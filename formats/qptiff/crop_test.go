package qptiff_test

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// The public QPTIFF fixtures (wsi-fixtures v17, CC BY 4.0, PerkinElmer),
// at WSIREADER_TESTDIR/qptiff, run in CI: crops of two of the OME sample
// scans that keep every directory, tag and description of the source (their
// .PROVENANCE files say how they were cut).
//
//   - HandEcompressed_crop.qptiff: brightfield, classic TIFF. Levels 0–3
//     hold the scanner's JPEG tiles byte for byte (RGB-encoded, component
//     IDs R, G, B); level 4 is JPEG strips, re-encoded with the scanner's
//     settings and markers.
//   - LuCa-7color_crop.qptiff: 5 fluorescence bands, BigTIFF, LZW
//     re-encoded. The rectangle of ome-tiff/LuCa-7color_crop.ome.tiff,
//     Bio-Formats' OME-TIFF of the same scan: the two decode to the same
//     pixels.
//
// testdata/<name>.tifffile.txt holds tifffile's hash of every tile and
// associated image of each (tifffile decodes independently of wsireader).

var crops = []scanWant{
	{
		file: "HandEcompressed_crop.qptiff",
		sizes: []wsireader.Size{
			{W: 3840, H: 3520}, {W: 1920, H: 1760}, {W: 960, H: 880}, {W: 480, H: 440}, {W: 240, H: 220},
		},
		compression: wsireader.CompressionJPEG, mpp: 0.4989,
		assoc: []assocWant{
			{wsireader.AssociatedThumbnail, wsireader.Size{W: 480, H: 416}, ""},
			{wsireader.AssociatedOverview, wsireader.Size{W: 2084, H: 4024}, ""},
			{wsireader.AssociatedLabel, wsireader.Size{W: 521, H: 449}, ""},
		},
		oracle: "HandEcompressed_crop.tifffile.txt",
	},
	{
		file: "LuCa-7color_crop.qptiff",
		sizes: []wsireader.Size{
			{W: 2528, H: 2656}, {W: 1264, H: 1328}, {W: 632, H: 664}, {W: 316, H: 332}, {W: 158, H: 166}, {W: 79, H: 83},
		},
		compression: wsireader.CompressionLZW, mpp: 0.4980,
		bands: lucaBands, colors: lucaColors, exposures: lucaExposures,
		assoc: []assocWant{
			{wsireader.AssociatedThumbnail, wsireader.Size{W: 195, H: 270}, ""},
			{wsireader.AssociatedOverview, wsireader.Size{W: 2090, H: 4036}, ""},
			{wsireader.AssociatedLabel, wsireader.Size{W: 522, H: 450}, ""},
		},
		oracle: "LuCa-7color_crop.tifffile.txt",
	},
}

// TestCrops checks the public crops as TestScans checks the scans, and
// every tile of every plane and level, and every associated image, against
// tifffile.
func TestCrops(t *testing.T) {
	for _, sc := range crops {
		t.Run(sc.file, func(t *testing.T) {
			checkScan(t, sc)
		})
	}
}

