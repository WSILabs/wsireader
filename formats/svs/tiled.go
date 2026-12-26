package svs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"
	"math"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// tiledImage is the SVS Level implementation for tiled pages.
//
// v0.2 returns each tile as a standalone valid JPEG: for JPEG-compressed
// tiles the shared JPEGTables (DQT/DHT) are spliced before SOS, with an
// APP14 "Adobe" segment advertising the RGB colorspace Aperio uses unless
// the page is tagged YCbCr (see rgbMarker). For Aperio's files this matches
// Python opentile's SvsTiledImage.get_tile output byte-for-byte.
// JP2K-compressed tiles are passthrough (self-contained codestream, no
// shared tables).
type tiledImage struct {
	index       int
	size        wsireader.Size
	tileSize    wsireader.Size
	grid        wsireader.Size
	compression wsireader.Compression
	predictor   int // TIFF tag 317 (0/1 none, 2 horizontal differencing); reversed on decode
	mpp         wsireader.MPP
	pyrIndex    int

	offsets    []uint64
	counts     []uint64
	jpegTables []byte // TIFF tag 347 payload (SOI..DQT/DHT..EOI); nil for non-JPEG pages
	reader     io.ReaderAt
	fileSize   int64 // size of the source; tiles past its end fail when read (#106)

	// maxTileSize is the cached upper bound for Tile/TileInto output:
	//   max(counts) + JPEGTables splice overhead (when applicable).
	// Computed once at level open in newTiledImage.
	maxTileSize int

	// bodyMaxSize is the cached upper bound for on-disk tile bytes:
	//   max(counts). Strictly less than maxTileSize when the level
	// carries shared JPEGTables (splice path). Used by TileBodyMaxSize.
	// Computed once at level open in newTiledImage.
	bodyMaxSize int

	// splicePrefix is the constant-per-level payload inserted between
	// SOI and SOS on every tile read: tablesMid, plus adobeAPP14 when
	// rgbFix is set. nil when the level doesn't need a splice (non-JPEG,
	// or JPEG with no shared JPEGTables). v0.9 in-place splicer uses
	// this; legacy Tile() retains the alloc-per-call jpeg.InsertTables /
	// InsertTablesAndAPP14 path for backward compat.
	splicePrefix []byte

	// rgbFix reports whether the splice adds the Adobe APP14 RGB marker
	// (rgbMarker of the page's Photometric).
	rgbFix bool

	cfg *format.Config
}

