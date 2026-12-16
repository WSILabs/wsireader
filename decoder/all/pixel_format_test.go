package all_test

import (
	"errors"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
)

// TestDecoderRejectsUnsupportedPixelFormat: every compressed codec
// produces RGB8 and RGBA8 only, and a raw codec given an RGB8 Dst accepts
// only what RGB8 converts to, so asking for any other format fails with
// decoder.ErrUnsupportedPixelFormat — before the input is parsed, so the
// (garbage) bytes don't matter. The exception is JPEG's Gray8, which a
// 1-component JPEG gives (#42 step 3), so it depends on the header; the
// jpeg package tests it. A stub decoder (codec left out of this build)
// answers ErrCodecUnavailable instead.
func TestDecoderRejectsUnsupportedPixelFormat(t *testing.T) {
	in := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0x4A, 0x46}
	for _, name := range decoder.Registered() {
		fac, _ := decoder.Get(name)
		for _, f := range []decoder.PixelFormat{decoder.Gray8, decoder.Gray16, decoder.RGB16, {Samples: 2, Bits: 8}} {
			if name == "jpeg" && f == decoder.Gray8 {
				continue
			}
			d := fac.New()
			// A Dst for the codecs whose bytes carry no dimensions.
			_, err := d.Decode(in, decoder.DecodeOptions{Format: f, Dst: decoder.NewImage(1, 1)})
			d.Close()
			if errors.Is(err, decoder.ErrCodecUnavailable) {
				continue
			}
			if !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
				t.Errorf("decoder %q, Format %v: err = %v, want ErrUnsupportedPixelFormat", name, f, err)
			}
		}
	}
}
