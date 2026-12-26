package tests

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// adobeAPP14 is the start of the Adobe APP14 segment the SVS reader
// splices in for RGB pages.
var adobeAPP14 = []byte{0xFF, 0xEE, 0x00, 0x0E, 'A', 'd', 'o', 'b', 'e'}

// TestSVSYCbCrNoRGBMarker (#164): an SVS page tagged YCbCr, with shared
// JPEGTables and no JFIF marker in its tiles, gets the tables spliced in
// without the Adobe APP14 RGB marker. So it decodes as YCbCr, with the same
// pixels as the generic TIFF reader gives for the same bytes. With the
// marker, the tiles decoded as RGB, with wrong colors (mean RGB 134, 138,
// 146 instead of 159, 117, 151).
func TestSVSYCbCrNoRGBMarker(t *testing.T) {
	path := filepath.Join("..", "formats", "svs", "testdata", "ycbcr.svs")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The same file with a description the SVS reader doesn't claim.
	twin := bytes.Replace(data, []byte("Aperio Image Library"), []byte("Xperio Image Library"), -1)
	twinPath := filepath.Join(t.TempDir(), "twin.tif")
	if err := os.WriteFile(twinPath, twin, 0o644); err != nil {
		t.Fatal(err)
	}

	svs := openFormat(t, path, wsireader.FormatSVS)
	gen := openFormat(t, twinPath, wsireader.FormatGenericTIFF)
	ls, lg := level0(t, svs), level0(t, gen)

	if bytes.Contains(ls.TilePrefix(), []byte("Adobe")) {
		t.Errorf("TilePrefix has the Adobe APP14 marker on a YCbCr page")
	}
	for ty := 0; ty < ls.Grid.H; ty++ {
		for tx := 0; tx < ls.Grid.W; tx++ {
			raw, err := ls.Tile(tx, ty)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(raw, adobeAPP14) {
				t.Errorf("tile (%d,%d) has the Adobe APP14 marker", tx, ty)
			}
			into := make([]byte, ls.TileMaxSize())
			n, err := ls.TileInto(tx, ty, into)
			if err != nil || !bytes.Equal(into[:n], raw) {
				t.Errorf("tile (%d,%d): TileInto differs from Tile (%v)", tx, ty, err)
			}
			got, err := ls.DecodedTile(tx, ty)
			testutil.SkipIfNoDecode(t, err)
			if err != nil {
				t.Fatal(err)
			}
			want, err := lg.DecodedTile(tx, ty)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Pix, want.Pix) {
				t.Errorf("tile (%d,%d): SVS pixels differ from the generic TIFF reader's (mean %v vs %v)",
					tx, ty, meanRGB(got), meanRGB(want))
			}
		}
	}

	// The thumbnail: the readers join its strips differently, so rows at
	// strip boundaries may differ, but the colors must agree.
	ts, tg := thumbnail(t, svs), thumbnail(t, gen)
	b, err := ts.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, adobeAPP14) {
		t.Errorf("thumbnail Bytes has the Adobe APP14 marker")
	}
	is, err := ts.Decode(decoder.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ig, err := tg.Decode(decoder.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ms, mg := meanRGB(is), meanRGB(ig)
	for c := range ms {
		if d := ms[c] - mg[c]; d > 1 || d < -1 {
			t.Errorf("thumbnail mean RGB %v, generic TIFF reader %v", ms, mg)
			break
		}
	}
}

// TestSVSRGBKeepsMarker (#164): Aperio's pages, tagged RGB, keep the Adobe
// APP14 marker (Python opentile's bytes).
func TestSVSRGBKeepsMarker(t *testing.T) {
	root := os.Getenv("WSIREADER_TESTDIR")
	if root == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	path := filepath.Join(root, "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(path); err != nil {
		t.Skip("fixture missing: ", path)
	}
	s := openFormat(t, path, wsireader.FormatSVS)
	l := level0(t, s)
	if !bytes.Contains(l.TilePrefix(), []byte("Adobe")) {
		t.Errorf("TilePrefix lacks the Adobe APP14 marker on an RGB page")
	}
	raw, err := l.Tile(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, adobeAPP14) {
		t.Errorf("tile (0,0) lacks the Adobe APP14 marker on an RGB page")
	}
	b, err := thumbnail(t, s).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, adobeAPP14) {
		t.Errorf("thumbnail Bytes lacks the Adobe APP14 marker on an RGB page")
	}
}

func openFormat(t *testing.T, path string, want wsireader.Format) *wsireader.Slide {
	t.Helper()
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if s.Format() != want {
		t.Fatalf("%s opened as %v, want %v", path, s.Format(), want)
	}
	return s
}

func level0(t *testing.T, s *wsireader.Slide) *wsireader.Level {
	t.Helper()
	l, err := s.Default().Level(0)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func thumbnail(t *testing.T, s *wsireader.Slide) wsireader.AssociatedImage {
	t.Helper()
	for _, a := range s.AssociatedImages() {
		if a.Type() == wsireader.AssociatedThumbnail {
			return a
		}
	}
	t.Fatal("no thumbnail")
	return nil
}

func meanRGB(img *decoder.Image) [3]float64 {
	var s [3]float64
	n := 0
	bpp := img.Format.BytesPerPixel()
	for y := 0; y < img.Height; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+img.Width*bpp]
		for x := 0; x+2 < len(row); x += bpp {
			s[0] += float64(row[x])
			s[1] += float64(row[x+1])
			s[2] += float64(row[x+2])
			n++
		}
	}
	for i := range s {
		s[i] /= float64(n)
	}
	return s
}