// readOracle reads testdata/file: tile hashes keyed "plane level tx ty",
// and associated images by type.
func readOracle(t *testing.T, file string) (map[string]string, map[wsireader.AssociatedType]assocWant) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	tiles := map[string]string{}
	assoc := map[wsireader.AssociatedType]assocWant{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for n := 1; sc.Scan(); n++ {
		f := strings.Fields(sc.Text()) // Fields drops a CR a checkout may add
		switch {
		case len(f) == 0 || strings.HasPrefix(f[0], "#"):
		case f[0] == "assoc" && len(f) == 4:
			a := assocWant{typ: wsireader.AssociatedType(strings.ToLower(f[1])), hash: f[3]}
			if _, err := fmt.Sscanf(f[2], "%dx%d", &a.size.W, &a.size.H); err != nil {
				t.Fatalf("%s:%d: %v", file, n, err)
			}
			if _, dup := assoc[a.typ]; dup {
				t.Fatalf("%s:%d: second %s", file, n, a.typ)
			}
			assoc[a.typ] = a
		case len(f) == 5:
			key := strings.Join(f[:4], " ")
			if _, dup := tiles[key]; dup {
				t.Fatalf("%s:%d: second tile %s", file, n, key)
			}
			tiles[key] = f[4]
		default:
			t.Fatalf("%s:%d: can't parse %q", file, n, sc.Text())
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return tiles, assoc
}

// checkOracle checks every tile of every plane and level of pyr, and every
// associated image of s, against the oracle file's hashes, and that the
// file has no hash left unchecked.
func checkOracle(t *testing.T, s *wsireader.Slide, pyr *wsireader.Pyramid, file string) {
	tiles, assoc := readOracle(t, file)
	checked := 0
	for qi := range pyr.Planes {
		for k := range pyr.Planes[qi].Levels {
			lv := &pyr.Planes[qi].Levels[k]
			for ty := 0; ty < lv.Grid.H; ty++ {
				for tx := 0; tx < lv.Grid.W; tx++ {
					key := fmt.Sprintf("%d %d %d %d", qi, k, tx, ty)
					want, ok := tiles[key]
					if !ok {
						t.Errorf("tile %s isn't in %s", key, file)
						continue
					}
					checked++
					img, err := lv.DecodedTile(tx, ty)
					testutil.SkipIfNoDecode(t, err)
					if err != nil {
						t.Errorf("tile %s: %v", key, err)
						continue
					}
					if img.Format != pyr.Planes[qi].Format() {
						t.Errorf("tile %s: format %v, want the plane's %v", key, img.Format, pyr.Planes[qi].Format())
						continue
					}
					w, h := inImage(lv, tx, ty)
					if got := hashCrop(img, w, h); got != want {
						t.Errorf("tile %s: hash %s, tifffile %s", key, got, want)
					}
				}
			}
		}
	}
	if checked != len(tiles) {
		t.Errorf("checked %d tiles, %s has %d", checked, file, len(tiles))
	}

	images := s.AssociatedImages()
	if len(images) != len(assoc) {
		t.Errorf("%d associated images, %s has %d", len(images), file, len(assoc))
	}
	for _, a := range images {
		want, ok := assoc[a.Type()]
		if !ok {
			t.Errorf("associated %s isn't in %s", a.Type(), file)
			continue
		}
		if a.Size() != want.size {
			t.Errorf("associated %s: %v, tifffile %v", a.Type(), a.Size(), want.size)
			continue
		}
		img, err := a.Decode(decoder.DecodeOptions{})
		if err != nil {
			t.Errorf("associated %s: %v", a.Type(), err)
			continue
		}
		if got := hashCrop(img, want.size.W, want.size.H); got != want.hash {
			t.Errorf("associated %s: hash %s, tifffile %s", a.Type(), got, want.hash)
		}
	}
}

// TestLuCaCropMatchesOMETIFF: the QPTIFF crop of LuCa and Bio-Formats'
// OME-TIFF crop of the same rectangle decode to the same pixels, every
// tile of every band and level (bands matched by index, in the same order
// in both).
func TestLuCaCropMatchesOMETIFF(t *testing.T) {
	qp, err := wsireader.OpenFile(sample(t, "LuCa-7color_crop.qptiff"))
	if err != nil {
		t.Fatal(err)
	}
	defer qp.Close()
	ome, err := wsireader.OpenFile(testdirFile(t, filepath.Join("ome-tiff", "LuCa-7color_crop.ome.tiff")))
	if err != nil {
		t.Fatal(err)
	}
	defer ome.Close()
	if ome.Format() != wsireader.FormatOMETIFF {
		t.Fatalf("OME crop opens as %q", ome.Format())
	}

	a, b := qp.Pyramids()[0], ome.Pyramids()[0]
	if len(a.Planes) != 5 || len(b.Planes) != len(a.Planes) {
		t.Fatalf("%d QPTIFF planes, %d OME-TIFF planes, want 5", len(a.Planes), len(b.Planes))
	}
	compared := 0
	for c := range a.Planes {
		if a.Channels[c].Name != b.Channels[c].Name {
			t.Errorf("band %d: %q, OME-TIFF %q", c, a.Channels[c].Name, b.Channels[c].Name)
		}
		qa, qb := &a.Planes[c], &b.Planes[c]
		if qa.Format() != decoder.Gray8 || qb.Format() != decoder.Gray8 {
			t.Fatalf("band %d: formats %v and %v, want Gray8", c, qa.Format(), qb.Format())
		}
		if len(qa.Levels) != len(qb.Levels) {
			t.Fatalf("band %d: %d levels, OME-TIFF %d", c, len(qa.Levels), len(qb.Levels))
		}
		for k := range qa.Levels {
			la, lb := &qa.Levels[k], &qb.Levels[k]
			if la.Size != lb.Size || la.TileSize != lb.TileSize {
				t.Errorf("band %d level %d: %v tile %v, OME-TIFF %v tile %v", c, k, la.Size, la.TileSize, lb.Size, lb.TileSize)
				continue
			}
			for ty := 0; ty < la.Grid.H; ty++ {
				for tx := 0; tx < la.Grid.W; tx++ {
					ia, err := la.DecodedTile(tx, ty)
					testutil.SkipIfNoDecode(t, err)
					if err != nil {
						t.Fatalf("band %d level %d tile (%d, %d): %v", c, k, tx, ty, err)
					}
					ib, err := lb.DecodedTile(tx, ty)
					if err != nil {
						t.Fatalf("OME-TIFF band %d level %d tile (%d, %d): %v", c, k, tx, ty, err)
					}
					// The in-image part: padding beyond the image is the
					// writer's (QPTIFF) or wsireader's (OME strip levels).
					w, h := inImage(la, tx, ty)
					if !bytes.Equal(cropPix(ia, w, h), cropPix(ib, w, h)) {
						t.Errorf("band %d level %d tile (%d, %d) differs from the OME-TIFF's", c, k, tx, ty)
					}
					compared++
				}
			}
		}
	}
	if compared != 230 {
		t.Errorf("compared %d tiles, want 230 (5 bands × 46)", compared)
	}
}

// TestHandECropStoredTiles: the H&E crop's tiled levels serve the scanner's
// JPEG tiles as stored, RGB-encoded with component IDs R, G and B and no
// tables to splice in, at the byte ranges TileLocation reports. The strip
// level stores no tiles.
func TestHandECropStoredTiles(t *testing.T) {
	path := sample(t, "HandEcompressed_crop.qptiff")
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if src := s.Sources(); len(src) != 1 || src[0] != filepath.Base(path) {
		t.Fatalf("Sources() = %q", src)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	levels := s.Default().Levels
	if len(levels) != 5 {
		t.Fatalf("%d levels, want 5", len(levels))
	}
	stored := 0
	for k := range levels[:4] {
		lv := &levels[k]
		if p := lv.TilePrefix(); len(p) != 0 {
			t.Errorf("level %d: TilePrefix %d bytes, want none", k, len(p))
		}
		for ty := 0; ty < lv.Grid.H; ty++ {
			for tx := 0; tx < lv.Grid.W; tx++ {
				tile, err := lv.Tile(tx, ty)
				if err != nil {
					t.Fatalf("level %d tile (%d, %d): %v", k, tx, ty, err)
				}
				if !bytes.HasPrefix(tile, []byte{0xFF, 0xD8}) {
					t.Errorf("level %d tile (%d, %d): starts % x, want SOI", k, tx, ty, tile[:min(2, len(tile))])
					continue
				}
				sof, err := jpeg.FirstFragmentSOF(tile)
				if err != nil {
					t.Errorf("level %d tile (%d, %d): %v", k, tx, ty, err)
					continue
				}
				var ids []byte
				for _, c := range sof.Components {
					ids = append(ids, c.ID)
					if c.SamplingH != 1 || c.SamplingV != 1 {
						t.Errorf("level %d tile (%d, %d): component %q sampled %d×%d, want 1×1", k, tx, ty, c.ID, c.SamplingH, c.SamplingV)
					}
				}
				if string(ids) != "RGB" {
					t.Errorf("level %d tile (%d, %d): component IDs %q, want \"RGB\"", k, tx, ty, ids)
				}

				loc, err := lv.TileLocation(tx, ty)
				if err != nil {
					t.Errorf("level %d tile (%d, %d): TileLocation: %v", k, tx, ty, err)
					continue
				}
				if loc.Source != 0 || loc.Length != int64(len(tile)) {
					t.Errorf("level %d tile (%d, %d): location %+v, tile %d bytes", k, tx, ty, loc, len(tile))
					continue
				}
				got := make([]byte, loc.Length)
				if _, err := f.ReadAt(got, loc.Offset); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, tile) {
					t.Errorf("level %d tile (%d, %d): bytes at %d differ from Tile", k, tx, ty, loc.Offset)
				}
				stored++
			}
		}
	}
	if stored != 56+16+4+1 {
		t.Errorf("%d stored tiles checked, want 77", stored)
	}
	if _, err := levels[4].TileLocation(0, 0); !errors.Is(err, wsireader.ErrTileNotStored) {
		t.Errorf("strip level TileLocation: %v, want ErrTileNotStored", err)
	}
}
