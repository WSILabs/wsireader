package leicascn

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/wsilabs/wsireader"
)

// helperBuildCompositeLevel builds a real compositeLevel for the
// given fixture's level 0. Shared across the multi-region tests.
func helperBuildCompositeLevel(t *testing.T, fixture string, level int) *compositeLevel {
	t.Helper()
	c, tf, _ := openSCNTestFile(t, fixture)
	var mains []Image
	for _, img := range c.Images {
		if !IsAuxiliary(img, c) {
			mains = append(mains, img)
		}
	}
	composite, err := ComposePyramid(mains, c)
	if err != nil {
		t.Fatal(err)
	}
	if level >= len(composite) {
		t.Fatalf("level %d out of range (composite has %d levels)", level, len(composite))
	}
	cl := composite[level]
	regions := make([]*tiledRegion, len(cl.Regions))
	for i, rl := range cl.Regions {
		tr, err := newTiledRegion(rl, tf, tf.ReaderAt())
		if err != nil {
			t.Fatal(err)
		}
		regions[i] = tr
	}
	cmpl, err := newCompositeLevel(level, level, 0, cl, regions, &blankTiles{})
	if err != nil {
		t.Fatal(err)
	}
	return cmpl
}

func TestCompositeLevel_Leica1_SingleRegion(t *testing.T) {
	cl := helperBuildCompositeLevel(t, "Leica-1.scn", 0)
	if cl.size.W != 36832 || cl.size.H != 38432 {
		t.Errorf("size = %v, want 36832×38432", cl.size)
	}
	if cl.tileSize.W != 512 || cl.tileSize.H != 512 {
		t.Errorf("tileSize = %v, want 512×512", cl.tileSize)
	}
	if cl.grid.W != 72 || cl.grid.H != 76 {
		t.Errorf("grid = %v, want 72×76", cl.grid)
	}
	if len(cl.regions) != 1 || len(cl.regionBounds) != 1 {
		t.Fatalf("regions=%d, bounds=%d, want 1 each", len(cl.regions), len(cl.regionBounds))
	}
	// Single-region composite: bounds[0] must be (0, 0, full size).
	rb := cl.regionBounds[0]
	if rb.OffsetX != 0 || rb.OffsetY != 0 ||
		rb.PixelSizeX != 36832 || rb.PixelSizeY != 38432 {
		t.Errorf("regionBounds[0] = %+v, want full coverage", rb)
	}

	// L0 (0, 0) → real region tile.
	b, err := cl.Tile(0, 0)
	if err != nil {
		t.Fatalf("Tile(0,0): %v", err)
	}
	if !bytes.Equal(b[:2], []byte{0xFF, 0xD8}) {
		t.Errorf("first 2 bytes = % x, want FF D8", b[:2])
	}
}

