package resample

import "github.com/wsilabs/wsireader/decoder"

// bilinearInto resamples 8-bit formats; imageInto sends 16-bit ones to
// bilinear16. Sample coordinates are clamped to the image, so an upsample's
// first row and column take the edge pixel (#77): the weights stay in
// [0, 1] and the result in [0, 255]. It rounds half up (v+0.5, truncated).
func bilinearInto(src, dst *decoder.Image, done func() error) error {
	bpp := src.Format.BytesPerPixel() // 1, 3 or 4 samples, checked by imageInto
	sx := float64(src.Width) / float64(dst.Width)
	sy := float64(src.Height) / float64(dst.Height)
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		fy := max((float64(dy)+0.5)*sy-0.5, 0) // clamp to the first row (#77)
		y0 := int(fy)
		y1 := y0 + 1
		if y1 >= src.Height {
			y1 = src.Height - 1
		}
		wy := fy - float64(y0)
		for dx := 0; dx < dst.Width; dx++ {
			fx := max((float64(dx)+0.5)*sx-0.5, 0) // clamp to the first column (#77)
			x0 := int(fx)
			x1 := x0 + 1
			if x1 >= src.Width {
				x1 = src.Width - 1
			}
			wx := fx - float64(x0)

			for c := 0; c < bpp; c++ {
				p00 := float64(src.Pix[y0*src.Stride+x0*bpp+c])
				p10 := float64(src.Pix[y0*src.Stride+x1*bpp+c])
				p01 := float64(src.Pix[y1*src.Stride+x0*bpp+c])
				p11 := float64(src.Pix[y1*src.Stride+x1*bpp+c])
				v := (1-wy)*((1-wx)*p00+wx*p10) + wy*((1-wx)*p01+wx*p11)
				dst.Pix[dy*dst.Stride+dx*bpp+c] = byte(v + 0.5)
			}
		}
	}
	return nil
}
