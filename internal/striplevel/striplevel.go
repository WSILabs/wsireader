// Package striplevel reads non-tiled TIFF pyramid levels stored in strips:
// it assembles a level whole and serves it as virtual tiles of the
// pyramid's tile size. A reader decides which pages are pyramid levels and
// hands them over (IsMultiStripJPEG, IsRawStrips, New); a slide's levels
// share one byte-bounded Cache of assembled pixels.
//
// Moved from formats/ometiff (#13), where it was written for OME-TIFF's
// strip levels (#60, #42), so other TIFF readers can use it.
package striplevel

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"iter"
	"math"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/boxhalve"
	"github.com/wsilabs/wsireader/internal/tiff"
	"github.com/wsilabs/wsireader/internal/tifflzw"
)

// Level is a non-tiled level stored in strips, which wsireader
// assembles whole and serves as virtual tiles of the pyramid's tile size.
// Two kinds:
//
//   - JPEG strips (#60): each strip a standalone JPEG of RowsPerStrip rows,
//     of all samples (chunky) or of one sample plane (PlanarConfiguration
//     2). Bio-Formats writes the small levels of Leica-1/-2.ome.tiff this
//     way: planar, one row per strip, one 1-component JPEG per row per
//     plane (Leica-1 level 3: 3 × 600 = 1,800 strips). wsireader used to
//     read only strip 0, as upstream opentile does, which gave one real
//     row over gray; this reads every strip. Assembled as RGB8.
//   - Raw strips (#42): uncompressed, LZW or Deflate, 8-bit, one sample
//     (BlackIsZero) or three chunky RGB samples, Predictor 1 or 2, any
//     RowsPerStrip. LuCa-7color stores levels 3–5 of each channel this way,
//     one row per strip (level 3: 4,320 strips). Assembled in the stored
//     samples (Gray8 or RGB8).
//
// The level is decoded and assembled on first use and kept in the slide's
// Cache, byte-bounded, so an evicted level is assembled again when
// next read. Decoded reads
// (DecodedTile, ReadRegion, …) crop the assembled pixels exactly, through
// the reader's ImageDecodedTile, which calls Level.DecodedTile. The stored
// strips can't be cut into tiles as they
// are, so Tile re-encodes the crop: JPEG strips as a JPEG of quality
// stripTileQuality, raw strips losslessly as TIFF LZW (the level reports
// CompressionLZW and decodes back to exactly the crop). TileLocation reports
// ErrTileNotStored.
type Level struct {
	index, pyrIndex int
	size, tileSize  wsireader.Size
	grid            wsireader.Size
	mpp             wsireader.MPP

	// comp is the strips' TIFF Compression: 7 (JPEG), or 1, 5, 8 or 32946
	// (raw: uncompressed, LZW, Deflate).
	comp uint32
	// format is the assembled pixels' format, what a decoded read returns
	// by default: RGB8 for JPEG strips, the stored samples (Gray8 or RGB8)
	// for raw strips.
	format decoder.PixelFormat

	page     *tiff.Page
	reader   io.ReaderAt
	fileSize int64 // size of the source; strips past its end fail when read (#106)

	// cache holds the assembled pixels (format, size.W × size.H).
	cache *Cache
}

// stripTileQuality is the JPEG quality Tile re-encodes at (as the BIF blank
// tile and other synthesized tiles).
const stripTileQuality = 95

// maxStripLevelBytes bounds an assembled level, so a hostile or corrupt file
// can't make a reader allocate without limit. The levels stored this way
// are a pyramid's small ones (Leica-1 level 2: 16.6 MB RGB; LuCa-7color
// level 3: 13.5 MB per channel).
const maxStripLevelBytes = 512 << 20

// TIFF Compression (259) values of the raw codecs Level assembles.
const (
	compNone         = 1
	compLZW          = 5
	compDeflate      = 8
	compAdobeDeflate = 32946
	compJPEG         = 7
)

