//go:build cgo && !nocgo

package jpeg

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

func TestRegistered(t *testing.T) {
	f, ok := decoder.Get("jpeg")
	if !ok {
		t.Fatalf("jpeg decoder not registered")
	}
	if got := f.TIFFCompressionTags(); len(got) != 1 || got[0] != 7 {
		t.Errorf("TIFFCompressionTags: got %v want [7]", got)
	}
}

func TestDecodeBasic(t *testing.T) {
	// Encode a 16x16 RGB image as JPEG using the stdlib encoder.
	src := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			src.Pix[(y*16+x)*4+0] = byte(x * 16)
			src.Pix[(y*16+x)*4+1] = byte(y * 16)
			src.Pix[(y*16+x)*4+2] = 128
			src.Pix[(y*16+x)*4+3] = 0xFF
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, src, &jpeg.Options{Quality: 90})

	f, _ := decoder.Get("jpeg")
	d := f.New()
	defer d.Close()
	got, err := d.Decode(buf.Bytes(), decoder.DecodeOptions{})
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Width != 16 || got.Height != 16 {
		t.Errorf("dimensions: got %dx%d want 16x16", got.Width, got.Height)
	}
	if got.Format != decoder.RGB8 {
		t.Errorf("format: got %v want RGB", got.Format)
	}
	if got.Stride != 16*3 {
		t.Errorf("stride: got %d want %d", got.Stride, 16*3)
	}
}

func TestDecodeIDCTScale(t *testing.T) {
	// Encode 32x32, decode at scale 2 -> 16x16.
	src := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for i := range src.Pix {
		src.Pix[i] = byte(i)
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, src, &jpeg.Options{Quality: 90})

	f, _ := decoder.Get("jpeg")
	d := f.New()
	defer d.Close()
	got, err := d.Decode(buf.Bytes(), decoder.DecodeOptions{Scale: 2})
	if err != nil {
		t.Fatalf("Decode scale=2: %v", err)
	}
	if got.Width != 16 || got.Height != 16 {
		t.Errorf("scale=2 dimensions: got %dx%d want 16x16", got.Width, got.Height)
	}
}

func TestDecodeUnsupportedScale(t *testing.T) {
	f, _ := decoder.Get("jpeg")
	d := f.New()
	defer d.Close()
	_, err := d.Decode([]byte{0xFF, 0xD8, 0xFF, 0xD9}, decoder.DecodeOptions{Scale: 3})
	if err == nil {
		t.Errorf("scale=3: expected error")
	}
}

// grayJPEG encodes a w×h gradient as a 1-component (grayscale) JPEG; the
// stdlib encoder writes one component for an *image.Gray.
func grayJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	src := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			src.Pix[y*w+x] = byte(x*7 + y*3)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestDecodeGray8: a grayscale JPEG decodes to Gray8, one byte per pixel,
// equal to every component of its RGB8 decode (libjpeg-turbo replicates the
// one component), at full size and IDCT-scaled. A caller's Dst is filled.
func TestDecodeGray8(t *testing.T) {
	src := grayJPEG(t, 40, 24)
	f, _ := decoder.Get("jpeg")
	d := f.New()
	defer d.Close()
	for _, scale := range []int{1, 2, 4, 8} {
		g, err := d.Decode(src, decoder.DecodeOptions{Scale: scale, Format: decoder.Gray8})
		if err != nil {
			t.Fatalf("scale %d: Gray8: %v", scale, err)
		}
		rgb, err := d.Decode(src, decoder.DecodeOptions{Scale: scale, Format: decoder.RGB8})
		if err != nil {
			t.Fatalf("scale %d: RGB8: %v", scale, err)
		}
		w, h := (40+scale-1)/scale, (24+scale-1)/scale
		if g.Format != decoder.Gray8 || g.Width != w || g.Height != h || g.Stride != w || len(g.Pix) != w*h {
			t.Fatalf("scale %d: got %v %dx%d stride %d len %d, want Gray8 %dx%d stride %d",
				scale, g.Format, g.Width, g.Height, g.Stride, len(g.Pix), w, h, w)
		}
		for i, v := range g.Pix {
			if rgb.Pix[3*i] != v || rgb.Pix[3*i+1] != v || rgb.Pix[3*i+2] != v {
				t.Fatalf("scale %d: pixel %d: Gray8 %d, RGB8 %v", scale, i, v, rgb.Pix[3*i:3*i+3])
			}
		}
	}
	dst := decoder.NewImageFormat(40, 24, decoder.Gray8)
	out, err := d.Decode(src, decoder.DecodeOptions{Format: decoder.Gray8, Dst: dst})
	if err != nil || out != dst {
		t.Fatalf("Gray8 into Dst: out %p dst %p err %v", out, dst, err)
	}
}

