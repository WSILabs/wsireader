package resample

import (
	"encoding/binary"

	"github.com/wsilabs/wsireader/decoder"
)

// The 16-bit kernels: Gray16 and RGB16, samples stored as little-endian
// uint16. Each follows the geometry and arithmetic of its 8-bit kernel and
// rounds the same way, with 65,535 as the top of the range:
//
//   - Nearest copies whole pixels (nearestInto handles every depth).
//   - Bilinear blends in float64 and rounds half up (v+0.5, truncated). Its
//     sample coordinates are clamped to the image (#77), so the weights are
//     in [0, 1] and v stays in range; the clamp to [0, 65535] is a guard.
//   - Box sums the box in uint64 and rounds half up, (sum + n/2) / n, over
//     the exact integer span of boxSpan (#79). An average stays in range.
//   - Lanczos runs the same separable float64 passes with the same weights
//     and rounds half up once at the end, clamped to [0, 65535]: the
//     negative lobes overshoot at edges.
//
// They work one channel at a time, so a Gray16 image takes the tight
// single-sample loops of gray.go and each channel of an RGB16 image is
// resampled exactly as a Gray16 image would be.

// sample16 reads the 16-bit sample at sample index i (pixel × samples +
// channel) of a row.
func sample16(row []byte, i int) uint16 {
	return binary.LittleEndian.Uint16(row[2*i:])
}

// put16 writes v as the 16-bit sample at sample index i of a row.
func put16(row []byte, i int, v uint16) {
	binary.LittleEndian.PutUint16(row[2*i:], v)
}

// round16 rounds v half up and clamps it to [0, 65535], as the 8-bit
// Lanczos kernel does to [0, 255].
func round16(v float64) uint16 {
	v += 0.5
	if v < 0 {
		return 0
	}
	if v > 65535 {
		return 65535
	}
	return uint16(v)
}

func bilinear16(src, dst *decoder.Image, r resolved, done func() error) error {
	spp := int(src.Format.Samples) // 1 or 3, checked by partInto
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		y0, y1, wy := r.y.idx[dy], r.y.end[dy], r.y.w[dy]
		r0 := src.Pix[y0*src.Stride:]
		r1 := src.Pix[y1*src.Stride:]
		d := dst.Pix[dy*dst.Stride:]
		for dx := 0; dx < dst.Width; dx++ {
			x0, x1, wx := r.x.idx[dx], r.x.end[dx], r.x.w[dx]
			for c := 0; c < spp; c++ {
				i0, i1 := x0*spp+c, x1*spp+c
				p00 := float64(sample16(r0, i0))
				p10 := float64(sample16(r0, i1))
				p01 := float64(sample16(r1, i0))
				p11 := float64(sample16(r1, i1))
				v := (1-wy)*((1-wx)*p00+wx*p10) + wy*((1-wx)*p01+wx*p11)
				put16(d, dx*spp+c, round16(v))
			}
		}
	}
	return nil
}

// boxSpan is the source range [s0, s1) that box output position d (of
// out) covers in a source of n: [⌊d·n/out⌋, ⌊(d+1)·n/out⌋), at least one
// pixel wide. Computed in integers, so the last box ends exactly at n;
// in floating point, 11·(15/11) came out just under 15 and the last source
// column was dropped (#79). Axis.box uses it for a whole-image mapping.
func boxSpan(d, n, out int) (s0, s1 int) {
	s0 = int(int64(d) * int64(n) / int64(out))
	s1 = int(int64(d+1) * int64(n) / int64(out))
	if s1 == s0 {
		s1 = s0 + 1
	}
	if s1 > n {
		s1 = n
	}
	return s0, s1
}

func box16(src, dst *decoder.Image, r resolved, done func() error) error {
	spp := int(src.Format.Samples) // 1 or 3, checked by partInto
	for c := 0; c < spp; c++ {
		for dy := 0; dy < dst.Height; dy++ {
			if err := checkDone(done, dy); err != nil {
				return err
			}
			y0, y1 := r.y.idx[dy], r.y.end[dy]
			d := dst.Pix[dy*dst.Stride:]
			for dx := 0; dx < dst.Width; dx++ {
				x0, x1 := r.x.idx[dx], r.x.end[dx]
				var acc uint64
				for sy := y0; sy < y1; sy++ {
					s := src.Pix[sy*src.Stride:]
					for sx := x0; sx < x1; sx++ {
						acc += uint64(sample16(s, sx*spp+c))
					}
				}
				n := uint64((y1 - y0) * (x1 - x0))
				put16(d, dx*spp+c, uint16((acc+n/2)/n))
			}
		}
	}
	return nil
}

func lanczos16(src, dst *decoder.Image, r resolved, done func() error) error {
	spp := int(src.Format.Samples) // 1 or 3, checked by partInto
	xw, yw := r.x.rows, r.y.rows
	lo, hi := r.y.lo, r.y.hi

	row := make([]float64, src.Width)
	tmp := make([]float64, (hi-lo)*dst.Width)
	acc := make([]float64, dst.Width)
	for c := 0; c < spp; c++ {
		// Horizontal pass, as lanczosGray's: channel c of each source row
		// the output reads, widened to float once, into tmp
		// (dst.Width × (hi−lo)).
		for sy := lo; sy < hi; sy++ {
			if err := checkDone(done, sy-lo); err != nil {
				return err
			}
			s := src.Pix[sy*src.Stride:]
			for x := range row {
				row[x] = float64(sample16(s, x*spp+c))
			}
			t := tmp[(sy-lo)*dst.Width : (sy-lo+1)*dst.Width]
			for dx, wr := range xw {
				px := row[wr.start : wr.start+len(wr.w)]
				var a float64
				for k, wk := range wr.w {
					a += wk * px[k]
				}
				t[dx] = a
			}
		}

		// Vertical pass, as lanczosGray's, rounding once at the end.
		for dy := 0; dy < dst.Height; dy++ {
			if err := checkDone(done, dy); err != nil {
				return err
			}
			wr := yw[dy]
			clear(acc)
			for k, wk := range wr.w {
				ri := wr.start + k - lo
				t := tmp[ri*dst.Width : (ri+1)*dst.Width]
				for dx, v := range t {
					acc[dx] += wk * v
				}
			}
			d := dst.Pix[dy*dst.Stride:]
			for dx, a := range acc {
				put16(d, dx*spp+c, round16(a))
			}
		}
	}
	return nil
}