func newTiledImage(
	index int,
	p *tiff.Page,
	baseSize wsireader.Size,
	baseMPP float64,
	r io.ReaderAt,
	fileSize int64,
	cfg *format.Config,
) (*tiledImage, error) {
	iw, ok := p.ImageWidth()
	if !ok {
		return nil, fmt.Errorf("ImageWidth missing")
	}
	il, ok := p.ImageLength()
	if !ok {
		return nil, fmt.Errorf("ImageLength missing")
	}
	tw, ok := p.TileWidth()
	if !ok || tw == 0 {
		return nil, fmt.Errorf("TileWidth missing or zero")
	}
	tl, ok := p.TileLength()
	if !ok || tl == 0 {
		return nil, fmt.Errorf("TileLength missing or zero")
	}
	gx, gy, err := p.TileGrid()
	if err != nil {
		return nil, err
	}
	offsets, err := p.TileOffsets64()
	if err != nil {
		return nil, err
	}
	counts, err := p.TileByteCounts64()
	if err != nil {
		return nil, err
	}
	if len(offsets) != len(counts) || len(offsets) != gx*gy {
		return nil, fmt.Errorf("tile table length mismatch: offsets=%d counts=%d grid=%dx%d", len(offsets), len(counts), gx, gy)
	}
	comp, _ := p.Compression()
	ocomp := tiffCompressionToWSIReader(comp)
	pred, _ := p.Predictor()

	// Cache JPEGTables (tag 347) once; only populated for JPEG-compressed
	// pages. JP2K pages have no shared tables — every codestream is
	// self-contained.
	var jpegTables []byte
	if ocomp == wsireader.CompressionJPEG {
		if tb, ok := p.JPEGTables(); ok {
			jpegTables = tb
		}
	}

	// Pyramid index: log2(baseSize.W / iw), rounded to nearest int.
	var pyr int
	if baseSize.W > 0 {
		pyr = int(math.Round(math.Log2(float64(baseSize.W) / float64(iw))))
		if pyr < 0 {
			pyr = 0
		}
	}

	scale := float64(1)
	if iw > 0 {
		scale = float64(baseSize.W) / float64(iw)
	}
	// baseMPP is µm/px at L0; multiply by scale to get µm/px at this level.
	mpp := wsireader.MPP{X: baseMPP * scale, Y: baseMPP * scale}

	// Cache the upper-bound output size for Tile/TileInto. For JPEG
	// pages with shared JPEGTables, the splice inserts DQT + DHT (and
	// the 16-byte APP14 marker when rgbFix): len(splicePrefix) bytes.
	// For JP2K / other compressions the tile bytes are returned
	// verbatim. Only tiles inside the file count: one past its end
	// fails when read.
	var maxCount uint64
	for i, c := range counts {
		if c > maxCount && tiff.InFile(fileSize, offsets[i], c) {
			maxCount = c
		}
	}
	bodyMaxSize := int(maxCount)
	maxTileSize := bodyMaxSize
	photo, _ := p.Photometric()
	rgbFix := rgbMarker(photo)
	var splicePrefix []byte
	if ocomp == wsireader.CompressionJPEG && len(jpegTables) > 0 {
		var err error
		splicePrefix, err = jpeg.BuildSplicePrefix(jpegTables, rgbFix)
		if err != nil {
			return nil, fmt.Errorf("svs: build splice prefix: %w", err)
		}
		maxTileSize += len(splicePrefix)
	}

	return &tiledImage{
		index:        index,
		size:         wsireader.Size{W: int(iw), H: int(il)},
		tileSize:     wsireader.Size{W: int(tw), H: int(tl)},
		grid:         wsireader.Size{W: gx, H: gy},
		compression:  ocomp,
		predictor:    int(pred),
		mpp:          mpp,
		pyrIndex:     pyr,
		offsets:      offsets,
		counts:       counts,
		jpegTables:   jpegTables,
		reader:       r,
		fileSize:     fileSize,
		maxTileSize:  maxTileSize,
		bodyMaxSize:  bodyMaxSize,
		splicePrefix: splicePrefix,
		rgbFix:       rgbFix,
		cfg:          cfg,
	}, nil
}

// photometricYCbCr is TIFF PhotometricInterpretation (262) YCbCr.
const photometricYCbCr = 6

// rgbMarker reports whether JPEG data whose page has PhotometricInterpretation
// photometric gets the Adobe APP14 RGB marker (ColorTransform 0) spliced in
// with its JPEGTables (#164).
//
// Aperio stores RGB components in JPEG with no marker and tags the page RGB
// (2). Without the marker, libjpeg would decode them as YCbCr. A page tagged
// YCbCr (6) holds YCbCr components, so it gets the tables only and decodes as
// libtiff and OpenSlide decode it; with the marker its colors came out wrong.
// Every other value, or none (0), keeps the marker, as Python opentile always
// adds it. Measured on the local SVS samples:
//   - Aperio and ImageScope levels are tagged RGB.
//   - Grundium levels are tagged YCbCr but carry no JPEGTables, so nothing
//     is spliced.
//   - Converted files (wsitools among them) tagged YCbCr with JPEGTables
//     have a JFIF marker in every tile, which already made them decode as
//     YCbCr.
func rgbMarker(photometric uint32) bool { return photometric != photometricYCbCr }

func (l *tiledImage) Index() int                         { return l.index }
func (l *tiledImage) Size() wsireader.Size               { return l.size }
func (l *tiledImage) TileSize() wsireader.Size           { return l.tileSize }
func (l *tiledImage) Grid() wsireader.Size               { return l.grid }
func (l *tiledImage) Compression() wsireader.Compression { return l.compression }
func (l *tiledImage) MPP() wsireader.MPP                 { return l.mpp }
func (l *tiledImage) TileOverlap() wsireader.Point       { return wsireader.Point{} }

