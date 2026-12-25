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
	"fmt"
	"image"
	"image/png"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/boxhalve"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// ViaCodec decodes faithful, standalone image-codec bytes (JPEG, JPEG 2000,
// HTJ2K, WebP, AVIF, JPEG XL) through the registered decoder for comp,
// honoring opts. Returns a wrapped decoder.ErrCodecUnavailable when no
// decoder is registered for the codec (e.g. a jp2k image under a nojp2k
// build), matching the region-decode path's behavior, and a wrapped
// wsireader.ErrUnsupportedCompression for CompressionUnknown.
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
// See fitsDeclared for the margin. JPEG, PNG, JPEG 2000 / HTJ2K and JPEG XL
// headers are read; WebP and AVIF are decoded unchecked.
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
	if comp == wsireader.CompressionUnknown {
		// No codec import would decode it (a DICOM transfer syntax
		// wsireader doesn't know, say), so not ErrCodecUnavailable, which
		// means this build lacks a codec.
		return nil, fmt.Errorf("assocdecode: %w: the reader doesn't know how the image is compressed", wsireader.ErrUnsupportedCompression)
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
// as size (codestream.Fits).
func fitsDeclared(w, h int, size wsireader.Size) bool {
	return codestream.Fits(w, h, size.W, size.H)
}

// codestreamSize reads the image size a codestream's header declares, for
// JPEG, PNG, JPEG 2000 / HTJ2K and JPEG XL (codestream.Size); ok is false
// for other codecs.
func codestreamSize(comp wsireader.Compression, data []byte) (w, h int, ok bool, err error) {
	return codestream.Size(codecOf(comp), data)
}

// codecOf is the codestream.Codec of a compression.
func codecOf(comp wsireader.Compression) codestream.Codec {
	switch comp {
	case wsireader.CompressionJPEG:
		return codestream.JPEG
	case wsireader.CompressionPNG:
		return codestream.PNG
	case wsireader.CompressionJP2K, wsireader.CompressionHTJ2K:
		return codestream.J2K
	case wsireader.CompressionJPEGXL:
		return codestream.JXL
	}
	return codestream.Unknown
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
