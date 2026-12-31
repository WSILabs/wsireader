package resample

import "github.com/wsilabs/wsireader/decoder"

// boxGray and lanczosGray are the Gray8 versions of boxPart and
// lanczosPart: the same geometry and the same arithmetic in the same
// order, so a gray image resamples exactly as each channel of an RGB8
// image would (TestGrayMatchesRGB keeps them in step). Fluorescence reads
// one gray plane per channel, and those kernels' per-sample loops cost the
// 1-sample case most: the gray versions are about 3× (Lanczos) and 1.5×
// (Box) faster on it. Nearest and Bilinear gain little, so gray runs
// through their shared kernels.

func boxGray(src, dst *decoder.Image, r resolved, done func() error) error {
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		srcY0, srcY1 := r.y.idx[dy], r.y.end[dy]
		d := dst.Pix[dy*dst.Stride : dy*dst.Stride+dst.Width]
		for dx := range d {
			srcX0, srcX1 := r.x.idx[dx], r.x.end[dx]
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

func lanczosGray(src, dst *decoder.Image, r resolved, done func() error) error {
	xw, yw := r.x.rows, r.y.rows
	lo, hi := r.y.lo, r.y.hi

	// Horizontal pass: source rows [lo, hi) → tmp (dst.Width × (hi−lo)), in
	// float.
	tmp := make([]float64, (hi-lo)*dst.Width)
	for sy := lo; sy < hi; sy++ {
		if err := checkDone(done, sy-lo); err != nil {
			return err
		}
		s := src.Pix[sy*src.Stride : sy*src.Stride+src.Width]
		t := tmp[(sy-lo)*dst.Width : (sy-lo+1)*dst.Width]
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
			row := wr.start + k - lo
			t := tmp[row*dst.Width : (row+1)*dst.Width]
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
