package qptiff_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// The OME sample set's QPTIFF files (CC BY 4.0, PerkinElmer), local only:
// WSIREADER_TESTDIR/qptiff/{PKI_scans,PKI_fields}. docs/formats/qptiff.md
// describes them. Crops of two scans are public fixtures (crop_test.go).

// sample returns a sample's path under WSIREADER_TESTDIR/qptiff, or skips
// when it is absent.
func sample(t *testing.T, rel string) string {
	t.Helper()
	return testdirFile(t, filepath.Join("qptiff", rel))
}

// testdirFile returns WSIREADER_TESTDIR/rel, or skips when it is absent.
func testdirFile(t *testing.T, rel string) string {
	t.Helper()
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR unset")
	}
	p := filepath.Join(dir, rel)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture missing: %s", p)
	}
	return p
}

// tileHash is a sampled tile's expected pixels: the first 16 hex digits of
// the SHA-256 of tifffile's decode of the tile (a strip level's pixels cut
// into 512 × 512 tiles), cropped to the image.
type tileHash struct {
	plane, level, x, y int
	hash               string
}

type assocWant struct {
	typ  wsireader.AssociatedType
	size wsireader.Size
	hash string // tifffile's asarray(), as tileHash; "" when an oracle file has it
}

var (
	handESizes = []wsireader.Size{{W: 30720, H: 26640}, {W: 15360, H: 13320}, {W: 7680, H: 6660}, {W: 3840, H: 3330}, {W: 1920, H: 1665}}
	lucaSizes  = []wsireader.Size{{W: 24960, H: 34560}, {W: 12480, H: 17280}, {W: 6240, H: 8640}, {W: 3120, H: 4320}, {W: 1560, H: 2160}, {W: 780, H: 1080}}

	// LuCa's bands, in file order, with their colors and exposure times (µs).
	lucaBands     = []string{"DAPI", "FITC", "CY3", "Texas Red", "CY5"}
	lucaColors    = []wsireader.RGB{{R: 0, G: 0, B: 255}, {R: 0, G: 255, B: 0}, {R: 255, G: 255, B: 0}, {R: 255, G: 128, B: 0}, {R: 255, G: 0, B: 0}}
	lucaExposures = []string{"1592", "2021", "11621", "48317", "3180"}
)

// scanWant is what a scan, or a crop of one, opens as.
type scanWant struct {
	file        string // under WSIREADER_TESTDIR/qptiff
	sizes       []wsireader.Size
	compression wsireader.Compression // every level's
	mpp         float64               // µm, to 4 decimals
	bands       []string              // nil for brightfield
	colors      []wsireader.RGB
	exposures   []string
	assoc       []assocWant
	tiles       []tileHash // sampled tiles
	// oracle names a testdata file holding tifffile's hash of every tile of
	// every plane and level, and of every associated image (crop_test.go).
	oracle string
}

