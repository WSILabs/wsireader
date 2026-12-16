// Package boxhalve finishes a partial codec resolution reduction by box-
// averaging the residual power-of-two factor, so a wavelet decoder that
// could only reduce part of the requested Scale still lands on exact dims.
//
// Halve and To take 8-bit images of 1, 3 or 4 samples per pixel (Gray8,
// RGB8, RGBA8) and 16-bit images of 1 or 3 (Gray16, RGB16, little-endian
// uint16 samples), and return the same format. Each output sample is the
// mean of its 2x2 block rounded half up, (sum + 2) / 4. They can't report
// an error, so other formats (the zero value included) aren't supported.
package boxhalve

import (
	"encoding/binary"

	"github.com/wsilabs/wsireader/decoder"
)

// Halve box-reduces img by 2^times in each dimension (ceil), averaging
// 2x2 source blocks (edge blocks average the available 1- or 2-wide cells).
// times <= 0 returns img unchanged.
func Halve(img *decoder.Image, times int) *decoder.Image {
	cur := img
	for t := 0; t < times; t++ {
		cur = halveOnce(cur)
	}
	return cur
}

// To halves img repeatedly until it reaches (w, h). Requires that w,h are
// img dims reduced by a power of two (the codec-reduction residual always
// is); it halves ceil-wise until both dimensions are <= the targets.
func To(img *decoder.Image, w, h int) *decoder.Image {
	cur := img
	for cur.Width > w || cur.Height > h {
		cur = halveOnce(cur)
	}
	return cur
}

func halveOnce(src *decoder.Image) *decoder.Image {
	if src.Format.Bits == 16 {
		return halveOnce16(src)
	}
	b := src.Format.BytesPerPixel() // 1, 3 or 4 samples of 8 bits
	dw := (src.Width + 1) / 2
	dh := (src.Height + 1) / 2
	dst := decoder.NewImageFormat(dw, dh, src.Format)
	for dy := 0; dy < dh; dy++ {
		for dx := 0; dx < dw; dx++ {
			x0, y0 := dx*2, dy*2
			x1, y1 := x0+1, y0+1
			if x1 >= src.Width {
				x1 = x0
			}
			if y1 >= src.Height {
				y1 = y0
			}
			do := dy*dst.Stride + dx*b
			for c := 0; c < b; c++ {
				s := int(src.Pix[y0*src.Stride+x0*b+c]) +
					int(src.Pix[y0*src.Stride+x1*b+c]) +
					int(src.Pix[y1*src.Stride+x0*b+c]) +
					int(src.Pix[y1*src.Stride+x1*b+c])
				dst.Pix[do+c] = byte((s + 2) / 4)
			}
		}
	}
	return dst
}

// halveOnce16 is halveOnce for 16-bit samples: the same blocks, summed in
// int (four samples can't overflow it) and rounded the same way.
func halveOnce16(src *decoder.Image) *decoder.Image {
	spp := int(src.Format.Samples) // 1 or 3 samples of 16 bits
	dw := (src.Width + 1) / 2
	dh := (src.Height + 1) / 2
	dst := decoder.NewImageFormat(dw, dh, src.Format)
	at := func(row []byte, i int) int { return int(binary.LittleEndian.Uint16(row[2*i:])) }
	for dy := 0; dy < dh; dy++ {
		y0 := dy * 2
		y1 := y0 + 1
		if y1 >= src.Height {
			y1 = y0
		}
		r0 := src.Pix[y0*src.Stride:]
		r1 := src.Pix[y1*src.Stride:]
		d := dst.Pix[dy*dst.Stride:]
		for dx := 0; dx < dw; dx++ {
			x0 := dx * 2
			x1 := x0 + 1
			if x1 >= src.Width {
				x1 = x0
			}
			for c := 0; c < spp; c++ {
				i0, i1 := x0*spp+c, x1*spp+c
				s := at(r0, i0) + at(r0, i1) + at(r1, i0) + at(r1, i1)
				binary.LittleEndian.PutUint16(d[2*(dx*spp+c):], uint16((s+2)/4))
			}
		}
	}
	return dst
}
