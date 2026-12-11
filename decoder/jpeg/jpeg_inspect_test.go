//go:build cgo && !nocgo

package jpeg_test

import (
	"bytes"
	"image"
	"image/color"
	gojpeg "image/jpeg"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

func encodeJPEG(t *testing.T, im image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := gojpeg.Encode(&b, im, &gojpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestJPEGInspect(t *testing.T) {
	f, ok := decoder.Get("jpeg")
	if !ok {
		t.Skip("jpeg decoder not registered")
	}
	p, ok := f.(decoder.CodestreamInspector)
	if !ok {
		t.Fatal("jpeg factory does not implement decoder.CodestreamInspector")
	}

	// Color JPEG (image/jpeg encodes YCbCr).
	rgb := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			rgb.Set(x, y, color.RGBA{uint8(x * 16), uint8(y * 16), 128, 255})
		}
	}
	ci, err := p.Inspect(encodeJPEG(t, rgb))
	if err != nil {
		t.Fatal(err)
	}
	// image/jpeg encodes YCbCr with 4:2:0 chroma subsampling. libjpeg-turbo
	// decodes to RGB, so DecodedColorSpace diverges from the stored ColorEncoding.
	if ci.Components != 3 || ci.BitDepth != 8 || ci.Lossless != decoder.LosslessNo ||
		ci.ColorEncoding != decoder.ColorYCbCr || ci.DecodedColorSpace != decoder.ColorRGB ||
		ci.ChromaSubsampling != decoder.Subsampling420 || ci.Boxed {
		t.Errorf("color JPEG inspect = %+v, want comps=3 depth=8 lossy YCbCr decoded=RGB 4:2:0 raw", ci)
	}

	// Grayscale JPEG → no chroma.
	gray := image.NewGray(image.Rect(0, 0, 16, 16))
	for i := range gray.Pix {
		gray.Pix[i] = uint8(i)
	}
	ci, err = p.Inspect(encodeJPEG(t, gray))
	if err != nil {
		t.Fatal(err)
	}
	if ci.Components != 1 || ci.ColorEncoding != decoder.ColorGrayscale ||
		ci.DecodedColorSpace != decoder.ColorGrayscale || ci.ChromaSubsampling != decoder.SubsamplingNone {
		t.Errorf("gray JPEG inspect = %+v, want comps=1 grayscale decoded=grayscale none", ci)
	}

	// Corrupt input → error.
	if _, err := p.Inspect([]byte{0x00, 0x01, 0x02}); err == nil {
		t.Error("expected error probing non-JPEG bytes")
	}
}
