package resample

import (
	"encoding/binary"

	"github.com/wsilabs/wsireader/decoder"
)

// The background kernels resample a piece that reads past its source
// (Part.Background): each source pixel outside src reads as the background
// pixel r.bg, and src holds only the rest. Each does the arithmetic its
// kernel does over a source padded with that pixel, in the same order, so
// the output is the same byte for byte (TestPartBackgroundMatchesPadded)
// while memory follows src: the padding is never made. One function per
// kernel serves every format; samples are 8-bit, or 16-bit little-endian.
// The tables are relative to src (resolve), which holds source pixels
// [0, Width) × [0, Height).

// sampleAt is the sample at sample index i (pixel × samples + channel) of
// a row of 8- or 16-bit samples.
func sampleAt(row []byte, i int, wide bool) float64 {
	if wide {
		return float64(binary.LittleEndian.Uint16(row[2*i:]))
	}
	return float64(row[i])
}

// held splits a window of n source pixels from start into the part before
// src, the part src holds and the part after it: [0, a) and [b, n) are
// background, [a, b) are src's.
func held(start, n, srcLen int) (a, b int) {
	a = min(max(-start, 0), n)
	b = min(max(srcLen-start, a), n)
	return a, b
}

// nearestBG copies each output's pixel, or the background.
func nearestBG(src, dst *decoder.Image, r resolved, done func() error) error {
	bpp := src.Format.BytesPerPixel()
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		sy := r.y.idx[dy]
		rowHeld := sy >= 0 && sy < src.Height
		for dx := 0; dx < dst.Width; dx++ {
			px := r.bg
			if sx := r.x.idx[dx]; rowHeld && sx >= 0 && sx < src.Width {
				px = src.Pix[sy*src.Stride+sx*bpp:]
			}
			dstOff := dy*dst.Stride + dx*bpp
			copy(dst.Pix[dstOff:dstOff+bpp], px[:bpp])
		}
	}
	return nil
}

// bilinearBG is bilinearPart and bilinear16 with each of the four samples
// read from src or the background.
func bilinearBG(src, dst *decoder.Image, r resolved, done func() error) error {
	wide := src.Format.Bits == 16
	spp := int(src.Format.Samples)
	at := func(y, x, c int) float64 {
		if y >= 0 && y < src.Height && x >= 0 && x < src.Width {
			return sampleAt(src.Pix[y*src.Stride:], x*spp+c, wide)
		}
		return sampleAt(r.bg, c, wide)
	}
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		y0, y1, wy := r.y.idx[dy], r.y.end[dy], r.y.w[dy]
		d := dst.Pix[dy*dst.Stride:]
		for dx := 0; dx < dst.Width; dx++ {
			x0, x1, wx := r.x.idx[dx], r.x.end[dx], r.x.w[dx]
			for c := 0; c < spp; c++ {
				p00 := at(y0, x0, c)
				p10 := at(y0, x1, c)
				p01 := at(y1, x0, c)
				p11 := at(y1, x1, c)
				v := (1-wy)*((1-wx)*p00+wx*p10) + wy*((1-wx)*p01+wx*p11)
				if wide {
					put16(d, dx*spp+c, round16(v))
				} else {
					d[dx*spp+c] = byte(v + 0.5)
				}
			}
		}
	}
	return nil
}

// boxBG sums the part of each box src holds and adds the background for
// the rest: integers, so the order doesn't matter.
func boxBG(src, dst *decoder.Image, r resolved, done func() error) error {
	wide := src.Format.Bits == 16
	spp := int(src.Format.Samples)
	var bg [4]uint64
	for c := 0; c < spp; c++ {
		bg[c] = uint64(sampleAt(r.bg, c, wide))
	}
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		y0, y1 := r.y.idx[dy], r.y.end[dy]
		hy0, hy1 := max(y0, 0), min(y1, src.Height)
		d := dst.Pix[dy*dst.Stride:]
		for dx := 0; dx < dst.Width; dx++ {
			x0, x1 := r.x.idx[dx], r.x.end[dx]
			hx0, hx1 := max(x0, 0), min(x1, src.Width)
			n := uint64(y1-y0) * uint64(x1-x0)
			var acc [4]uint64
			var inSrc uint64
			if hy0 < hy1 && hx0 < hx1 {
				inSrc = uint64(hy1-hy0) * uint64(hx1-hx0)
				for sy := hy0; sy < hy1; sy++ {
					row := src.Pix[sy*src.Stride:]
					for sx := hx0; sx < hx1; sx++ {
						for c := 0; c < spp; c++ {
							acc[c] += uint64(sampleAt(row, sx*spp+c, wide))
						}
					}
				}
			}
			for c := 0; c < spp; c++ {
				v := (acc[c] + (n-inSrc)*bg[c] + n/2) / n
				if wide {
					put16(d, dx*spp+c, uint16(v))
				} else {
					d[dx*spp+c] = byte(v)
				}
			}
		}
	}
	return nil
}

