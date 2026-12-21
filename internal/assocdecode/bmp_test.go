package assocdecode

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

// makeBMP builds a BI_RGB bitmap of w×h with pixel (x, y) = (x, y, x+y) in
// RGB, rows bottom-up unless topDown, at bpp 24 or 32.
func makeBMP(w, h, bpp int, topDown bool) []byte {
	stride := (w*bpp/8 + 3) &^ 3
	b := make([]byte, 54+stride*h)
	b[0], b[1] = 'B', 'M'
	le := binary.LittleEndian
	le.PutUint32(b[2:], uint32(len(b)))
	le.PutUint32(b[10:], 54)
	le.PutUint32(b[14:], 40)
	le.PutUint32(b[18:], uint32(w))
	hh := int32(h)
	if topDown {
		hh = -hh
	}
	le.PutUint32(b[22:], uint32(hh))
	le.PutUint16(b[26:], 1)
	le.PutUint16(b[28:], uint16(bpp))
	for y := 0; y < h; y++ {
		row := h - 1 - y
		if topDown {
			row = y
		}
		for x := 0; x < w; x++ {
			p := b[54+row*stride+x*bpp/8:]
			p[0], p[1], p[2] = byte(x+y), byte(y), byte(x) // B, G, R
		}
	}
	return b
}

func TestDecodeBMP(t *testing.T) {
	for _, c := range []struct {
		bpp     int
		topDown bool
	}{{24, false}, {24, true}, {32, false}, {32, true}} {
		const w, h = 5, 3 // 15-byte rows pad to 16 at 24 bits
		for _, f := range []decoder.PixelFormat{decoder.RGB8, decoder.RGBA8} {
			img, err := ViaCodec(wsireader.CompressionBMP, makeBMP(w, h, c.bpp, c.topDown), wsireader.Size{}, decoder.DecodeOptions{Format: f})
			if err != nil {
				t.Fatalf("%d-bit top-down %v: %v", c.bpp, c.topDown, err)
			}
			n := 3
			if f == decoder.RGBA8 {
				n = 4
			}
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					p := img.Pix[y*img.Stride+n*x:]
					if p[0] != byte(x) || p[1] != byte(y) || p[2] != byte(x+y) || (n == 4 && p[3] != 0xFF) {
						t.Fatalf("%d-bit top-down %v format %d: pixel (%d,%d) = %v", c.bpp, c.topDown, f, x, y, p[:n])
					}
				}
			}
		}
	}
	// Scale halves like the PNG path.
	img, err := ViaCodec(wsireader.CompressionBMP, makeBMP(8, 4, 24, false), wsireader.Size{}, decoder.DecodeOptions{Scale: 2})
	if err != nil || img.Width != 4 || img.Height != 2 {
		t.Errorf("scale 2: %v, %v", img, err)
	}
}

func TestDecodeBMPRefuses(t *testing.T) {
	good := makeBMP(4, 4, 24, false)
	mut := func(f func(b []byte)) []byte {
		b := append([]byte(nil), good...)
		f(b)
		return b
	}
	for name, b := range map[string][]byte{
		"not a bitmap":  mut(func(b []byte) { b[0] = 'X' }),
		"8-bit palette": mut(func(b []byte) { binary.LittleEndian.PutUint16(b[28:], 8) }),
		"RLE":           mut(func(b []byte) { binary.LittleEndian.PutUint32(b[30:], 1) }),
		"bitfields":     mut(func(b []byte) { binary.LittleEndian.PutUint32(b[30:], 3) }),
		"OS/2 header":   mut(func(b []byte) { binary.LittleEndian.PutUint32(b[14:], 12) }),
		"truncated":     good[:len(good)-1],
		"zero width":    mut(func(b []byte) { binary.LittleEndian.PutUint32(b[18:], 0) }),
	} {
		if _, err := ViaCodec(wsireader.CompressionBMP, b, wsireader.Size{}, decoder.DecodeOptions{}); !errors.Is(err, errBMP) {
			t.Errorf("%s: err = %v, want a bmp refusal", name, err)
		}
	}
}
