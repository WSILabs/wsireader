//go:build cgo && !nocgo && !nolcms2

package color

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/jpeg"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// iccSlides are local samples carrying an ICC profile (skipped if absent).
var iccSlides = []string{
	"svs/CMU-2.svs",
	"ife/cervix_2x_jpeg.iris",
	"dicom/3DHISTECH-2",
}

// testProfiles returns the synthetic linear profile and the profiles of the
// local ICC samples.
func testProfiles(t *testing.T) map[string][]byte {
	t.Helper()
	out := map[string][]byte{"linear": linearProfile()}
	base := os.Getenv("WSIREADER_TESTDIR")
	for _, rel := range iccSlides {
		if base == "" {
			break
		}
		s, err := wsireader.OpenFile(filepath.Join(base, rel))
		if err != nil {
			continue
		}
		if p := s.ICCProfile(); len(p) > 0 {
			out[rel] = append([]byte(nil), p...)
		}
		s.Close()
	}
	return out
}

// The slide builds one transform per profile, for RGB, and converts RGBA by
// packing it to RGB (#53). That is only right if lcms2's RGB transform gives
// exactly what its RGBA transform (cmsFLAGS_COPY_ALPHA) does: check every
// 24-bit color, with alpha varying.
func TestRGBTransformMatchesRGBA(t *testing.T) {
	for name, prof := range testProfiles(t) {
		t.Run(name, func(t *testing.T) {
			rgb, freeRGB, ok := newTransform(prof, false)
			if !ok {
				t.Fatal("RGB transform not built")
			}
			defer freeRGB()
			rgba, freeRGBA, ok := newTransform(prof, true)
			if !ok {
				t.Fatal("RGBA transform not built")
			}
			defer freeRGBA()
			const n = 1 << 16 // one row per (R, G) plane slice: 256 rows of 256 colors
			a := make([]byte, 3*n)
			b := make([]byte, 4*n)
			for r := 0; r < 256; r++ {
				for i := 0; i < n; i++ {
					g, bl := i>>8, i&0xff
					a[3*i], a[3*i+1], a[3*i+2] = byte(r), byte(g), byte(bl)
					b[4*i], b[4*i+1], b[4*i+2], b[4*i+3] = byte(r), byte(g), byte(bl), byte(i*7)
				}
				rgb(a, n, 1, 3*n)
				rgba(b, n, 1, 4*n)
				for i := 0; i < n; i++ {
					if a[3*i] != b[4*i] || a[3*i+1] != b[4*i+1] || a[3*i+2] != b[4*i+2] || b[4*i+3] != byte(i*7) {
						t.Fatalf("color (%d,%d,%d): RGB %v, RGBA %v", r, i>>8, i&0xff, a[3*i:3*i+3], b[4*i:4*i+4])
					}
				}
			}
		})
	}
}

// End to end: Slide.ToSRGB on an RGBA tile equals the RGB conversion, alpha
// untouched, and RGB and RGBA reads share the one transform.
func TestSlideToSRGBRGBA(t *testing.T) {
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	tested := 0
	for _, rel := range iccSlides {
		s, err := wsireader.OpenFile(filepath.Join(base, rel))
		if err != nil {
			continue
		}
		func() {
			defer s.Close()
			lv := s.Levels()[len(s.Levels())-1]
			rgb, err := lv.DecodedTile(0, 0, wsireader.WithFormat(decoder.PixelFormatRGB))
			if err != nil {
				t.Logf("%s: %v", rel, err)
				return
			}
			rgba := decoder.NewImageFormat(rgb.Width, rgb.Height, decoder.PixelFormatRGBA)
			for y := 0; y < rgb.Height; y++ {
				for x := 0; x < rgb.Width; x++ {
					copy(rgba.Pix[y*rgba.Stride+4*x:], rgb.Pix[y*rgb.Stride+3*x:y*rgb.Stride+3*x+3])
					rgba.Pix[y*rgba.Stride+4*x+3] = byte(x + y)
				}
			}
			if !s.ToSRGB(rgba) || !s.ToSRGB(rgb) {
				t.Fatalf("%s: ToSRGB not applied", rel)
			}
			for y := 0; y < rgb.Height; y++ {
				for x := 0; x < rgb.Width; x++ {
					p, q := rgb.Pix[y*rgb.Stride+3*x:][:3], rgba.Pix[y*rgba.Stride+4*x:][:4]
					if !bytes.Equal(p, q[:3]) || q[3] != byte(x+y) {
						t.Fatalf("%s: pixel (%d,%d): RGB %v, RGBA %v", rel, x, y, p, q)
					}
				}
			}
			tested++
		}()
	}
	if tested == 0 {
		t.Skip("no local ICC samples")
	}
}
