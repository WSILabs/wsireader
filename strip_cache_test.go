package wsireader

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/wsilabs/wsireader/decoder"
)

func TestTileCachePutGet(t *testing.T) {
	c := newTileCache(10)
	img := decoder.NewImage(16, 16)

	c.put(tileKey{tx: 0, ty: 0}, img, nil)

	got, err, ok := c.tryGet(tileKey{tx: 0, ty: 0})
	if !ok {
		t.Fatalf("tryGet: not found")
	}
	if err != nil {
		t.Errorf("err: %v, want nil", err)
	}
	if got != img {
		t.Errorf("img pointer mismatch")
	}
}

func TestTileCacheTryGetMissing(t *testing.T) {
	c := newTileCache(10)
	_, _, ok := c.tryGet(tileKey{tx: 5, ty: 7})
	if ok {
		t.Errorf("tryGet missing key: ok=true, want false")
	}
}

func TestTileCacheWaitForDecode(t *testing.T) {
	c := newTileCache(10)
	k := tileKey{tx: 0, ty: 0}
	c.reserve(k) // mark as in-flight

	img := decoder.NewImage(16, 16)
	go func() {
		time.Sleep(50 * time.Millisecond)
		c.put(k, img, nil)
	}()

	got, err, ok := c.waitGet(k, nil)
	if !ok {
		t.Fatalf("waitGet: cache miss after put")
	}
	if err != nil {
		t.Errorf("err: %v", err)
	}
	if got != img {
		t.Errorf("img pointer mismatch")
	}
}

func TestTileCacheWaitGetError(t *testing.T) {
	c := newTileCache(10)
	k := tileKey{tx: 0, ty: 0}
	c.reserve(k)

	want := errors.New("decode failed")
	go func() {
		time.Sleep(20 * time.Millisecond)
		c.put(k, nil, want)
	}()

	_, err, ok := c.waitGet(k, nil)
	if !ok {
		t.Fatalf("waitGet: should report cache hit even on error")
	}
	if err != want {
		t.Errorf("err: got %v, want %v", err, want)
	}
}

func TestTileCacheRefCountEviction(t *testing.T) {
	c := newTileCache(2) // capacity 2

	k1 := tileKey{tx: 1, ty: 0}
	k2 := tileKey{tx: 2, ty: 0}
	k3 := tileKey{tx: 3, ty: 0}

	c.put(k1, decoder.NewImage(16, 16), nil)
	c.put(k2, decoder.NewImage(16, 16), nil)

	// k1's refCount is 0 (no consumer); k2's also 0. Putting k3
	// should evict the oldest entry with refCount=0 (k1).
	c.put(k3, decoder.NewImage(16, 16), nil)

	if _, _, ok := c.tryGet(k1); ok {
		t.Errorf("k1 should have been evicted")
	}
	if _, _, ok := c.tryGet(k2); !ok {
		t.Errorf("k2 should still be present")
	}
	if _, _, ok := c.tryGet(k3); !ok {
		t.Errorf("k3 should be present")
	}
}

func TestTileCacheRefCountBlocksEviction(t *testing.T) {
	c := newTileCache(2)
	k1 := tileKey{tx: 1, ty: 0}
	k2 := tileKey{tx: 2, ty: 0}
	k3 := tileKey{tx: 3, ty: 0}

	c.put(k1, decoder.NewImage(16, 16), nil)
	c.put(k2, decoder.NewImage(16, 16), nil)

	// Increment refCount on both — neither can be evicted.
	c.acquire(k1)
	c.acquire(k2)

	// Putting k3 should block waiting for an entry to free up.
	done := make(chan struct{})
	go func() {
		c.put(k3, decoder.NewImage(16, 16), nil)
		close(done)
	}()

	select {
	case <-done:
		t.Errorf("put completed despite all entries having refCount > 0")
	case <-time.After(50 * time.Millisecond):
		// OK — put is blocked.
	}

	// Release one entry; put should unblock.
	c.release(k1)
	select {
	case <-done:
		// OK — put completed after release.
	case <-time.After(500 * time.Millisecond):
		t.Errorf("put did not unblock after release")
	}
}

func TestTileCacheConcurrentAccess(t *testing.T) {
	c := newTileCache(100)
	const N = 50
	var wg sync.WaitGroup
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k := tileKey{tx: i, ty: 0}
			c.put(k, decoder.NewImage(16, 16), nil)
			if _, _, ok := c.tryGet(k); !ok {
				t.Errorf("concurrent put/tryGet %d: ok=false", i)
			}
		}(i)
	}
	wg.Wait()
}

// TestTileCacheReserveOrAcquirePinsAgainstEviction is the regression for the
// "tile missing from cache" flake: the consumer's reserve()+waitGet() left a
// window in which an unpinned, produced entry could be evicted between the two
// lock holds. reserveOrAcquire pins atomically, so a held tile survives churn.
func TestTileCacheReserveOrAcquirePinsAgainstEviction(t *testing.T) {
	c := newTileCache(2) // tiny → every new reservation forces an eviction
	k0 := tileKey{0, 0}
	if created := c.reserveOrAcquire(k0); !created {
		t.Fatal("k0 should be newly created")
	}
	c.put(k0, decoder.NewImage(1, 1), nil)

	// Churn many other tiles through the 2-slot cache. Each is pinned for its
	// turn then released, so it becomes the eviction victim — never k0, which
	// stays pinned.
	for i := 1; i <= 32; i++ {
		ki := tileKey{i, 0}
		c.reserveOrAcquire(ki)
		c.put(ki, decoder.NewImage(1, 1), nil)
		c.release(ki)
	}

	// k0 was pinned the whole time → must still be retrievable.
	img, err, ok := c.waitGet(k0, nil)
	if !ok || img == nil || err != nil {
		t.Fatalf("pinned k0 was evicted: ok=%v img=%v err=%v", ok, img, err)
	}
	c.release(k0)

	// reserveOrAcquire reports created correctly: existing → false, fresh → true.
	if created := c.reserveOrAcquire(k0); created {
		t.Error("k0 still present, want created=false")
	}
	c.release(k0)
	if created := c.reserveOrAcquire(tileKey{999, 999}); !created {
		t.Error("fresh key, want created=true")
	}
	c.release(tileKey{999, 999})
}