// IsMultiStripJPEG reports whether a non-tiled page is a JPEG stored in more
// than one strip, which Level reads (a single strip goes to oneframe).
func IsMultiStripJPEG(p *tiff.Page) bool {
	comp, _ := p.Compression()
	if comp != compJPEG {
		return false
	}
	offs, err := p.ScalarArrayU64(tiff.TagStripOffsets)
	return err == nil && len(offs) > 1
}

// IsRawStrips reports whether a non-tiled page is stored in strips of a raw
// codec that Level assembles: uncompressed, LZW or Deflate; 8-bit
// unsigned samples, one (BlackIsZero, or a palette of intensities that
// paletteOK accepts) or three chunky (RGB); Predictor none or
// horizontal. Other raw pages keep the one-frame path they had before.
//
// paletteOK decides a one-sample palette page (Photometric 3), returning
// nil to accept it, whose indices Level then assembles as Gray8: which
// palettes read as intensities is the reader's call (OME-TIFF passes its
// checkIntensityPalette). nil refuses every palette.
func IsRawStrips(p *tiff.Page, paletteOK func(*tiff.Page) error) bool {
	comp, ok := p.Compression()
	if !ok {
		comp = compNone // the TIFF default
	}
	switch comp {
	case compNone, compLZW, compDeflate, compAdobeDeflate:
	default:
		return false
	}
	spp, ok := p.SamplesPerPixel()
	if !ok {
		spp = 1
	}
	bps, ok := p.BitsPerSample()
	if !ok {
		bps = 1 // the TIFF default
	}
	if bps != 8 {
		return false
	}
	if sf, ok := p.ScalarU32(339); ok && sf != 1 { // SampleFormat: unsigned only
		return false
	}
	if pred, _ := p.Predictor(); pred > 2 {
		return false
	}
	ph, _ := p.Photometric()
	switch spp {
	case 1:
		if ph != 1 && (ph != 3 || paletteOK == nil || paletteOK(p) != nil) {
			return false
		}
	case 3:
		if planar, _ := p.ScalarU32(284); planar == 2 || ph != 2 { // PlanarConfiguration
			return false
		}
	default:
		return false
	}
	offs, err := p.ScalarArrayU64(tiff.TagStripOffsets)
	return err == nil && len(offs) > 0
}

// New builds the level of page p, read from r, a source of fileSize
// bytes. cache is the slide's Cache; nil gives the level a cache of its
// own.
func New(index int, p *tiff.Page, tileSize, baseSize wsireader.Size, baseMPP wsireader.MPP, r io.ReaderAt, fileSize int64, cache *Cache) (*Level, error) {
	iw, _ := p.ImageWidth()
	il, _ := p.ImageLength()
	size := wsireader.Size{W: int(iw), H: int(il)}
	if size.W <= 0 || size.H <= 0 {
		return nil, fmt.Errorf("strip level: size %v", size)
	}
	comp, ok := p.Compression()
	if !ok {
		comp = compNone
	}
	format := decoder.RGB8
	if spp, _ := p.SamplesPerPixel(); comp != compJPEG && spp <= 1 {
		format = decoder.Gray8
	}
	if n := int64(size.W) * int64(size.H) * int64(format.BytesPerPixel()); n > maxStripLevelBytes {
		return nil, fmt.Errorf("strip level %v: %d bytes decoded exceeds the %d-byte limit", size, n, maxStripLevelBytes)
	}
	if cache == nil {
		cache = NewCache(DefaultCacheBytes)
	}
	pyr := 0
	if baseSize.W > 0 {
		pyr = max(int(math.Round(math.Log2(float64(baseSize.W)/float64(size.W)))), 0)
	}
	return &Level{
		index: index, pyrIndex: pyr,
		size: size, tileSize: tileSize,
		grid:   wsireader.Size{W: (size.W + tileSize.W - 1) / tileSize.W, H: (size.H + tileSize.H - 1) / tileSize.H},
		mpp:    scaleMPP(baseMPP, baseSize, size),
		comp:   comp,
		format: format,
		page:   p, reader: r, fileSize: fileSize,
		cache: cache,
	}, nil
}