// Leica-2's four regions make a stitched level (#152): the grid stacks the
// regions' own tile grids, one band of rows per region, and each cell is
// its region's stored tile byte for byte. Each region keeps its exact
// offset (region 0's was snapped from y 24427 to 24064), and no cell is a
// blank tile.
func TestCompositeLevel_Leica2_MultiRegion_StackedBands(t *testing.T) {
	cl := helperBuildCompositeLevel(t, "Leica-2.scn", 0)
	if got := len(cl.regions); got != 4 {
		t.Fatalf("regions = %d, want 4", got)
	}
	// 39168 and 39360 px wide: 77 tiles each; 51, 46, 46 and 51 rows.
	if !cl.stitched || cl.grid != (wsireader.Size{W: 77, H: 194}) || fmt.Sprint(cl.bandRow) != "[0 51 97 143]" {
		t.Errorf("stitched %v, grid %v, bands %v; want true, 77x194, [0 51 97 143]", cl.stitched, cl.grid, cl.bandRow)
	}
	if cl.size != (wsireader.Size{W: 44956, H: 139277}) {
		t.Errorf("size %v, want the union 44956x139277", cl.size)
	}
	if rb := cl.regionBounds[0]; rb != (regionBound{OffsetX: 5382, OffsetY: 24427, PixelSizeX: 39168, PixelSizeY: 26048}) {
		t.Errorf("region 0 at %+v, want (5382, 24427) 39168x26048", rb)
	}
	for r, reg := range cl.regions {
		for _, c := range [][2]int{{0, 0}, {reg.grid.W - 1, 0}, {reg.grid.W / 2, reg.grid.H / 2}, {reg.grid.W - 1, reg.grid.H - 1}} {
			got, err := cl.Tile(c[0], cl.bandRow[r]+c[1])
			if err != nil {
				t.Fatalf("Tile(%d,%d): %v", c[0], cl.bandRow[r]+c[1], err)
			}
			want, err := reg.Tile(0, c[0], c[1])
			if err != nil {
				t.Fatalf("region %d Tile(%d,%d): %v", r, c[0], c[1], err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("cell (%d,%d) != region %d tile (%d,%d) (%d vs %d bytes)",
					c[0], cl.bandRow[r]+c[1], r, c[0], c[1], len(got), len(want))
			}
		}
	}
	// No blank tile counts toward the size bounds.
	maxBody := 0
	for _, reg := range cl.regions {
		maxBody = max(maxBody, reg.bodyMaxSize())
	}
	if cl.TileMaxSize() != cl.maxTile || cl.TileBodyMaxSize() != maxBody {
		t.Errorf("TileMaxSize %d, TileBodyMaxSize %d; want %d, %d (stored tiles only)",
			cl.TileMaxSize(), cl.TileBodyMaxSize(), cl.maxTile, maxBody)
	}
}

func TestCompositeLevel_Fluorescence_PerChannelTile(t *testing.T) {
	cl := helperBuildCompositeLevel(t, "Leica-Fluorescence-1.scn", 0)
	if cl.sizeC != 3 {
		t.Fatalf("sizeC = %d, want 3", cl.sizeC)
	}
	tiles := make([][]byte, 3)
	for c := 0; c < 3; c++ {
		b, err := cl.tileChannel(c, 0, 0)
		if err != nil {
			t.Fatalf("tileChannel(C=%d,0,0): %v", c, err)
		}
		tiles[c] = b
	}
	if bytes.Equal(tiles[0], tiles[1]) || bytes.Equal(tiles[0], tiles[2]) {
		t.Error("tileChannel returned identical bytes across channels (should differ)")
	}
}

func TestCompositeLevel_OOBReturnsErrTileOutOfBounds(t *testing.T) {
	cl := helperBuildCompositeLevel(t, "Leica-1.scn", 0)
	for _, p := range []struct{ x, y int }{
		{-1, 0},
		{0, -1},
		{cl.grid.W, 0},
		{0, cl.grid.H},
	} {
		_, err := cl.Tile(p.x, p.y)
		if !errors.Is(err, wsireader.ErrTileOutOfBounds) {
			t.Errorf("(%d,%d): got %v, want ErrTileOutOfBounds", p.x, p.y, err)
		}
	}
}

func TestCompositeLevel_TileChannel_RejectsChannelOutOfRange(t *testing.T) {
	cl := helperBuildCompositeLevel(t, "Leica-1.scn", 0)
	for _, c := range []int{-1, cl.sizeC} {
		_, err := cl.tileChannel(c, 0, 0)
		if !errors.Is(err, errChannelOutOfRange) {
			t.Errorf("tileChannel(c=%d): got %v, want errChannelOutOfRange", c, err)
		}
	}
}

func TestCompositeLevel_TileEqualsTileInto(t *testing.T) {
	cl := helperBuildCompositeLevel(t, "Leica-1.scn", 0)
	buf := make([]byte, cl.TileMaxSize())
	for _, p := range []struct{ x, y int }{
		{0, 0},
		{cl.grid.W - 1, 0},
		{cl.grid.W / 2, cl.grid.H / 2},
	} {
		a, errA := cl.Tile(p.x, p.y)
		n, errB := cl.TileInto(p.x, p.y, buf)
		if (errA == nil) != (errB == nil) {
			t.Errorf("(%d,%d): Tile err=%v, TileInto err=%v", p.x, p.y, errA, errB)
			continue
		}
		if errA != nil {
			continue
		}
		if !bytes.Equal(a, buf[:n]) {
			t.Errorf("(%d,%d): Tile %d bytes != TileInto %d bytes",
				p.x, p.y, len(a), n)
		}
	}
}

func TestBlankTile_ValidJPEG(t *testing.T) {
	b, err := (&blankTiles{}).get(512, 512)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b[:2], []byte{0xFF, 0xD8}) {
		t.Errorf("first 2 = % x, want FF D8 (SOI)", b[:2])
	}
	if !bytes.Equal(b[len(b)-2:], []byte{0xFF, 0xD9}) {
		t.Errorf("last 2 = % x, want FF D9 (EOI)", b[len(b)-2:])
	}
}

func TestBlankTile_Cached(t *testing.T) {
	bt := &blankTiles{}
	a, _ := bt.get(256, 256)
	b, _ := bt.get(256, 256)
	// Cache returns the same underlying slice. We don't require
	// pointer-equality (the cache could be defensive in a future
	// refactor), but the byte content must match.
	if !bytes.Equal(a, b) {
		t.Error("blankTiles cache returned divergent bytes for the same key")
	}
}

func TestBlankTile_RejectsBadDims(t *testing.T) {
	bt := &blankTiles{}
	if _, err := bt.get(0, 100); err == nil {
		t.Error("expected error for w=0")
	}
	if _, err := bt.get(100, -1); err == nil {
		t.Error("expected error for h<0")
	}
}