// TestTileCacheNoDoubleInsert: two callers wait in a full cache to insert
// the same key. Producing one in-flight entry lets the first insert it;
// the second must then find it rather than insert it again once a second
// entry is produced. It used to insert it twice, leaving an LRU element
// without a map entry, and a later eviction scan panicked (#159). In a
// strip iterator the pair is the lookahead's reserve and Next's
// reserveOrAcquire. The put pair didn't corrupt the cache before either
// (the second put evicted the first's ready entry and inserted it again),
// and a worker's put never waits: its key is reserved and in flight.
func TestTileCacheNoDoubleInsert(t *testing.T) {
	img := &decoder.Image{Width: 1, Height: 1}
	reserve := func(c *tileCache, k tileKey) { c.reserve(k) }
	acquire := func(c *tileCache, k tileKey) { c.reserveOrAcquire(k) }
	put := func(c *tileCache, k tileKey) { c.put(k, img, nil) }
	for _, op := range []struct {
		name   string
		do     [2]func(c *tileCache, k tileKey)
		pinned int // k's refCount afterwards
	}{
		{"reserve", [2]func(*tileCache, tileKey){reserve, reserve}, 0},
		{"reserveOrAcquire", [2]func(*tileCache, tileKey){acquire, acquire}, 2},
		{"reserve+reserveOrAcquire", [2]func(*tileCache, tileKey){reserve, acquire}, 1},
		{"put", [2]func(*tileCache, tileKey){put, put}, 0},
	} {
		t.Run(op.name, func(t *testing.T) {
			c := newTileCache(2)
			a, b, k := tileKey{0, 0}, tileKey{1, 0}, tileKey{2, 0}
			c.reserve(a)
			c.reserve(b) // full, both in flight: nothing can be evicted
			var wg sync.WaitGroup
			for _, do := range op.do {
				wg.Add(1)
				go func() {
					defer wg.Done()
					do(c, k)
				}()
			}
			waitUntil(t, "both callers waiting", func() bool { return c.waiting == 2 }, c)
			c.put(a, img, nil)
			waitUntil(t, "k inserted", func() bool { _, ok := c.entries[k]; return ok }, c)
			c.put(b, img, nil)
			done := make(chan struct{})
			go func() { wg.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("callers didn't return")
			}
			checkTileCacheConsistent(t, c)
			if e := c.entries[k]; e == nil || e.refCount != op.pinned {
				t.Errorf("k's entry %+v, want one pinned %d times", e, op.pinned)
			}
		})
	}
}

// TestTileCacheShutdown: shutdown wakes a caller waiting for room, and
// afterwards nothing new is cached or waited for. Without it, a strip
// iterator's lookahead could wait forever on Close in a cache full of
// tiles no worker would decode.
func TestTileCacheShutdown(t *testing.T) {
	c := newTileCache(2)
	c.reserve(tileKey{0, 0})
	c.reserve(tileKey{1, 0}) // full, both in flight: nothing can be evicted
	got := make(chan bool, 1)
	go func() { got <- c.reserve(tileKey{2, 0}) }()
	waitUntil(t, "the caller waiting", func() bool { return c.waiting == 1 }, c)
	c.shutdown()
	select {
	case ok := <-got:
		if ok {
			t.Error("reserve after shutdown reserved the key")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown didn't wake the waiting reserve")
	}
	if c.reserveOrAcquire(tileKey{3, 0}) {
		t.Error("reserveOrAcquire after shutdown reserved a new key")
	}
	c.put(tileKey{4, 0}, &decoder.Image{Width: 1, Height: 1}, nil)
	c.put(tileKey{0, 0}, &decoder.Image{Width: 1, Height: 1}, nil) // reserved: still stored
	checkTileCacheConsistent(t, c)
	if len(c.entries) != 2 {
		t.Errorf("%d entries after shutdown, want the 2 reserved before", len(c.entries))
	}
	if img, _, ok := c.tryGet(tileKey{0, 0}); !ok || img == nil {
		t.Error("a reserved tile put after shutdown wasn't stored")
	}
}

// waitUntil polls cond under c.mu for up to 5 s.
func waitUntil(t *testing.T, what string, cond func() bool, c *tileCache) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		ok := cond()
		c.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// checkTileCacheConsistent: every LRU element has its key's map entry,
// which points back at it, and there is one element per entry.
func checkTileCacheConsistent(t *testing.T, c *tileCache) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lru.Len() != len(c.entries) {
		t.Errorf("%d LRU elements, %d entries", c.lru.Len(), len(c.entries))
	}
	for e := c.lru.Front(); e != nil; e = e.Next() {
		k := e.Value.(tileKey)
		if ent := c.entries[k]; ent == nil || ent.lruElem != e {
			t.Errorf("LRU element for %v has no entry pointing back at it", k)
		}
	}
}
