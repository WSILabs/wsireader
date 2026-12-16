package tiffstrip

import (
	"fmt"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// sampleAt is a deterministic sample value with enough texture that the
// predictor wraps and planes differ from one another.
func sampleAt(x, y, c int) byte {
	return byte(x*7 + y*13 + c*61 + (x*y)%5*c)
}

// stripsOf splits a w×h raster of samples-per-row bytes into rps-row strips,
// encoded with comp.
func stripsOf(t *testing.T, raster []byte, w, h, samples, rps, comp int) [][]byte {
	t.Helper()
	r := rps
	if r <= 0 || r > h {
		r = h
	}
	rowBytes := w * samples
	var out [][]byte
	for y := 0; y < h; y += r {
		end := y + r
		if end > h {
			end = h
		}
		raw := append([]byte(nil), raster[y*rowBytes:end*rowBytes]...)
		if comp == CompLZW {
			raw = lzwEncode(t, raw)
		}
		out = append(out, raw)
	}
	return out
}

// planarParams builds a PlanarConfiguration 2 image: every strip of plane 0,
// then plane 1, and so on, each plane differenced on its own (stride 1) when
// predictor is 2.
func planarParams(t *testing.T, w, h, samples, rps, comp, predictor int) Params {
	t.Helper()
	var strips [][]byte
	for c := 0; c < samples; c++ {
		plane := make([]byte, w*h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				plane[y*w+x] = sampleAt(x, y, c)
			}
		}
		if predictor == 2 {
			applyHorizontalPredictor(plane, w, h, 1)
		}
		strips = append(strips, stripsOf(t, plane, w, h, 1, rps, comp)...)
	}
	photometric := 2
	if samples == 1 {
		photometric = 1
	}
	return Params{
		Width: w, Height: h, Samples: samples, Photometric: photometric,
		Predictor: predictor, Compression: comp, RowsPerStrip: rps,
		Planar: PlanarSeparate, Strips: strips,
	}
}

// chunkyParams is the same image as planarParams, stored interleaved.
func chunkyParams(t *testing.T, w, h, samples, rps, comp, predictor int) Params {
	t.Helper()
	raster := make([]byte, w*h*samples)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			for c := 0; c < samples; c++ {
				raster[(y*w+x)*samples+c] = sampleAt(x, y, c)
			}
		}
	}
	if predictor == 2 {
		applyHorizontalPredictor(raster, w, h, samples)
	}
	photometric := 2
	if samples == 1 {
		photometric = 1
	}
	return Params{
		Width: w, Height: h, Samples: samples, Photometric: photometric,
		Predictor: predictor, Compression: comp, RowsPerStrip: rps,
		Strips: stripsOf(t, raster, w, h, samples, rps, comp),
	}
}

// checkPixels compares img against the source samples: planes 0–2 as R, G, B
// (gray replicated for one sample), alpha opaque for RGBA8.
func checkPixels(t *testing.T, img *decoder.Image, w, h, samples int, format decoder.PixelFormat) {
	t.Helper()
	if img.Width != w || img.Height != h || img.Format != format {
		t.Fatalf("img = %dx%d %v, want %dx%d %v", img.Width, img.Height, img.Format, w, h, format)
	}
	bpp := format.BytesPerPixel()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			o := y*img.Stride + x*bpp
			for c := 0; c < 3; c++ {
				src := c
				if samples == 1 {
					src = 0
				}
				if got, want := img.Pix[o+c], sampleAt(x, y, src); got != want {
					t.Fatalf("pixel (%d,%d) c%d = %d, want %d", x, y, c, got, want)
				}
			}
			if bpp == 4 && img.Pix[o+3] != 0xFF {
				t.Fatalf("alpha (%d,%d) = %d, want 255", x, y, img.Pix[o+3])
			}
		}
	}
}

func TestDecodePlanar(t *testing.T) {
	const w, h = 13, 9
	for _, samples := range []int{1, 3, 4} {
		for _, comp := range []int{CompLZW, CompNone} {
			for _, predictor := range []int{1, 2} {
				// 1 row per strip (LuCa), 4 rows (4, 4, 1: a short last
				// strip), 0 (one strip per plane) and more than the height.
				for _, rps := range []int{1, 4, 0, 100} {
					for _, format := range []decoder.PixelFormat{decoder.RGB8, decoder.RGBA8} {
						name := fmt.Sprintf("spp%d/comp%d/pred%d/rps%d/%v", samples, comp, predictor, rps, format)
						t.Run(name, func(t *testing.T) {
							p := planarParams(t, w, h, samples, rps, comp, predictor)
							img, err := Decode(p, decoder.DecodeOptions{Format: format})
							if err != nil {
								t.Fatalf("Decode: %v", err)
							}
							checkPixels(t, img, w, h, samples, format)

							// The same image stored chunky decodes identically.
							want, err := Decode(chunkyParams(t, w, h, samples, rps, comp, predictor), decoder.DecodeOptions{Format: format})
							if err != nil {
								t.Fatalf("Decode chunky: %v", err)
							}
							if string(img.Pix) != string(want.Pix) {
								t.Fatal("planar and chunky decodes differ")
							}
						})
					}
				}
			}
		}
	}
}

// TestDecodePlanarTooFewStrips: a plane short of strips fails rather than
// reading the next plane's strips as its own.
func TestDecodePlanarTooFewStrips(t *testing.T) {
	p := planarParams(t, 6, 5, 3, 1, CompLZW, 1)
	p.Strips = p.Strips[:len(p.Strips)-1]
	_, err := Decode(p, decoder.DecodeOptions{})
	if err == nil || !strings.Contains(err.Error(), "want 3 planes × 5 strips") {
		t.Fatalf("err = %v, want a strip-count error", err)
	}
}

// TestDecodePlanarCorruptStripNumber: errors name the strip's index in the
// whole strip list, not within its plane.
func TestDecodePlanarCorruptStripNumber(t *testing.T) {
	p := planarParams(t, 6, 5, 3, 1, CompNone, 1)
	p.Strips[7] = p.Strips[7][:2] // plane 1, row 2
	_, err := Decode(p, decoder.DecodeOptions{})
	if err == nil || !strings.Contains(err.Error(), "strip 7 short") {
		t.Fatalf("err = %v, want strip 7 short", err)
	}
}

func TestDecodeUnsupportedPlanar(t *testing.T) {
	p := chunkyParams(t, 4, 4, 3, 0, CompNone, 1)
	p.Planar = 3
	if _, err := Decode(p, decoder.DecodeOptions{}); err == nil {
		t.Fatal("PlanarConfiguration 3 decoded, want an error")
	}
}
