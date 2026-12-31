package resample

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// rand16 returns a w×h image of a 16-bit format f, each row pad bytes longer
// than its pixels (random, like randImage's). A quarter of the samples are
// within 3 of 0 and a quarter within 3 of 65,535, so the kernels' clamping
// is exercised; the rest are uniform (xorshift64 from seed).
func rand16(w, h int, f decoder.PixelFormat, pad int, seed uint64) *decoder.Image {
	img := randImage(w, h, f, pad, seed)
	x := seed*0x9E3779B97F4A7C15 | 1
	n := w * int(f.Samples)
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride:]
		for i := 0; i < n; i++ {
			x ^= x << 13
			x ^= x >> 7
			x ^= x << 17
			v := uint16(x >> 32)
			switch x >> 62 {
			case 0:
				v &= 3
			case 1:
				v |= 0xFFFC
			}
			binary.LittleEndian.PutUint16(row[2*i:], v)
		}
	}
	return img
}

// get16 reads sample c of pixel (x, y) of a 16-bit image, decoding its two
// bytes as little-endian by hand.
func get16(img *decoder.Image, x, y, c int) uint16 {
	o := y*img.Stride + 2*(x*int(img.Format.Samples)+c)
	return uint16(img.Pix[o]) | uint16(img.Pix[o+1])<<8
}

// gray16ToRGB16 returns g as an RGB16 image with R = G = B = the gray value,
// each row pad bytes longer than its pixels.
func gray16ToRGB16(g *decoder.Image, pad int) *decoder.Image {
	rgb := newPadded(g.Width, g.Height, decoder.RGB16, pad)
	for y := 0; y < g.Height; y++ {
		for x := 0; x < g.Width; x++ {
			v := g.Pix[y*g.Stride+2*x : y*g.Stride+2*x+2]
			o := y*rgb.Stride + 6*x
			copy(rgb.Pix[o:], v)
			copy(rgb.Pix[o+2:], v)
			copy(rgb.Pix[o+4:], v)
		}
	}
	return rgb
}

// checkGray16IsR fails unless every Gray16 sample equals sample R of the same
// RGB16 pixel, byte for byte, and gray's row padding (zeroed when allocated)
// is untouched.
func checkGray16IsR(t *testing.T, name string, gray, rgb *decoder.Image) {
	t.Helper()
	bad := 0
	for y := 0; y < gray.Height; y++ {
		row := gray.Pix[y*gray.Stride : (y+1)*gray.Stride]
		for x := 0; x < gray.Width; x++ {
			g := row[2*x : 2*x+2]
			r := rgb.Pix[y*rgb.Stride+6*x : y*rgb.Stride+6*x+2]
			if g[0] != r[0] || g[1] != r[1] {
				if bad == 0 {
					t.Errorf("%s: (%d,%d) gray %d, RGB R %d", name, x, y, get16(gray, x, y, 0), get16(rgb, x, y, 0))
				}
				bad++
			}
		}
		for x := 2 * gray.Width; x < len(row); x++ {
			if row[x] != 0 {
				t.Fatalf("%s: row %d padding byte %d written", name, y, x-2*gray.Width)
			}
		}
	}
	if bad > 1 {
		t.Errorf("%s: %d pixels differ", name, bad)
	}
}

// A Gray16 image resamples to exactly channel R of the RGB16 image whose
// R = G = B are its gray values, for every kernel and geometry.
func TestWideGrayMatchesRGB(t *testing.T) {
	for _, k := range testKernels {
		for i, c := range resampleCases {
			name := k.name + "/" + c.name
			g := rand16(c.sw, c.sh, decoder.Gray16, c.pad, uint64(6000+i))
			gd := newPadded(c.dw, c.dh, decoder.Gray16, c.pad)
			if err := k.run(g, gd); err != nil {
				t.Fatalf("%s: gray: %v", name, err)
			}
			rd := newPadded(c.dw, c.dh, decoder.RGB16, c.pad)
			if err := k.run(gray16ToRGB16(g, c.pad), rd); err != nil {
				t.Fatalf("%s: RGB: %v", name, err)
			}
			checkGray16IsR(t, name, gd, rd)
		}
	}
}