// Index is the level's index in its pyramid, as given to New.
func (l *Level) Index() int { return l.index }

// Size is the level's size in pixels.
func (l *Level) Size() wsireader.Size { return l.size }

// TileSize is the size of the virtual tiles the level is served in.
func (l *Level) TileSize() wsireader.Size { return l.tileSize }

// Grid is the level's tile grid: Size in TileSize tiles, rounded up.
func (l *Level) Grid() wsireader.Size { return l.grid }

// MPP is the base MPP given to New, scaled to the level's size.
func (l *Level) MPP() wsireader.MPP { return l.mpp }

// Format is the assembled pixels' format, what DecodedTile returns by
// default: RGB8 for JPEG strips, the stored samples (Gray8 or RGB8) for raw
// strips.
func (l *Level) Format() decoder.PixelFormat { return l.format }

// Compression is what the level reports: what Tile returns.
func (l *Level) Compression() wsireader.Compression {
	if l.comp == compJPEG {
		return wsireader.CompressionJPEG
	}
	return wsireader.CompressionLZW
}

// assembled returns the level's pixels, every strip decoded, from the
// slide's Cache.
func (l *Level) assembled() (*decoder.Image, error) {
	return l.cache.get(l, func() (*decoder.Image, error) {
		if l.comp == compJPEG {
			return l.assembleJPEG()
		}
		return l.assembleRaw()
	})
}

// stripLayout reads the strip offsets, byte counts and rows per strip. The
// strips must lie in the file and together hold no more than it
// (tiff.CheckStrips): the level decodes every one, so overlapping ranges
// would let a small file cost many times its size (#106).
func (l *Level) stripLayout() (offs, counts []uint64, rps int, err error) {
	p := l.page
	if offs, err = p.ScalarArrayU64(tiff.TagStripOffsets); err != nil {
		return nil, nil, 0, err
	}
	if counts, err = p.ScalarArrayU64(tiff.TagStripByteCounts); err != nil {
		return nil, nil, 0, err
	}
	if _, err = tiff.CheckStrips(l.fileSize, offs, counts); err != nil {
		return nil, nil, 0, fmt.Errorf("strip level: %w", err)
	}
	r, ok := p.ScalarU32(tiff.TagRowsPerStrip)
	if !ok || r == 0 || int(r) > l.size.H {
		r = uint32(l.size.H)
	}
	return offs, counts, int(r), nil
}

