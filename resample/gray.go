package resample

import "github.com/wsilabs/wsireader/decoder"

// boxGray and lanczosGray are the Gray8 versions of boxInto and
// lanczosSeparableInto: the same geometry and the same arithmetic in the
// same order, so a gray image resamples exactly as each channel of an RGB8
// image would (TestGrayMatchesRGB keeps them in step). Fluorescence reads
// one gray plane per channel, and those kernels' per-sample loops cost the
// 1-sample case most: the gray versions are about 3× (Lanczos) and 1.5×
// (Box) faster on it. Nearest and Bilinear gain little, so gray runs
// through their shared kernels.

func boxGray(src, dst *decoder.Image, done func() error) error {
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		srcY0, srcY1 := boxSpan(dy, src.Height, dst.Height)
		d := dst.Pix[dy*dst.Stride : dy*dst.Stride+dst.Width]
		for dx := range d {
			srcX0, srcX1 := boxSpan(dx, src.Width, dst.Width)
			var acc uint
			n := uint((srcY1 - srcY0) * (srcX1 - srcX0))
			for sy := srcY0; sy < srcY1; sy++ {
				for _, p := range src.Pix[sy*src.Stride+srcX0 : sy*src.Stride+srcX1] {
					acc += uint(p)
				}
			}
			d[dx] = byte((acc + n/2) / n)
		}
	}
	return nil
}

func lanczosGray(src, dst *decoder.Image, done func() error) error {
	scaleX := float64(src.Width) / float64(dst.Width)
	scaleY := float64(src.Height) / float64(dst.Height)

	supportX := lanczosA
	if scaleX > 1 {
		supportX = lanczosA * scaleX
	}
	supportY := lanczosA
	if scaleY > 1 {
		supportY = lanczosA * scaleY
	}

	xw := buildLanczosWeights(dst.Width, src.Width, scaleX, supportX)
	yw := buildLanczosWeights(dst.Height, src.Height, scaleY, supportY)

	// Horizontal pass: src (W×H) → tmp (dst.Width × src.Height), in float.
	tmp := make([]float64, src.Height*dst.Width)
	for sy := 0; sy < src.Height; sy++ {
		if err := checkDone(done, sy); err != nil {
			return err
		}
		s := src.Pix[sy*src.Stride : sy*src.Stride+src.Width]
		t := tmp[sy*dst.Width : (sy+1)*dst.Width]
		for dx, wr := range xw {
			px := s[wr.start : wr.start+len(wr.w)]
			var acc float64
			for k, wk := range wr.w {
				acc += wk * float64(px[k])
			}
			t[dx] = acc
		}
	}

	// Vertical pass: tmp → dst. Each output row accumulates its source rows
	// in turn (k ascending, as the shared kernel sums per pixel), which
	// reads tmp row by row instead of down a column.
	acc := make([]float64, dst.Width)
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		wr := yw[dy]
		clear(acc)
		for k, wk := range wr.w {
			t := tmp[(wr.start+k)*dst.Width : (wr.start+k+1)*dst.Width]
			for dx, v := range t {
				acc[dx] += wk * v
			}
		}
		d := dst.Pix[dy*dst.Stride : dy*dst.Stride+dst.Width]
		for dx, a := range acc {
			v := a + 0.5
			if v < 0 {
				v = 0
			} else if v > 255 {
				v = 255
			}
			d[dx] = byte(v)
		}
	}
	return nil
}
