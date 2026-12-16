package resample

import "github.com/wsilabs/wsireader/decoder"

// nearestInto copies each output pixel's nearest source pixel whole, so
// it handles 8- and 16-bit formats alike.
func nearestInto(src, dst *decoder.Image, done func() error) error {
	bpp := src.Format.BytesPerPixel() // 1, 2, 3, 4 or 6 bytes, checked by imageInto
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		sy := dy * src.Height / dst.Height
		if sy >= src.Height {
			sy = src.Height - 1
		}
		for dx := 0; dx < dst.Width; dx++ {
			sx := dx * src.Width / dst.Width
			if sx >= src.Width {
				sx = src.Width - 1
			}
			srcOff := sy*src.Stride + sx*bpp
			dstOff := dy*dst.Stride + dx*bpp
			copy(dst.Pix[dstOff:dstOff+bpp], src.Pix[srcOff:srcOff+bpp])
		}
	}
	return nil
}