// lanczosPartBG is lanczosPart over a padded source, without the padding,
// for RGB8 and RGBA8: the horizontal pass runs over the source rows src
// holds, each window's columns past src taking the background, and once
// over a row of background, which every source row outside src gives. Its
// loops are lanczosPart's, line for line, but for where each value comes
// from, so a build that fuses a multiply and an add (FMA: arm64, and
// amd64 at GOAMD64=v3) fuses both alike (TestPartBackgroundMatchesPaddedOnTies).
func lanczosPartBG(src, dst *decoder.Image, r resolved, done func() error) error {
	bpp := src.Format.BytesPerPixel() // 3 or 4 samples
	bg := r.bg
	xw, yw := r.x.rows, r.y.rows
	lo, hi := max(r.y.lo, 0), min(r.y.hi, src.Height)
	hi = max(hi, lo)

	// Horizontal pass: source rows [lo, hi) → tmp, then the background row
	// after them, at bgRow.
	rowStride := dst.Width * bpp
	tmp := make([]float64, (hi-lo+1)*rowStride)
	bgRow := (hi - lo) * rowStride
	for dx := 0; dx < dst.Width; dx++ {
		wr := xw[dx]
		var acc [4]float64
		for _, wk := range wr.w {
			for c := 0; c < bpp; c++ {
				acc[c] += wk * float64(bg[c])
			}
		}
		to := bgRow + dx*bpp
		for c := 0; c < bpp; c++ {
			tmp[to+c] = acc[c]
		}
	}
	for sy := lo; sy < hi; sy++ {
		if err := checkDone(done, sy-lo); err != nil {
			return err
		}
		srcRow := sy * src.Stride
		tmpRow := (sy - lo) * rowStride
		for dx := 0; dx < dst.Width; dx++ {
			wr := xw[dx]
			a, b := held(wr.start, len(wr.w), src.Width)
			var acc [4]float64
			for _, wk := range wr.w[:a] {
				for c := 0; c < bpp; c++ {
					acc[c] += wk * float64(bg[c])
				}
			}
			for k, wk := range wr.w[a:b] {
				so := srcRow + (wr.start+a+k)*bpp
				for c := 0; c < bpp; c++ {
					acc[c] += wk * float64(src.Pix[so+c])
				}
			}
			for _, wk := range wr.w[b:] {
				for c := 0; c < bpp; c++ {
					acc[c] += wk * float64(bg[c])
				}
			}
			to := tmpRow + dx*bpp
			for c := 0; c < bpp; c++ {
				tmp[to+c] = acc[c]
			}
		}
	}

	// Vertical pass: tmp → dst, a source row outside src being the
	// background row, rounding/clamping once at the end.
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
				to := bgRow + col
				if sy := wr.start + k; sy >= 0 && sy < src.Height {
					to = (sy-lo)*rowStride + col
				}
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

// lanczosBG is lanczosGray and lanczos16 over a padded source, without
// the padding, as lanczosPartBG is lanczosPart: the horizontal pass runs
// over the source rows src holds, each window's columns past src taking
// the background, and once over a row of background, which every source
// row outside src gives.
func lanczosBG(src, dst *decoder.Image, r resolved, done func() error) error {
	wide := src.Format.Bits == 16
	spp := int(src.Format.Samples)
	top := 255.0
	if wide {
		top = 65535
	}
	bg := make([]float64, spp)
	for c := range bg {
		bg[c] = sampleAt(r.bg, c, wide)
	}
	xw, yw := r.x.rows, r.y.rows
	lo, hi := max(r.y.lo, 0), min(r.y.hi, src.Height)
	hi = max(hi, lo)
	rowLen := dst.Width * spp

	// Horizontal pass: source rows [lo, hi) into tmp, then the background
	// row after them.
	tmp := make([]float64, (hi-lo+1)*rowLen)
	bgRow := tmp[(hi-lo)*rowLen:]
	for dx, wr := range xw {
		for c := 0; c < spp; c++ {
			var acc float64
			for _, wk := range wr.w {
				acc += wk * bg[c]
			}
			bgRow[dx*spp+c] = acc
		}
	}
	line := make([]float64, src.Width*spp)
	for sy := lo; sy < hi; sy++ {
		if err := checkDone(done, sy-lo); err != nil {
			return err
		}
		s := src.Pix[sy*src.Stride:]
		for i := range line {
			line[i] = sampleAt(s, i, wide)
		}
		t := tmp[(sy-lo)*rowLen : (sy-lo+1)*rowLen]
		for dx, wr := range xw {
			a, b := held(wr.start, len(wr.w), src.Width)
			for c := 0; c < spp; c++ {
				var acc float64
				for k := 0; k < a; k++ {
					acc += wr.w[k] * bg[c]
				}
				for k := a; k < b; k++ {
					acc += wr.w[k] * line[(wr.start+k)*spp+c]
				}
				for k := b; k < len(wr.w); k++ {
					acc += wr.w[k] * bg[c]
				}
				t[dx*spp+c] = acc
			}
		}
	}

	// Vertical pass: each output row adds its source rows in turn, a row
	// outside src being the background row, and rounds once at the end.
	acc := make([]float64, rowLen)
	for dy := 0; dy < dst.Height; dy++ {
		if err := checkDone(done, dy); err != nil {
			return err
		}
		wr := yw[dy]
		clear(acc)
		for k, wk := range wr.w {
			row := bgRow
			if sy := wr.start + k; sy >= 0 && sy < src.Height {
				row = tmp[(sy-lo)*rowLen : (sy-lo+1)*rowLen]
			}
			for i, v := range row {
				acc[i] += wk * v
			}
		}
		d := dst.Pix[dy*dst.Stride:]
		for i, a := range acc {
			v := a + 0.5
			if v < 0 {
				v = 0
			} else if v > top {
				v = top
			}
			if wide {
				put16(d, i, uint16(v))
			} else {
				d[i] = byte(v)
			}
		}
	}
	return nil
}
