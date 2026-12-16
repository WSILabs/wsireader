package none

import (
	"bytes"
	"errors"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

func TestRegistered(t *testing.T) {
	f, ok := decoder.Get("none")
	if !ok {
		t.Fatalf("none decoder not registered")
	}
	if got := f.TIFFCompressionTags(); len(got) != 1 || got[0] != 1 {
		t.Errorf("TIFFCompressionTags: got %v want [1]", got)
	}
}

func TestDecodeRGBPassthrough(t *testing.T) {
	// Uncompressed: bytes ARE the pixels. 2x2 RGB.
	src := []byte{
		1, 2, 3, 4, 5, 6, // row 0: two pixels
		7, 8, 9, 10, 11, 12, // row 1: two pixels
	}
	f, _ := decoder.Get("none")
	d := f.New()
	defer d.Close()

	// Need width/height somehow — for "none" the caller must size via Dst.
	// Allocate a destination of known size and the decoder fills it.
	dst := decoder.NewImage(2, 2)
	got, err := d.Decode(src, decoder.DecodeOptions{Dst: dst})
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got != dst {
		t.Errorf("Decode should return the supplied Dst")
	}
	if !bytes.Equal(dst.Pix, src) {
		t.Errorf("Pix: got %v want %v", dst.Pix, src)
	}
}

func TestDecodeRequiresDst(t *testing.T) {
	// Without Dst, the decoder has no way to know image dimensions for raw bytes.
	f, _ := decoder.Get("none")
	d := f.New()
	defer d.Close()
	_, err := d.Decode([]byte{1, 2, 3}, decoder.DecodeOptions{})
	if err == nil {
		t.Errorf("Decode without Dst should error")
	}
}

// encode is the identity: uncompressed bytes are the pixels.
func encode(b []byte) []byte { return b }

// decode runs one Decode through a fresh decoder.
func decode(t *testing.T, data []byte, opts decoder.DecodeOptions) (*decoder.Image, error) {
	t.Helper()
	f, _ := decoder.Get("none")
	d := f.New()
	defer d.Close()
	return d.Decode(data, opts)
}

// The stored samples are copied verbatim into Dst, whose Format is the
// stored layout: a Gray8 Dst gets the gray samples for any request Gray8
// converts to (the caller converts afterwards).
func TestDecodeGray8Dst(t *testing.T) {
	pixels := []byte{10, 20, 30, 40, 50, 60} // 3×2 gray
	for _, req := range []decoder.PixelFormat{{}, decoder.Gray8, decoder.RGB8, decoder.RGBA8} {
		dst := decoder.NewImageFormat(3, 2, decoder.Gray8)
		got, err := decode(t, encode(pixels), decoder.DecodeOptions{Format: req, Dst: dst})
		if err != nil {
			t.Fatalf("Format %v: Decode: %v", req, err)
		}
		if got != dst || got.Format != decoder.Gray8 || !bytes.Equal(got.Pix, pixels) {
			t.Errorf("Format %v: got %v %v (same Dst %v), want Gray8 %v", req, got.Format, got.Pix, got == dst, pixels)
		}
	}
}

// 16-bit samples are copied as stored (little-endian, as the reader
// requires) into a Gray16 Dst, for any request Gray16 converts to; an
// 8-bit request is refused (16 to 8 bits would lose data).
func TestDecodeGray16Dst(t *testing.T) {
	// 3×2 Gray16: 1, 258, 4100, 0x1234, 65535, 0.
	pixels := []byte{1, 0, 2, 1, 4, 16, 0x34, 0x12, 0xFF, 0xFF, 0, 0}
	for _, req := range []decoder.PixelFormat{{}, decoder.Gray16, decoder.RGB16} {
		dst := decoder.NewImageFormat(3, 2, decoder.Gray16)
		got, err := decode(t, encode(pixels), decoder.DecodeOptions{Format: req, Dst: dst})
		if err != nil {
			t.Fatalf("Format %v: Decode: %v", req, err)
		}
		if got != dst || got.Format != decoder.Gray16 || !bytes.Equal(got.Pix, pixels) {
			t.Errorf("Format %v: got %v %v (same Dst %v), want Gray16 %v", req, got.Format, got.Pix, got == dst, pixels)
		}
	}
	for _, req := range []decoder.PixelFormat{decoder.Gray8, decoder.RGB8, decoder.RGBA8} {
		dst := decoder.NewImageFormat(3, 2, decoder.Gray16)
		if _, err := decode(t, encode(pixels), decoder.DecodeOptions{Format: req, Dst: dst}); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("Format %v into a Gray16 Dst: err = %v, want ErrUnsupportedPixelFormat", req, err)
		}
	}
}

// A request Dst's layout can't convert to, or a Dst of no known layout, is
// refused before decoding.
func TestDecodeFormatRules(t *testing.T) {
	cases := []struct {
		name     string
		dst, req decoder.PixelFormat
	}{
		{"Gray16 from Gray8", decoder.Gray8, decoder.Gray16},
		{"RGB16 from Gray8", decoder.Gray8, decoder.RGB16},
		{"Gray8 from RGB8", decoder.RGB8, decoder.Gray8},
		{"RGB8 from RGBA8", decoder.RGBA8, decoder.RGB8},
		{"unknown Dst", decoder.PixelFormat{Samples: 2, Bits: 8}, decoder.PixelFormat{}},
	}
	for _, c := range cases {
		dst := &decoder.Image{Width: 3, Height: 2, Stride: 3 * c.dst.BytesPerPixel(), Format: c.dst}
		dst.Pix = make([]byte, dst.Stride*dst.Height)
		_, err := decode(t, encode(make([]byte, len(dst.Pix))), decoder.DecodeOptions{Format: c.req, Dst: dst})
		if !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("%s: err = %v, want ErrUnsupportedPixelFormat", c.name, err)
		}
	}
}

// A Dst with a zero Format takes the resolved request, as before: RGB8 by
// default, RGBA8 when asked (the bytes are still copied verbatim).
func TestDecodeZeroDstFormat(t *testing.T) {
	for _, c := range []struct {
		req, want decoder.PixelFormat
	}{
		{decoder.PixelFormat{}, decoder.RGB8},
		{decoder.RGB8, decoder.RGB8},
		{decoder.RGBA8, decoder.RGBA8},
	} {
		pixels := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}[:2*c.want.BytesPerPixel()]
		dst := &decoder.Image{Width: 2, Height: 1, Stride: len(pixels), Pix: make([]byte, len(pixels))}
		got, err := decode(t, encode(pixels), decoder.DecodeOptions{Format: c.req, Dst: dst})
		if err != nil {
			t.Fatalf("Format %v: Decode: %v", c.req, err)
		}
		if got.Format != c.want || !bytes.Equal(got.Pix, pixels) {
			t.Errorf("Format %v: got %v %v, want %v %v", c.req, got.Format, got.Pix, c.want, pixels)
		}
	}
	// A request an RGB8 source can't produce still fails.
	dst := &decoder.Image{Width: 2, Height: 1, Stride: 2, Pix: make([]byte, 2)}
	if _, err := decode(t, encode([]byte{1, 2}), decoder.DecodeOptions{Format: decoder.Gray8, Dst: dst}); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("Gray8 into a zero-format Dst: err = %v, want ErrUnsupportedPixelFormat", err)
	}
}
