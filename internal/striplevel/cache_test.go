package striplevel

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wsilabs/wsireader/decoder"
)

func grayLoad(n int, calls *atomic.Int32) func() (*decoder.Image, error) {
	return func() (*decoder.Image, error) {
		calls.Add(1)
		return decoder.NewImageFormat(n, 1, decoder.Gray8), nil
	}
}

// Least recently used levels go first; an evicted level loads again.
func TestStripCacheEvictsLRU(t *testing.T) {
	c := NewCache(100)
	a, b, d := &Level{}, &Level{}, &Level{}
	var la, lb, ld atomic.Int32
	c.get(a, grayLoad(40, &la))
	c.get(b, grayLoad(40, &lb))
	c.get(a, grayLoad(40, &la)) // a is now the most recent
	c.get(d, grayLoad(40, &ld)) // 120 > 100: b goes
	if got := c.ResidentBytes(); got != 80 {
		t.Errorf("resident %d bytes, want 80", got)
	}
	c.get(a, grayLoad(40, &la))
	c.get(b, grayLoad(40, &lb))
	if la.Load() != 1 || lb.Load() != 2 || ld.Load() != 1 {
		t.Errorf("loads a %d b %d d %d, want 1, 2, 1", la.Load(), lb.Load(), ld.Load())
	}
	c.SetMaxBytes(40)
	if got := c.ResidentBytes(); got != 40 {
		t.Errorf("after shrinking: resident %d bytes, want 40", got)
	}
}

// A level larger than the cache is kept alone rather than reassembled for
// every read.
func TestStripCacheOversizeKeptAlone(t *testing.T) {
	c := NewCache(10)
	a, b := &Level{}, &Level{}
	var la, lb atomic.Int32
	c.get(a, grayLoad(40, &la))
	c.get(a, grayLoad(40, &la))
	if la.Load() != 1 || c.ResidentBytes() != 40 {
		t.Errorf("loads %d, resident %d; want 1 and 40", la.Load(), c.ResidentBytes())
	}
	c.get(b, grayLoad(30, &lb))
	if c.ResidentBytes() != 30 {
		t.Errorf("resident %d, want only the newest level's 30", c.ResidentBytes())
	}
}

// Concurrent misses share one load; a failed load isn't kept.
func TestStripCacheSharedLoadAndErrors(t *testing.T) {
	c := NewCache(1 << 20)
	a := &Level{}
	var calls atomic.Int32
	slow := func() (*decoder.Image, error) {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return decoder.NewImageFormat(8, 8, decoder.Gray8), nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if img, err := c.get(a, slow); err != nil || img == nil {
				t.Errorf("get: %v", err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("%d loads, want 1", calls.Load())
	}

	b := &Level{}
	boom := errors.New("boom")
	var fails atomic.Int32
	fail := func() (*decoder.Image, error) { fails.Add(1); return nil, boom }
	for i := 0; i < 2; i++ {
		if _, err := c.get(b, fail); !errors.Is(err, boom) {
			t.Errorf("err = %v, want boom", err)
		}
	}
	if fails.Load() != 2 {
		t.Errorf("%d failed loads, want 2 (errors aren't kept)", fails.Load())
	}
}

// Cached reports a loaded level's pixels without loading, nil for a level
// not held (never loaded, failed, or evicted); MaxBytes follows SetMaxBytes.
func TestStripCacheCachedAndMaxBytes(t *testing.T) {
	c := NewCache(100)
	a, b := &Level{}, &Level{}
	if c.Cached(a) != nil {
		t.Fatal("Cached before any load is not nil")
	}
	var la, lb atomic.Int32
	px, _ := c.get(a, grayLoad(60, &la))
	if got := c.Cached(a); got != px || got == nil {
		t.Fatalf("Cached(a) = %p, want the loaded %p", got, px)
	}
	c.get(b, grayLoad(60, &lb)) // 120 > 100: a goes
	if c.Cached(a) != nil || c.Cached(b) == nil {
		t.Errorf("after eviction: Cached(a) %v, Cached(b) %v; want nil and b's pixels", c.Cached(a) != nil, c.Cached(b) != nil)
	}
	if la.Load() != 1 {
		t.Errorf("Cached loaded a: %d loads", la.Load())
	}
	if c.MaxBytes() != 100 {
		t.Errorf("MaxBytes %d, want 100", c.MaxBytes())
	}
	c.SetMaxBytes(7)
	if c.MaxBytes() != 7 {
		t.Errorf("MaxBytes %d after SetMaxBytes(7)", c.MaxBytes())
	}
}
