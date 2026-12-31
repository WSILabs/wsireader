package resample

import "github.com/wsilabs/wsireader/decoder"

// bilinearPart resamples 8-bit formats; partInto sends 16-bit ones to
// bilinear16. Sample coordinates are clamped to the image (Axis.bilinear),
// so an upsample's first row and column take the edge pixel (#77): the
// weights stay in [0, 1] and the result in [0, 255]. It rounds half up
// (v+0.5, truncated).
func bilinearPart(src, dst *decoder.Image, r resolved, done func() error) error {
	bpp := src.Format.BytesPerPixel() // 1, 3 or 4 samples, checked by partInto
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		y0, y1, wy := r.y.idx[dy], r.y.end[dy], r.y.w[dy]
		for dx := 0; dx < dst.Width; dx++ {
			x0, x1, wx := r.x.idx[dx], r.x.end[dx], r.x.w[dx]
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
