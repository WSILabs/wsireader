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

func bilinear16(src, dst *decoder.Image, done func() error) error {
	spp := int(src.Format.Samples) // 1 or 3, checked by imageInto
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
		r0 := src.Pix[y0*src.Stride:]
		r1 := src.Pix[y1*src.Stride:]
		d := dst.Pix[dy*dst.Stride:]
		for dx := 0; dx < dst.Width; dx++ {
			fx := max((float64(dx)+0.5)*sx-0.5, 0) // clamp to the first column (#77)
			x0 := int(fx)
			x1 := x0 + 1
			if x1 >= src.Width {
				x1 = src.Width - 1
			}
			wx := fx - float64(x0)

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
// column was dropped (#79). Every Box kernel uses it.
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

func box16(src, dst *decoder.Image, done func() error) error {
	spp := int(src.Format.Samples) // 1 or 3, checked by imageInto
	xs := make([][2]int, dst.Width)
	for dx := range xs {
		xs[dx][0], xs[dx][1] = boxSpan(dx, src.Width, dst.Width)
	}
	for c := 0; c < spp; c++ {
		for dy := 0; dy < dst.Height; dy++ {
			if err := checkDone(done, dy); err != nil {
				return err
			}
			y0, y1 := boxSpan(dy, src.Height, dst.Height)
			d := dst.Pix[dy*dst.Stride:]
			for dx, x := range xs {
				var acc uint64
				for sy := y0; sy < y1; sy++ {
					s := src.Pix[sy*src.Stride:]
					for sx := x[0]; sx < x[1]; sx++ {
						acc += uint64(sample16(s, sx*spp+c))
					}
				}
				n := uint64((y1 - y0) * (x[1] - x[0]))
				put16(d, dx*spp+c, uint16((acc+n/2)/n))
			}
		}
	}
	return nil
}

func lanczos16(src, dst *decoder.Image, done func() error) error {
	spp := int(src.Format.Samples) // 1 or 3, checked by imageInto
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

	row := make([]float64, src.Width)
	tmp := make([]float64, src.Height*dst.Width)
	acc := make([]float64, dst.Width)
	for c := 0; c < spp; c++ {
		// Horizontal pass, as lanczosGray's: channel c of each source row,
		// widened to float once, into tmp (dst.Width × src.Height).
		for sy := 0; sy < src.Height; sy++ {
			if err := checkDone(done, sy); err != nil {
				return err
			}
			s := src.Pix[sy*src.Stride:]
			for x := range row {
				row[x] = float64(sample16(s, x*spp+c))
			}
			t := tmp[sy*dst.Width : (sy+1)*dst.Width]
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
				t := tmp[(wr.start+k)*dst.Width : (wr.start+k+1)*dst.Width]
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
