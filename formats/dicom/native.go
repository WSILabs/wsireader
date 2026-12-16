package dicom

import (
	"fmt"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
	"github.com/wsilabs/wsireader/internal/fastpath"
)

// ImageDecodedTile decodes native (uncompressed) frames, which carry no
// dimensions or pixel layout of their own: the instance's Samples per Pixel,
// Photometric Interpretation, Bits Allocated and Planar Configuration say
// what the bytes are. Encapsulated frames fall through (fastpath.ErrUnsupported)
// to the pooled codec path.
//
// Decoded: a fluorescence channel plane's 8- or 16-bit samples as Gray8 or
// Gray16 (#42 step 4); on a brightfield series, 8-bit RGB (either planar
// configuration) and 8-bit MONOCHROME2, expanded to gray RGB. Refused with
// decoder.ErrUnsupportedPixelFormat, raw tiles still readable: brightfield
// with more than 8 bits, MONOCHROME1 and YBR photometrics (not seen in any
// sample).
func (t *Tiler) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	e, err := t.engine(image, level)
	if err != nil {
		return nil, err
	}
	in := e.info.inst
	if in.PixelData.Encapsulated {
		return nil, fmt.Errorf("dicom: ImageDecodedTile: %w", fastpath.ErrUnsupported)
	}
	if !t.channels {
		if err := nativeDecodable(in); err != nil {
			return nil, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: err}
		}
	}
	if opts.Scale > 1 {
		return nil, fmt.Errorf("dicom: native frames: %w", decoder.ErrUnsupportedScale)
	}
	raw, err := t.ImageRawTile(image, level, tx, ty)
	if err != nil {
		return nil, err
	}
	if t.channels {
		// A fluorescence channel plane (#42 step 4): Gray8 or Gray16, as
		// checked at open (checkChannelInstance).
		return decodeNativeGray(raw, in, opts)
	}
	return decodeNative(raw, in, opts)
}

// nativeDecodable reports why native frames of in can't be decoded to 8-bit
// RGB(A), or nil.
func nativeDecodable(in idicom.Instance) error {
	if b := in.BitsAllocated; b != 0 && b != 8 {
		return fmt.Errorf("dicom: %d-bit native frames (%d bits stored) can't be decoded to 8-bit pixels yet: %w", b, in.BitsStored, decoder.ErrUnsupportedPixelFormat)
	}
	switch {
	case in.SamplesPerPixel == 1 && in.Photometric == "MONOCHROME2":
	case in.SamplesPerPixel == 3 && in.Photometric == "RGB":
	default:
		return fmt.Errorf("dicom: native %s frames with %d samples per pixel aren't supported: %w", in.Photometric, in.SamplesPerPixel, decoder.ErrUnsupportedPixelFormat)
	}
	return nil
}

// decodeNative converts one native frame to opts.Format (RGB8 for the zero
// value, or RGBA8), into opts.Dst when it is given, the right size and in
// that format (a zero Dst format counts as RGB8 and is filled in).
func decodeNative(raw []byte, in idicom.Instance, opts decoder.DecodeOptions) (*decoder.Image, error) {
	format, err := decoder.ResolveRGB8(opts.Format)
	if err != nil {
		return nil, fmt.Errorf("dicom: native frames: %w", err)
	}
	w, h := in.TileCols, in.TileRows
	spp := in.SamplesPerPixel
	if len(raw) != w*h*spp {
		return nil, fmt.Errorf("dicom: native frame is %d bytes, want %d×%d×%d: %w", len(raw), w, h, spp, decoder.ErrCorruptInput)
	}
	dst := opts.Dst
	if dst == nil || dst.Width != w || dst.Height != h || decoder.Resolve(dst.Format, decoder.RGB8) != format {
		dst = decoder.NewImageFormat(w, h, format)
	}
	dst.Format = format
	bpp := format.BytesPerPixel()
	plane := w * h
	for y := 0; y < h; y++ {
		row := dst.Pix[y*dst.Stride:]
		for x := 0; x < w; x++ {
			p := y*w + x
			var r, g, b byte
			switch {
			case spp == 1:
				r = raw[p]
				g, b = r, r
			case in.PlanarConfig == 1: // R plane, then G, then B
				r, g, b = raw[p], raw[plane+p], raw[2*plane+p]
			default:
				r, g, b = raw[3*p], raw[3*p+1], raw[3*p+2]
			}
			o := x * bpp
			row[o], row[o+1], row[o+2] = r, g, b
			if bpp == 4 {
				row[o+3] = 0xFF
			}
		}
	}
	return dst, nil
}