// ImageIntoContext on a Gray16 image matches channel R of the RGB16
// resample while the context is live, and both formats stop with
// ctx.Err() once it is done.
func TestWideImageIntoContext(t *testing.T) {
	for _, k := range []Kernel{Nearest, Bilinear, Lanczos, Box} {
		for i, c := range resampleCases {
			name := fmt.Sprintf("kernel %d %s", k, c.name)
			g := rand16(c.sw, c.sh, decoder.Gray16, c.pad, uint64(7000+i))
			gd := newPadded(c.dw, c.dh, decoder.Gray16, c.pad)
			if err := ImageIntoContext(context.Background(), g, gd, k); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			rgb := gray16ToRGB16(g, c.pad)
			rd := newPadded(c.dw, c.dh, decoder.RGB16, c.pad)
			if err := ImageInto(rgb, rd, k); err != nil {
				t.Fatalf("%s: RGB: %v", name, err)
			}
			checkGray16IsR(t, name, gd, rd)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			for _, src := range []*decoder.Image{g, rgb} {
				err := ImageIntoContext(ctx, src, newPadded(c.dw, c.dh, src.Format, 0), k)
				if !errors.Is(err, context.Canceled) {
					t.Errorf("%s %v: cancelled context: err = %v, want context.Canceled", name, src.Format, err)
				}
			}
		}
	}
}

// Image allocates its output in src's format, Gray16 and RGB16 included.
func TestImageWide(t *testing.T) {
	for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
		src := rand16(9, 7, f, 0, 5)
		out := Image(src, 4, 3, Lanczos)
		if out.Format != f || out.Width != 4 || out.Height != 3 || len(out.Pix) != 12*f.BytesPerPixel() {
			t.Fatalf("%v: got %dx%d %v, %d bytes", f, out.Width, out.Height, out.Format, len(out.Pix))
		}
		want := newPadded(4, 3, f, 0)
		if err := ImageInto(src, want, Lanczos); err != nil {
			t.Fatal(err)
		}
		if string(out.Pix) != string(want.Pix) {
			t.Errorf("%v: Image differs from ImageInto", f)
		}
	}
}

// Reference kernels for the 16-bit tests: the same math as each kernel,
// written per output sample for clarity rather than speed. Each returns the
// unrounded value of every output sample (rows top to bottom, channel
// innermost); refRound turns one into the stored sample.

// refRound rounds v half up, then clamps it to the 16-bit range.
func refRound(v float64) uint16 {
	return uint16(math.Max(0, math.Min(65535, math.Floor(v+0.5))))
}

// refNearest takes source pixel ⌊d·srcLen/dstLen⌋ along each axis.
func refNearest(src *decoder.Image, dw, dh int) []float64 {
	spp := int(src.Format.Samples)
	var out []float64
	for y := 0; y < dh; y++ {
		sy := min(y*src.Height/dh, src.Height-1)
		for x := 0; x < dw; x++ {
			sx := min(x*src.Width/dw, src.Width-1)
			for c := 0; c < spp; c++ {
				out = append(out, float64(get16(src, sx, sy, c)))
			}
		}
	}
	return out
}

// refBilinearAxis maps output position d to the source position of its
// center, f = (d + ½)·srcLen/dstLen − ½, and returns the two source pixels
// it falls between and the weight of the second. On the first row or column
// of an upsample f < 0, so the weight is negative: the kernel extrapolates.
func refBilinearAxis(d, srcLen, dstLen int) (i0, i1 int, w float64) {
	f := max((float64(d)+0.5)*(float64(srcLen)/float64(dstLen))-0.5, 0) // inside the image (#77)
	i0 = int(f)
	i1 = min(i0+1, srcLen-1)
	return i0, i1, f - float64(i0)
}

