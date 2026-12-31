package resample

import "github.com/wsilabs/wsireader/decoder"

// nearestPart copies each output pixel's nearest source pixel whole, so
// it handles 8- and 16-bit formats alike. Axis.nearest picks the pixel.
func nearestPart(src, dst *decoder.Image, r resolved, done func() error) error {
	bpp := src.Format.BytesPerPixel() // 1, 2, 3, 4 or 6 bytes, checked by partInto
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		sy := r.y.idx[dy]
		for dx := 0; dx < dst.Width; dx++ {
			srcOff := sy*src.Stride + r.x.idx[dx]*bpp
			dstOff := dy*dst.Stride + dx*bpp
			copy(dst.Pix[dstOff:dstOff+bpp], src.Pix[srcOff:srcOff+bpp])
		}
	}
	return nil
}
