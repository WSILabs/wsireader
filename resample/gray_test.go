package resample

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// grayToRGB returns g as an RGB8 image with R = G = B = the gray value, each
// row pad bytes longer than its pixels.
func grayToRGB(g *decoder.Image, pad int) *decoder.Image {
	rgb := newPadded(g.Width, g.Height, decoder.RGB8, pad)
	for y := 0; y < g.Height; y++ {
		for x := 0; x < g.Width; x++ {
			v := g.Pix[y*g.Stride+x]
			o := y*rgb.Stride + 3*x
			rgb.Pix[o], rgb.Pix[o+1], rgb.Pix[o+2] = v, v, v
		}
	}
	return rgb
}

// checkGrayIsR fails unless every pixel of gray equals sample R of the same
// pixel of rgb, and gray's row padding (zeroed when allocated) is untouched.
func checkGrayIsR(t *testing.T, name string, gray, rgb *decoder.Image) {
	t.Helper()
	bad := 0
	for y := 0; y < gray.Height; y++ {
		row := gray.Pix[y*gray.Stride : (y+1)*gray.Stride]
		for x := 0; x < gray.Width; x++ {
			if g, r := row[x], rgb.Pix[y*rgb.Stride+3*x]; g != r {
				if bad == 0 {
					t.Errorf("%s: (%d,%d) gray %d, RGB R %d", name, x, y, g, r)
				}
				bad++
			}
		}
		for x := gray.Width; x < len(row); x++ {
			if row[x] != 0 {
				t.Fatalf("%s: row %d padding byte %d written", name, y, x-gray.Width)
			}
		}
	}
	if bad > 1 {
		t.Errorf("%s: %d pixels differ", name, bad)
	}
}

// A Gray8 image resamples to exactly channel R of the RGB8 image whose
// R = G = B are its gray values, for every kernel and geometry.
func TestGrayMatchesRGB(t *testing.T) {
	for _, k := range testKernels {
		for i, c := range resampleCases {
			name := k.name + "/" + c.name
			g := randImage(c.sw, c.sh, decoder.Gray8, c.pad, uint64(3000+i))
			gd := newPadded(c.dw, c.dh, decoder.Gray8, c.pad)
			if err := k.run(g, gd); err != nil {
				t.Fatalf("%s: gray: %v", name, err)
			}
			rd := newPadded(c.dw, c.dh, decoder.RGB8, c.pad)
			if err := k.run(grayToRGB(g, c.pad), rd); err != nil {
				t.Fatalf("%s: RGB: %v", name, err)
			}
			checkGrayIsR(t, name, gd, rd)
		}
	}
}

// ImageIntoContext on a Gray8 image matches channel R of the RGB8 resample
// while the context is live, and stops with ctx.Err() once it is done.
func TestGrayImageIntoContext(t *testing.T) {
	for _, k := range []Kernel{Nearest, Bilinear, Lanczos, Box} {
		for i, c := range resampleCases {
			g := randImage(c.sw, c.sh, decoder.Gray8, c.pad, uint64(4000+i))
			gd := newPadded(c.dw, c.dh, decoder.Gray8, c.pad)
			if err := ImageIntoContext(context.Background(), g, gd, k); err != nil {
				t.Fatalf("kernel %d %s: %v", k, c.name, err)
			}
			rd := newPadded(c.dw, c.dh, decoder.RGB8, c.pad)
			if err := ImageInto(grayToRGB(g, c.pad), rd, k); err != nil {
				t.Fatalf("kernel %d %s: RGB: %v", k, c.name, err)
			}
			checkGrayIsR(t, fmt.Sprintf("kernel %d %s", k, c.name), gd, rd)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if err := ImageIntoContext(ctx, g, newPadded(c.dw, c.dh, decoder.Gray8, 0), k); !errors.Is(err, context.Canceled) {
				t.Errorf("kernel %d %s: cancelled context: err = %v, want context.Canceled", k, c.name, err)
			}
		}
	}
}

// Image allocates its output in src's format, Gray8 included.
func TestImageGray(t *testing.T) {
	g := randImage(9, 7, decoder.Gray8, 0, 5)
	out := Image(g, 4, 3, Lanczos)
	if out.Format != decoder.Gray8 || out.Width != 4 || out.Height != 3 || len(out.Pix) != 12 {
		t.Fatalf("got %dx%d %v, %d bytes; want 4x3 Gray8, 12 bytes", out.Width, out.Height, out.Format, len(out.Pix))
	}
	want := newPadded(4, 3, decoder.Gray8, 0)
	if err := ImageInto(g, want, Lanczos); err != nil {
		t.Fatal(err)
	}
	if string(out.Pix) != string(want.Pix) {
		t.Error("Image differs from ImageInto")
	}
}

// Formats other than Gray8, Gray16, RGB8, RGB16 and RGBA8 are refused with
// ErrUnsupportedPixelFormat, the zero value too; differing formats are
// refused because resampling doesn't convert.
func TestImageIntoFormats(t *testing.T) {
	for _, f := range []decoder.PixelFormat{{}, {Samples: 2, Bits: 8}, {Samples: 4, Bits: 16}, {Samples: 1, Bits: 12}} {
		for _, k := range []Kernel{Nearest, Bilinear, Lanczos, Box} {
			src := &decoder.Image{Width: 4, Height: 4, Stride: 12, Format: f, Pix: make([]byte, 48)}
			dst := &decoder.Image{Width: 2, Height: 2, Stride: 12, Format: f, Pix: make([]byte, 24)}
			if err := ImageInto(src, dst, k); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
				t.Errorf("%v kernel %d: err = %v, want ErrUnsupportedPixelFormat", f, k, err)
			}
		}
	}
	pairs := [][2]decoder.PixelFormat{
		{decoder.Gray8, decoder.RGB8}, {decoder.RGB8, decoder.Gray8},
		{decoder.Gray8, decoder.RGBA8}, {decoder.RGBA8, decoder.Gray8},
		{decoder.Gray16, decoder.Gray8}, {decoder.Gray8, decoder.Gray16},
		{decoder.RGB16, decoder.RGB8}, {decoder.Gray16, decoder.RGB16},
	}
	for _, p := range pairs {
		src := decoder.NewImageFormat(4, 4, p[0])
		dst := decoder.NewImageFormat(2, 2, p[1])
		if err := ImageInto(src, dst, Lanczos); err == nil {
			t.Errorf("%v to %v: no error, want a format mismatch", p[0], p[1])
		}
	}
}