func (l *Level) assembleJPEG() (*decoder.Image, error) {
	p := l.page
	offs, counts, rps, err := l.stripLayout()
	if err != nil {
		return nil, err
	}
	spp, ok := p.SamplesPerPixel()
	if !ok {
		spp = 1
	}
	planar, _ := p.ScalarU32(284) // PlanarConfiguration
	if spp != 1 && spp != 3 {
		return nil, fmt.Errorf("strip level: %d samples per pixel (want 1 or 3)", spp)
	}
	planes := 1
	if planar == 2 && spp > 1 {
		planes = int(spp)
	}
	perPlane := (l.size.H + rps - 1) / rps
	if len(offs) != planes*perPlane || len(counts) != len(offs) {
		return nil, fmt.Errorf("strip level: %d strips (%d counts), want %d planes × %d", len(offs), len(counts), planes, perPlane)
	}
	if p.HasTag(tiff.TagJPEGTables) {
		return nil, fmt.Errorf("strip level: shared JPEGTables aren't supported")
	}

	fac, ok := decoder.GetByCompressionTag(compJPEG)
	if !ok {
		return nil, fmt.Errorf("strip level: no JPEG decoder registered: %w", decoder.ErrCodecUnavailable)
	}
	dec := fac.New()
	defer dec.Close()

	out := decoder.NewImageFormat(l.size.W, l.size.H, decoder.RGB8)
	var buf []byte
	for s := range offs {
		plane, row0 := s/perPlane, (s%perPlane)*rps
		rows := min(rps, l.size.H-row0)
		if err := tiff.CheckRange(l.fileSize, offs[s], counts[s]); err != nil {
			return nil, fmt.Errorf("strip level: strip %d: %w", s, err)
		}
		if uint64(cap(buf)) < counts[s] {
			buf = make([]byte, counts[s])
		}
		b := buf[:counts[s]]
		if err := tiff.ReadAtFull(l.reader, b, int64(offs[s])); err != nil {
			return nil, fmt.Errorf("strip level: strip %d: %w", s, err)
		}
		img, err := dec.Decode(b, decoder.DecodeOptions{Format: decoder.RGB8})
		if err != nil {
			return nil, fmt.Errorf("strip level: strip %d: %w", s, err)
		}
		if img.Width < l.size.W || img.Height < rows {
			return nil, fmt.Errorf("strip level: strip %d decodes to %dx%d, need %dx%d", s, img.Width, img.Height, l.size.W, rows)
		}
		for y := 0; y < rows; y++ {
			src := img.Pix[y*img.Stride:]
			dst := out.Pix[(row0+y)*out.Stride:]
			if planes == 1 {
				copy(dst[:3*l.size.W], src[:3*l.size.W])
				continue
			}
			// One plane: a 1-component JPEG decodes to gray in R=G=B.
			for x := 0; x < l.size.W; x++ {
				dst[3*x+plane] = src[3*x]
			}
		}
	}
	return out, nil
}

// assembleRaw decodes raw-codec strips into the stored samples, reversing a
// horizontal predictor (it differences within a row, so strips don't
// matter).
func (l *Level) assembleRaw() (*decoder.Image, error) {
	offs, counts, rps, err := l.stripLayout()
	if err != nil {
		return nil, err
	}
	perImage := (l.size.H + rps - 1) / rps
	if len(offs) != perImage || len(counts) != len(offs) {
		return nil, fmt.Errorf("strip level: %d strips (%d counts), want %d", len(offs), len(counts), perImage)
	}
	out := decoder.NewImageFormat(l.size.W, l.size.H, l.format)
	rowBytes := out.Stride // tightly packed
	var buf []byte
	for s := range offs {
		row0 := s * rps
		rows := min(rps, l.size.H-row0)
		if err := tiff.CheckRange(l.fileSize, offs[s], counts[s]); err != nil {
			return nil, fmt.Errorf("strip level: strip %d: %w", s, err)
		}
		if uint64(cap(buf)) < counts[s] {
			buf = make([]byte, counts[s])
		}
		b := buf[:counts[s]]
		if err := tiff.ReadAtFull(l.reader, b, int64(offs[s])); err != nil {
			return nil, fmt.Errorf("strip level: strip %d: %w", s, err)
		}
		if err := inflateStrip(l.comp, b, out.Pix[row0*rowBytes:(row0+rows)*rowBytes]); err != nil {
			return nil, fmt.Errorf("strip level: strip %d: %w", s, err)
		}
	}
	if pred, _ := l.page.Predictor(); pred == 2 {
		spp := int(l.format.Samples)
		for y := 0; y < l.size.H; y++ {
			row := out.Pix[y*rowBytes : (y+1)*rowBytes]
			for i := spp; i < len(row); i++ {
				row[i] += row[i-spp]
			}
		}
	}
	return out, nil
}