// refBilinear blends the four source pixels around each output center,
// first along x (top and bottom rows), then along y.
func refBilinear(src *decoder.Image, dw, dh int) []float64 {
	spp := int(src.Format.Samples)
	var out []float64
	for y := 0; y < dh; y++ {
		y0, y1, wy := refBilinearAxis(y, src.Height, dh)
		for x := 0; x < dw; x++ {
			x0, x1, wx := refBilinearAxis(x, src.Width, dw)
			for c := 0; c < spp; c++ {
				p := func(sx, sy int) float64 { return float64(get16(src, sx, sy, c)) }
				top := (1-wx)*p(x0, y0) + wx*p(x1, y0)
				bottom := (1-wx)*p(x0, y1) + wx*p(x1, y1)
				out = append(out, (1-wy)*top+wy*bottom)
			}
		}
	}
	return out
}

// refAreaTaps is the source pixels output d covers along an axis and their
// weights: the part of each inside [d·srcLen/dstLen, (d+1)·srcLen/dstLen),
// over the interval's length (#200).
func refAreaTaps(d, srcLen, dstLen int) (first int, w []float64) {
	x0 := float64(d*srcLen) / float64(dstLen)
	x1 := float64((d+1)*srcLen) / float64(dstLen)
	first = int(math.Floor(x0))
	var sum float64
	for s := first; s < min(int(math.Ceil(x1)), srcLen); s++ {
		v := math.Min(x1, float64(s+1)) - math.Max(x0, float64(s))
		w = append(w, v)
		sum += v
	}
	for i := range w {
		w[i] /= sum
	}
	return first, w
}

// refBox is each output pixel's area average (#200): a pass along the
// rows, then one down the columns, as the kernels do.
func refBox(src *decoder.Image, dw, dh int) []float64 {
	spp := int(src.Format.Samples)
	tmp := make([]float64, src.Height*dw*spp)
	for y := 0; y < src.Height; y++ {
		for x := 0; x < dw; x++ {
			first, w := refAreaTaps(x, src.Width, dw)
			for c := 0; c < spp; c++ {
				var acc float64
				for k, wk := range w {
					acc += wk * float64(get16(src, first+k, y, c))
				}
				tmp[(y*dw+x)*spp+c] = acc
			}
		}
	}
	var out []float64
	for y := 0; y < dh; y++ {
		first, w := refAreaTaps(y, src.Height, dh)
		for x := 0; x < dw; x++ {
			for c := 0; c < spp; c++ {
				var acc float64
				for k, wk := range w {
					acc += wk * tmp[((first+k)*dw+x)*spp+c]
				}
				out = append(out, acc)
			}
		}
	}
	return out
}

// refLanczos3 is the Lanczos window with a = 3: sinc(x)·sinc(x/3).
func refLanczos3(x float64) float64 {
	if x == 0 {
		return 1
	}
	if math.Abs(x) > 3 {
		return 0
	}
	px := math.Pi * x
	return 3 * math.Sin(px) * math.Sin(px/3) / (px * px)
}

// refLanczosTaps returns the first source position and the weights of
// output position d along one axis: every source position within the
// support of d's center (3, widened by the scale when downsampling), clipped
// to the image, weighted by the window at the distance in source pixels
// (divided by the scale when downsampling) and normalized to sum 1.
func refLanczosTaps(d, srcLen, dstLen int) (first int, w []float64) {
	scale := float64(srcLen) / float64(dstLen)
	support := 3.0
	if scale > 1 {
		support = 3 * scale
	}
	center := (float64(d)+0.5)*scale - 0.5
	lo := max(int(math.Floor(center-support)), 0)
	hi := max(min(int(math.Ceil(center+support)), srcLen-1), lo)
	var sum float64
	for i := lo; i <= hi; i++ {
		w = append(w, refLanczos3((float64(i)-center)/max(scale, 1)))
		sum += w[len(w)-1]
	}
	if sum == 0 {
		sum = 1
	}
	for i := range w {
		w[i] /= sum
	}
	return lo, w
}

