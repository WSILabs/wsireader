package wsireader

import (
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// closeTrackingReader is stripsTestReader with a Close that is recorded.
// Each tile read stays in flight for 50 ms. Close counts the reads in
// flight when it runs, and each read whether the reader was closed by the
// time it finished: a slide's mmap readers fault there.
type closeTrackingReader struct {
	stripsTestReader
	started          chan struct{}
	startOnce        atomic.Bool
	inFlight         atomic.Int32
	reads            atomic.Int32
	closed           atomic.Bool
	inFlightAtClose  atomic.Int32
	readsAfterClose  atomic.Int32
	readBeforeFinish time.Duration // how long a read stays in flight
}

func newCloseTrackingReader() *closeTrackingReader {
	return &closeTrackingReader{started: make(chan struct{}), readBeforeFinish: 50 * time.Millisecond}
}

func (r *closeTrackingReader) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	r.inFlight.Add(1)
	defer r.inFlight.Add(-1)
	r.reads.Add(1)
	if r.startOnce.CompareAndSwap(false, true) {
		close(r.started)
	}
	time.Sleep(r.readBeforeFinish)
	if r.closed.Load() {
		r.readsAfterClose.Add(1)
	}
	return r.stripsTestReader.ImageRawTile(image, level, tx, ty)
}

func (r *closeTrackingReader) Close() error {
	r.inFlightAtClose.Add(r.inFlight.Load())
	r.closed.Store(true)
	return nil
}

// checkNoReadAcrossClose fails if a tile read was in flight when the
// reader closed, or finished after it.
func checkNoReadAcrossClose(t *testing.T, r *closeTrackingReader) {
	t.Helper()
	if n := r.inFlightAtClose.Load(); n != 0 {
		t.Errorf("%d tile reads in flight when the reader closed", n)
	}
	if n := r.readsAfterClose.Load(); n != 0 {
		t.Errorf("%d tile reads finished after the reader closed", n)
	}
}

// waitStarted waits for the first tile read.
func waitStarted(t *testing.T, r *closeTrackingReader) {
	t.Helper()
	select {
	case <-r.started: // the lookahead has workers reading tiles
	case <-time.After(5 * time.Second):
		t.Fatal("no tile read started")
	}
}

// TestSlideCloseClosesStripIterators: Slide.Close closes a strip iterator
// left open and waits for its decode workers before closing the reader.
// They used to keep reading tiles from a closed, unmapped file (#157).
func TestSlideCloseClosesStripIterators(t *testing.T) {
	r := newCloseTrackingReader()
	s := &Slide{r: r}
	it := s.imageScaledStrips(0, Region{Size: Size{W: 1000, H: 1000}}, Size{W: 1000, H: 1000}, 64)
	waitStarted(t, r)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	checkNoReadAcrossClose(t, r)
	if _, err := it.Next(); err != io.ErrClosedPipe {
		t.Errorf("Next after Slide.Close: %v, want io.ErrClosedPipe", err)
	}
	if err := it.Close(); err != nil {
		t.Errorf("Close after Slide.Close: %v", err)
	}
	s.itersMu.Lock()
	n := len(s.iters)
	s.itersMu.Unlock()
	if n != 0 {
		t.Errorf("%d iterators still tracked", n)
	}
}

// TestStripIteratorUntracked: an iterator the caller closes is no longer
// tracked, so Slide.Close has nothing left to close.
func TestStripIteratorUntracked(t *testing.T) {
	s := newTestSlideForStrips()
	it := s.imageScaledStrips(0, Region{Size: Size{W: 100, H: 100}}, Size{W: 50, H: 50}, 25)
	s.itersMu.Lock()
	tracked := len(s.iters)
	s.itersMu.Unlock()
	if tracked != 1 {
		t.Fatalf("%d iterators tracked, want 1", tracked)
	}
	it.Close()
	s.itersMu.Lock()
	tracked = len(s.iters)
	s.itersMu.Unlock()
	if tracked != 0 {
		t.Errorf("%d iterators tracked after Close, want 0", tracked)
	}
}

