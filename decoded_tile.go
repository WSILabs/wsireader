package wsireader

import (
	"errors"
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/fastpath"
)

// decodedTiler is the unexported interface that format readers
// implement when they provide a fast pixel-path. imageDecodedTile
// type-asserts on s.r and dispatches when matched. Readers signal
// "this level doesn't support the fast path" by returning
// fastpath.ErrUnsupported; the dispatcher then falls back to the
// existing RawTile + Decode path.
//
// Added in v0.27.
type decodedTiler interface {
	ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error)
}

// imageDecodedTile is the logic-bearing decoded-tile read, backing
// (*Level).DecodedTile via its (plane image id, Index) coordinates. The
// output pixel format defaults to RGB8; override via
// WithFormat. JPEG sources support IDCT-time scaling via WithScale.
//
// Requires that a decoder for the level's Compression is registered.
// Blank-import github.com/wsilabs/wsireader/decoder/all or the
// specific codec subpackage (e.g., decoder/jpeg) to enable. Returns
// ErrCodecNotRegistered (wrapped with the compression name) if not.
//
// v0.27 fast-path dispatch: when s.r implements decodedTiler and the
// fast path succeeds, returns its output directly. ErrUnsupported from
// the reader signals "no fast path for this level" and falls through to
// the v0.26 RawTile + fresh-decoder path. Any other error propagates.
// Other formats and non-stripped NDPI levels keep the original RawTile +
// fresh-decoder path, which is preserved unchanged.
func (s *Slide) imageDecodedTile(image, level, tx, ty int, opts ...DecodeOption) (*decoder.Image, error) {
	cfg := newDecodeConfig(opts)

	if dr, ok := s.r.(decodedTiler); ok {
		out, err := dr.ImageDecodedTile(image, level, tx, ty, decoder.DecodeOptions{
			Format: cfg.format,
			Scale:  cfg.scale,
		})
		if err == nil {
			return out, nil
		}
		if !errors.Is(err, fastpath.ErrUnsupported) {
			return nil, err
		}
		// fast path declined — fall through.
	}

	lvl, err := s.r.Level(image, level)
	if err != nil {
		return nil, err
	}
	compressed, err := s.r.ImageRawTile(image, level, tx, ty)
	if err != nil {
		return nil, err
	}
	tag := CompressionToTIFFTag(lvl.Compression)
	pool, err := s.decoderFor(tag)
	if err != nil {
		return nil, err
	}
	dec, err := pool.Borrow()
	if err != nil {
		return nil, err
	}
	defer pool.Return(dec)
	dopts := decoder.DecodeOptions{
		Scale:  cfg.scale,
		Format: cfg.format,
	}
	// LZW / uncompressed / Deflate tile bytes carry no intrinsic dimensions,
	// so the decoder requires a sized Dst (JPEG / JPEG2000 / HTJ2K / WebP /
	// AVIF / JPEG XL / PNG self-describe and allocate their own output). A
	// tiled TIFF tile is always TileWidth×TileLength — even at the image edge,
	// where it is zero-padded — so the level's TileSize is the decoded size.
	// These codecs copy the stored samples verbatim, so they decode into the
	// stored layout (RGB8 for every such level today) and are widened to the
	// requested format afterwards; an RGBA8 Dst used to fail on size.
	if needsExplicitTileDims(lvl.Compression) {
		dopts.Format = storedRawFormat
		dopts.Dst = decoder.NewImageFormat(lvl.TileSize.W, lvl.TileSize.H, storedRawFormat)
	}
	img, err := dec.Decode(compressed, dopts)
	if err != nil {
		return nil, err
	}
	if err := undoPredictor(img, lvl); err != nil {
		return nil, err
	}
	if img.Format != cfg.format {
		out := decoder.NewImageFormat(img.Width, img.Height, cfg.format)
		if err := copyImageInto(img, out); err != nil {
			return nil, err
		}
		img = out
	}
	return img, nil
}

// storedRawFormat is the layout the raw codecs (LZW, Deflate, uncompressed)
// decode to: the stored samples, interleaved RGB for every such level today.
var storedRawFormat = decoder.RGB8

// undoPredictor reverses a TIFF Predictor on a freshly decoded raw-codec tile
// (wsireader#50). LZW / Deflate / uncompressed tiles decode to the stored
// samples verbatim, so with Predictor = 2 each row holds horizontal
// differences: sample i is stored as s[i] - s[i-spp] (mod 256). Self-describing
// codecs (JPEG, JPEG 2000, …) never carry a predictor and are left alone.
func undoPredictor(img *decoder.Image, lvl Level) error {
	if lvl.Predictor <= 1 || !needsExplicitTileDims(lvl.Compression) {
		return nil
	}
	if lvl.Predictor != 2 {
		return fmt.Errorf("wsireader: TIFF Predictor %d not supported (only 1 none, 2 horizontal): %w", lvl.Predictor, ErrUnsupportedCompression)
	}
	// Raw codecs write the stored interleaved RGB samples straight into Pix,
	// so the sample stride is 3 bytes regardless of the requested format.
	const spp = 3
	rowBytes := img.Width * spp
	for y := 0; y < img.Height; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+rowBytes]
		for i := spp; i < len(row); i++ {
			row[i] += row[i-spp]
		}
	}
	return nil
}

