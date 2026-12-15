package assocdecode

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/boxhalve"
)

// errBMP is wrapped by every BMP decode failure.
var errBMP = errors.New("assocdecode: bmp")

// decodeBMP decodes an uncompressed Windows bitmap: a 14-byte file header,
// then a BITMAPINFOHEADER or a later version (40, 108 or 124 bytes), with
// BI_RGB (0) compression and 24 or 32 bits per pixel (BGR / BGRX; the
// fourth byte is ignored). Rows are padded to 4 bytes and stored bottom-up
// for a positive height, top-down for a negative one. This covers MIRAX
// BMP24 stored images (measured on Mirax2.2-4-BMP: 40-byte header, 24-bit,
// bottom-up). Other variants (palettes, bitfields, RLE) fail rather than
// being guessed at. opts.Scale 1/2/4/8 downscales like the PNG path.
func decodeBMP(data []byte, opts decoder.DecodeOptions) (*decoder.Image, error) {
	format, err := decoder.ResolveRGB8(opts.Format)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errBMP, err)
	}
	if len(data) < 14+40 || data[0] != 'B' || data[1] != 'M' {
		return nil, fmt.Errorf("%w: not a bitmap (%d bytes)", errBMP, len(data))
	}
	le := binary.LittleEndian
	pixOff := int64(le.Uint32(data[10:]))
	hdr := le.Uint32(data[14:])
	if hdr != 40 && hdr != 108 && hdr != 124 {
		return nil, fmt.Errorf("%w: unsupported %d-byte info header", errBMP, hdr)
	}
	w := int64(int32(le.Uint32(data[18:])))
	h := int64(int32(le.Uint32(data[22:])))
	planes := le.Uint16(data[26:])
	bpp := int64(le.Uint16(data[28:]))
	comp := le.Uint32(data[30:])
	if planes != 1 || comp != 0 || (bpp != 24 && bpp != 32) {
		return nil, fmt.Errorf("%w: unsupported layout (planes %d, compression %d, %d bits per pixel); only uncompressed 24/32-bit", errBMP, planes, comp, bpp)
	}
	topDown := h < 0
	if topDown {
		h = -h
	}
	const maxSide = 1 << 16
	if w <= 0 || h <= 0 || w > maxSide || h > maxSide {
		return nil, fmt.Errorf("%w: size %d×%d", errBMP, w, h)
	}
	stride := (w*bpp/8 + 3) &^ 3
	if pixOff < 14+int64(hdr) || pixOff+stride*h > int64(len(data)) {
		return nil, fmt.Errorf("%w: %d×%d pixels at offset %d need %d bytes, have %d", errBMP, w, h, pixOff, pixOff+stride*h, len(data))
	}
	out := decoder.NewImageFormat(int(w), int(h), format)
	bppOut := out.Format.BytesPerPixel() // RGB8 or RGBA8
	in := int(bpp / 8)
	for y := 0; y < int(h); y++ {
		sy := int64(y)
		if !topDown {
			sy = h - 1 - sy
		}
		src := data[pixOff+sy*stride:]
		dst := out.Pix[y*out.Stride:]
		for x := 0; x < int(w); x++ {
			s, d := src[x*in:], dst[x*bppOut:]
			d[0], d[1], d[2] = s[2], s[1], s[0]
			if bppOut == 4 {
				d[3] = 0xFF
			}
		}
	}
	switch opts.Scale {
	case 0, 1:
		return out, nil
	case 2:
		return boxhalve.Halve(out, 1), nil
	case 4:
		return boxhalve.Halve(out, 2), nil
	case 8:
		return boxhalve.Halve(out, 3), nil
	}
	return nil, decoder.ErrUnsupportedScale
}
