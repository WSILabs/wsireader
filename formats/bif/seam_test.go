package bif_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestStitchedLevelsNoWhiteSeams renders every stitched (overlapping) level
// small enough to read whole and fails on any 1-px white seam: a row (or
// column) where at least 10% of pixels are pure white with non-white pixels
// directly on both sides. opentile-go#137: the subtile unit size was floored, so at legacy
// iScan L9 (1360/512 = 2.66 px frames, floored to 2) every frame-row boundary
// left a white row. Ventana-1 runs in CI; OS-1/OS-2 are PHI/local-only.
func TestStitchedLevelsNoWhiteSeams(t *testing.T) {
	const maxPixels = 1024 * 1024 // the coarse levels, where rounding bites (L7+ on legacy iScan)
	for _, name := range []string{"Ventana-1.bif", "OS-1.bif", "OS-2.bif"} {
		t.Run(name, func(t *testing.T) {
			dir := os.Getenv("WSIREADER_TESTDIR")
			path := filepath.Join(dir, "bif", name)
			if _, err := os.Stat(path); dir == "" || err != nil {
				t.Skip(name + " absent")
			}
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			checked := 0
			for _, l := range s.Levels() {
				if !l.Overlapping || l.Size.W*l.Size.H > maxPixels {
					continue
				}
				// One display tile covering the whole level: pixel-identical to
				// ReadRegion, but composited from the decoded-frame cache rather
				// than re-decoding the stored tile once per subtile.
				img := decoder.NewImageFormat(l.Size.W, l.Size.H, decoder.PixelFormatRGB)
				err := l.StitchedTileInto(0, 0, img)
				testutil.SkipIfNoDecode(t, err)
				if err != nil {
					t.Fatalf("L%d StitchedTileInto: %v", l.Index, err)
				}
				if rows, cols := whiteSeams(img); len(rows)+len(cols) > 0 {
					t.Errorf("L%d (%dx%d): white seams at rows %v, cols %v", l.Index, l.Size.W, l.Size.H, rows, cols)
				}
				checked++
			}
			if checked == 0 {
				t.Fatal("no stitched level small enough to check")
			}
		})
	}
}

// whiteSeams returns the rows and columns that are 1-px white seams (see
// TestStitchedLevelsNoWhiteSeams).
func whiteSeams(img *decoder.Image) (rows, cols []int) {
	bpp := 3
	if img.Format == decoder.PixelFormatRGBA {
		bpp = 4
	}
	white := func(x, y int) bool {
		p := img.Pix[y*img.Stride+x*bpp:]
		return p[0] == 255 && p[1] == 255 && p[2] == 255
	}
	for y := 1; y < img.Height-1; y++ {
		n := 0
		for x := 0; x < img.Width; x++ {
			if white(x, y) && !white(x, y-1) && !white(x, y+1) {
				n++
			}
		}
		if n*10 >= img.Width {
			rows = append(rows, y)
		}
	}
	for x := 1; x < img.Width-1; x++ {
		n := 0
		for y := 0; y < img.Height; y++ {
			if white(x, y) && !white(x-1, y) && !white(x+1, y) {
				n++
			}
		}
		if n*10 >= img.Height {
			cols = append(cols, x)
		}
	}
	return rows, cols
}