// needsExplicitTileDims reports whether a codec's decompressed bytes carry no
// intrinsic dimensions, so decoding a tile through it needs a sized Dst.
func needsExplicitTileDims(c Compression) bool {
	switch c {
	case CompressionLZW, CompressionNone, CompressionDeflate:
		return true
	default:
		return false
	}
}

// imageDecodedTileInto is the logic-bearing decode-into-dst read,
// backing (*Level).DecodedTileInto and the region blit loop.
//
// v0.27 fast-path dispatch: when s.r implements decodedTiler and the
// fast path succeeds, copies its output into dst. Otherwise routes
// through the v0.26 path which decodes directly into dst.
func (s *Slide) imageDecodedTileInto(image, level, tx, ty int, dst *decoder.Image, opts ...DecodeOption) error {
	cfg := newDecodeConfig(opts)

	if dr, ok := s.r.(decodedTiler); ok {
		// v0.29 Layer 2: pass dst as opts.Dst so the fast path can
		// write directly into it (eliminating the v0.28 copy step).
		// Fast-path impls that ignore Dst still return a fresh Image;
		// the out != dst branch below covers that defensively.
		out, err := dr.ImageDecodedTile(image, level, tx, ty, decoder.DecodeOptions{
			Format: cfg.format,
			Scale:  cfg.scale,
			Dst:    dst,
		})
		if err == nil {
			if out == dst {
				return nil
			}
			return copyImageInto(out, dst)
		}
		if !errors.Is(err, fastpath.ErrUnsupported) {
			return err
		}
	}

	lvl, err := s.r.Level(image, level)
	if err != nil {
		return err
	}
	compressed, err := s.r.ImageRawTile(image, level, tx, ty)
	if err != nil {
		return err
	}
	tag := CompressionToTIFFTag(lvl.Compression)
	pool, err := s.decoderFor(tag)
	if err != nil {
		return err
	}
	dec, err := pool.Borrow()
	if err != nil {
		return err
	}
	defer pool.Return(dec)
	// Raw codecs copy the stored samples verbatim (see imageDecodedTile):
	// decode into a stored-layout scratch when dst is wider, then widen.
	if needsExplicitTileDims(lvl.Compression) && dst.Format != storedRawFormat {
		scratch := decoder.NewImageFormat(dst.Width, dst.Height, storedRawFormat)
		out, err := dec.Decode(compressed, decoder.DecodeOptions{Scale: cfg.scale, Format: storedRawFormat, Dst: scratch})
		if err != nil {
			return err
		}
		if err := undoPredictor(out, lvl); err != nil {
			return err
		}
		return copyImageInto(out, dst)
	}
	out, err := dec.Decode(compressed, decoder.DecodeOptions{
		Scale:  cfg.scale,
		Format: cfg.format,
		Dst:    dst,
	})
	if err != nil {
		return err
	}
	return undoPredictor(out, lvl)
}

// copyImageInto copies src's pixels into dst. Dimensions must match;
// formats may differ (RGB ↔ RGBA conversion via per-pixel copy).
func copyImageInto(src, dst *decoder.Image) error {
	if src.Width != dst.Width || src.Height != dst.Height {
		return fmt.Errorf("wsireader: ImageDecodedTileInto: size mismatch src=%dx%d dst=%dx%d",
			src.Width, src.Height, dst.Width, dst.Height)
	}
	srcBpp := 3
	if src.Format == decoder.RGBA8 {
		srcBpp = 4
	}
	dstBpp := 3
	if dst.Format == decoder.RGBA8 {
		dstBpp = 4
	}
	if srcBpp == dstBpp && src.Stride == dst.Stride {
		copy(dst.Pix, src.Pix)
		return nil
	}
	for r := 0; r < src.Height; r++ {
		so := r * src.Stride
		do := r * dst.Stride
		for c := 0; c < src.Width; c++ {
			dst.Pix[do+0] = src.Pix[so+0]
			dst.Pix[do+1] = src.Pix[so+1]
			dst.Pix[do+2] = src.Pix[so+2]
			if dstBpp == 4 {
				dst.Pix[do+3] = 0xFF
			}
			so += srcBpp
			do += dstBpp
		}
	}
	return nil
}
