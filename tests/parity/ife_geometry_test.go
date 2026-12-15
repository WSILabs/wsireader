package parity

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// ifeLevelExpect captures one Level's expected geometry on an IFE
// fixture. Derived from the T1–T4 cervix gate findings (file storage
// is coarsest-first; the API is native-first, so index 0 = native).
type ifeLevelExpect struct {
	W, H         int
	TileW, TileH int
	GridW, GridH int
}

type ifeFixture struct {
	filename string
	format   wsireader.Format
	levels   []ifeLevelExpect
	// L0 (0,0) tile bytes start with these magic bytes for the
	// fixture's encoding. JPEG: ff d8 (SOI).
	tileMagic []byte
}

var ifeFixtures = []ifeFixture{
	{
		filename: "cervix_2x_jpeg.iris",
		format:   wsireader.FormatIFE,
		levels: []ifeLevelExpect{
			// L0 and L1 are unchanged (derived from TILE_TABLE x_extent/y_extent).
			// L2-L8 updated to true content extent (opentile-go#78): scale-derived from the
			// per-layer scale field, fixing the old overlap-padded values.
			// Every adjacent ratio is now ~2×. Grid is the stored tile count
			// (unchanged; Grid×TileSize gives the padded raster extent).
			{W: 126976, H: 88576, TileW: 256, TileH: 256, GridW: 496, GridH: 346},
			{W: 63488, H: 44288, TileW: 256, TileH: 256, GridW: 248, GridH: 173},
			{W: 31744, H: 22144, TileW: 256, TileH: 256, GridW: 124, GridH: 87},
			{W: 15872, H: 11072, TileW: 256, TileH: 256, GridW: 62, GridH: 44},
			{W: 7936, H: 5536, TileW: 256, TileH: 256, GridW: 31, GridH: 22},
			{W: 3968, H: 2768, TileW: 256, TileH: 256, GridW: 16, GridH: 11},
			{W: 1984, H: 1384, TileW: 256, TileH: 256, GridW: 8, GridH: 6},
			{W: 992, H: 692, TileW: 256, TileH: 256, GridW: 4, GridH: 3},
			{W: 496, H: 346, TileW: 256, TileH: 256, GridW: 2, GridH: 2},
		},
		tileMagic: []byte{0xFF, 0xD8}, // JPEG SOI
	},
}

// TestIFEGeometry pins per-fixture expected geometry for IFE files.
// Skipped cleanly when WSIREADER_TESTDIR is unset; otherwise locates
// the fixture under dir/ife/ and asserts level count, dimensions,
// tile size, grid, format identifier, and the first two bytes of
// L0 (0,0)'s tile (encoding-magic check).
func TestIFEGeometry(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}

	for _, fx := range ifeFixtures {
		t.Run(fx.filename, func(t *testing.T) {
			path := filepath.Join(dir, "ife", fx.filename)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("%s not present", path)
			}
			tiler, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatalf("OpenFile: %v", err)
			}
			defer tiler.Close()

			if got := tiler.Format(); got != fx.format {
				t.Errorf("Format = %v, want %v", got, fx.format)
			}
			levels := tiler.Default().Levels
			if len(levels) != len(fx.levels) {
				t.Fatalf("level count = %d, want %d", len(levels), len(fx.levels))
			}
			for i, exp := range fx.levels {
				lvl := levels[i]
				if got := lvl.Size; got.W != exp.W || got.H != exp.H {
					t.Errorf("L%d Size = %v, want {W:%d H:%d}", i, got, exp.W, exp.H)
				}
				if got := lvl.TileSize; got.W != exp.TileW || got.H != exp.TileH {
					t.Errorf("L%d TileSize = %v, want {W:%d H:%d}", i, got, exp.TileW, exp.TileH)
				}
				if got := lvl.Grid; got.W != exp.GridW || got.H != exp.GridH {
					t.Errorf("L%d Grid = %v, want {W:%d H:%d}", i, got, exp.GridW, exp.GridH)
				}
			}

			// L0 (0,0) — encoding magic check.
			b, err := mustLevel(t, tiler, 0).Tile(0, 0)
			if err != nil {
				t.Fatalf("L0 RawTile(0,0): %v", err)
			}
			if len(b) < len(fx.tileMagic) {
				t.Fatalf("L0 (0,0): %d bytes returned; want at least %d", len(b), len(fx.tileMagic))
			}
			for i, m := range fx.tileMagic {
				if b[i] != m {
					t.Errorf("L0 (0,0): byte %d = 0x%02x, want 0x%02x", i, b[i], m)
				}
			}

			// Out-of-bounds on the native level surfaces ErrTileOutOfBounds.
			lastGrid := levels[0].Grid
			_, err = mustLevel(t, tiler, 0).Tile(lastGrid.W, 0)
			if !errors.Is(err, wsireader.ErrTileOutOfBounds) {
				t.Errorf("OOB on L0: got %v, want ErrTileOutOfBounds", err)
			}
		})
	}
}