// inflateStrip decompresses one raw-codec strip into dst, which it must fill:
// a strip may decode to more (padding), never to less.
func inflateStrip(comp uint32, src, dst []byte) error {
	var r io.Reader
	switch comp {
	case compNone:
		if len(src) < len(dst) {
			return fmt.Errorf("%d bytes, want %d", len(src), len(dst))
		}
		copy(dst, src)
		return nil
	case compLZW:
		lr := tifflzw.NewReader(bytes.NewReader(src), tifflzw.MSB, 8)
		defer lr.Close()
		r = lr
	case compDeflate, compAdobeDeflate:
		zr, err := zlib.NewReader(bytes.NewReader(src))
		if err != nil {
			return err
		}
		defer zr.Close()
		r = zr
	default:
		return fmt.Errorf("compression %d not supported", comp)
	}
	if _, err := io.ReadFull(r, dst); err != nil {
		return fmt.Errorf("decompressed short of %d bytes: %w", len(dst), err)
	}
	return nil
}

// background is the fill past the level's edge: white for RGB, 0 (no
// signal) for one sample, as the rest of wsireader fills outside an image.
func (l *Level) background() byte {
	if l.format.Samples == 1 {
		return 0
	}
	return 0xFF
}

// crop returns tile (x, y) as the level's pixels at tileSize, filled with
// the background past the level's edge.
func (l *Level) crop(x, y int) (*decoder.Image, error) {
	px, err := l.assembled()
	if err != nil {
		return nil, err
	}
	t := decoder.NewImageFormat(l.tileSize.W, l.tileSize.H, l.format)
	if bg := l.background(); bg != 0 {
		for i := range t.Pix {
			t.Pix[i] = bg
		}
	}
	bpp := l.format.BytesPerPixel()
	x0, y0 := x*l.tileSize.W, y*l.tileSize.H
	w, h := min(l.tileSize.W, l.size.W-x0), min(l.tileSize.H, l.size.H-y0)
	for r := 0; r < h; r++ {
		copy(t.Pix[r*t.Stride:r*t.Stride+bpp*w], px.Pix[(y0+r)*px.Stride+bpp*x0:])
	}
	return t, nil
}

func (l *Level) inGrid(x, y int) bool {
	return x >= 0 && y >= 0 && x < l.grid.W && y < l.grid.H
}

// PixelFormatError is the error DecodedTile returns when it can't give the
// requested pixel format: one the level's pixels don't convert to, or a
// failed conversion into the caller's Dst. Its message is "strip level: "
// and the cause's; a reader may prefix its own name (OME-TIFF's read
// "ome: strip level: …", as they did before this code moved here).
type PixelFormatError struct {
	Err error
}

func (e *PixelFormatError) Error() string { return "strip level: " + e.Err.Error() }
func (e *PixelFormatError) Unwrap() error { return e.Err }

// DecodedTile is tile (x, y) in opts.Format (zero: the level's format, which
// widens as decoder.ConvertInto allows), downscaled by opts.Scale (1, 2, 4
// or 8, box-filtered like the PNG path). It writes into opts.Dst when that
// has the result's size and format. A pixel-format failure is a
// *PixelFormatError.
func (l *Level) DecodedTile(x, y int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	if !l.inGrid(x, y) {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	format, err := decoder.ResolveFrom(opts.Format, l.format)
	if err != nil {
		return nil, &PixelFormatError{Err: err}
	}
	t, err := l.crop(x, y)
	if err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	switch opts.Scale {
	case 0, 1:
	case 2:
		t = boxhalve.Halve(t, 1)
	case 4:
		t = boxhalve.Halve(t, 2)
	case 8:
		t = boxhalve.Halve(t, 3)
	default:
		return nil, decoder.ErrUnsupportedScale
	}
	dst := opts.Dst
	if dst == nil || dst.Width != t.Width || dst.Height != t.Height || dst.Format != format {
		if format == t.Format {
			return t, nil
		}
		dst = decoder.NewImageFormat(t.Width, t.Height, format)
	}
	if err := decoder.ConvertInto(t, dst); err != nil {
		return nil, &PixelFormatError{Err: err}
	}
	return dst, nil
}

// Tile returns tile (x, y) re-encoded: a JPEG for JPEG strips, TIFF LZW of
// the tile's stored samples (row-major, padded to the tile size) for raw
// strips.
func (l *Level) Tile(x, y int) ([]byte, error) {
	if l.comp != compJPEG {
		return l.lzwTile(x, y)
	}
	t, err := l.DecodedTile(x, y, decoder.DecodeOptions{})
	if err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rect(0, 0, t.Width, t.Height))
	for r := 0; r < t.Height; r++ {
		s, d := t.Pix[r*t.Stride:], img.Pix[r*img.Stride:]
		for c := 0; c < t.Width; c++ {
			d[4*c], d[4*c+1], d[4*c+2], d[4*c+3] = s[3*c], s[3*c+1], s[3*c+2], 0xFF
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: stripTileQuality}); err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return buf.Bytes(), nil
}

