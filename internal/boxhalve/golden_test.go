package boxhalve

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// halveCase is one source size and reduction: Halve(times) when w, h are 0,
// otherwise To(w, h).
type halveCase struct {
	name   string
	sw, sh int
	times  int
	w, h   int
	pad    int
}

// halveCases covers even and odd sizes (the ceil edge), one to three
// halvings, To, padded source strides and 1-pixel images.
var halveCases = []halveCase{
	{"even_x1", 64, 48, 1, 0, 0, 0},
	{"odd_x1", 37, 29, 1, 0, 0, 0},
	{"odd_x2_padded", 37, 29, 2, 0, 0, 5},
	{"odd_x3", 37, 29, 3, 0, 0, 0},
	{"to_odd", 75, 61, 0, 10, 8, 0},
	{"one_row", 9, 1, 1, 0, 0, 0},
	{"one_col_padded", 1, 7, 2, 0, 0, 3},
	{"single", 1, 1, 1, 0, 0, 0},
}

func (c halveCase) run(img *decoder.Image) *decoder.Image {
	if c.w == 0 && c.h == 0 {
		return Halve(img, c.times)
	}
	return To(img, c.w, c.h)
}

// randImage returns a w×h image of format f, each row pad bytes longer than
// its pixels, filled with deterministic pseudo-random bytes (xorshift64).
func randImage(w, h int, f decoder.PixelFormat, pad int, seed uint64) *decoder.Image {
	stride := w*f.BytesPerPixel() + pad
	img := &decoder.Image{Width: w, Height: h, Stride: stride, Format: f, Pix: make([]byte, stride*h)}
	x := seed | 1
	for i := range img.Pix {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		img.Pix[i] = byte(x >> 32)
	}
	return img
}

// TestHalveGolden pins RGB8 and RGBA8 output to the hashes recorded before
// Gray8 support was added (#42 step 1), so RGB and RGBA stay byte-identical.
func TestHalveGolden(t *testing.T) {
	for _, f := range []decoder.PixelFormat{decoder.RGB8, decoder.RGBA8} {
		for i, c := range halveCases {
			key := f.String() + "/" + c.name
			got := c.run(randImage(c.sw, c.sh, f, c.pad, uint64(2000+i)))
			s := sha256.Sum256(got.Pix)
			h := fmt.Sprintf("%dx%d %s %s", got.Width, got.Height, got.Format, hex.EncodeToString(s[:]))
			want, ok := halveGolden[key]
			if !ok {
				t.Errorf("no golden hash: %q: %q,", key, h)
				continue
			}
			if h != want {
				t.Errorf("%s: got %s, want %s", key, h, want)
			}
		}
	}
}

// halveGolden holds output size, format and the SHA-256 of Pix for every
// format and case of TestHalveGolden, recorded on the code before Gray8
// support.
var halveGolden = map[string]string{
	"RGB8/even_x1":         "32x24 RGB8 6e5db1d0416dab40c7e852974f19aa30d8f9281c22afc75ee1c9ec5d1a853a63",
	"RGB8/odd_x1":          "19x15 RGB8 5219a2f2102ac3fb155163363c707be6576f053f5a4969a0b90c1d04e566b50b",
	"RGB8/odd_x2_padded":   "10x8 RGB8 9d595de48d1a65f776b59f69f57ba6862c08fb57dea38692c980de79f3ce1260",
	"RGB8/odd_x3":          "5x4 RGB8 2b3deccfaeb13b2e660f1e0b10162449b0e6a2ab0c510060e76322640034eb71",
	"RGB8/to_odd":          "10x8 RGB8 0226aba2b88cd53d4e709708c4e8e84e3a12a93c41a52cf9fe24538d30a3b6a0",
	"RGB8/one_row":         "5x1 RGB8 e4b8aed9a21f598773cb593a5e7676e678d7b38f831d811d59cdfcb271ec63b1",
	"RGB8/one_col_padded":  "1x2 RGB8 7955f0a42e5cc75c1df4832f40940e8761a80182f6fa5b9d7f1c79abad43844b",
	"RGB8/single":          "1x1 RGB8 6c5369a850b5cbf89cbf638e18d55042308482e6875e6840efda8ab5f950b43a",
	"RGBA8/even_x1":        "32x24 RGBA8 838c478c203e590129b8d7ae0008a0482dd74bccbe742735b15934d7f9e81582",
	"RGBA8/odd_x1":         "19x15 RGBA8 1b1b5212855bd9d1f26d0f21963c23cccbf40d9fed4765ac8ce0baad62fbb7d4",
	"RGBA8/odd_x2_padded":  "10x8 RGBA8 dafcea10e245b62f0a24bd732468f09b4ecc1a3b29120c2c8b57016d31f43706",
	"RGBA8/odd_x3":         "5x4 RGBA8 e0d31e98a306d3fd1f30c9dd9ef7a1e0f6dc26b74f4efbd850dc9d46e1a4dad9",
	"RGBA8/to_odd":         "10x8 RGBA8 d2ef1d397ad322151e5f6fe3e2b9d123bef47c931e6285e269d8e15edebf3891",
	"RGBA8/one_row":        "5x1 RGBA8 b4a7f50cacd7d00463261aeb5dbfa63d216039789e2f6cf3781c147dc09f6f45",
	"RGBA8/one_col_padded": "1x2 RGBA8 9270b68c725d6322b1acfeaa112039ee4a4e2c2f6365187427c696d659bc4364",
	"RGBA8/single":         "1x1 RGBA8 a246005664fbf4793a8fd3bb338c027c729c0feb35eaaa477b5964c0028f6cd0",
}

// A Gray8 image halves to exactly channel R of the RGB8 image whose
// R = G = B are its gray values, staying Gray8.
func TestHalveGrayMatchesRGB(t *testing.T) {
	for i, c := range halveCases {
		g := randImage(c.sw, c.sh, decoder.Gray8, c.pad, uint64(5000+i))
		rgb := &decoder.Image{Width: g.Width, Height: g.Height, Stride: 3 * g.Width, Format: decoder.RGB8, Pix: make([]byte, 3*g.Width*g.Height)}
		for y := 0; y < g.Height; y++ {
			for x := 0; x < g.Width; x++ {
				v := g.Pix[y*g.Stride+x]
				o := y*rgb.Stride + 3*x
				rgb.Pix[o], rgb.Pix[o+1], rgb.Pix[o+2] = v, v, v
			}
		}
		gotG, gotRGB := c.run(g), c.run(rgb)
		if gotG.Format != decoder.Gray8 || gotG.Width != gotRGB.Width || gotG.Height != gotRGB.Height || gotG.Stride != gotG.Width {
			t.Fatalf("%s: gray out %dx%d %v stride %d, RGB out %dx%d", c.name,
				gotG.Width, gotG.Height, gotG.Format, gotG.Stride, gotRGB.Width, gotRGB.Height)
		}
		for y := 0; y < gotG.Height; y++ {
			for x := 0; x < gotG.Width; x++ {
				if gv, rv := gotG.Pix[y*gotG.Stride+x], gotRGB.Pix[y*gotRGB.Stride+3*x]; gv != rv {
					t.Fatalf("%s: (%d,%d) gray %d, RGB R %d", c.name, x, y, gv, rv)
				}
			}
		}
	}
}
