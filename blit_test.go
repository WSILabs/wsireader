package wsireader

import (
	"bytes"
	"errors"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

func TestBlitIntoRGBSameSize(t *testing.T) {
	src := decoder.NewImage(4, 4)
	for i := range src.Pix {
		src.Pix[i] = byte(i)
	}
	dst := decoder.NewImage(4, 4)
	blitInto(src, 0, 0, 4, 4, dst, 0, 0)
	if !bytes.Equal(src.Pix, dst.Pix) {
		t.Errorf("identity blit changed pixels")
	}
}

func TestBlitIntoSubregion(t *testing.T) {
	src := decoder.NewImage(4, 4)
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			off := y*src.Stride + x*3
			src.Pix[off] = byte(x)
			src.Pix[off+1] = byte(y)
			src.Pix[off+2] = 0
		}
	}
	dst := decoder.NewImage(2, 2)
	blitInto(src, 1, 1, 2, 2, dst, 0, 0)
	if dst.Pix[0] != 1 || dst.Pix[1] != 1 || dst.Pix[2] != 0 {
		t.Errorf("dst[0,0]: got %v, want [1, 1, 0]", dst.Pix[0:3])
	}
	dstOff := 1*dst.Stride + 1*3
	if dst.Pix[dstOff] != 2 || dst.Pix[dstOff+1] != 2 || dst.Pix[dstOff+2] != 0 {
		t.Errorf("dst[1,1]: got %v, want [2, 2, 0]", dst.Pix[dstOff:dstOff+3])
	}
}

func TestBlitIntoRGBAPreservesAlpha(t *testing.T) {
	src := decoder.NewImageFormat(2, 2, decoder.RGBA8)
	for i := 0; i < len(src.Pix); i += 4 {
		src.Pix[i] = 10
		src.Pix[i+1] = 20
		src.Pix[i+2] = 30
		src.Pix[i+3] = 255
	}
	dst := decoder.NewImageFormat(2, 2, decoder.RGBA8)
	blitInto(src, 0, 0, 2, 2, dst, 0, 0)
	for i := 3; i < len(dst.Pix); i += 4 {
		if dst.Pix[i] != 255 {
			t.Errorf("alpha lost: dst.Pix[%d]=%d", i, dst.Pix[i])
		}
	}
}

// TestBlitIntoRefusesOutOfBounds: a rectangle outside src, or a destination
// outside dst, copies nothing and returns an error instead of panicking. A
// fuzzed Philips edge tile decoded smaller than its place in the level, and
// ReadRegion's copy ran past it (slice bounds out of range).
func TestBlitIntoRefusesOutOfBounds(t *testing.T) {
	src := decoder.NewImageFormat(4, 4, decoder.RGB8)
	for _, c := range []struct {
		name                   string
		sx, sy, sw, sh, dx, dy int
		dstW, dstH             int
		corrupt                bool // the source is the problem (ErrCorruptTile)
	}{
		{"wider than src", 0, 0, 5, 4, 0, 0, 8, 8, true},
		{"taller than src", 0, 1, 4, 4, 0, 0, 8, 8, true},
		{"negative src", -1, 0, 2, 2, 0, 0, 8, 8, true},
		{"past dst", 0, 0, 4, 4, 5, 0, 8, 8, false},
		{"negative dst", 0, 0, 2, 2, 0, -1, 8, 8, false},
	} {
		dst := decoder.NewImageFormat(c.dstW, c.dstH, decoder.RGB8)
		err := blitInto(src, c.sx, c.sy, c.sw, c.sh, dst, c.dx, c.dy)
		if err == nil || errors.Is(err, ErrCorruptTile) != c.corrupt {
			t.Errorf("%s: err = %v, want an error (ErrCorruptTile %v)", c.name, err, c.corrupt)
		}
		for _, b := range dst.Pix {
			if b != 0 {
				t.Errorf("%s: copied despite the error", c.name)
				break
			}
		}
	}
	// A short Pix (a stride the rows don't fit) is refused too.
	short := &decoder.Image{Width: 4, Height: 4, Stride: 12, Format: decoder.RGB8, Pix: make([]byte, 40)}
	if err := blitInto(short, 0, 0, 4, 4, decoder.NewImageFormat(4, 4, decoder.RGB8), 0, 0); !errors.Is(err, ErrCorruptTile) {
		t.Errorf("short Pix: err = %v", err)
	}
}
