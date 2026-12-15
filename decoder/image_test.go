package decoder

import (
	"errors"
	"testing"
)

func TestNewImageRGB(t *testing.T) {
	im := NewImage(100, 50)
	if im.Width != 100 || im.Height != 50 {
		t.Errorf("dimensions: got %dx%d want 100x50", im.Width, im.Height)
	}
	if im.Format != RGB8 {
		t.Errorf("default format: got %v want RGB8", im.Format)
	}
	if im.Stride != 100*3 {
		t.Errorf("RGB stride: got %d want %d", im.Stride, 100*3)
	}
	if len(im.Pix) != im.Stride*im.Height {
		t.Errorf("Pix size: got %d want %d", len(im.Pix), im.Stride*im.Height)
	}
}

func TestNewImageFormatRGBA(t *testing.T) {
	im := NewImageFormat(100, 50, RGBA8)
	if im.Format != RGBA8 {
		t.Errorf("format: got %v want RGBA8", im.Format)
	}
	if im.Stride != 100*4 {
		t.Errorf("RGBA stride: got %d want %d", im.Stride, 100*4)
	}
	if len(im.Pix) != im.Stride*im.Height {
		t.Errorf("Pix size: got %d want %d", len(im.Pix), im.Stride*im.Height)
	}
}

func TestNewImageZeroDimensions(t *testing.T) {
	im := NewImage(0, 0)
	if im.Width != 0 || im.Height != 0 || len(im.Pix) != 0 {
		t.Errorf("zero dimensions: got %+v", im)
	}
}

func TestNewImageFormatZeroIsRGB8(t *testing.T) {
	im := NewImageFormat(10, 2, PixelFormat{})
	if im.Format != RGB8 || im.Stride != 30 || len(im.Pix) != 60 {
		t.Errorf("zero format: got %v stride %d len %d, want RGB8 30 60", im.Format, im.Stride, len(im.Pix))
	}
}

func TestPixelFormat(t *testing.T) {
	cases := []struct {
		f      PixelFormat
		name   string
		bpp    int
		isZero bool
	}{
		{PixelFormat{}, "native", 3, true},
		{Gray8, "Gray8", 1, false},
		{Gray16, "Gray16", 2, false},
		{RGB8, "RGB8", 3, false},
		{RGB16, "RGB16", 6, false},
		{RGBA8, "RGBA8", 4, false},
		{PixelFormat{Samples: 2, Bits: 8}, "PixelFormat{2,8}", 2, false},
		{PixelFormat{Samples: 4, Bits: 16}, "PixelFormat{4,16}", 8, false},
	}
	for _, c := range cases {
		if got := c.f.String(); got != c.name {
			t.Errorf("%#v.String() = %q, want %q", c.f, got, c.name)
		}
		if got := c.f.BytesPerPixel(); got != c.bpp {
			t.Errorf("%v.BytesPerPixel() = %d, want %d", c.f, got, c.bpp)
		}
		if got := c.f.IsZero(); got != c.isZero {
			t.Errorf("%v.IsZero() = %v, want %v", c.f, got, c.isZero)
		}
	}
	// The named formats are distinct values.
	named := []PixelFormat{Gray8, Gray16, RGB8, RGB16, RGBA8}
	for i := range named {
		for j := i + 1; j < len(named); j++ {
			if named[i] == named[j] {
				t.Errorf("%v == %v", named[i], named[j])
			}
		}
	}
}

func TestResolve(t *testing.T) {
	cases := []struct{ requested, native, want PixelFormat }{
		{PixelFormat{}, RGB8, RGB8},
		{PixelFormat{}, Gray16, Gray16},
		{RGBA8, RGB8, RGBA8},
		{Gray8, RGB8, Gray8}, // Resolve doesn't check support
		{RGB8, Gray16, RGB8},
	}
	for _, c := range cases {
		if got := Resolve(c.requested, c.native); got != c.want {
			t.Errorf("Resolve(%v, %v) = %v, want %v", c.requested, c.native, got, c.want)
		}
	}
}

func TestResolveRGB8(t *testing.T) {
	for _, c := range []struct{ requested, want PixelFormat }{
		{PixelFormat{}, RGB8},
		{RGB8, RGB8},
		{RGBA8, RGBA8},
	} {
		got, err := ResolveRGB8(c.requested)
		if err != nil || got != c.want {
			t.Errorf("ResolveRGB8(%v) = %v, %v; want %v, nil", c.requested, got, err, c.want)
		}
	}
	for _, f := range []PixelFormat{Gray8, Gray16, RGB16, {Samples: 2, Bits: 8}, {Samples: 4, Bits: 16}} {
		got, err := ResolveRGB8(f)
		if !errors.Is(err, ErrUnsupportedPixelFormat) {
			t.Errorf("ResolveRGB8(%v) err = %v, want ErrUnsupportedPixelFormat", f, err)
		}
		if !got.IsZero() {
			t.Errorf("ResolveRGB8(%v) = %v on error, want the zero value", f, got)
		}
	}
}
