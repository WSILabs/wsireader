package wsireader

import (
	"errors"
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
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
// output pixel format defaults to the plane's native format (Plane.Format);
// override via WithFormat. JPEG sources support IDCT-time scaling via
// WithScale.
//
// Requires that a decoder for the level's Compression is registered.
// Blank-import github.com/wsilabs/wsireader/decoder/all or the
// specific codec subpackage (e.g., decoder/jpeg) to enable. Returns
// ErrCodecNotRegistered (wrapped with the compression name) if not, and
// ErrUnsupportedCompression for a level of CompressionUnknown.
//
// v0.27 fast-path dispatch: when s.r implements decodedTiler and the
// fast path succeeds, returns its output directly. ErrUnsupported from
// the reader signals "no fast path for this level" and falls through to
// the v0.26 RawTile + fresh-decoder path. Any other error propagates.
// Other formats and non-stripped NDPI levels keep the original RawTile +
// fresh-decoder path, which is preserved unchanged.
func (s *Slide) imageDecodedTile(image, level, tx, ty int, opts ...DecodeOption) (*decoder.Image, error) {
	native := s.planeFormat(image)
	cfg := newDecodeConfig(opts, native)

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
	if err := checkTileCodestream(lvl, level, tx, ty, compressed); err != nil {
		return nil, err
	}
	pool, err := s.levelDecoder(lvl)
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
	// stored layout, the plane's native format, and are widened to the
	// requested format afterwards; an RGBA8 Dst used to fail on size.
	// 16-bit samples are taken as little-endian, as stored: readers refuse
	// big-endian 16-bit files.
	if needsExplicitTileDims(lvl.Compression) {
		dopts.Format = native
		dopts.Dst = decoder.NewImageFormat(lvl.TileSize.W, lvl.TileSize.H, native)
	}
	img, err := dec.Decode(compressed, dopts)
	if err != nil {
		return nil, err
	}
	if err := undoPredictor(img, lvl); err != nil {
		return nil, err
	}
	return convertTo(img, cfg.format)
}

// convertTo returns img in format f: img itself when it already is, else a
// new image widened from it by decoder.ConvertInto.
func convertTo(img *decoder.Image, f decoder.PixelFormat) (*decoder.Image, error) {
	if img.Format == f {
		return img, nil
	}
	out := decoder.NewImageFormat(img.Width, img.Height, f)
	if err := decoder.ConvertInto(img, out); err != nil {
		return nil, fmt.Errorf("wsireader: %w", err)
	}
	return out, nil
}

// undoPredictor reverses a TIFF Predictor on a freshly decoded raw-codec tile
// (wsireader#50). LZW / Deflate / uncompressed tiles decode to the stored
// samples verbatim, in the plane's native format, so with Predictor = 2 each
// row holds horizontal differences: sample i is stored as s[i] - s[i-spp]
// (mod 256), spp being the stored samples per pixel. Self-describing codecs
// (JPEG, JPEG 2000, …) never carry a predictor and are left alone.
func undoPredictor(img *decoder.Image, lvl Level) error {
	if lvl.Predictor <= 1 || !needsExplicitTileDims(lvl.Compression) {
		return nil
	}
	if lvl.Predictor != 2 {
		return fmt.Errorf("wsireader: TIFF Predictor %d not supported (only 1 none, 2 horizontal): %w", lvl.Predictor, ErrUnsupportedCompression)
	}
	// 16-bit differences are taken on whole samples in the file's byte
	// order, which a byte-wise pass would corrupt. No sample has them, so
	// they stay refused.
	if img.Format.Bits != 8 {
		return fmt.Errorf("wsireader: TIFF Predictor 2 on %d-bit samples not supported: %w", img.Format.Bits, ErrUnsupportedCompression)
	}
	// Raw codecs write the stored interleaved samples straight into Pix.
	spp := int(img.Format.Samples)
	rowBytes := img.Width * spp
	for y := 0; y < img.Height; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+rowBytes]
		for i := spp; i < len(row); i++ {
			row[i] += row[i-spp]
		}
	}
	return nil
}

