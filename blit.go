package wsireader

import (
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
)

// blitInto copies a rectangular sub-region of src into dst at the
// given destination position. src and dst must have the same Format.
// srcRect is (srcX, srcY, srcW, srcH) in src's coord space; (dstX, dstY)
// is the top-left of the destination position. Pure-Go memcpy per row.
//
// It clips nothing: a rectangle that isn't inside src, or a destination
// that isn't inside dst, copies nothing and returns an error (wrapping
// ErrCorruptTile for the source). A decoded tile can be smaller than its
// place in the level: a fuzzed Philips edge tile's codestream declared
// fewer pixels, and ReadRegion's copy ran past them (a panic).
func blitInto(src *decoder.Image, srcX, srcY, srcW, srcH int, dst *decoder.Image, dstX, dstY int) error {
	if srcW <= 0 || srcH <= 0 {
		return nil
	}
	bpp := src.Format.BytesPerPixel()
	inside := func(img *decoder.Image, x, y int) bool {
		return x >= 0 && y >= 0 && x+srcW <= img.Width && y+srcH <= img.Height &&
			(y+srcH-1)*img.Stride+(x+srcW)*bpp <= len(img.Pix)
	}
	if !inside(src, srcX, srcY) {
		return fmt.Errorf("%w: the decoded %dx%d image has no %dx%d region at (%d,%d)",
			ErrCorruptTile, src.Width, src.Height, srcW, srcH, srcX, srcY)
	}
	if dst.Format.BytesPerPixel() != bpp || !inside(dst, dstX, dstY) {
		return fmt.Errorf("wsireader: a %dx%d copy to (%d,%d) doesn't fit the %dx%d destination",
			srcW, srcH, dstX, dstY, dst.Width, dst.Height)
	}
	rowBytes := srcW * bpp
	for row := 0; row < srcH; row++ {
		srcOff := (srcY+row)*src.Stride + srcX*bpp
		dstOff := (dstY+row)*dst.Stride + dstX*bpp
		copy(dst.Pix[dstOff:dstOff+rowBytes], src.Pix[srcOff:srcOff+rowBytes])
	}
	return nil
}