var scans = []scanWant{
	{
		file: "PKI_scans/HandEcompressed_Scan1.qptiff", sizes: handESizes,
		compression: wsireader.CompressionJPEG, mpp: 0.4989,
		assoc: []assocWant{
			{wsireader.AssociatedThumbnail, wsireader.Size{W: 480, H: 416}, "799d2909dd91133b"},
			{wsireader.AssociatedOverview, wsireader.Size{W: 2084, H: 4024}, "110d6dc7ffbe587c"},
			{wsireader.AssociatedLabel, wsireader.Size{W: 521, H: 449}, "118cd70b835ae515"},
		},
		tiles: []tileHash{
			{0, 0, 30, 26, "0ac9bbc9f43b6792"}, {0, 0, 59, 52, "9e156cd23f00e12f"},
			{0, 2, 7, 7, "38e538f5efafb80c"},
			{0, 4, 0, 0, "7228c7f16db59ee2"}, {0, 4, 1, 2, "0ab2ebe7307a14f5"}, {0, 4, 3, 3, "f4962f79f6ea0e5d"},
		},
	},
	{
		file: "PKI_scans/HandEuncompressed_Scan1.qptiff", sizes: handESizes,
		compression: wsireader.CompressionLZW, mpp: 0.4989,
		assoc: []assocWant{
			{wsireader.AssociatedThumbnail, wsireader.Size{W: 480, H: 416}, "717ca371928daade"},
			{wsireader.AssociatedOverview, wsireader.Size{W: 2084, H: 4024}, "13eada2581e63a74"},
			{wsireader.AssociatedLabel, wsireader.Size{W: 521, H: 449}, "97cee0fe5b239c26"},
		},
		tiles: []tileHash{
			{0, 0, 30, 26, "c93d1c06902b7ab8"}, {0, 0, 59, 52, "4b48cf95d0cea42a"},
			{0, 2, 7, 7, "a2c1f3ac1f75cb3a"},
			{0, 4, 0, 0, "51a3dfe72ff390c4"}, {0, 4, 1, 2, "9911bfa5bc1737f5"}, {0, 4, 3, 3, "078272c5ca64f5ca"},
		},
	},
	{
		file: "PKI_scans/LuCa-7color_Scan1.qptiff", sizes: lucaSizes,
		compression: wsireader.CompressionLZW, mpp: 0.4980,
		bands: lucaBands, colors: lucaColors, exposures: lucaExposures,
		assoc: []assocWant{
			{wsireader.AssociatedThumbnail, wsireader.Size{W: 195, H: 270}, "9d229acdf214817c"},
			{wsireader.AssociatedOverview, wsireader.Size{W: 2090, H: 4036}, "ea49ea6da3dc0594"},
			{wsireader.AssociatedLabel, wsireader.Size{W: 522, H: 450}, "2e3bfcbad56ff76c"},
		},
		tiles: []tileHash{
			{0, 0, 24, 34, "f541d3481587098f"}, {1, 0, 24, 34, "c48795bd2956a96f"}, {2, 0, 24, 34, "60f8bc6954a12830"},
			{3, 0, 24, 34, "3a495290eb0df18c"}, {4, 0, 24, 34, "ccbac9a1a0ab2d12"},
			// Edge tiles with content (the corner tile (48, 67) is blank in
			// every band, so it can't tell a read from a fill): the right
			// column, 384 wide, in every band; the bottom row, 256 high.
			{0, 0, 48, 34, "13ab4ca91b09bab7"}, {1, 0, 48, 34, "dbe876084f205bc4"}, {2, 0, 48, 34, "57751a012ad913be"},
			{3, 0, 48, 34, "d356f8d1a86fbec2"}, {4, 0, 48, 34, "58f06d97be3af984"},
			{0, 0, 18, 67, "317ada05ad4fc84a"}, {4, 0, 19, 67, "afdc63dcf2b12632"},
			{0, 3, 3, 4, "52ca50ae18a3acac"}, {3, 3, 3, 4, "c7eb56f14d943066"},
			{0, 5, 0, 0, "7a96d4fa41b23250"}, {1, 5, 0, 0, "f5831e670c03dfbe"}, {2, 5, 0, 0, "352cfa529ef5600b"},
			{3, 5, 0, 0, "bbe29cd63dadaeb8"}, {4, 5, 0, 0, "ff9fb9c3d4d9063b"},
			{0, 5, 1, 2, "dbe0eab948c257e4"}, {3, 5, 1, 2, "f197b8499a3dcca2"}, {4, 5, 1, 2, "267c5aedd6a35aab"},
			{1, 5, 1, 1, "65e1a90794dbea3e"}, {1, 5, 0, 2, "c6707abbcadbc744"},
		},
	},
}

// cropPix returns img's top-left w × h pixels, packed.
func cropPix(img *decoder.Image, w, h int) []byte {
	row := w * img.Format.BytesPerPixel()
	out := make([]byte, 0, row*h)
	for y := 0; y < h; y++ {
		out = append(out, img.Pix[y*img.Stride:y*img.Stride+row]...)
	}
	return out
}

// hashCrop hashes img's top-left w × h pixels, packed, as tileHash.
func hashCrop(img *decoder.Image, w, h int) string {
	sum := sha256.Sum256(cropPix(img, w, h))
	return hex.EncodeToString(sum[:])[:16]
}

// inImage returns the part of tile (tx, ty) of lv inside the image.
func inImage(lv *wsireader.Level, tx, ty int) (w, h int) {
	return min(lv.TileSize.W, lv.Size.W-tx*lv.TileSize.W), min(lv.TileSize.H, lv.Size.H-ty*lv.TileSize.H)
}

// TestScans opens the three whole-slide scans and checks their structure,
// metadata, associated images, and sampled tiles against tifffile: tiled
// levels and the strip-stored coarsest one, every band of LuCa.
func TestScans(t *testing.T) {
	for _, sc := range scans {
		t.Run(filepath.Base(sc.file), func(t *testing.T) {
			checkScan(t, sc)
		})
	}
}