// TestStripIteratorConcurrentClose: a Close running alongside another
// returns only once the workers have stopped, so Slide.Close and the
// caller's Close can't let a worker outlive the reader.
func TestStripIteratorConcurrentClose(t *testing.T) {
	r := newCloseTrackingReader()
	s := &Slide{r: r}
	it := s.imageScaledStrips(0, Region{Size: Size{W: 1000, H: 1000}}, Size{W: 1000, H: 1000}, 64)
	waitStarted(t, r)
	done := make(chan struct{})
	go func() {
		it.Close()
		close(done)
	}()
	// Slide.Close's Close starts once the caller's has: a worker is still
	// reading (each read takes 50 ms).
	deadline := time.Now().Add(5 * time.Second)
	for {
		it.mu.Lock()
		closing := it.closed
		it.mu.Unlock()
		if closing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the caller's Close didn't start")
		}
		time.Sleep(time.Millisecond)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	checkNoReadAcrossClose(t, r)
}

// TestSlideCloseConcurrent: of two Slide.Close calls at once, the second
// used to find no iterators (the first had taken them) and close the
// reader while the first still waited for the workers.
func TestSlideCloseConcurrent(t *testing.T) {
	r := newCloseTrackingReader()
	s := &Slide{r: r}
	it := s.imageScaledStrips(0, Region{Size: Size{W: 1000, H: 1000}}, Size{W: 1000, H: 1000}, 64)
	defer it.Close()
	waitStarted(t, r)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	checkNoReadAcrossClose(t, r)
}

// TestStripIteratorAfterSlideClose: an iterator made after Slide.Close
// starts no workers and reads nothing; its Next returns io.ErrClosedPipe.
// It used to read tiles from the closed reader and stay tracked.
func TestStripIteratorAfterSlideClose(t *testing.T) {
	r := newCloseTrackingReader()
	s := &Slide{r: r}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	it := s.imageScaledStrips(0, Region{Size: Size{W: 1000, H: 1000}}, Size{W: 1000, H: 1000}, 64)
	defer it.Close()
	if _, err := it.Next(); err != io.ErrClosedPipe {
		t.Errorf("Next: %v, want io.ErrClosedPipe", err)
	}
	time.Sleep(20 * time.Millisecond) // a worker, if any, would have started a read
	if n := r.reads.Load(); n != 0 {
		t.Errorf("%d tile reads after Slide.Close", n)
	}
	s.itersMu.Lock()
	n := len(s.iters)
	s.itersMu.Unlock()
	if n != 0 {
		t.Errorf("%d iterators tracked after Slide.Close", n)
	}
}

// gateReader is stripsTestReader whose tile reads wait for gate.
type gateReader struct {
	stripsTestReader
	gate     chan struct{}
	inDecode atomic.Int32
}

func (r *gateReader) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	r.inDecode.Add(1)
	<-r.gate
	return r.stripsTestReader.ImageRawTile(image, level, tx, ty)
}

// TestStripIteratorCloseFullCache: Close wakes a lookahead waiting for
// room in a full cache. Before the cache was shut down on Close, nothing
// woke it but a worker producing a tile, so it could wait forever: it
// reserved tiles while the cancelled workers exited, until the cache held
// only queued requests (the independent review hung it within a few
// hundred rounds). Here 4 workers hold 4 tiles in decode, 4 more requests
// are queued, and the lookahead waits for room in the 8-tile cache. Close
// runs, and the lookahead must exit while the decodes are still held.
func TestStripIteratorCloseFullCache(t *testing.T) {
	for round := 0; round < 20; round++ {
		r := &gateReader{gate: make(chan struct{})}
		s := &Slide{r: r, readBudget: 1} // cache capacity: the floor of 8
		it := s.imageScaledStrips(0, Region{Size: Size{W: 1000, H: 1000}}, Size{W: 1000, H: 1000}, 64,
			WithStripWorkers(4), WithStripLookahead(16))
		if it.cache.capacity != 8 {
			t.Fatalf("cache capacity %d, want 8", it.cache.capacity)
		}
		waitUntil(t, "a full cache with the lookahead waiting", func() bool {
			return len(it.cache.entries) == 8 && it.cache.waiting == 1
		}, it.cache)
		done := make(chan struct{})
		go func() {
			s.Close()
			close(done)
		}()
		deadline := time.Now().Add(5 * time.Second)
		for {
			it.mu.Lock()
			closing := it.closed
			it.mu.Unlock()
			if closing {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("Close didn't start")
			}
			time.Sleep(time.Millisecond)
		}
		lookaheadExited := make(chan struct{})
		go func() {
			it.lookaheadDone.Wait()
			close(lookaheadExited)
		}()
		select {
		case <-lookaheadExited:
		case <-time.After(5 * time.Second):
			close(r.gate)
			t.Fatalf("round %d: the lookahead still waits for cache room after Close", round)
		}
		close(r.gate)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("round %d: Slide.Close hung", round)
		}
	}
}
