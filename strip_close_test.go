package wsireader

import (
	"io"
	"sync/atomic"
	"testing"
	"time"
)

// closeTrackingReader is stripsTestReader with a Close that is recorded.
// Each tile read stays in flight for 50 ms and counts whether the reader
// was closed by the time it finished: a slide's mmap readers fault there.
type closeTrackingReader struct {
	stripsTestReader
	started         chan struct{}
	startOnce       atomic.Bool
	closed          atomic.Bool
	readsAfterClose atomic.Int32
}

func (r *closeTrackingReader) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	if r.startOnce.CompareAndSwap(false, true) {
		close(r.started)
	}
	time.Sleep(50 * time.Millisecond)
	if r.closed.Load() {
		r.readsAfterClose.Add(1)
	}
	return r.stripsTestReader.ImageRawTile(image, level, tx, ty)
}

func (r *closeTrackingReader) Close() error {
	r.closed.Store(true)
	return nil
}

// TestSlideCloseClosesStripIterators: Slide.Close closes a strip iterator
// left open and waits for its decode workers before closing the reader.
// They used to keep reading tiles from a closed, unmapped file (#157).
func TestSlideCloseClosesStripIterators(t *testing.T) {
	r := &closeTrackingReader{started: make(chan struct{})}
	s := &Slide{r: r}
	it := s.imageScaledStrips(0, Region{Size: Size{W: 1000, H: 1000}}, Size{W: 1000, H: 1000}, 64)
	select {
	case <-r.started: // the lookahead has workers reading tiles
	case <-time.After(5 * time.Second):
		t.Fatal("no tile read started")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if n := r.readsAfterClose.Load(); n != 0 {
		t.Errorf("%d tile reads finished after the reader closed", n)
	}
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
	r := &closeTrackingReader{started: make(chan struct{})}
	s := &Slide{r: r}
	it := s.imageScaledStrips(0, Region{Size: Size{W: 1000, H: 1000}}, Size{W: 1000, H: 1000}, 64)
	<-r.started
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
	if n := r.readsAfterClose.Load(); n != 0 {
		t.Errorf("%d tile reads finished after the reader closed", n)
	}
}
