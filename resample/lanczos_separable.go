package resample

import (
	"math"

	"github.com/wsilabs/wsireader/decoder"
)

// weightRow is a precomputed 1-D resampling kernel for one output position:
// the source index where the window starts and the normalized weights.
type weightRow struct {
	start int
	w     []float64
}

// lanczosRows precomputes, for output positions [d0, d1) of a, the
// clamped source window and its Lanczos weights normalized to sum 1.
// Normalizing per axis is exactly equivalent to the naive 2-D convolution's
// single wSum = (Σwx)(Σwy) normalization, so output is preserved. All sin()
// calls happen here, once per output position — never in the resample
// loops. The support widens with the scale when downsampling.
func (a Axis) lanczosRows(d0, d1 int) []weightRow {
	scale := a.Scale
	support := a.lanczosSupport()
	rows := make([]weightRow, d1-d0)
	for i := range rows {
		center, i0, i1 := a.lanczosWindow(d0+i, support)
		n := i1 - i0 + 1
		w := make([]float64, n)
		var sum float64
		for k := 0; k < n; k++ {
			wk := lanczosWeight((float64(i0+k) - center) / scale)
			w[k] = wk
			sum += wk
		}
		if sum == 0 {
			sum = 1 // matches the naive impl's wSum==0 guard
		}
		for k := range w {
			w[k] /= sum
		}
		rows[i] = weightRow{start: i0, w: w}
	}
	return rows
}

// lanczosSupport is how far the kernel reaches from its center, in source
// pixels: three, widened with the scale when downsampling.
func (a Axis) lanczosSupport() float64 {
	if a.Scale > 1 {
		return lanczosA * a.Scale
	}
	return lanczosA
}

// lanczosWindow is output d's kernel center and the source pixels [i0, i1]
// its window holds, within the source.
func (a Axis) lanczosWindow(d int, support float64) (center float64, i0, i1 int) {
	center = (float64(d)+0.5)*a.Scale - 0.5
	if a.Offset != 0 {
		center += a.Offset
	}
	// A center more than half a pixel past the source would leave the
	// window no weight, or one weighted only by the lobes. A whole-image
	// mapping's centers lie strictly inside, so ImageInto never clamps.
	if center < -0.5 {
		center = -0.5
	} else if c := float64(a.SrcLen) - 0.5; center > c {
		center = c
	}
	i0 = int(math.Floor(center - support))
	i1 = int(math.Ceil(center + support))
	if i0 < 0 {
		i0 = 0
	}
	if i1 >= a.SrcLen {
		i1 = a.SrcLen - 1
	}
	if i1 < i0 {
		i1 = i0 // degenerate safety; SrcLen >= 1
	}
	return center, i0, i1
}

// lanczosWeights counts the weights lanczosRows keeps for outputs [d0,
// d1), stopping once the count passes limit, and how many of them weigh
// source pixels outside [lo, hi).
func (a Axis) lanczosWeights(d0, d1, lo, hi, limit int) (n, outside int) {
	support := a.lanczosSupport()
	for d := d0; d < d1 && n <= limit; d++ {
		_, i0, i1 := a.lanczosWindow(d, support)
		n += i1 - i0 + 1
		outside += i1 - i0 + 1 - max(0, min(i1+1, hi)-max(i0, lo))
	}
	return n, outside
}

// lanczosSeparableInto resamples the whole of src into dst: lanczosPart
// with ImageInto's mapping.
func lanczosSeparableInto(src, dst *decoder.Image, done func() error) error {
	r, err := resolve(src, dst, Lanczos, fullPart(src, dst))
	if err != nil {
		return err
	}
	return lanczosPart(src, dst, r, done)
}

// lanczosPart resamples 8-bit RGB and RGBA with separable Lanczos (a=3),
// the best quality for arbitrary downsampling ratios: a horizontal 1-D
// pass into a float intermediate, then a vertical 1-D pass. This is
// O(out·scale) with no transcendental in the hot loops (the naive 2-D form
// is O(out·scale²) with two sin() per source pixel). Output matches the
// naive convolution to within 1 LSB per channel (see
// TestLanczosSeparableEquivalence). Rounding happens only once, at the end
// of the vertical pass, to avoid double-rounding. Only the source rows the
// output reads, [r.y.lo, r.y.hi), take the horizontal pass. partInto sends
// Gray8 to lanczosGray and 16-bit formats to lanczos16.
func lanczosPart(src, dst *decoder.Image, r resolved, done func() error) error {
	bpp := src.Format.BytesPerPixel() // 1, 3 or 4 samples, checked by partInto
	xw, yw := r.x.rows, r.y.rows
	lo, hi := r.y.lo, r.y.hi

	// Horizontal pass: source rows [lo, hi) → tmp (dst.Width × (hi−lo)),
	// kept in float to avoid an intermediate round. tmp is row-major over
	// source rows, each row holding dst.Width packed pixels of bpp channels.
	tmp := make([]float64, (hi-lo)*dst.Width*bpp)
	for sy := lo; sy < hi; sy++ {
		if err := checkDone(done, sy-lo); err != nil {
			return err
		}
		srcRow := sy * src.Stride
		tmpRow := (sy - lo) * dst.Width * bpp
		for dx := 0; dx < dst.Width; dx++ {
			wr := xw[dx]
			var acc [4]float64
			for k, wk := range wr.w {
				so := srcRow + (wr.start+k)*bpp
				for c := 0; c < bpp; c++ {
					acc[c] += wk * float64(src.Pix[so+c])
				}
			}
			to := tmpRow + dx*bpp
			for c := 0; c < bpp; c++ {
				tmp[to+c] = acc[c]
			}
		}
	}

	// Vertical pass: tmp → dst, rounding/clamping once at the end.
	rowStride := dst.Width * bpp
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		wr := yw[dy]
		dstRow := dy * dst.Stride
		for dx := 0; dx < dst.Width; dx++ {
			col := dx * bpp
			var acc [4]float64
			for k, wk := range wr.w {
				to := (wr.start+k-lo)*rowStride + col
				for c := 0; c < bpp; c++ {
					acc[c] += wk * tmp[to+c]
				}
			}
			do := dstRow + col
			for c := 0; c < bpp; c++ {
				v := acc[c] + 0.5
				if v < 0 {
					v = 0
				} else if v > 255 {
					v = 255
				}
				dst.Pix[do+c] = byte(v)
			}
		}
	}
	return nil
}
