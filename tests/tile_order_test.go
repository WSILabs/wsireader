package tests

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// TestTileOrderMeasured pins the tile orders measured on real files
// (#66; docs/formats). want "" means no known strategy fits, "-" means the
// level stores no tiles (ErrTileNotStored). The first group is in the
// public corpus; the rest skip when absent.
func TestTileOrderMeasured(t *testing.T) {
	root := os.Getenv("WSIREADER_TESTDIR")
	if root == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	cases := []struct {
		file  string
		level int
		want  string
	}{
		{"svs/239551.svs", 0, "column-major"}, // Aperio level 0
		{"svs/239551.svs", 1, "row-major"},
		{"svs/CMU-1-Small-Region.svs", 0, "row-major"},
		{"generic-tiff/CMU-1-Small-Region.stripped.tiff", 0, "row-major"},
		{"dicom/Leica-4", 0, ""},     // bottom row first
		{"bif/Ventana-1.bif", 0, ""}, // DP 200: serpentine swaths
		{"ndpi/CMU-1.ndpi", 0, "-"},
		// The QPTIFF crops store tiles row-major, as the scans do; the
		// coarsest level is strips.
		{"qptiff/HandEcompressed_crop.qptiff", 0, "row-major"},
		{"qptiff/HandEcompressed_crop.qptiff", 4, "-"},
		{"qptiff/LuCa-7color_crop.qptiff", 0, "row-major"},
		{"qptiff/LuCa-7color_crop.qptiff", 5, "-"},

		{"svs/CMU-1.svs", 0, "column-major"},
		{"svs/CMU-1.svs", 1, "row-major"},
		{"mrxs/CMU-1-Saved-1_16.mrxs", 0, "column-major"},
		{"philips-tiff/Philips-1.tiff", 1, ""},
		{"bif/OS-1.bif", 0, ""},
		{"ife/cervix_2x_jpeg.iris", 0, ""},
		{"szi/scan_618_grundium_SZI.szi", 0, "row-major"},
		// QPTIFF: tiled levels row-major; the coarsest level is strips.
		{"qptiff/PKI_scans/HandEcompressed_Scan1.qptiff", 0, "row-major"},
		{"qptiff/PKI_scans/HandEcompressed_Scan1.qptiff", 3, "row-major"},
		{"qptiff/PKI_scans/HandEcompressed_Scan1.qptiff", 4, "-"},
		{"qptiff/PKI_scans/LuCa-7color_Scan1.qptiff", 0, "row-major"},
		{"qptiff/PKI_scans/LuCa-7color_Scan1.qptiff", 5, "-"},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s/L%d", c.file, c.level), func(t *testing.T) {
			path := filepath.Join(root, c.file)
			if _, err := os.Stat(path); err != nil {
				t.Skip("fixture missing")
			}
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			l, err := s.Default().Level(c.level)
			if err != nil {
				t.Fatal(err)
			}
			got, err := l.TileOrder(context.Background())
			if c.want == "-" {
				if !errors.Is(err, wsireader.ErrTileNotStored) {
					t.Fatalf("err = %v, want ErrTileNotStored", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			name := ""
			if got.Strategy != nil {
				name = got.Strategy.Name()
			}
			if name != c.want {
				t.Errorf("level %d: order %q, want %q (%d stored)", c.level, name, c.want, got.Stored)
			}
			// The file-order listing is sorted and complete.
			tiles, err := l.TilesInFileOrder(context.Background())
			if err != nil || len(tiles) != got.Stored {
				t.Fatalf("TilesInFileOrder: %d tiles, %v", len(tiles), err)
			}
			for i := 1; i < len(tiles); i++ {
				a, b := tiles[i-1].Location, tiles[i].Location
				if b.Source < a.Source || (b.Source == a.Source && b.Offset < a.Offset) {
					t.Fatalf("not sorted at %d: %+v then %+v", i, a, b)
				}
			}
		})
	}
}
