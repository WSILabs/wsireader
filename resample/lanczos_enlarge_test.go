package resample

import (
	"encoding/binary"
	"fmt"
	"math"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// Enlarging, Lanczos-3 interpolates the source: its window keeps a width
// of 3 source pixels whatever the factor (#212). It used to divide the
// distance by the scale, which narrowed the window by the enlargement
// factor, so past 6× outputs between source pixels got no weight and came
// out 0.

// lanczosEnlargeFormats are the kernels the enlargement tests run: the
// separable 8-bit RGB/RGBA one, the gray one and the 16-bit one.
var lanczosEnlargeFormats = []decoder.PixelFormat{decoder.Gray8, decoder.RGB8, decoder.RGBA8, decoder.Gray16, decoder.RGB16}

func enlargeSample(img *decoder.Image, x, y, c int) int {
	off := y*img.Stride + x*img.Format.BytesPerPixel()
	if img.Format.Bits == 16 {
		return int(binary.LittleEndian.Uint16(img.Pix[off+2*c:]))
	}
	return int(img.Pix[off+c])
}

func setEnlargeSample(img *decoder.Image, x, y, c, v int) {
	off := y*img.Stride + x*img.Format.BytesPerPixel()
	if img.Format.Bits == 16 {
		binary.LittleEndian.PutUint16(img.Pix[off+2*c:], uint16(v))
		return
	}
	img.Pix[off+c] = byte(v)
}

// A uniform image stays uniform at every enlargement, on either axis or
// both, by any factor.
func TestLanczosEnlargeUniform(t *testing.T) {
	sizes := []struct{ w, h int }{
		{16, 16}, {48, 48}, {50, 50}, {56, 56}, {64, 64}, {80, 80}, {200, 200},
		{8, 80},   // y only
		{80, 4},   // x enlarged, y reduced
		{1000, 3}, // 125× on x
	}
	for _, f := range lanczosEnlargeFormats {
		v := 200
		if f.Bits == 16 {
			v = 51234
		}
		src := decoder.NewImageFormat(8, 8, f)
		for y := 0; y < 8; y++ {
			for x := 0; x < 8; x++ {
				for c := 0; c < int(f.Samples); c++ {
					setEnlargeSample(src, x, y, c, v)
				}
			}
		}
		for _, s := range sizes {
			dst := decoder.NewImageFormat(s.w, s.h, f)
			if err := ImageInto(src, dst, Lanczos); err != nil {
				t.Fatal(err)
			}
			bad := 0
			for y := 0; y < s.h; y++ {
				for x := 0; x < s.w; x++ {
					for c := 0; c < int(f.Samples); c++ {
						if enlargeSample(dst, x, y, c) != v {
							bad++
						}
					}
				}
			}
			if bad > 0 {
				t.Errorf("%v 8×8 onto %d×%d: %d samples differ from the uniform %d", f, s.w, s.h, bad, v)
			}
		}
	}
}

// Enlarging a smooth signal follows it: a sine of period 16 source pixels,
// enlarged 1.5× to 64×, stays within 1.5 levels (8-bit) of the sine at
// every output center away from the edges. The narrowed kernel was off by
// 6–23 levels from 1.5× to 6× and by up to 228 past 6×.
func TestLanczosEnlargeInterpolates(t *testing.T) {
	const n, period = 64, 16.0
	for _, f := range []decoder.PixelFormat{decoder.Gray8, decoder.RGB8, decoder.Gray16} {
		amp, mid, unit := 100.0, 128.0, 1.0
		if f.Bits == 16 {
			unit = 257 // the same tolerance in 8-bit levels
			amp, mid = amp*unit, mid*unit
		}
		signal := func(c float64) float64 { return mid + amp*math.Sin(2*math.Pi*c/period) }
		for _, vertical := range []bool{false, true} {
			sw, sh := n, 1
			if vertical {
				sw, sh = 1, n
			}
			src := decoder.NewImageFormat(sw, sh, f)
			for i := 0; i < n; i++ {
				x, y := i, 0
				if vertical {
					x, y = 0, i
				}
				for c := 0; c < int(f.Samples); c++ {
					setEnlargeSample(src, x, y, c, int(math.Round(signal(float64(i)))))
				}
			}
			for _, k := range []float64{1.5, 2, 3, 4, 6, 6.25, 8, 16, 64} {
				m := int(n * k)
				dw, dh := m, 1
				if vertical {
					dw, dh = 1, m
				}
				dst := decoder.NewImageFormat(dw, dh, f)
				if err := ImageInto(src, dst, Lanczos); err != nil {
					t.Fatal(err)
				}
				worst := 0.0
				for i := 0; i < m; i++ {
					c := (float64(i)+0.5)/k - 0.5
					if c < 4 || c > n-5 {
						continue // the edges clip the window
					}
					x, y := i, 0
					if vertical {
						x, y = 0, i
					}
					for s := 0; s < int(f.Samples); s++ {
						worst = math.Max(worst, math.Abs(float64(enlargeSample(dst, x, y, s))-signal(c))/unit)
					}
				}
				name := fmt.Sprintf("%v %g× vertical=%v", f, k, vertical)
				if worst > 1.5 {
					t.Errorf("%s: off the sine by %.2f levels, want at most 1.5", name, worst)
				}
			}
		}
	}
}

// A piece of an enlarged output reads the same window as the whole:
// PartInto of every strip matches ImageInto, and Needs covers what each
// strip's weights reach.
func TestLanczosEnlargeParts(t *testing.T) {
	src := decoder.NewImageFormat(7, 5, decoder.RGB8)
	for i := range src.Pix {
		src.Pix[i] = byte(i * 37)
	}
	whole := decoder.NewImageFormat(70, 45, decoder.RGB8)
	if err := ImageInto(src, whole, Lanczos); err != nil {
		t.Fatal(err)
	}
	ax, ay := FullAxis(7, 70), FullAxis(5, 45)
	for y0 := 0; y0 < 45; y0 += 4 {
		y1 := min(y0+4, 45)
		s0, s1, err := ay.Needs(Lanczos, y0, y1)
		if err != nil {
			t.Fatal(err)
		}
		piece := decoder.NewImageFormat(7, s1-s0, decoder.RGB8)
		copy(piece.Pix, src.Pix[s0*src.Stride:s1*src.Stride])
		dst := decoder.NewImageFormat(70, y1-y0, decoder.RGB8)
		if err := PartInto(piece, dst, Lanczos, Part{X: ax, Y: ay, DstY: y0, SrcY: s0}); err != nil {
			t.Fatal(err)
		}
		for y := y0; y < y1; y++ {
			got := dst.Pix[(y-y0)*dst.Stride : (y-y0+1)*dst.Stride]
			want := whole.Pix[y*whole.Stride : (y+1)*whole.Stride]
			if string(got) != string(want) {
				t.Fatalf("rows [%d, %d): row %d differs from ImageInto", y0, y1, y)
			}
		}
	}
}
