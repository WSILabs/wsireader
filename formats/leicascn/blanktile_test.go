package leicascn

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// The uniform image encodes to the same bytes as the filled raster it
// replaced, including sizes that end in a partial MCU.
func TestBlankTileMatchesRaster(t *testing.T) {
	bt := &blankTiles{}
	for _, c := range []struct{ w, h int }{{512, 512}, {256, 256}, {17, 9}, {1, 1}} {
		got, err := bt.get(c.w, c.h)
		if err != nil {
			t.Fatalf("get(%d, %d): %v", c.w, c.h, err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, c.w, c.h))
		for i := range img.Pix {
			img.Pix[i] = 255
		}
		var want bytes.Buffer
		if err := jpeg.Encode(&want, img, &jpeg.Options{Quality: blankTileQuality}); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want.Bytes()) {
			t.Errorf("%dx%d: %d bytes, the raster encodes to %d", c.w, c.h, len(got), want.Len())
		}
	}
}

// Encoding a blank tile allocates nothing per pixel: a 1024 × 1024
// raster was 4 MiB.
func TestBlankTileAllocation(t *testing.T) {
	bt := &blankTiles{}
	n := testutil.AllocatedBytes(func() {
		if _, err := bt.get(1024, 1024); err != nil {
			t.Fatal(err)
		}
	})
	if n > 1<<20 {
		t.Errorf("a 1024x1024 blank tile allocated %d bytes, want at most 1 MiB", n)
	}
}

// Blank tiles have at most maxBlankTilePixels pixels; the check comes
// before any encoding. 0xaaaaaaaa × 64 is the tile size a fuzzed file
// declared (733 GB as a raster).
func TestBlankTileLimit(t *testing.T) {
	bt := &blankTiles{}
	for _, c := range []struct{ w, h int }{{4096, 4097}, {8192, 8192}, {0xaaaaaaaa, 64}, {1 << 40, 1 << 40}} {
		if _, err := bt.get(c.w, c.h); err == nil || !strings.Contains(err.Error(), "pixels a blank tile may have") {
			t.Errorf("get(%d, %d): err = %v, want the size limit", c.w, c.h, err)
		}
	}
	if len(bt.tiles) != 0 {
		t.Errorf("%d tiles cached after refusals", len(bt.tiles))
	}
}

// A level whose tiles are too large for a blank tile still opens: its
// TileMaxSize is its largest stored tile, and only its gap cells fail.
func TestCompositeLevelOversizedBlank(t *testing.T) {
	l := &compositeLevel{
		tileSize: wsireader.Size{W: 0xaaaaaaaa, H: 64},
		grid:     wsireader.Size{W: 1, H: 1},
		sizeC:    1,
		maxTile:  100,
		blanks:   &blankTiles{},
	}
	if got := l.TileMaxSize(); got != 100 {
		t.Errorf("TileMaxSize = %d, want 100 (the stored tiles)", got)
	}
	if got := l.TileBodyMaxSize(); got != 0 {
		t.Errorf("TileBodyMaxSize = %d, want 0 (no stored tiles)", got)
	}
	var te *wsireader.TileError
	if _, err := l.Tile(0, 0); !errors.As(err, &te) || !strings.Contains(err.Error(), "pixels a blank tile may have") {
		t.Errorf("Tile(gap) err = %v, want a TileError naming the size limit", err)
	}
	if _, err := l.TileInto(0, 0, make([]byte, 100)); err == nil {
		t.Error("TileInto(gap) succeeded, want the size limit")
	}
	if _, err := l.TileBodyInto(0, 0, make([]byte, 100)); err == nil {
		t.Error("TileBodyInto(gap) succeeded, want the size limit")
	}
}

// TileMaxSize and TileBodyMaxSize count the blank tile gap cells read as,
// built when first needed, and a gap cell fits a TileMaxSize buffer.
func TestCompositeLevelBlankCounts(t *testing.T) {
	l := &compositeLevel{
		tileSize: wsireader.Size{W: 256, H: 256},
		grid:     wsireader.Size{W: 1, H: 1},
		sizeC:    1,
		maxTile:  1,
		blanks:   &blankTiles{},
	}
	bt, err := l.blank()
	if err != nil {
		t.Fatal(err)
	}
	if got := l.TileMaxSize(); got != len(bt) {
		t.Errorf("TileMaxSize = %d, want the blank tile's %d", got, len(bt))
	}
	if got := l.TileBodyMaxSize(); got != len(bt) {
		t.Errorf("TileBodyMaxSize = %d, want the blank tile's %d", got, len(bt))
	}
	buf := make([]byte, l.TileMaxSize())
	if n, err := l.TileInto(0, 0, buf); err != nil || !bytes.Equal(buf[:n], bt) {
		t.Errorf("TileInto(gap) = %d, %v; want the blank tile", n, err)
	}
	if _, err := l.TileInto(0, 0, buf[:len(bt)-1]); !errors.Is(err, io.ErrShortBuffer) {
		t.Errorf("TileInto(gap) one byte short: err = %v, want io.ErrShortBuffer", err)
	}
}

// A stitched level (several regions, #152) has no blank tile: TileMaxSize
// and TileBodyMaxSize are its stored tiles', and none is built.
func TestStitchedLevelNoBlank(t *testing.T) {
	l := &compositeLevel{
		tileSize: wsireader.Size{W: 256, H: 256},
		grid:     wsireader.Size{W: 1, H: 1},
		sizeC:    1,
		maxTile:  1,
		blanks:   &blankTiles{},
		stitched: true,
	}
	if got := l.TileMaxSize(); got != 1 {
		t.Errorf("TileMaxSize = %d, want 1 (the stored tiles)", got)
	}
	if got := l.TileBodyMaxSize(); got != 0 {
		t.Errorf("TileBodyMaxSize = %d, want 0 (no stored tiles)", got)
	}
	if len(l.blanks.tiles) != 0 {
		t.Errorf("%d blank tiles built", len(l.blanks.tiles))
	}
}