// refLanczos filters every source row along x into float64, then those
// rows along y, rounding only the final value.
func refLanczos(src *decoder.Image, dw, dh int) []float64 {
	spp := int(src.Format.Samples)
	rows := make([][]float64, src.Height) // rows[sy][x*spp+c], dw pixels
	for sy := range rows {
		rows[sy] = make([]float64, dw*spp)
		for x := 0; x < dw; x++ {
			first, w := refLanczosTaps(x, src.Width, dw)
			for c := 0; c < spp; c++ {
				var sum float64
				for k, wk := range w {
					sum += wk * float64(get16(src, first+k, sy, c))
				}
				rows[sy][x*spp+c] = sum
			}
		}
	}
	var out []float64
	for y := 0; y < dh; y++ {
		first, w := refLanczosTaps(y, src.Height, dh)
		for x := 0; x < dw; x++ {
			for c := 0; c < spp; c++ {
				var sum float64
				for k, wk := range w {
					sum += wk * rows[first+k][x*spp+c]
				}
				out = append(out, sum)
			}
		}
	}
	return out
}

// wideRefs pairs each kernel with its reference. float marks the kernels
// that compute in floating point.
var wideRefs = []struct {
	name  string
	k     Kernel
	ref   func(src *decoder.Image, dw, dh int) []float64
	float bool
}{
	{"Nearest", Nearest, refNearest, false},
	{"Bilinear", Bilinear, refBilinear, true},
	{"Lanczos", Lanczos, refLanczos, true},
	{"Box", Box, refBox, true},
}

// Every kernel's 16-bit output equals its reference, sample for sample, for
// Gray16 and RGB16 at every geometry. The inputs are full of values near 0
// and 65,535, so Lanczos overshoots the range; the test checks that
// happens, and the reference clamps. Bilinear never leaves the range: its
// coordinates are clamped to the image (#77), so its weights are in [0, 1].
//
// The float kernels are compared exactly where the golden hashes are
// (pinFloatGolden, no fused multiply-add); elsewhere the compiler may fuse
// x*y+z differently in kernel and reference, so they may differ by 1.
func TestWideReference(t *testing.T) {
	for _, r := range wideRefs {
		exact := !r.float || pinFloatGolden
		clamped := 0
		for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
			spp := int(f.Samples)
			for i, c := range resampleCases {
				name := r.name + "/" + f.String() + "/" + c.name
				src := rand16(c.sw, c.sh, f, c.pad, uint64(8000+i))
				dst := newPadded(c.dw, c.dh, f, c.pad)
				if err := ImageInto(src, dst, r.k); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				raw := r.ref(src, c.dw, c.dh)
				want := newPadded(c.dw, c.dh, f, c.pad)
				for j, v := range raw {
					if v+0.5 < 0 || v+0.5 >= 65536 {
						clamped++
					}
					x, y, ch := j/spp%c.dw, j/spp/c.dw, j%spp
					binary.LittleEndian.PutUint16(want.Pix[y*want.Stride+2*(x*spp+ch):], refRound(v))
				}
				if exact {
					if string(dst.Pix) != string(want.Pix) {
						t.Errorf("%s: differs from the reference (%s)", name, firstDiff16(dst, want))
					}
				} else if d := maxDiff16(dst, want); d > 1 {
					t.Errorf("%s: differs from the reference by %d, want <= 1", name, d)
				} else if d == 1 {
					t.Logf("%s: differs from the reference by 1 (fused multiply-add)", name)
				}
			}
		}
		t.Logf("%s: %d reference samples out of range, clamped", r.name, clamped)
		if r.k == Lanczos && clamped == 0 {
			t.Errorf("%s: no sample left the 16-bit range; clamping not exercised", r.name)
		}
		if r.k == Bilinear && clamped != 0 {
			t.Errorf("%s: %d samples left the 16-bit range; bilinear weights must stay in [0, 1]", r.name, clamped)
		}
	}
}

