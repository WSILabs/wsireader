// Package assocdecode is a thin shared helper for decoding image-codec
// associated images through the decoder registry, so each format's
// AssociatedImage.Decode doesn't duplicate the registry plumbing.
//
// Strip-based (LZW / Deflate / uncompressed) associated images do NOT go
// through here — they use internal/tiffstrip, which owns the predictor +
// sample-interpretation knowledge.
package assocdecode

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/boxhalve"
	"github.com/wsilabs/wsireader/internal/jpeg"
)

// ViaCodec decodes faithful, standalone image-codec bytes (JPEG, JPEG 2000,
// HTJ2K, WebP, AVIF, JPEG XL) through the registered decoder for comp,
// honoring opts. Returns a wrapped decoder.ErrCodecUnavailable when no
// decoder is registered for the codec (e.g. a jp2k image under a nojp2k
// build), matching the region-decode path's behavior.
//
// PNG (CompressionPNG) is handled directly via the standard library — it is
// pure Go, needs no cgo decoder, and is not a TIFF codec (no compression tag),
// so it does not go through the registry. This covers PNG-encoded associated
// images, e.g. IFE IMAGE_ENCODING_PNG=1 (opentile-go#74), and works under nocgo.
// BMP (CompressionBMP, MIRAX BMP24 tiles) is decoded the same way, by
// decodeBMP.
//
// size is the image's size as its file declares it outside the codestream
// (an associated image's Size, a tile's extent). A decoder allocates the
// size the codestream's own header declares, so a codestream claiming far
// more is refused before decoding: a 790-byte JPEG in a 48×32 BIF overview
// declared about 3 million pixels, and JPEG allows 65535×65535 (13 GB).
// See fitsDeclared for the margin. JPEG, PNG and JPEG 2000 / HTJ2K headers
// are read; other codecs are decoded unchecked.
func ViaCodec(comp wsireader.Compression, data []byte, size wsireader.Size, opts decoder.DecodeOptions) (*decoder.Image, error) {
	if w, h, ok, err := codestreamSize(comp, data); err != nil {
		return nil, fmt.Errorf("assocdecode: %s header: %w", comp, err)
	} else if ok && !fitsDeclared(w, h, size) {
		return nil, fmt.Errorf("assocdecode: the %s codestream declares %d×%d, more than its image's %d×%d allows: %w",
			comp, w, h, size.W, size.H, decoder.ErrDestinationSize)
	}
	switch comp {
	case wsireader.CompressionPNG:
		return decodePNG(data, opts)
	case wsireader.CompressionBMP:
		return decodeBMP(data, opts)
	}
	tag := wsireader.CompressionToTIFFTag(comp)
	fac, ok := decoder.GetByCompressionTag(tag)
	if !ok {
		return nil, fmt.Errorf("assocdecode: no decoder registered for %s: %w", comp, decoder.ErrCodecUnavailable)
	}
	d := fac.New()
	defer d.Close()
	return d.Decode(data, opts)
}

// fitsDeclared reports whether a codestream of w×h fits an image declared
// as size: each side at most twice the declared one, or the declared one
// plus 1024, whichever is larger. A codestream may be padded past its
// image: Leica SCN stores a 101×291 overview in a 512×512 tile (the only
// mismatch among the 92 JPEG and PNG associated images of the local
// samples, measured 2026-12-21).
func fitsDeclared(w, h int, size wsireader.Size) bool {
	limit := func(d int) int {
		d = max(d, 0)
		return max(2*d, d+1024)
	}
	return w <= limit(size.W) && h <= limit(size.H)
}

// codestreamSize reads the image size a codestream's header declares, for
// JPEG (its first SOF of any kind), PNG (IHDR) and JPEG 2000 / HTJ2K (SIZ);
// ok is false for other codecs. An error means the header can't be read,
// which the decoder would fail on too.
func codestreamSize(comp wsireader.Compression, data []byte) (w, h int, ok bool, err error) {
	switch comp {
	case wsireader.CompressionJPEG:
		for seg, err := range jpeg.Scan(bytes.NewReader(data)) {
			if err != nil {
				return 0, 0, false, err
			}
			switch m := seg.Marker; {
			case m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC:
				sof, err := jpeg.ParseSOF(seg.Payload)
				if err != nil {
					return 0, 0, false, err
				}
				return int(sof.Width), int(sof.Height), true, nil
			case m == jpeg.SOS:
				return 0, 0, false, fmt.Errorf("no SOF before SOS")
			}
		}
		return 0, 0, false, fmt.Errorf("no SOF")
	case wsireader.CompressionPNG:
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return 0, 0, false, err
		}
		return cfg.Width, cfg.Height, true, nil
	case wsireader.CompressionJP2K, wsireader.CompressionHTJ2K:
		// SOC then SIZ: Lsiz, Rsiz, Xsiz, Ysiz, XOsiz, YOsiz (PS15444-1
		// A.5.1), whether the codestream stands alone or sits in a JP2 box.
		i := bytes.Index(data, []byte{0xFF, 0x4F, 0xFF, 0x51})
		if i < 0 || len(data) < i+4+2+2+16 {
			return 0, 0, false, fmt.Errorf("no SIZ marker")
		}
		p := data[i+8:]
		be := binary.BigEndian
		xs, ys, xo, yo := int64(be.Uint32(p)), int64(be.Uint32(p[4:])), int64(be.Uint32(p[8:])), int64(be.Uint32(p[12:]))
		if xo > xs || yo > ys {
			return 0, 0, false, fmt.Errorf("SIZ offset (%d, %d) past the size (%d, %d)", xo, yo, xs, ys)
		}
		return int(xs - xo), int(ys - yo), true, nil
	}
	return 0, 0, false, nil
}

// decodePNG decodes PNG bytes via image/png into a decoder.Image in the
// requested pixel format, honoring opts.Scale (1/2/4/8 via box downscale, to
// match the codec decoders' contract).
func decodePNG(data []byte, opts decoder.DecodeOptions) (*decoder.Image, error) {
	format, err := decoder.ResolveRGB8(opts.Format)
	if err != nil {
		return nil, fmt.Errorf("assocdecode: png: %w", err)
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("assocdecode: png decode: %w", err)
	}
	out := pngImageToDecoder(src, format)
	switch opts.Scale {
	case 0, 1:
		// no scaling
	case 2:
		out = boxhalve.Halve(out, 1)
	case 4:
		out = boxhalve.Halve(out, 2)
	case 8:
		out = boxhalve.Halve(out, 3)
	default:
		return nil, decoder.ErrUnsupportedScale
	}
	return out, nil
}

// pngImageToDecoder converts a decoded image.Image to a decoder.Image in the
// requested format (RGB8 or RGBA8, resolved by the caller). Uses the generic
// At().RGBA() path — associated images are small, so per-pixel access is fine.
func pngImageToDecoder(src image.Image, format decoder.PixelFormat) *decoder.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	out := decoder.NewImageFormat(w, h, format)
	bpp := out.Format.BytesPerPixel()
	for y := 0; y < h; y++ {
		rowOff := y * out.Stride
		for x := 0; x < w; x++ {
			r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA() // 16-bit per channel
			o := rowOff + x*bpp
			out.Pix[o] = uint8(r >> 8)
			out.Pix[o+1] = uint8(g >> 8)
			out.Pix[o+2] = uint8(bl >> 8)
			if bpp == 4 {
				out.Pix[o+3] = uint8(a >> 8)
			}
		}
	}
	return out
}
