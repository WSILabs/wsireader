package boxhalve

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// rand16 returns a w×h image of a 16-bit format f, each row pad bytes longer
// than its pixels, with random samples of which a quarter are within 3 of 0
// and a quarter within 3 of 65,535 (xorshift64 from seed).
func rand16(w, h int, f decoder.PixelFormat, pad int, seed uint64) *decoder.Image {
	img := randImage(w, h, f, pad, seed)
	x := seed*0x9E3779B97F4A7C15 | 1
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride:]
		for i := 0; i < w*int(f.Samples); i++ {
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
func get16(img *decoder.Image, x, y, c int) int {
	o := y*img.Stride + 2*(x*int(img.Format.Samples)+c)
	return int(img.Pix[o]) | int(img.Pix[o+1])<<8
}

// refHalve is one halving written per output sample: the float64 mean of
// the source pixels at 2x..2x+1, 2y..2y+1 (the last pixel repeated where
// that runs past an odd edge), rounded half up.
func refHalve(src *decoder.Image) *decoder.Image {
	spp := int(src.Format.Samples)
	w, h := (src.Width+1)/2, (src.Height+1)/2
	dst := decoder.NewImageFormat(w, h, src.Format)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			for c := 0; c < spp; c++ {
				var sum float64
				for _, sy := range []int{2 * y, min(2*y+1, src.Height-1)} {
					for _, sx := range []int{2 * x, min(2*x+1, src.Width-1)} {
						sum += float64(get16(src, sx, sy, c))
					}
				}
				v := uint16(math.Floor(sum/4 + 0.5))
				binary.LittleEndian.PutUint16(dst.Pix[y*dst.Stride+2*(x*spp+c):], v)
			}
		}
	}
	return dst
}

// refRun applies refHalve as c.run applies halveOnce.
func (c halveCase) refRun(img *decoder.Image) *decoder.Image {
	if c.w == 0 && c.h == 0 {
		for i := 0; i < c.times; i++ {
			img = refHalve(img)
		}
		return img
	}
	for img.Width > c.w || img.Height > c.h {
		img = refHalve(img)
	}
	return img
}

// levels is how many halvings c makes of an sw×sh image.
func (c halveCase) levels() int {
	if c.w == 0 && c.h == 0 {
		return c.times
	}
	n := 0
	for w, h := c.sw, c.sh; w > c.w || h > c.h; w, h = (w+1)/2, (h+1)/2 {
		n++
	}
	return n
}

// Gray16 and RGB16 halve to exactly the reference: same size, format and
// samples, with a tight stride.
func TestHalveWideReference(t *testing.T) {
	for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
		for i, c := range halveCases {
			name := f.String() + "/" + c.name
			src := rand16(c.sw, c.sh, f, c.pad, uint64(6000+i))
			got, want := c.run(src), c.refRun(src)
			if got.Format != f || got.Width != want.Width || got.Height != want.Height || got.Stride != got.Width*f.BytesPerPixel() {
				t.Fatalf("%s: got %dx%d %v stride %d, want %dx%d %v", name,
					got.Width, got.Height, got.Format, got.Stride, want.Width, want.Height, f)
			}
			if string(got.Pix) != string(want.Pix) {
				t.Errorf("%s: differs from the reference", name)
			}
		}
	}
}

// A Gray16 image halves to exactly channel R of the RGB16 image whose
// R = G = B are its gray values.
func TestHalveWideGrayMatchesRGB(t *testing.T) {
	for i, c := range halveCases {
		g := rand16(c.sw, c.sh, decoder.Gray16, c.pad, uint64(7000+i))
		rgb := decoder.NewImageFormat(g.Width, g.Height, decoder.RGB16)
		for y := 0; y < g.Height; y++ {
			for x := 0; x < g.Width; x++ {
				v := g.Pix[y*g.Stride+2*x : y*g.Stride+2*x+2]
				o := y*rgb.Stride + 6*x
				copy(rgb.Pix[o:], v)
				copy(rgb.Pix[o+2:], v)
				copy(rgb.Pix[o+4:], v)
			}
		}
		gotG, gotRGB := c.run(g), c.run(rgb)
		if gotG.Width != gotRGB.Width || gotG.Height != gotRGB.Height {
			t.Fatalf("%s: gray out %dx%d, RGB out %dx%d", c.name, gotG.Width, gotG.Height, gotRGB.Width, gotRGB.Height)
		}
		for y := 0; y < gotG.Height; y++ {
			for x := 0; x < gotG.Width; x++ {
				if gv, rv := get16(gotG, x, y, 0), get16(gotRGB, x, y, 0); gv != rv {
					t.Fatalf("%s: (%d,%d) gray %d, RGB R %d", c.name, x, y, gv, rv)
				}
			}
		}
	}
}