// indexOf computes the row-major tile index for (x, y) and validates the
// tile entry. Out-of-grid coords yield ErrTileOutOfBounds. An entry with
// offset and byte count 0 is an empty tile, ErrSparseTile (#138); a byte
// count of 0 at any other offset yields ErrCorruptTile. All are wrapped in
// wsireader.TileError. Every raw read and the tile location rely on the
// check happening here, so they don't repeat it.
//
// Upstream opentile reads a zero-length tile on the right or bottom edge
// of a reduced level as Aperio's corrupt-edge bug and rebuilds that edge
// from the level above (#1, not ported: no local SVS has such tiles). Such
// a tile at offset 0 reads as empty here, as in tifffile and OpenSlide.
func (l *tiledImage) indexOf(x, y int) (int, error) {
	if x < 0 || y < 0 || x >= l.grid.W || y >= l.grid.H {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	idx := y*l.grid.W + x
	switch {
	case tiff.Sparse(l.offsets[idx], l.counts[idx]):
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrSparseTile}
	case l.counts[idx] == 0:
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrCorruptTile}
	}
	return idx, nil
}

func (l *tiledImage) TileMaxSize() int { return l.maxTileSize }

// TilePrefix returns the cached SVS splice prefix (DQT + DHT, + APP14
// unless the page is tagged YCbCr) or nil if this level doesn't carry
// shared JPEGTables. SVS pyramid
// levels typically all carry shared tables; the nil case applies if
// a future SVS variant ships without tag 347 or uses JP2K compression.
//
// Returns a defensive copy — caller may mutate the returned slice.
//
// Specialized in v0.13.
func (l *tiledImage) TilePrefix() []byte {
	if len(l.splicePrefix) == 0 {
		return nil
	}
	out := make([]byte, len(l.splicePrefix))
	copy(out, l.splicePrefix)
	return out
}

// TileBodyInto reads the on-disk tile bytes into dst WITHOUT applying
// the splice prefix. Caller can call wsireader.SpliceJPEGTile with
// TilePrefix() output to reconstitute the full JPEG.
//
// Specialized in v0.13.
func (l *tiledImage) TileBodyInto(x, y int, dst []byte) (int, error) {
	idx, err := l.indexOf(x, y)
	if err != nil {
		return 0, err
	}
	if err := tiff.CheckRange(l.fileSize, l.offsets[idx], l.counts[idx]); err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	count := int(l.counts[idx])
	if len(dst) < count {
		return 0, io.ErrShortBuffer
	}
	if err := tiff.ReadAtFull(l.reader, dst[:count], int64(l.offsets[idx])); err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return count, nil
}

// TileBodyMaxSize returns max(counts) — the upper bound on body
// (on-disk tile) bytes. Strictly less than TileMaxSize when the
// level carries shared JPEGTables.
//
// Specialized in v0.13.
func (l *tiledImage) TileBodyMaxSize() int { return l.bodyMaxSize }

// warm pre-faults the page-cache pages backing every tile on this
// level. Called via Tiler.WarmLevel.
func (l *tiledImage) warm() error {
	for i, off := range l.offsets {
		if err := tiff.TouchPages(l.reader, int64(off), int64(l.counts[i])); err != nil {
			return err
		}
	}
	return nil
}

