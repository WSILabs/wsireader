package ometiff

import (
	"bytes"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/tiff"
)

func grayLoad(n int, calls *atomic.Int32) func() (*decoder.Image, error) {
	return func() (*decoder.Image, error) {
		calls.Add(1)
		return decoder.NewImageFormat(n, 1, decoder.Gray8), nil
	}
}

// Least recently used levels go first; an evicted level loads again.
func TestStripCacheEvictsLRU(t *testing.T) {
	c := newStripCache(100)
	a, b, d := &stripImage{}, &stripImage{}, &stripImage{}
	var la, lb, ld atomic.Int32
	c.get(a, grayLoad(40, &la))
	c.get(b, grayLoad(40, &lb))
	c.get(a, grayLoad(40, &la)) // a is now the most recent
	c.get(d, grayLoad(40, &ld)) // 120 > 100: b goes
	if got := c.residentBytes(); got != 80 {
		t.Errorf("resident %d bytes, want 80", got)
	}
	c.get(a, grayLoad(40, &la))
	c.get(b, grayLoad(40, &lb))
	if la.Load() != 1 || lb.Load() != 2 || ld.Load() != 1 {
		t.Errorf("loads a %d b %d d %d, want 1, 2, 1", la.Load(), lb.Load(), ld.Load())
	}
	c.setMaxBytes(40)
	if got := c.residentBytes(); got != 40 {
		t.Errorf("after shrinking: resident %d bytes, want 40", got)
	}
}

// A level larger than the cache is kept alone rather than reassembled for
// every read.
func TestStripCacheOversizeKeptAlone(t *testing.T) {
	c := newStripCache(10)
	a, b := &stripImage{}, &stripImage{}
	var la, lb atomic.Int32
	c.get(a, grayLoad(40, &la))
	c.get(a, grayLoad(40, &la))
	if la.Load() != 1 || c.residentBytes() != 40 {
		t.Errorf("loads %d, resident %d; want 1 and 40", la.Load(), c.residentBytes())
	}
	c.get(b, grayLoad(30, &lb))
	if c.residentBytes() != 30 {
		t.Errorf("resident %d, want only the newest level's 30", c.residentBytes())
	}
}

// Concurrent misses share one load; a failed load isn't kept.
func TestStripCacheSharedLoadAndErrors(t *testing.T) {
	c := newStripCache(1 << 20)
	a := &stripImage{}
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

	b := &stripImage{}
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

// openZStackTiler opens palette-zstack.ome.tif (every level in strips) as
// the OME reader itself.
func openZStackTiler(t *testing.T) *tiler {
	t.Helper()
	b, err := os.ReadFile("testdata/palette-zstack.ome.tif")
	if err != nil {
		t.Fatal(err)
	}
	file, err := tiff.Open(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	r, err := openFromTIFFFile(file, &format.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return r.(*tiler)
}

// Strip levels read through the slide's cache: a level is assembled once
// and its entry reused by later reads.
func TestStripLevelsUseCache(t *testing.T) {
	tl := openZStackTiler(t)
	si, ok := tl.levels[0][0].(*stripImage)
	if !ok || si.cache != tl.strips {
		t.Fatalf("plane 0 level 0 is %T, not a stripImage on the tiler's cache", tl.levels[0][0])
	}
	read := func() {
		if _, err := tl.ImageDecodedTile(0, 0, 0, 0, decoder.DecodeOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	read()
	tl.strips.mu.Lock()
	e := tl.strips.entries[si]
	tl.strips.mu.Unlock()
	if e == nil || e.pixels == nil || tl.strips.residentBytes() != 40*30 {
		t.Fatalf("after one read: entry %v, %d bytes resident; want the 40 × 30 level cached", e, tl.strips.residentBytes())
	}
	read()
	tl.strips.mu.Lock()
	again := tl.strips.entries[si]
	tl.strips.mu.Unlock()
	if again != e {
		t.Error("a second read assembled the level again")
	}
}

// SetReadBudget bounds the reader's assembled strip levels: reading every
// plane of palette-zstack.ome.tif (6 level-0 planes of 1,200 bytes) keeps
// at most the budget's share, and the cache holds the latest levels.
func TestStripCacheFollowsReadBudget(t *testing.T) {
	tl := openZStackTiler(t)
	tl.SetReadBudget(2500 * stripCacheShare)
	for id := range tl.levels {
		for lv := range tl.levels[id] {
			if _, err := tl.ImageDecodedTile(id, lv, 0, 0, decoder.DecodeOptions{}); err != nil {
				t.Fatalf("plane %d level %d: %v", id, lv, err)
			}
			if got := tl.strips.residentBytes(); got > 2500 || got == 0 {
				t.Fatalf("after plane %d level %d: %d bytes resident, want 1–2500", id, lv, got)
			}
		}
	}
}

// The Slide's WithMemoryBudget reaches the cache through SetReadBudget.
func TestReadBudgetReachesStripCache(t *testing.T) {
	const budget = 80 << 20
	s, err := wsireader.OpenFile("testdata/palette-zstack.ome.tif", wsireader.WithMemoryBudget(budget))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v any = s
	var tl *tiler
	for i := 0; v != nil && tl == nil && i <= maxUnwrapHops; i++ {
		if x, ok := v.(*tiler); ok {
			tl = x
			break
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			break
		}
		v = u.UnwrapReader()
	}
	if tl == nil {
		t.Fatal("no OME tiler behind the slide")
	}
	tl.strips.mu.Lock()
	got := tl.strips.maxBytes
	tl.strips.mu.Unlock()
	if got != budget/stripCacheShare {
		t.Errorf("cache holds %d bytes, want %d (1/%d of the budget)", got, budget/stripCacheShare, stripCacheShare)
	}
}