// checkScan opens sc.file and checks it against sc.
func checkScan(t *testing.T, sc scanWant) {
	s, err := wsireader.OpenFile(sample(t, sc.file))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Format() != wsireader.FormatQPTIFF {
		t.Errorf("Format = %q", s.Format())
	}
	pyrs := s.Pyramids()
	if len(pyrs) != 1 {
		t.Fatalf("%d pyramids, want 1", len(pyrs))
	}
	pyr := pyrs[0]
	nPlanes := max(1, len(sc.bands))
	if len(pyr.Planes) != nPlanes || len(pyr.Channels) != nPlanes {
		t.Fatalf("%d planes, %d channels, want %d", len(pyr.Planes), len(pyr.Channels), nPlanes)
	}
	for c, ch := range pyr.Channels {
		if sc.bands == nil {
			if ch.Samples != 3 || ch.BitsStored != 8 || ch.Name != "" || ch.Color != nil {
				t.Errorf("brightfield channel %+v", ch)
			}
			continue
		}
		if ch.Name != sc.bands[c] || ch.Color == nil || *ch.Color != sc.colors[c] || ch.Samples != 1 || ch.BitsStored != 8 {
			t.Errorf("channel %d = %+v (color %v), want %q %v", c, ch, ch.Color, sc.bands[c], sc.colors[c])
		}
		if got := ch.Properties["qptiff.exposure_time"]; got != sc.exposures[c] {
			t.Errorf("channel %d exposure %q, want %q", c, got, sc.exposures[c])
		}
	}
	wantFormat := decoder.RGB8
	if sc.bands != nil {
		wantFormat = decoder.Gray8
	}
	for qi := range pyr.Planes {
		q := &pyr.Planes[qi]
		if q.C != qi || q.Format() != wantFormat {
			t.Errorf("plane %d: C %d, format %v", qi, q.C, q.Format())
		}
		if len(q.Levels) != len(sc.sizes) {
			t.Fatalf("plane %d: %d levels, want %d", qi, len(q.Levels), len(sc.sizes))
		}
		for k, lv := range q.Levels {
			if lv.Size != sc.sizes[k] || lv.TileSize != (wsireader.Size{W: 512, H: 512}) || lv.Compression != sc.compression {
				t.Errorf("plane %d level %d: %v tile %v %v, want %v tile 512x512 %v", qi, k, lv.Size, lv.TileSize, lv.Compression, sc.sizes[k], sc.compression)
			}
			if want := float64(sc.sizes[0].W) / float64(sc.sizes[k].W); lv.Downsample != want {
				t.Errorf("plane %d level %d: downsample %v, want %v", qi, k, lv.Downsample, want)
			}
		}
	}
	md := s.Metadata()
	if got := math.Round(md.MPP.X*1e4) / 1e4; got != sc.mpp || md.MPP.X != md.MPP.Y {
		t.Errorf("MPP %v, want %.4f", md.MPP, sc.mpp)
	}
	if md.Magnification != 20 {
		t.Errorf("Magnification %v, want 20", md.Magnification)
	}
	if md.ScannerManufacturer != "PerkinElmer" || md.Writer != "VectraPolaris 1.0" || len(md.ScannerSoftware) != 1 || md.ScannerSoftware[0] != "VectraPolaris 1.0" {
		t.Errorf("scanner %q writer %q software %q", md.ScannerManufacturer, md.Writer, md.ScannerSoftware)
	}
	if md.AcquisitionDateTime.IsZero() {
		t.Error("no AcquisitionDateTime")
	}
	if md.Properties["qptiff.DescriptionVersion"] != "2" || md.Properties["qptiff.ScanResolution.Magnification"] != "20" || md.Properties["qptiff.Software"] != "PerkinElmer-QPI" {
		t.Errorf("properties %v", md.Properties)
	}

	assoc := s.AssociatedImages()
	if len(assoc) != len(sc.assoc) {
		t.Fatalf("%d associated images, want %d", len(assoc), len(sc.assoc))
	}
	for i, want := range sc.assoc {
		a := assoc[i]
		if a.Type() != want.typ || a.Size() != want.size || a.Compression() != wsireader.CompressionLZW {
			t.Errorf("associated %d: %s %v %v, want %s %v LZW", i, a.Type(), a.Size(), a.Compression(), want.typ, want.size)
			continue
		}
		if want.hash == "" {
			continue
		}
		img, err := a.Decode(decoder.DecodeOptions{})
		if err != nil {
			t.Errorf("%s: %v", want.typ, err)
			continue
		}
		if got := hashCrop(img, want.size.W, want.size.H); got != want.hash {
			t.Errorf("%s: hash %s, want %s", want.typ, got, want.hash)
		}
	}

	for _, th := range sc.tiles {
		lv, err := pyr.Planes[th.plane].Level(th.level)
		if err != nil {
			t.Fatal(err)
		}
		img, err := lv.DecodedTile(th.x, th.y)
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Errorf("plane %d level %d tile (%d, %d): %v", th.plane, th.level, th.x, th.y, err)
			continue
		}
		w, h := inImage(lv, th.x, th.y)
		if got := hashCrop(img, w, h); got != th.hash {
			t.Errorf("plane %d level %d tile (%d, %d): hash %s, want %s", th.plane, th.level, th.x, th.y, got, th.hash)
		}
	}
	if sc.oracle != "" {
		checkOracle(t, s, pyr, sc.oracle)
	}
}

// TestComponentExportsRefused: inForm's unmixed component exports share the
// container but aren't slides; each is refused, saying so.
func TestComponentExportsRefused(t *testing.T) {
	for _, f := range []string{
		"PKI_fields/HnE_3_1x1component_data.tif",
		"PKI_fields/HandEcompressed_[11004,54205]_2x2component_data.tif",
		"PKI_fields/LuCa-7color_[13860,52919]_1x1component_data.tif",
		"PKI_fields/LuCa-7color_[17572,60173]_3x3component_data.tif",
	} {
		t.Run(filepath.Base(f), func(t *testing.T) {
			s, err := wsireader.OpenFile(sample(t, f))
			if err == nil {
				s.Close()
				t.Fatal("opened")
			}
			if !errors.Is(err, wsireader.ErrUnsupportedFormat) || !strings.Contains(err.Error(), "inForm component export") {
				t.Errorf("err = %v, want ErrUnsupportedFormat naming an inForm component export", err)
			}
		})
	}
}
