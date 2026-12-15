package wsireader

import (
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// fillWhite makes every pixel byte 0xFF and leaves Stride padding alone, for
// RGB and RGBA, packed and padded rows.
func TestFillWhite(t *testing.T) {
	for _, c := range []struct {
		w, h, bpp, stride int
		f                 decoder.PixelFormat
	}{
		{7, 5, 3, 21, decoder.RGB8},
		{7, 5, 3, 24, decoder.RGB8}, // padded rows
		{7, 5, 4, 28, decoder.RGBA8},
		{7, 5, 4, 32, decoder.RGBA8},
		{1, 1, 3, 3, decoder.RGB8},
		{0, 3, 3, 0, decoder.RGB8},
	} {
		img := &decoder.Image{Width: c.w, Height: c.h, Stride: c.stride, Format: c.f, Pix: make([]byte, c.stride*c.h)}
		for i := range img.Pix {
			img.Pix[i] = 0x11
		}
		fillWhite(img)
		for y := 0; y < c.h; y++ {
			for x := 0; x < c.stride; x++ {
				want := byte(0x11)
				if x < c.w*c.bpp {
					want = 0xFF
				}
				if got := img.Pix[y*c.stride+x]; got != want {
					t.Fatalf("%+v: byte (%d,%d) = %#x, want %#x", c, x, y, got, want)
				}
			}
		}
	}
}
