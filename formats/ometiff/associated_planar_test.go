package ometiff

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// TestLuCaPlanarAssociated decodes LuCa-7color's three associated images —
// RGB, PlanarConfiguration 2, LZW, one row per strip (#42) — and compares
// them with tifffile. The images are built from the parsed pages the way
// openFromTIFFFile does, so the strip layout can be checked too; the tests
// in luca_test.go open the file.
//
// Expected: tifffile 2026.12.12 page.asarray() on IFDs 5, 6 and 7 (3×H×W),
// transposed to H×W×3, SHA-256 of the bytes. The crop and the full
// LuCa-7color_Scan1.ome.tiff hash the same.
func TestLuCaPlanarAssociated(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	path := filepath.Join(dir, "ome-tiff", "LuCa-7color_crop.ome.tiff")
	f, err := os.Open(path)
	if err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	file, err := tiff.Open(f, st.Size())
	if err != nil {
		t.Fatalf("tiff.Open: %v", err)
	}
	pages := file.Pages()
	desc, _ := pages[0].ImageDescription()
	md, err := parseOMEMetadata(desc)
	if err != nil {
		t.Fatalf("parseOMEMetadata: %v", err)
	}
	pageByName := map[string]int{}
	for i, m := range md.Images {
		pageByName[m.Name] = pageOf(md.Images, i)
	}

	for _, tc := range []struct {
		name string // OME Image Name
		page int    // its TiffData IFD
		typ  wsireader.AssociatedType
		size wsireader.Size
		sha  string
	}{
		{"thumbnail", 5, wsireader.AssociatedThumbnail, wsireader.Size{W: 195, H: 270},
			"9d229acdf214817cbc9c3a9ef24b943b44b53fcad0947f981e9bd4f2df358c92"},
		{"Overview", 6, wsireader.AssociatedOverview, wsireader.Size{W: 2090, H: 4036},
			"ea49ea6da3dc0594db194ce937afbcbf2cafd9cce6e100c031e9bfefe48422c6"},
		{"Label", 7, wsireader.AssociatedLabel, wsireader.Size{W: 522, H: 450},
			"2e3bfcbad56ff76c0e5ab17461842277ff6b2baa13c5eff07511cd77de5d66f4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := pageByName[tc.name]; !ok || got != tc.page {
				t.Fatalf("OME Image %q at page %d (found %v), want %d", tc.name, got, ok, tc.page)
			}
			a, err := newAssociatedImage(tc.typ, pages[tc.page], file.ReaderAt(), file.Size())
			if err != nil {
				t.Fatalf("newAssociatedImage: %v", err)
			}
			if a.planar != 2 || a.samples != 3 || a.rowsPerStrip != 1 || a.compression != wsireader.CompressionLZW {
				t.Fatalf("planar %d samples %d rows/strip %d %v, want 2, 3, 1, LZW",
					a.planar, a.samples, a.rowsPerStrip, a.compression)
			}
			// Every strip of every plane: SamplesPerPixel × StripsPerImage.
			if n, want := len(a.stripOffsets), 3*tc.size.H; n != want {
				t.Fatalf("%d strips, want %d", n, want)
			}
			if a.Size() != tc.size {
				t.Fatalf("Size %v, want %v", a.Size(), tc.size)
			}
			for _, format := range []decoder.PixelFormat{decoder.RGB8, decoder.RGBA8} {
				img, err := a.Decode(decoder.DecodeOptions{Format: format})
				if err != nil {
					t.Fatalf("Decode %v: %v", format, err)
				}
				if got := rgbSHA256(img); got != tc.sha {
					t.Errorf("%v pixels sha256 %s, want %s (tifffile)", format, got, tc.sha)
				}
			}
		})
	}
}

// rgbSHA256 hashes img's R, G, B bytes row by row (alpha and row padding
// left out), matching an H×W×3 numpy array's tobytes().
func rgbSHA256(img *decoder.Image) string {
	h := sha256.New()
	bpp := img.Format.BytesPerPixel()
	row := make([]byte, img.Width*3)
	for y := 0; y < img.Height; y++ {
		src := img.Pix[y*img.Stride:]
		for x := 0; x < img.Width; x++ {
			copy(row[x*3:x*3+3], src[x*bpp:x*bpp+3])
		}
		h.Write(row)
	}
	return hex.EncodeToString(h.Sum(nil))
}
