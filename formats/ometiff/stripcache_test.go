package ometiff

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/striplevel"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// The strip cache's own unit tests are in internal/striplevel; these check
// that the OME reader puts its strip levels on one cache sized by its read
// budget.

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
	si, ok := tl.levels[0][0].(*striplevel.Level)
	if !ok || tl.strips == nil {
		t.Fatalf("plane 0 level 0 is %T, not a striplevel.Level (tiler's cache %p)", tl.levels[0][0], tl.strips)
	}
	read := func() {
		if _, err := tl.ImageDecodedTile(0, 0, 0, 0, decoder.DecodeOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	read()
	// The level's pixels are in the tiler's cache only if the level is on
	// that cache (a level on a cache of its own leaves the tiler's empty).
	px := tl.strips.Cached(si)
	if px == nil || tl.strips.ResidentBytes() != 40*30 {
		t.Fatalf("after one read: cached pixels %v, %d bytes resident; want the 40 × 30 level cached on the tiler's cache", px != nil, tl.strips.ResidentBytes())
	}
	read()
	if again := tl.strips.Cached(si); again != px {
		t.Error("a second read assembled the level again")
	}
}

// SetReadBudget bounds the reader's assembled strip levels: reading every
// plane of palette-zstack.ome.tif (6 level-0 planes of 1,200 bytes) keeps
// at most the budget's share, and the cache holds the latest levels.
func TestStripCacheFollowsReadBudget(t *testing.T) {
	tl := openZStackTiler(t)
	tl.SetReadBudget(2500 * striplevel.CacheShare)
	for id := range tl.levels {
		for lv := range tl.levels[id] {
			if _, err := tl.ImageDecodedTile(id, lv, 0, 0, decoder.DecodeOptions{}); err != nil {
				t.Fatalf("plane %d level %d: %v", id, lv, err)
			}
			if got := tl.strips.ResidentBytes(); got > 2500 || got == 0 {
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
	got := tl.strips.MaxBytes()
	if got != budget/striplevel.CacheShare {
		t.Errorf("cache holds %d bytes, want %d (1/%d of the budget)", got, budget/striplevel.CacheShare, striplevel.CacheShare)
	}
}

// A strip level's pixel-format error keeps the text it had while the strip
// levels were OME's: "ome: strip level: …", the cause still reachable.
func TestStripLevelPixelFormatErrorText(t *testing.T) {
	tl := openZStackTiler(t)
	_, err := tl.ImageDecodedTile(0, 0, 0, 0, decoder.DecodeOptions{Format: decoder.Gray16})
	if !errors.Is(err, decoder.ErrUnsupportedPixelFormat) || !strings.HasPrefix(err.Error(), "ome: strip level: ") {
		t.Errorf("Gray16 from a Gray8 strip level: %v; want ErrUnsupportedPixelFormat reading \"ome: strip level: …\"", err)
	}
	var pe *striplevel.PixelFormatError
	if !errors.As(err, &pe) {
		t.Errorf("%T doesn't wrap a *striplevel.PixelFormatError", err)
	}
	// Errors that weren't prefixed aren't now.
	_, err = tl.ImageDecodedTile(0, 0, 0, 0, decoder.DecodeOptions{Scale: 3})
	if err != decoder.ErrUnsupportedScale {
		t.Errorf("Scale 3: %v, want the bare ErrUnsupportedScale", err)
	}
	var te *wsireader.TileError
	if _, err = tl.ImageDecodedTile(0, 0, 99, 0, decoder.DecodeOptions{}); !errors.As(err, &te) || strings.HasPrefix(err.Error(), "ome:") {
		t.Errorf("out of grid: %v, want an unprefixed *wsireader.TileError", err)
	}
}
