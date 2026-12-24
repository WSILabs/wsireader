package parity

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// TestTileBodyReconstitutionInvariant_AllFormats walks one fixture
// per format, reads 5 sampled tiles per L0, and confirms the v0.13
// invariant:
//
//	SpliceJPEGTile(TilePrefix(0), TileBodyInto(0, p)) ==byte== RawTile(0, p)
//
// Catches any format that implements TilePrefix/TileBodyInto
// inconsistently with what the existing RawTile() output is.
//
// Skipped cleanly when WSIREADER_TESTDIR is unset OR the slide isn't
// on disk.
func TestTileBodyReconstitutionInvariant_AllFormats(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR unset")
	}
	for _, tc := range []struct {
		subdir, name string
	}{
		{"svs", "CMU-1-Small-Region.svs"},
		{"ndpi", "CMU-1.ndpi"},
		{"philips-tiff", "Philips-1.tiff"},
		{"ome-tiff", "Leica-1.ome.tiff"},
		{"bif", "Ventana-1.bif"}, // per-tile embedded — TilePrefix nil
		{"bif", "OS-1.bif"},      // shared — TilePrefix non-nil
		{"ife", "cervix_2x_jpeg.iris"},
		{"generic-tiff", "CMU-1.tiff"},
		{"scn", "Leica-1.scn"},
		{"scn", "Leica-2.scn"}, // multi-region: stitched, the regions' tiles stacked (#152)
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.subdir, tc.name)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("%s not present", path)
			}
			tiler, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer tiler.Close()

			levels := tiler.Default().Levels
			if len(levels) == 0 {
				t.Skip("no levels")
			}
			lvl := levels[0]
			grid := lvl.Grid
			if grid.W == 0 || grid.H == 0 {
				t.Skip("L0 has empty grid")
			}
			prefix := lvl.TilePrefix()
			bodyBuf := make([]byte, lvl.TileBodyMaxSize())

			positions := []struct{ x, y int }{
				{0, 0},
				{grid.W - 1, 0},
				{0, grid.H - 1},
				{grid.W - 1, grid.H - 1},
				{grid.W / 2, grid.H / 2},
			}
			for _, p := range positions {
				full, errFull := lvl.Tile(p.x, p.y)
				n, errBody := lvl.TileBodyInto(p.x, p.y, bodyBuf)
				if (errFull == nil) != (errBody == nil) {
					t.Errorf("(%d,%d): RawTile err=%v, TileBodyInto err=%v", p.x, p.y, errFull, errBody)
					continue
				}
				if errFull != nil {
					continue // skip empty/missing tiles consistently
				}
				reconstituted, err := wsireader.SpliceJPEGTile(prefix, bodyBuf[:n])
				if err != nil {
					t.Errorf("(%d,%d): SpliceJPEGTile: %v", p.x, p.y, err)
					continue
				}
				if !bytes.Equal(full, reconstituted) {
					t.Errorf("(%d,%d): reconstituted (%d bytes) != RawTile() (%d bytes)",
						p.x, p.y, len(reconstituted), len(full))
				}
			}
		})
	}
}