// checkTileCodestream refuses a tile whose codestream header declares far
// more pixels than the level's tiles (codestream.FitsTile): a decoder allocates
// what the header declares before it decodes anything, and OpenJPEG does
// so even into a caller's Dst. A fuzzed 726-byte JPEG tile of a legacy BIF
// level with 32×40 tiles declared 18464×184 (10 MB per decode), and JPEG
// allows 65535×65535 (13 GB). JPEG, PNG, JPEG 2000 / HTJ2K and JPEG XL
// headers are read (a 2 KB JPEG XL frame can declare 4096×4096, #155);
// WebP and AVIF tiles are decoded unchecked.
func checkTileCodestream(lvl Level, level, tx, ty int, data []byte) error {
	w, h, ok, err := codestream.Size(tileCodec(lvl.Compression), data)
	if err != nil {
		return fmt.Errorf("wsireader: tile (%d,%d) at level %d: %s header: %v: %w",
			tx, ty, level, lvl.Compression, err, ErrCorruptTile)
	}
	if ok && !codestream.FitsTile(w, h, lvl.TileSize.W, lvl.TileSize.H) {
		return fmt.Errorf("wsireader: tile (%d,%d) at level %d: the %s codestream declares %d×%d, more than the level's %d×%d tiles allow: %w",
			tx, ty, level, lvl.Compression, w, h, lvl.TileSize.W, lvl.TileSize.H, ErrCorruptTile)
	}
	return nil
}

// tileCodec is the codestream.Codec whose header checkTileCodestream reads
// for a level's compression.
func tileCodec(c Compression) codestream.Codec {
	switch c {
	case CompressionJPEG:
		return codestream.JPEG
	case CompressionPNG:
		return codestream.PNG
	case CompressionJP2K, CompressionHTJ2K:
		return codestream.J2K
	case CompressionJPEGXL:
		return codestream.JXL
	}
	return codestream.Unknown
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
	native := s.planeFormat(image)
	cfg := newDecodeConfig(opts, native)
	// Codecs write packed rows (libjpeg-turbo, OpenJPEG and the rest take no
	// row pitch from Dst), so a destination with padded rows is never handed
	// to a decoder as Dst: the tile is decoded into a packed buffer and
	// copied row by row.
	packed := dst.Stride == dst.Width*cfg.format.BytesPerPixel()

	if dr, ok := s.r.(decodedTiler); ok {
		// v0.29 Layer 2: pass dst as opts.Dst so the fast path can
		// write directly into it (eliminating the v0.28 copy step).
		// Fast-path impls that ignore Dst still return a fresh Image;
		// the out != dst branch below covers that defensively. A padded
		// dst isn't passed: a fast path's codec fallback (NDPI edge
		// tiles, scaled reads) would write packed rows into it.
		fastDst := dst
		if !packed {
			fastDst = nil
		}
		out, err := dr.ImageDecodedTile(image, level, tx, ty, decoder.DecodeOptions{
			Format: cfg.format,
			Scale:  cfg.scale,
			Dst:    fastDst,
		})
		if err == nil {
			if out == dst {
				return nil
			}
			return convertInto(out, dst)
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
	if err := checkTileCodestream(lvl, level, tx, ty, compressed); err != nil {
		return err
	}
	pool, err := s.levelDecoder(lvl)
	if err != nil {
		return err
	}
	dec, err := pool.Borrow()
	if err != nil {
		return err
	}
	defer pool.Return(dec)
	// Raw codecs copy the stored samples verbatim into a tightly packed Dst
	// (see imageDecodedTile): decode into a stored-layout scratch when dst
	// is wider or its rows are padded, then copy row by row.
	if needsExplicitTileDims(lvl.Compression) && (dst.Format != native || dst.Stride != dst.Width*native.BytesPerPixel()) {
		scratch := decoder.NewImageFormat(dst.Width, dst.Height, native)
		out, err := dec.Decode(compressed, decoder.DecodeOptions{Scale: cfg.scale, Format: native, Dst: scratch})
		if err != nil {
			return err
		}
		if err := undoPredictor(out, lvl); err != nil {
			return err
		}
		return convertInto(out, dst)
	}
	if !packed {
		scratch := decoder.NewImageFormat(dst.Width, dst.Height, cfg.format)
		out, err := dec.Decode(compressed, decoder.DecodeOptions{Scale: cfg.scale, Format: cfg.format, Dst: scratch})
		if err != nil {
			return err
		}
		if err := undoPredictor(out, lvl); err != nil {
			return err
		}
		return convertInto(out, dst)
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

// convertInto copies src's pixels into dst, widening src's format to dst's
// as decoder.ConvertInto allows (gray replicated, opaque alpha).
// Dimensions must match.
func convertInto(src, dst *decoder.Image) error {
	if err := decoder.ConvertInto(src, dst); err != nil {
		return fmt.Errorf("wsireader: decoded tile: %w", err)
	}
	return nil
}
