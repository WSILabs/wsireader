package resample

import "github.com/wsilabs/wsireader/decoder"

// boxInto resamples src into dst using area-averaging (box filter).
// Best-quality fast downsample for integer ratios (2x, 4x, 8x);
// acceptable for arbitrary ratios. For upscaling, falls through to
// nearest-neighbor behavior.
//
// Algorithm ported from wsitools/internal/resample/area.go.
// The wsitools implementation performs a fixed 2×2 average (half
// dimensions, RGB-only). This version generalizes to arbitrary output
// dimensions and handles Gray8, RGB8 and RGBA8 (1, 3 or 4 bytes/pixel)
// using src.Stride / dst.Stride; imageInto sends Gray8 to boxGray and
// 16-bit formats to box16.
func boxInto(src, dst *decoder.Image, done func() error) error {
	bpp := src.Format.BytesPerPixel() // 1, 3 or 4 samples, checked by imageInto

	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		// The range of source rows and columns that map to dst (dx, dy).
		srcY0, srcY1 := boxSpan(dy, src.Height, dst.Height)
		for dx := 0; dx < dst.Width; dx++ {
			srcX0, srcX1 := boxSpan(dx, src.Width, dst.Width)

			// Accumulate pixel values across the source box.
			var acc [4]uint
			n := uint((srcY1 - srcY0) * (srcX1 - srcX0))
			for sy := srcY0; sy < srcY1; sy++ {
				for sx := srcX0; sx < srcX1; sx++ {
					off := sy*src.Stride + sx*bpp
					for c := 0; c < bpp; c++ {
						acc[c] += uint(src.Pix[off+c])
					}
				}
			}

			// Write rounded average into dst. Rounding: add n/2 before dividing
			// (same round-to-nearest as wsitools Area2x2 which uses +2 for n=4).
			dstOff := dy*dst.Stride + dx*bpp
			half := n / 2
			for c := 0; c < bpp; c++ {
				dst.Pix[dstOff+c] = byte((acc[c] + half) / n)
			}
		}
	}
	return nil
}