// A Gray16 image of 8-bit values v×257 halves to 257× the Gray8 result, up
// to rounding. Each halving rounds its mean half up, off by at most ½ in
// its own units: after k halvings the 8-bit result is within k/2 of the
// exact mean (128.5·k in 16-bit units) and the 16-bit one within k/2, so
// they differ by at most 129·k. One halving differs by at most 128: its
// 8-bit mean is rounded by 0, −¼, +½ or +¼, which at 16 bits is 0, −64,
// +128 or +64.
func TestHalveWideMatches8Bit(t *testing.T) {
	for i, c := range halveCases {
		g8 := randImage(c.sw, c.sh, decoder.Gray8, c.pad, uint64(8000+i))
		g16 := decoder.NewImageFormat(c.sw, c.sh, decoder.Gray16)
		for y := 0; y < c.sh; y++ {
			for x := 0; x < c.sw; x++ {
				binary.LittleEndian.PutUint16(g16.Pix[y*g16.Stride+2*x:], uint16(g8.Pix[y*g8.Stride+x])*257)
			}
		}
		d8, d16 := c.run(g8), c.run(g16)
		worst := 0
		for y := 0; y < d8.Height; y++ {
			for x := 0; x < d8.Width; x++ {
				worst = max(worst, abs(get16(d16, x, y, 0)-257*int(d8.Pix[y*d8.Stride+x])))
			}
		}
		k := c.levels()
		bound := 129 * k
		if k == 1 {
			bound = 128
		}
		t.Logf("%s (%d halvings): max |Gray16 - 257*Gray8| = %d", c.name, k, worst)
		if worst > bound {
			t.Errorf("%s: max |Gray16 - 257*Gray8| = %d, want <= %d", c.name, worst, bound)
		}
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// 16-bit samples are little-endian: built byte by byte, a 2×1 Gray16 image
// of 0x0100 (256) and 0x0003 halves to their mean 129.5, rounded half up to
// 130 (0x0082), stored as 0x82 0x00. Read big-endian, the same bytes would
// average 0x0001 and 0x0300 to 385. An RGB16 pixel of three distinct values
// halves (a 1×1 image) to itself.
func TestHalveWideLittleEndian(t *testing.T) {
	gray := &decoder.Image{Width: 2, Height: 1, Stride: 4, Format: decoder.Gray16, Pix: []byte{0x00, 0x01, 0x03, 0x00}}
	got := Halve(gray, 1)
	if want := []byte{0x82, 0x00}; got.Width != 1 || got.Height != 1 || string(got.Pix) != string(want) {
		t.Errorf("Gray16: %dx%d, bytes % x, want 1x1 % x", got.Width, got.Height, got.Pix, want)
	}
	rgb := []byte{0x34, 0x12, 0x78, 0x56, 0xBC, 0x9A} // 0x1234, 0x5678, 0x9ABC
	got = Halve(&decoder.Image{Width: 1, Height: 1, Stride: 6, Format: decoder.RGB16, Pix: rgb}, 1)
	if string(got.Pix) != string(rgb) || get16(got, 0, 0, 2) != 0x9ABC {
		t.Errorf("RGB16: bytes % x, want % x", got.Pix, rgb)
	}
	if got.Format != decoder.RGB16 {
		t.Errorf("RGB16: format %v", got.Format)
	}
}