// lzwTile is a raw-strip level's tile: the crop's samples, LZW-encoded as a
// TIFF tile is, so decoder/lzw decodes it to exactly those pixels.
func (l *Level) lzwTile(x, y int) ([]byte, error) {
	if !l.inGrid(x, y) {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	t, err := l.crop(x, y)
	if err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	var buf bytes.Buffer
	buf.Grow(len(t.Pix) / 2)
	w := tifflzw.NewWriter(&buf, tifflzw.MSB, 8)
	if _, err := w.Write(t.Pix); err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	if err := w.Close(); err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return buf.Bytes(), nil
}

func (l *Level) TileInto(x, y int, dst []byte) (int, error) {
	b, err := l.Tile(x, y)
	if err != nil {
		return 0, err
	}
	if len(dst) < len(b) {
		return 0, io.ErrShortBuffer
	}
	return copy(dst, b), nil
}

// TileMaxSize bounds a re-encoded tile. A baseline JPEG of q95 stays well
// under 3 bytes per pixel plus headers. LZW emits at most one code of at
// most 12 bits per input byte, plus a clear code each time its table fills
// (every ~3,800 codes) and the end codes.
func (l *Level) TileMaxSize() int {
	if l.comp == compJPEG {
		return 3*l.tileSize.W*l.tileSize.H + 4096
	}
	n := l.tileSize.W * l.tileSize.H * l.format.BytesPerPixel()
	return n + n/2 + n/1024 + 64
}

func (l *Level) TilePrefix() []byte                             { return nil }
func (l *Level) TileBodyMaxSize() int                           { return l.TileMaxSize() }
func (l *Level) TileBodyInto(x, y int, dst []byte) (int, error) { return l.TileInto(x, y, dst) }

func (l *Level) TileReader(x, y int) (io.ReadCloser, error) {
	b, err := l.Tile(x, y)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (l *Level) Tiles(ctx context.Context) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	return func(yield func(wsireader.Point, wsireader.TileResult) bool) {
		for y := 0; y < l.grid.H; y++ {
			for x := 0; x < l.grid.W; x++ {
				if err := ctx.Err(); err != nil {
					yield(wsireader.Point{X: x, Y: y}, wsireader.TileResult{Err: err})
					return
				}
				b, err := l.Tile(x, y)
				if !yield(wsireader.Point{X: x, Y: y}, wsireader.TileResult{Bytes: b, Err: err}) {
					return
				}
			}
		}
	}
}

// scaleMPP scales a base MPP by the per-axis pixel-count ratio between
// the base level and this level. A copy of formats/ometiff's scaleMPP,
// which mirrors Philips / SVS / NDPI.
func scaleMPP(baseMPP wsireader.MPP, baseSize, lvlSize wsireader.Size) wsireader.MPP {
	scaleW, scaleH := 1.0, 1.0
	if lvlSize.W > 0 {
		scaleW = float64(baseSize.W) / float64(lvlSize.W)
	}
	if lvlSize.H > 0 {
		scaleH = float64(baseSize.H) / float64(lvlSize.H)
	}
	return wsireader.MPP{
		X: baseMPP.X * scaleW,
		Y: baseMPP.Y * scaleH,
	}
}
