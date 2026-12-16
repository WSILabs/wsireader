//go:build cgo && !nocgo && !nojp2k

package jpeg2000

import (
	"encoding/binary"
	"errors"
	"os"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// grayPattern is the value testdata/make_gray.py encodes at (x, y).
func grayPattern(name string, x, y int) int {
	switch name {
	case "gray8.j2k":
		return (x*7 + y*3) % 256
	case "gray12.j2k":
		return (x*97 + y*31) % 4096
	}
	return (x*997 + y*331) % 65536
}

// TestDecodeGray: 1-component lossless codestreams (testdata/make_gray.py)
// decode to exactly the encoded samples, natively Gray8 (8-bit) or Gray16
// (12- and 16-bit, little-endian, as stored), and widen to RGB on request
// (#42 step 4).
func TestDecodeGray(t *testing.T) {
	d := &cgoDecoder{}
	for _, tc := range []struct {
		name   string
		native decoder.PixelFormat
	}{{"gray8.j2k", decoder.Gray8}, {"gray12.j2k", decoder.Gray16}, {"gray16.j2k", decoder.Gray16}} {
		src, err := os.ReadFile("testdata/" + tc.name)
		if err != nil {
			t.Fatal(err)
		}
		img, err := d.Decode(src, decoder.DecodeOptions{})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if img.Format != tc.native || img.Width != 40 || img.Height != 24 {
			t.Fatalf("%s: %v %dx%d, want %v 40x24", tc.name, img.Format, img.Width, img.Height, tc.native)
		}
		at := func(im *decoder.Image, x, y, k int) int {
			bpp := im.Format.BytesPerPixel()
			o := y*im.Stride + x*bpp
			if im.Format.Bits == 16 {
				return int(binary.LittleEndian.Uint16(im.Pix[o+2*k:]))
			}
			return int(im.Pix[o+k])
		}
		for y := 0; y < 24; y++ {
			for x := 0; x < 40; x++ {
				if got, want := at(img, x, y, 0), grayPattern(tc.name, x, y); got != want {
					t.Fatalf("%s (%d, %d): %d, want %d", tc.name, x, y, got, want)
				}
			}
		}
		wide := decoder.RGB16
		if tc.native == decoder.Gray8 {
			wide = decoder.RGBA8
		}
		w, err := d.Decode(src, decoder.DecodeOptions{Format: wide})
		if err != nil {
			t.Fatalf("%s as %v: %v", tc.name, wide, err)
		}
		for y := 0; y < 24; y++ {
			for x := 0; x < 40; x++ {
				v := grayPattern(tc.name, x, y)
				if at(w, x, y, 0) != v || at(w, x, y, 1) != v || at(w, x, y, 2) != v || (wide == decoder.RGBA8 && at(w, x, y, 3) != 255) {
					t.Fatalf("%s as %v (%d, %d): not the gray value %d replicated", tc.name, wide, x, y, v)
				}
			}
		}
		// A padded Dst gets its rows at its own stride.
		row := 40 * tc.native.BytesPerPixel()
		dst := &decoder.Image{Width: 40, Height: 24, Format: tc.native, Stride: row + 6, Pix: make([]byte, (row+6)*24)}
		if _, err := d.Decode(src, decoder.DecodeOptions{Dst: dst}); err != nil {
			t.Fatalf("%s into a padded Dst: %v", tc.name, err)
		}
		for y := 0; y < 24; y++ {
			for x := 0; x < 40; x++ {
				if at(dst, x, y, 0) != grayPattern(tc.name, x, y) {
					t.Fatalf("%s padded Dst (%d, %d) differs", tc.name, x, y)
				}
			}
		}
		// Scale 2 halves the size and keeps the format.
		half, err := d.Decode(src, decoder.DecodeOptions{Scale: 2})
		if err != nil || half.Format != tc.native || half.Width != 20 || half.Height != 12 {
			t.Fatalf("%s scale 2: %v, err %v", tc.name, half, err)
		}
	}
}

// TestDecodeGrayRefusals: what gray decoding can't give fails with
// ErrUnsupportedPixelFormat: signed samples, 16 → 8 bits, gray to a format
// it doesn't widen to, and a Dst of another format.
func TestDecodeGrayRefusals(t *testing.T) {
	d := &cgoDecoder{}
	read := func(name string) []byte {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, tc := range []struct {
		name string
		opts decoder.DecodeOptions
	}{
		{"signed16.j2k", decoder.DecodeOptions{}},
		{"gray16.j2k", decoder.DecodeOptions{Format: decoder.Gray8}},
		{"gray16.j2k", decoder.DecodeOptions{Format: decoder.RGB8}},
		{"gray8.j2k", decoder.DecodeOptions{Format: decoder.Gray16}},
		{"gray8.j2k", decoder.DecodeOptions{Format: decoder.Gray8, Dst: decoder.NewImageFormat(40, 24, decoder.RGB8)}},
	} {
		if _, err := d.Decode(read(tc.name), tc.opts); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("%s %+v: err %v, want ErrUnsupportedPixelFormat", tc.name, tc.opts.Format, err)
		}
	}
	if _, err := d.Decode(read("gray8.j2k"), decoder.DecodeOptions{Dst: decoder.NewImageFormat(20, 24, decoder.Gray8)}); !errors.Is(err, decoder.ErrDestinationSize) {
		t.Errorf("wrong-size Dst: err %v, want ErrDestinationSize", err)
	}
}
