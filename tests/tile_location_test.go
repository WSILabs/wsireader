package tests

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// locatingFormats must report a location for at least one sampled tile of
// every fixture; other formats may report none yet.
var locatingFormats = map[wsireader.Format]bool{
	wsireader.FormatSVS: true, wsireader.FormatGenericTIFF: true,
	wsireader.FormatOMETIFF: true, wsireader.FormatBIF: true,
	wsireader.FormatCOGWSI: true, wsireader.FormatPhilipsTIFF: true,
	wsireader.FormatLeicaSCN: true, wsireader.FormatDICOM: true, wsireader.FormatMRXS: true, wsireader.FormatIFE: true,
	wsireader.FormatQPTIFF: true,
}

// neverLocating formats build every tile, so every location must be
// ErrTileNotStored.
var neverLocating = map[wsireader.Format]bool{wsireader.FormatNDPI: true}

// neverLocatingFixtures store every level in strips, which wsireader serves
// as virtual tiles, so every location must be ErrTileNotStored too:
// retina_large's levels are all Deflate strips of one row (#42 step 5).
var neverLocatingFixtures = map[string]bool{"ome-tiff/retina_large_crop.ome.tiff": true}

// locationFixtures adds local-only slides to the public corpus when present.
var locationFixtures = append(append([]string{}, publicFixtures...),
	"bif/OS-2.bif", "scn/Leica-Fluorescence-1.scn", "svs/CMU-2.svs",
	"mrxs/CMU-1.mrxs", "mrxs/Mirax2.2-1.mrxs", "dicom/3DHISTECH-2", "ife/cervix_2x_jpeg.iris",
	"qptiff/PKI_scans/HandEcompressed_Scan1.qptiff", "qptiff/PKI_scans/HandEuncompressed_Scan1.qptiff",
	"qptiff/PKI_scans/LuCa-7color_Scan1.qptiff")

// TestTileLocationRoundTrip checks TileLocation's contract on every fixture
// (#24): for sampled tiles of every level, the reported byte range of the
// reported source, spliced with TilePrefix, equals Tile.
func TestTileLocationRoundTrip(t *testing.T) {
	root := os.Getenv("WSIREADER_TESTDIR")
	if root == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	for _, rel := range locationFixtures {
		path := filepath.Join(root, rel)
		st, err := os.Stat(path)
		if err != nil || (st.IsDir() && strings.HasPrefix(rel, "mrxs/")) {
			continue // absent, or an MRXS data folder
		}
		t.Run(rel, func(t *testing.T) {
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Skipf("open: %v", err) // e.g. the refused multichannel series
			}
			defer s.Close()
			base := path
			if !st.IsDir() {
				base = filepath.Dir(path)
			}
			sources := s.Sources()
			files := map[int]*os.File{}
			defer func() {
				for _, f := range files {
					f.Close()
				}
			}()
			located := 0
			for _, lv := range s.Default().Levels {
				for _, c := range sampleTiles(lv.Grid) {
					loc, err := lv.TileLocation(c[0], c[1])
					switch {
					case errors.Is(err, wsireader.ErrTileNotStored), errors.Is(err, wsireader.ErrSparseTile):
						continue
					case err != nil:
						t.Errorf("level %d tile %v: %v", lv.Index, c, err)
						continue
					case neverLocating[s.Format()] || neverLocatingFixtures[rel]:
						t.Errorf("level %d tile %v: located %+v, want ErrTileNotStored", lv.Index, c, loc)
						continue
					}
					if loc.Source < 0 || loc.Source >= len(sources) {
						t.Fatalf("level %d tile %v: source %d of %d", lv.Index, c, loc.Source, len(sources))
					}
					f, ok := files[loc.Source]
					if !ok {
						if f, err = os.Open(filepath.Join(base, filepath.FromSlash(sources[loc.Source]))); err != nil {
							t.Fatal(err)
						}
						files[loc.Source] = f
					}
					body := make([]byte, loc.Length)
					if _, err := f.ReadAt(body, loc.Offset); err != nil {
						t.Fatalf("level %d tile %v: read %+v: %v", lv.Index, c, loc, err)
					}
					want, err := lv.Tile(c[0], c[1])
					if err != nil {
						t.Fatalf("level %d tile %v: Tile: %v", lv.Index, c, err)
					}
					got := body
					if p := lv.TilePrefix(); len(p) > 0 {
						if got, err = wsireader.SpliceJPEGTile(p, body); err != nil {
							t.Fatalf("level %d tile %v: splice: %v", lv.Index, c, err)
						}
					}
					if !bytes.Equal(got, want) {
						t.Errorf("level %d tile %v: bytes at %+v don't reproduce Tile (%d vs %d bytes)", lv.Index, c, loc, len(got), len(want))
					}
					located++
				}
			}
			if locatingFormats[s.Format()] && !neverLocatingFixtures[rel] && located == 0 {
				t.Errorf("%s: no tile located", s.Format())
			}
			t.Logf("%s: %d sampled tiles located; sources %v", s.Format(), located, sources)
		})
	}
}

// sampleTiles returns corners, center and two interior tiles of a grid.
func sampleTiles(g wsireader.Size) [][2]int {
	seen := map[[2]int]bool{}
	var out [][2]int
	for _, c := range [][2]int{{0, 0}, {g.W - 1, 0}, {0, g.H - 1}, {g.W - 1, g.H - 1}, {g.W / 2, g.H / 2}, {g.W / 3, g.H / 4}, {2 * g.W / 3, 2 * g.H / 3}} {
		if c[0] >= 0 && c[1] >= 0 && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// Out-of-range coordinates and a slide opened from a reader.
func TestTileLocationEdges(t *testing.T) {
	path := filepath.Join(os.Getenv("WSIREADER_TESTDIR"), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(path); err != nil {
		t.Skip("CMU-1-Small-Region.svs absent")
	}
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := s.Sources(); len(got) != 1 || got[0] != "CMU-1-Small-Region.svs" {
		t.Errorf("Sources = %q, want [CMU-1-Small-Region.svs]", got)
	}
	lv := &s.Default().Levels[0]
	if _, err := lv.TileLocation(lv.Grid.W, 0); !errors.Is(err, wsireader.ErrTileOutOfBounds) {
		t.Errorf("past the grid: %v", err)
	}
	n := 0
	for _, r := range lv.TileLocations(context.Background()) {
		if r.Err != nil {
			t.Fatal(r.Err)
		}
		n++
	}
	if n != lv.Grid.W*lv.Grid.H {
		t.Errorf("TileLocations yielded %d, want %d", n, lv.Grid.W*lv.Grid.H)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := wsireader.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	if got := rs.Sources(); len(got) != 1 || got[0] != "" {
		t.Errorf("reader-opened Sources = %q, want [\"\"]", got)
	}
}