// Tile returns the tile at (x, y) as a standalone valid JPEG (for
// JPEG-compressed pages) or the raw JP2K codestream (for JP2K pages).
//
// For JPEG pages, the per-tile TIFF payload is an abbreviated scan without
// DQT/DHT tables — usable only alongside the page-level JPEGTables tag.
// Tile() splices tables[2:-2], and an Adobe APP14 RGB colorspace marker
// unless the page is tagged YCbCr, before SOS so the returned bytes decode
// as a self-contained JPEG. For Aperio's files the output matches Python
// opentile's SvsTiledImage.get_tile byte-for-byte.
//
// Tile keeps the v0.8-and-earlier fast path: read tile bytes, splice
// JPEGTables if needed, return the result. Allocates only the
// final output (one alloc on no-splice; one read scratch + one
// spliced output on the JPEG-splice path).
func (l *tiledImage) Tile(x, y int) ([]byte, error) {
	idx, err := l.indexOf(x, y)
	if err != nil {
		return nil, err
	}
	buf, err := tiff.ReadRange(l.reader, l.fileSize, l.offsets[idx], l.counts[idx])
	if err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	if l.compression == wsireader.CompressionJPEG && len(l.jpegTables) > 0 {
		insert := jpeg.InsertTables
		if l.rgbFix {
			insert = jpeg.InsertTablesAndAPP14
		}
		out, err := insert(buf, l.jpegTables)
		if err != nil {
			return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		return out, nil
	}
	return buf, nil
}

// TileInto reads tile bytes directly into dst, with zero internal
// allocations on every path:
//
//   - No-splice (JP2K / non-JPEG SVS): single ReadAt fills dst.
//   - JPEG-splice: tile bytes are read into dst at offset prefixLen,
//     then the splice prefix (cached at level open) is spliced in
//     place via jpeg.InsertPrefixInPlace. No scratch buffer; no
//     intermediate output buffer.
func (l *tiledImage) TileInto(x, y int, dst []byte) (int, error) {
	idx, err := l.indexOf(x, y)
	if err != nil {
		return 0, err
	}
	if err := tiff.CheckRange(l.fileSize, l.offsets[idx], l.counts[idx]); err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	length := int(l.counts[idx])
	off := int64(l.offsets[idx])
	if l.splicePrefix == nil {
		if len(dst) < length {
			return 0, io.ErrShortBuffer
		}
		if err := tiff.ReadAtFull(l.reader, dst[:length], off); err != nil {
			return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		return length, nil
	}
	prefixLen := len(l.splicePrefix)
	if len(dst) < length+prefixLen {
		return 0, io.ErrShortBuffer
	}
	if err := tiff.ReadAtFull(l.reader, dst[prefixLen:prefixLen+length], off); err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	n, err := jpeg.InsertPrefixInPlace(dst, length, l.splicePrefix)
	if err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return n, nil
}

// TileReader returns an io.ReadCloser carrying the same bytes as Tile.
//
// For JP2K pages this is a zero-copy io.SectionReader over the underlying
// TIFF file. For JPEG pages it is a bytes.Reader over the spliced buffer —
// the JPEGTables (+ APP14) splice is an unavoidable pre-pend that cannot be
// expressed as a pure offset/length window, so streaming buys nothing
// compared to Tile(). Deliberate v0.2 correctness trade-off.
func (l *tiledImage) TileReader(x, y int) (io.ReadCloser, error) {
	idx, err := l.indexOf(x, y)
	if err != nil {
		return nil, err
	}
	if l.compression == wsireader.CompressionJPEG && len(l.jpegTables) > 0 {
		b, err := l.Tile(x, y)
		if err != nil {
			return nil, err
		}
		return io.NopCloser(bytes.NewReader(b)), nil
	}
	sr, err := tiff.SectionReader(l.reader, l.fileSize, l.offsets[idx], l.counts[idx])
	if err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return io.NopCloser(sr), nil
}

// Tiles iterates all tiles in row-major order.
func (l *tiledImage) Tiles(ctx context.Context) iter.Seq2[wsireader.Point, wsireader.TileResult] {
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

// tileLocation reports where tile (x, y)'s stored body lives: the byte
// range TileBodyInto reads (#24).
func (l *tiledImage) tileLocation(x, y int) (int64, int64, error) {
	idx, err := l.indexOf(x, y)
	if err != nil {
		return 0, 0, err
	}
	off, n, err := tiff.Location(l.fileSize, l.offsets[idx], l.counts[idx])
	if err != nil {
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return off, n, nil
}
