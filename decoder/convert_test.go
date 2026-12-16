package decoder

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// allFormats is every defined format plus the zero value and two unknown
// layouts, the domain the CanConvert and ResolveFrom tests enumerate.
var allFormats = []PixelFormat{
	{}, Gray8, Gray16, RGB8, RGB16, RGBA8,
	{Samples: 2, Bits: 8}, {Samples: 4, Bits: 16},
}

// convertible is the full set of pairs CanConvert accepts.
var convertible = map[[2]PixelFormat]bool{
	{Gray8, Gray8}:   true,
	{Gray16, Gray16}: true,
	{RGB8, RGB8}:     true,
	{RGB16, RGB16}:   true,
	{RGBA8, RGBA8}:   true,
	{Gray8, RGB8}:    true,
	{Gray8, RGBA8}:   true,
	{RGB8, RGBA8}:    true,
	{Gray16, RGB16}:  true,
}

func TestCanConvert(t *testing.T) {
	for _, from := range allFormats {
		for _, to := range allFormats {
			want := convertible[[2]PixelFormat{from, to}]
			if got := CanConvert(from, to); got != want {
				t.Errorf("CanConvert(%v, %v) = %v, want %v", from, to, got, want)
			}
		}
	}
}

func TestResolveFrom(t *testing.T) {
	for _, native := range allFormats {
		for _, req := range allFormats {
			got, err := ResolveFrom(req, native)
			switch {
			case req.IsZero():
				if err != nil || got != native {
					t.Errorf("ResolveFrom(%v, %v) = %v, %v; want %v, nil", req, native, got, err, native)
				}
			case convertible[[2]PixelFormat{native, req}]:
				if err != nil || got != req {
					t.Errorf("ResolveFrom(%v, %v) = %v, %v; want %v, nil", req, native, got, err, req)
				}
			default:
				if !errors.Is(err, ErrUnsupportedPixelFormat) {
					t.Errorf("ResolveFrom(%v, %v) err = %v, want ErrUnsupportedPixelFormat", req, native, err)
					continue
				}
				if !got.IsZero() {
					t.Errorf("ResolveFrom(%v, %v) = %v on error, want the zero value", req, native, got)
				}
				// The message names both formats.
				if msg := err.Error(); !strings.Contains(msg, req.String()) || !strings.Contains(msg, native.String()) {
					t.Errorf("ResolveFrom(%v, %v) err = %q, want both formats named", req, native, msg)
				}
			}
		}
	}
}

func TestResolveFromMessages(t *testing.T) {
	cases := []struct {
		requested, native PixelFormat
		want              string
	}{
		{Gray8, RGB8, "decoder: unsupported pixel format: Gray8 from an RGB8 source (RGB8 or RGBA8 only)"},
		{RGB8, Gray16, "decoder: unsupported pixel format: RGB8 from a Gray16 source (Gray16 or RGB16 only)"},
		{Gray16, Gray8, "decoder: unsupported pixel format: Gray16 from a Gray8 source (Gray8, RGB8 or RGBA8 only)"},
		{RGB8, RGBA8, "decoder: unsupported pixel format: RGB8 from an RGBA8 source (RGBA8 only)"},
		{RGB8, PixelFormat{Samples: 2, Bits: 8}, "decoder: unsupported pixel format: RGB8 from a PixelFormat{2,8} source"},
	}
	for _, c := range cases {
		_, err := ResolveFrom(c.requested, c.native)
		if err == nil || err.Error() != c.want {
			t.Errorf("ResolveFrom(%v, %v) err = %v, want %q", c.requested, c.native, err, c.want)
		}
	}
}

// ResolveRGB8 is ResolveFrom with an RGB8 native format, for every input.
func TestResolveRGB8IsResolveFrom(t *testing.T) {
	for _, req := range allFormats {
		got, err := ResolveRGB8(req)
		want, wantErr := ResolveFrom(req, RGB8)
		if got != want || (err == nil) != (wantErr == nil) {
			t.Errorf("ResolveRGB8(%v) = %v, %v; ResolveFrom = %v, %v", req, got, err, want, wantErr)
		}
	}
}

// pad is the byte every test image's row padding (and unused tail) holds,
// so a write outside the pixels shows up.
const pad = 0xA5

// testImage returns a w×h image in format f whose rows are stride bytes
// apart (padding filled with pad), with distinct pixel values.
func testImage(w, h, stride int, f PixelFormat, seed byte) *Image {
	img := &Image{Width: w, Height: h, Stride: stride, Format: f, Pix: make([]byte, stride*h)}
	for i := range img.Pix {
		img.Pix[i] = pad
	}
	row := w * f.BytesPerPixel()
	for y := 0; y < h; y++ {
		for i := 0; i < row; i++ {
			img.Pix[y*stride+i] = seed + byte(31*y+7*i+1)
		}
	}
	return img
}

// wantPixel is an independent reference for one converted pixel: a gray
// sample fills R, G and B; a missing alpha is 0xFF.
func wantPixel(from, to PixelFormat, src []byte) []byte {
	bps := int(to.Bits) / 8
	out := make([]byte, to.BytesPerPixel())
	for k := 0; k < int(to.Samples); k++ {
		var sk int
		switch {
		case k < int(from.Samples):
			sk = k
		case from.Samples == 1 && k < 3:
			sk = 0
		default:
			for b := 0; b < bps; b++ {
				out[k*bps+b] = 0xFF
			}
			continue
		}
		copy(out[k*bps:(k+1)*bps], src[sk*bps:(sk+1)*bps])
	}
	return out
}