// TestDecodeGray8FromColorRefused: Gray8 from a 3-component JPEG would drop
// color, so it fails with ErrUnsupportedPixelFormat; 16-bit formats fail
// on any JPEG.
func TestDecodeGray8FromColorRefused(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for i := range src.Pix {
		src.Pix[i] = byte(i * 5)
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, src, &jpeg.Options{Quality: 90})
	f, _ := decoder.Get("jpeg")
	d := f.New()
	defer d.Close()
	if _, err := d.Decode(buf.Bytes(), decoder.DecodeOptions{Format: decoder.Gray8}); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("Gray8 from color: err %v, want ErrUnsupportedPixelFormat", err)
	}
	for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
		if _, err := d.Decode(grayJPEG(t, 16, 16), decoder.DecodeOptions{Format: f}); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("%v from gray JPEG: err %v, want ErrUnsupportedPixelFormat", f, err)
		}
	}
}

// TestDecodeDstChecked: a caller's Dst must match the decoded format and be
// large enough; a padded Dst gets its rows at its own pitch. Before, a
// Dst of the wrong format was filled and mislabeled, and a short one was
// overrun.
func TestDecodeDstChecked(t *testing.T) {
	src := grayJPEG(t, 40, 24)
	f, _ := decoder.Get("jpeg")
	d := f.New()
	defer d.Close()
	if _, err := d.Decode(src, decoder.DecodeOptions{Format: decoder.Gray8, Dst: decoder.NewImageFormat(40, 24, decoder.RGB8)}); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("Gray8 into an RGB8 Dst: err %v, want ErrUnsupportedPixelFormat", err)
	}
	short := &decoder.Image{Width: 40, Height: 24, Format: decoder.RGB8, Pix: make([]byte, 40*24)}
	if _, err := d.Decode(src, decoder.DecodeOptions{Format: decoder.RGB8, Dst: short}); !errors.Is(err, decoder.ErrDestinationSize) {
		t.Errorf("RGB8 into a Gray8-sized buffer: err %v, want ErrDestinationSize", err)
	}
	want, err := d.Decode(src, decoder.DecodeOptions{Format: decoder.Gray8})
	if err != nil {
		t.Fatal(err)
	}
	padded := &decoder.Image{Width: 40, Height: 24, Format: decoder.Gray8, Stride: 45, Pix: make([]byte, 45*24)}
	for i := range padded.Pix {
		padded.Pix[i] = 0xAB
	}
	if _, err := d.Decode(src, decoder.DecodeOptions{Format: decoder.Gray8, Dst: padded}); err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 24; y++ {
		if !bytes.Equal(padded.Pix[y*45:y*45+40], want.Pix[y*40:(y+1)*40]) {
			t.Fatalf("padded Dst: row %d differs", y)
		}
		if b := padded.Pix[y*45+40 : (y+1)*45]; !bytes.Equal(b, []byte{0xAB, 0xAB, 0xAB, 0xAB, 0xAB}) {
			t.Fatalf("padded Dst: row %d padding overwritten: % x", y, b)
		}
	}
}