// firstDiff16 describes the first sample where two same-shape 16-bit images
// differ.
func firstDiff16(a, b *decoder.Image) string {
	spp := int(a.Format.Samples)
	for y := 0; y < a.Height; y++ {
		for x := 0; x < a.Width; x++ {
			for c := 0; c < spp; c++ {
				if va, vb := get16(a, x, y, c), get16(b, x, y, c); va != vb {
					return fmt.Sprintf("(%d,%d) sample %d: %d, want %d", x, y, c, va, vb)
				}
			}
		}
	}
	return "padding differs"
}

// maxDiff16 is the largest difference between two same-shape 16-bit images,
// sample by sample.
func maxDiff16(a, b *decoder.Image) int {
	spp := int(a.Format.Samples)
	d := 0
	for y := 0; y < a.Height; y++ {
		for x := 0; x < a.Width; x++ {
			for c := 0; c < spp; c++ {
				d = max(d, abs(int(get16(a, x, y, c))-int(get16(b, x, y, c))))
			}
		}
	}
	return d
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Lanczos's negative lobes overshoot a step from 0 to 65,535 on both
// sides: the samples past the range are clamped to 0 and 65,535, not
// wrapped. Bilinear doesn't overshoot (its coordinates stay inside the
// image, #77): an upsample's first sample is the edge pixel.
func TestWideClamps(t *testing.T) {
	src := decoder.NewImageFormat(8, 1, decoder.Gray16)
	for x, v := range []uint16{65535, 0, 0, 0, 65535, 65535, 0, 0} {
		binary.LittleEndian.PutUint16(src.Pix[2*x:], v)
	}
	bl := decoder.NewImageFormat(29, 1, decoder.Gray16)
	if err := ImageInto(src, bl, Bilinear); err != nil {
		t.Fatal(err)
	}
	if got := get16(bl, 0, 0, 0); got != 65535 {
		t.Errorf("Bilinear: first sample %d, want the edge pixel 65535", got)
	}
	for _, r := range wideRefs {
		if r.k != Lanczos {
			continue
		}
		dst := decoder.NewImageFormat(29, 1, decoder.Gray16)
		if err := ImageInto(src, dst, r.k); err != nil {
			t.Fatal(err)
		}
		low, high := 0, 0
		for x, v := range r.ref(src, 29, 1) {
			got := get16(dst, x, 0, 0)
			switch {
			case v+0.5 < 0:
				low++
				if got != 0 {
					t.Errorf("%s: x=%d is %.1f before rounding, got %d, want 0", r.name, x, v, got)
				}
			case v+0.5 >= 65536:
				high++
				if got != 65535 {
					t.Errorf("%s: x=%d is %.1f before rounding, got %d, want 65535", r.name, x, v, got)
				}
			}
		}
		if high == 0 || low == 0 {
			t.Errorf("%s: %d samples below 0 and %d above 65,535 before rounding; the step should overshoot", r.name, low, high)
		}
	}
}

// A Gray16 image whose samples are 8-bit values v×257 (the same intensities
// at 16 bits) resamples to 257× the Gray8 result, up to rounding. The 8-bit
// kernel rounds its value x half up to r8, so x − r8 lies in [−½, ½) and
// 257x in [257·r8 − 128.5, 257·r8 + 128.5); the 16-bit kernel rounds 257x
// half up, which lands within 128 of 257·r8. Nearest copies, so it matches
// exactly. Every sample is compared: since #77 neither bilinear kernel
// extrapolates, so the 8-bit one no longer wraps where the 16-bit one
// clamped.
func TestWideMatches8Bit(t *testing.T) {
	for _, k := range testKernels {
		worst := 0
		for i, c := range resampleCases {
			g8 := randImage(c.sw, c.sh, decoder.Gray8, c.pad, uint64(9000+i))
			g16 := newPadded(c.sw, c.sh, decoder.Gray16, c.pad)
			for y := 0; y < c.sh; y++ {
				for x := 0; x < c.sw; x++ {
					binary.LittleEndian.PutUint16(g16.Pix[y*g16.Stride+2*x:], uint16(g8.Pix[y*g8.Stride+x])*257)
				}
			}
			d8 := newPadded(c.dw, c.dh, decoder.Gray8, 0)
			d16 := newPadded(c.dw, c.dh, decoder.Gray16, 0)
			if err := k.run(g8, d8); err != nil {
				t.Fatal(err)
			}
			if err := k.run(g16, d16); err != nil {
				t.Fatal(err)
			}
			for y := 0; y < c.dh; y++ {
				for x := 0; x < c.dw; x++ {
					v16 := int(get16(d16, x, y, 0))
					worst = max(worst, abs(v16-257*int(d8.Pix[y*d8.Stride+x])))
				}
			}
		}
		t.Logf("%s: max |Gray16 - 257*Gray8| = %d", k.name, worst)
		bound := 128
		if k.name == "Nearest" {
			bound = 0
		}
		if worst > bound {
			t.Errorf("%s: max |Gray16 - 257*Gray8| = %d, want <= %d", k.name, worst, bound)
		}
	}
}

// 16-bit samples are little-endian: built byte by byte, a 2×1 Gray16 image
// of 0x0100 (256) and 0x0003 averages to 129.5, rounded half up to 130
// (0x0082), stored as 0x82 0x00; Nearest takes the first pixel. Read
// big-endian, the same bytes would average 0x0001 and 0x0300 to 385. An
// RGB16 pixel of three distinct values comes back unchanged at 1:1.
func TestWideLittleEndian(t *testing.T) {
	gray := &decoder.Image{Width: 2, Height: 1, Stride: 4, Format: decoder.Gray16, Pix: []byte{0x00, 0x01, 0x03, 0x00}}
	for _, r := range wideRefs {
		want := []byte{0x82, 0x00}
		if r.k == Nearest {
			want = []byte{0x00, 0x01}
		}
		dst := decoder.NewImageFormat(1, 1, decoder.Gray16)
		if err := ImageInto(gray, dst, r.k); err != nil {
			t.Fatal(err)
		}
		if string(dst.Pix) != string(want) {
			t.Errorf("%s: Gray16 2x1 to 1x1: bytes % x, want % x", r.name, dst.Pix, want)
		}

		rgb := []byte{0x34, 0x12, 0x78, 0x56, 0xBC, 0x9A} // 0x1234, 0x5678, 0x9ABC
		src := &decoder.Image{Width: 1, Height: 1, Stride: 6, Format: decoder.RGB16, Pix: rgb}
		dst = decoder.NewImageFormat(1, 1, decoder.RGB16)
		if err := ImageInto(src, dst, r.k); err != nil {
			t.Fatal(err)
		}
		if string(dst.Pix) != string(rgb) {
			t.Errorf("%s: RGB16 1:1: bytes % x, want % x", r.name, dst.Pix, rgb)
		}
		if got := get16(dst, 0, 0, 2); got != 0x9ABC {
			t.Errorf("%s: RGB16 B = %#x, want 0x9abc", r.name, got)
		}
	}
}

// The separable 16-bit Lanczos matches the naive 2-D convolution to within
// 1 LSB, as the 8-bit kernels do (TestLanczosSeparableEquivalence).
func TestWideLanczosSeparableEquivalence(t *testing.T) {
	for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
		for i, c := range resampleCases {
			src := rand16(c.sw, c.sh, f, c.pad, uint64(10000+i))
			ref := newPadded(c.dw, c.dh, f, c.pad)
			if err := lanczosNaiveRef(src, ref); err != nil {
				t.Fatal(err)
			}
			got := newPadded(c.dw, c.dh, f, c.pad)
			if err := ImageInto(src, got, Lanczos); err != nil {
				t.Fatal(err)
			}
			if d := maxDiff16(ref, got); d > 1 {
				t.Errorf("%v %s: max sample diff = %d, want <= 1", f, c.name, d)
			}
		}
	}
}