func TestConvertInto(t *testing.T) {
	const w, h = 5, 3
	for pair := range convertible {
		from, to := pair[0], pair[1]
		sRow, dRow := w*from.BytesPerPixel(), w*to.BytesPerPixel()
		// Tight strides take the block-copy path for identity; padded and
		// unequal strides take the per-row path.
		for _, strides := range [][2]int{{sRow, dRow}, {sRow + 3, dRow + 5}, {sRow + 7, dRow}, {sRow, dRow + 2}} {
			t.Run(fmt.Sprintf("%v_to_%v_stride%d_%d", from, to, strides[0], strides[1]), func(t *testing.T) {
				src := testImage(w, h, strides[0], from, 10)
				srcCopy := append([]byte(nil), src.Pix...)
				dst := &Image{Width: w, Height: h, Stride: strides[1], Format: to, Pix: bytes.Repeat([]byte{pad}, strides[1]*h)}
				if err := ConvertInto(src, dst); err != nil {
					t.Fatalf("ConvertInto: %v", err)
				}
				if !bytes.Equal(src.Pix, srcCopy) {
					t.Errorf("src modified")
				}
				sb, db := from.BytesPerPixel(), to.BytesPerPixel()
				for y := 0; y < h; y++ {
					for x := 0; x < w; x++ {
						s := src.Pix[y*src.Stride+x*sb : y*src.Stride+(x+1)*sb]
						got := dst.Pix[y*dst.Stride+x*db : y*dst.Stride+(x+1)*db]
						if want := wantPixel(from, to, s); !bytes.Equal(got, want) {
							t.Fatalf("pixel (%d,%d) = %v, want %v (src %v)", x, y, got, want, s)
						}
					}
					for i := y*dst.Stride + dRow; i < (y+1)*dst.Stride; i++ {
						if dst.Pix[i] != pad {
							t.Fatalf("row %d padding byte %d written", y, i-y*dst.Stride)
						}
					}
				}
			})
		}
	}
}

// A dst that is a window into a larger image keeps the pixels around it.
func TestConvertIntoView(t *testing.T) {
	canvas := testImage(8, 4, 8*4, RGBA8, 50)
	before := append([]byte(nil), canvas.Pix...)
	// A 3×2 window at (2,1).
	off := 1*canvas.Stride + 2*4
	view := &Image{Width: 3, Height: 2, Stride: canvas.Stride, Format: RGBA8, Pix: canvas.Pix[off:]}
	src := testImage(3, 2, 3, Gray8, 1)
	if err := ConvertInto(src, view); err != nil {
		t.Fatalf("ConvertInto: %v", err)
	}
	for y := 0; y < 4; y++ {
		for x := 0; x < 8; x++ {
			i := y*canvas.Stride + x*4
			got := canvas.Pix[i : i+4]
			inside := x >= 2 && x < 5 && y >= 1 && y < 3
			want := before[i : i+4]
			if inside {
				v := src.Pix[(y-1)*src.Stride+(x-2)]
				want = []byte{v, v, v, 0xFF}
			}
			if !bytes.Equal(got, want) {
				t.Errorf("canvas (%d,%d) = %v, want %v (inside %v)", x, y, got, want, inside)
			}
		}
	}
}

func TestConvertIntoErrors(t *testing.T) {
	ok := func(f PixelFormat) *Image { return NewImageFormat(4, 2, f) }
	cases := []struct {
		name     string
		src, dst *Image
		want     error
	}{
		{"width", ok(RGB8), NewImageFormat(3, 2, RGB8), ErrDestinationSize},
		{"height", ok(RGB8), NewImageFormat(4, 3, RGB8), ErrDestinationSize},
		{"RGB8 to Gray8", ok(RGB8), ok(Gray8), ErrUnsupportedPixelFormat},
		{"RGBA8 to RGB8", ok(RGBA8), ok(RGB8), ErrUnsupportedPixelFormat},
		{"RGB16 to RGB8", ok(RGB16), ok(RGB8), ErrUnsupportedPixelFormat},
		{"Gray8 to Gray16", ok(Gray8), ok(Gray16), ErrUnsupportedPixelFormat},
		{"Gray16 to RGBA8", ok(Gray16), ok(RGBA8), ErrUnsupportedPixelFormat},
		{"zero src", &Image{Width: 4, Height: 2, Stride: 12, Pix: make([]byte, 24)}, ok(RGB8), ErrUnsupportedPixelFormat},
		{"zero dst", ok(RGB8), &Image{Width: 4, Height: 2, Stride: 12, Pix: make([]byte, 24)}, ErrUnsupportedPixelFormat},
		{"unknown", ok(PixelFormat{Samples: 2, Bits: 8}), ok(PixelFormat{Samples: 2, Bits: 8}), ErrUnsupportedPixelFormat},
		{"dst too short", ok(Gray8), &Image{Width: 4, Height: 2, Stride: 12, Format: RGB8, Pix: make([]byte, 23)}, ErrDestinationSize},
		{"dst stride too small", ok(Gray8), &Image{Width: 4, Height: 2, Stride: 11, Format: RGB8, Pix: make([]byte, 24)}, ErrDestinationSize},
	}
	for _, c := range cases {
		if err := ConvertInto(c.src, c.dst); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	// A src too short for its size fails rather than panics.
	short := &Image{Width: 4, Height: 2, Stride: 4, Format: Gray8, Pix: make([]byte, 7)}
	if err := ConvertInto(short, ok(RGB8)); err == nil {
		t.Errorf("short src: err = nil, want an error")
	}
	// An empty image converts to nothing.
	if err := ConvertInto(NewImageFormat(0, 3, Gray8), NewImageFormat(0, 3, RGBA8)); err != nil {
		t.Errorf("empty: err = %v", err)
	}
}
