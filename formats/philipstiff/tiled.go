package philipstiff

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"
	"math"
	"sync"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/jpegturbo"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// tiledImage is the Philips Level implementation. Mirrors v0.2's SVS
// tiledImage shape with two Philips-specific differences:
//
//  1. Sparse tiles. Philips deliberately leaves TileByteCounts[idx]=0
//     for tiles in scanner-skipped background regions. Tile() returns a
//     cached "blank tile" derived from the first valid frame, with
//     every DCT coefficient overwritten to a luminance fill. Direct port
//     of PhilipsLevelTiffImage._read_frame / _create_blank_tile
//     (philips_tiff_image.py:143-198).
//  2. JPEGTables splice without APP14. Philips encodes standard YCbCr,
//     so unlike SVS no Adobe APP14 colorspace marker is needed —
//     plain InsertTables (no APP14) is the byte-for-byte parity match.
//
// The reported Size() is the post-correction dimension from
// computeCorrectedSizes, NOT the on-disk page.imagewidth/imagelength.
// Philips's on-disk dimensions for non-baseline levels are placeholders
// (see formats/philipstiff/dimensions.go for the algorithm).
type tiledImage struct {
	index       int
	size        wsireader.Size
	tileSize    wsireader.Size
	grid        wsireader.Size
	compression wsireader.Compression
	predictor   int // TIFF tag 317 (0/1 none, 2 horizontal differencing); reversed on decode
	mpp         wsireader.MPP
	pyrIndex    int

	offsets     []uint64
	counts      []uint64
	jpegTables  []byte
	reader      io.ReaderAt
	fileSize    int64 // size of the source; tiles past its end fail when read (#106)
	cfg         *format.Config
	maxTileSize int // upper bound for stored tiles' Tile/TileInto output
	// bodyMaxSize is the cached upper bound for on-disk tile bytes:
	//   max(counts). Strictly less than maxTileSize when the level
	// carries shared JPEGTables (splice path). Used by TileBodyMaxSize.
	// Sparse tiles (counts[i]==0) are excluded from both; TileMaxSize
	// and TileBodyMaxSize add the blank tile when the level has any.
	bodyMaxSize  int
	splicePrefix []byte // tablesMid (no APP14 — Philips is YCbCr); nil for non-splice levels
	sparse       bool   // some tile has counts[i]==0

	// Lazy-built blank tile for sparse positions. Computed once on the
	// first sparse-tile read; subsequent reads return the cached bytes.
	// sync.Once ensures concurrent Tile() calls observe a single
	// well-defined blank tile. blank is the FillFrame output (the body
	// TileBodyInto serves); blankFull is what Tile and TileInto serve:
	// blank with the JPEGTables spliced in again, as upstream does.
	blankOnce sync.Once
	blank     []byte
	blankFull []byte
	blankErr  error
}

func newTiledImage(
	index int,
	p *tiff.Page,
	correctedSize wsireader.Size,
	baseSize wsireader.Size,
	baseMPP wsireader.MPP,
	r io.ReaderAt,
	fileSize int64,
	cfg *format.Config,
) (*tiledImage, error) {
	tw, ok := p.TileWidth()
	if !ok || tw == 0 {
		return nil, fmt.Errorf("TileWidth missing or zero")
	}
	tl, ok := p.TileLength()
	if !ok || tl == 0 {
		return nil, fmt.Errorf("TileLength missing or zero")
	}
	offsets, err := p.TileOffsets64()
	if err != nil {
		return nil, err
	}
	counts, err := p.TileByteCounts64()
	if err != nil {
		return nil, err
	}
	if len(offsets) != len(counts) {
		return nil, fmt.Errorf("tile table length mismatch: offsets=%d counts=%d",
			len(offsets), len(counts))
	}
	// Tile grid uses CORRECTED dims (not on-disk), matching Python
	// opentile's tiled_size = image_size.ceil_div(tile_size). On-disk
	// pages may carry more tile entries than gx*gy when the on-disk
	// imagewidth/imagelength placeholders happen to round up further
	// than the corrected dims; those trailing entries are unused but
	// must remain in the offsets/counts arrays for index compatibility
	// with NativeTiledTiffImage._tile_point_to_frame_index.
	gx := ceilDiv(correctedSize.W, int(tw))
	gy := ceilDiv(correctedSize.H, int(tl))
	if gx*gy > len(offsets) {
		return nil, fmt.Errorf("philips: corrected grid %dx%d exceeds on-disk tile table (%d entries)",
			gx, gy, len(offsets))
	}
	comp, _ := p.Compression()
	ocomp := tiffCompressionToWSIReader(comp)
	pred, _ := p.Predictor()

	var jpegTables []byte
	if ocomp == wsireader.CompressionJPEG {
		if tb, ok := p.JPEGTables(); ok {
			jpegTables = tb
		}
	}

	// Pyramid index: log2(baseSize.W / correctedSize.W), rounded.
	pyr := 0
	if baseSize.W > 0 && correctedSize.W > 0 {
		pyr = int(math.Round(math.Log2(float64(baseSize.W) / float64(correctedSize.W))))
		if pyr < 0 {
			pyr = 0
		}
	}

	// Per-axis MPP scaling. baseMPP is µm/px at the baseline;
	// each level's MPP scales by the level's reduction factor.
	scaleW, scaleH := 1.0, 1.0
	if correctedSize.W > 0 {
		scaleW = float64(baseSize.W) / float64(correctedSize.W)
	}
	if correctedSize.H > 0 {
		scaleH = float64(baseSize.H) / float64(correctedSize.H)
	}
	mpp := wsireader.MPP{
		X: baseMPP.X * scaleW,
		Y: baseMPP.Y * scaleH,
	}

	// Only tiles inside the file count: one past its end fails when read.
	var maxCount uint64
	for i, c := range counts {
		if c > maxCount && tiff.InFile(fileSize, offsets[i], c) {
			maxCount = c
		}
	}
	bodyMaxSize := int(maxCount)
	maxTileSize := bodyMaxSize
	var splicePrefix []byte
	if ocomp == wsireader.CompressionJPEG && len(jpegTables) > 0 {
		var err error
		splicePrefix, err = jpeg.BuildSplicePrefix(jpegTables, false)
		if err != nil {
			return nil, fmt.Errorf("philips: build splice prefix: %w", err)
		}
		maxTileSize += len(splicePrefix)
	}
	// Sparse tiles are served from a blank tile built on first use, which
	// needn't fit the stored tiles' max: TileMaxSize adds it.
	sparse := false
	for _, c := range counts {
		if c == 0 {
			sparse = true
			break
		}
	}

	return &tiledImage{
		index:        index,
		size:         correctedSize,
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
		cfg:          cfg,
		maxTileSize:  maxTileSize,
		bodyMaxSize:  bodyMaxSize,
		splicePrefix: splicePrefix,
		sparse:       sparse,
	}, nil
}

func (l *tiledImage) Index() int                         { return l.index }
func (l *tiledImage) Size() wsireader.Size               { return l.size }
func (l *tiledImage) TileSize() wsireader.Size           { return l.tileSize }
func (l *tiledImage) Grid() wsireader.Size               { return l.grid }
func (l *tiledImage) Compression() wsireader.Compression { return l.compression }
func (l *tiledImage) MPP() wsireader.MPP                 { return l.mpp }
func (l *tiledImage) TileOverlap() wsireader.Point       { return wsireader.Point{} }

// Tile returns the tile at (x, y) as a standalone valid JPEG. Drives
// upstream's NativeTiledTiffImage.get_tile shape: the per-tile bytes
// (or the cached blank tile for sparse positions) always have the
// page-level JPEGTables spliced before SOS. No APP14 — Philips uses
// standard YCbCr.
//
// Note that the blank-tile path produces a JPEG with duplicate DQT/DHT
// segments (one set inside the FillFrame output, one from the splice
// here). This matches Python opentile byte-for-byte:
// _create_blank_tile splices tables once before fill_frame, and
// NativeTiledTiffImage.get_tile splices them again unconditionally.
// JPEG decoders accept duplicate tables; later definitions override
// earlier ones.

// TileMaxSize is the largest stored tile with its splice prefix, or the
// blank tile served for sparse positions when that is larger (building
// it on first use).
func (l *tiledImage) TileMaxSize() int {
	if l.sparse {
		if _, full, err := l.blankTile(); err == nil {
			return max(l.maxTileSize, len(full))
		}
	}
	return l.maxTileSize
}

// TilePrefix returns the cached Philips splice prefix (DQT + DHT, no
// APP14) or nil if this level doesn't carry shared JPEGTables.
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
// the splice prefix. For sparse tiles (counts[idx]==0), the blank tile
// bytes are returned verbatim — the blank tile IS a complete JPEG
// (produced by FillFrame on a spliced source), so it is its own body.
//
// Specialized in v0.13.
func (l *tiledImage) TileBodyInto(x, y int, dst []byte) (int, error) {
	if x < 0 || y < 0 || x >= l.grid.W || y >= l.grid.H {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	idx := y*l.grid.W + x

	if l.counts[idx] == 0 {
		// Sparse: serve the cached blank tile as the body. The blank
		// tile is a complete self-contained JPEG (already spliced during
		// construction via FillFrame); Tile splices the tables into it
		// once more.
		b, _, err := l.blankTile()
		if err != nil {
			return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		if len(dst) < len(b) {
			return 0, io.ErrShortBuffer
		}
		return copy(dst, b), nil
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

// TileBodyMaxSize returns max(counts) — the upper bound on on-disk tile
// body bytes. Strictly less than TileMaxSize when the level carries
// shared JPEGTables (splice path). A level with sparse tiles also counts the
// blank tile served for them (built on first use).
//
// Specialized in v0.13.
func (l *tiledImage) TileBodyMaxSize() int {
	if l.sparse {
		if body, _, err := l.blankTile(); err == nil {
			return max(l.bodyMaxSize, len(body))
		}
	}
	return l.bodyMaxSize
}

// warm pre-faults the page-cache pages backing every tile on this
// level. Sparse-tile entries (counts[i] == 0) carry no on-disk
// bytes; TouchPages skips them via its length<=0 short-circuit.
func (l *tiledImage) warm() error {
	for i, off := range l.offsets {
		if err := tiff.TouchPages(l.reader, int64(off), int64(l.counts[i])); err != nil {
			return err
		}
	}
	return nil
}

// Tile keeps the v0.8-and-earlier fast path: sparse-fill check, read,
// splice. TileInto is the pool-friendly variant.
func (l *tiledImage) Tile(x, y int) ([]byte, error) {
	if x < 0 || y < 0 || x >= l.grid.W || y >= l.grid.H {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	idx := y*l.grid.W + x

	if l.counts[idx] == 0 {
		_, full, err := l.blankTile()
		if err != nil {
			return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		return bytes.Clone(full), nil
	}
	raw, err := tiff.ReadRange(l.reader, l.fileSize, l.offsets[idx], l.counts[idx])
	if err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}

	if l.compression == wsireader.CompressionJPEG && len(l.jpegTables) > 0 {
		out, err := jpeg.InsertTables(raw, l.jpegTables)
		if err != nil {
			return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		return out, nil
	}
	return raw, nil
}

// TileInto writes tile bytes (sparse blank-fill or on-disk) into
// dst. Splice path uses the in-place jpeg.InsertPrefixInPlace —
// zero internal allocations on the common case. Sparse blank tiles
// are still derived from the cached blank buffer (one alloc on
// first sparse access; subsequent reads reuse the cache).
func (l *tiledImage) TileInto(x, y int, dst []byte) (int, error) {
	if x < 0 || y < 0 || x >= l.grid.W || y >= l.grid.H {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	idx := y*l.grid.W + x

	if l.counts[idx] == 0 {
		// Sparse: the same bytes as Tile, the blank tile with the tables
		// spliced in again.
		_, b, err := l.blankTile()
		if err != nil {
			return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		if len(dst) < len(b) {
			return 0, io.ErrShortBuffer
		}
		return copy(dst, b), nil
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
// Always materializes the bytes via Tile() — Philips's JPEGTables
// splice and sparse-tile dispatch make a true zero-copy
// SectionReader path infeasible.
func (l *tiledImage) TileReader(x, y int) (io.ReadCloser, error) {
	b, err := l.Tile(x, y)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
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

// blankTile returns the lazy-built blank tile for this level, computing
// it on the first call. Subsequent calls observe the cached value.
//
// Mirrors PhilipsLevelTiffImage._create_blank_tile: locate the first
// non-sparse entry, read its raw bytes, splice JPEGTables (no APP14),
// and run through FillFrame(luminance=1.0) to overwrite all DCT
// coefficients with a white fill.
//
// It returns the FillFrame output (the body) and the tile Tile serves:
// the body with JPEGTables spliced in once more, matching upstream's
// get_tile, which splices unconditionally.
func (l *tiledImage) blankTile() (body, full []byte, err error) {
	l.blankOnce.Do(func() {
		l.blank, l.blankErr = l.computeBlankTile()
		if l.blankErr != nil {
			return
		}
		l.blankFull = l.blank
		if len(l.jpegTables) > 0 {
			l.blankFull, l.blankErr = jpeg.InsertTables(l.blank, l.jpegTables)
		}
	})
	return l.blank, l.blankFull, l.blankErr
}

func (l *tiledImage) computeBlankTile() ([]byte, error) {
	if l.compression != wsireader.CompressionJPEG {
		return nil, fmt.Errorf("philips: blank tile requires JPEG compression (got %v)", l.compression)
	}
	// First non-sparse entry → seed for the fill.
	seed := -1
	for i, c := range l.counts {
		if c != 0 {
			seed = i
			break
		}
	}
	if seed < 0 {
		return nil, fmt.Errorf("philips: no valid frames in level (all tiles sparse)")
	}
	buf, err := tiff.ReadRange(l.reader, l.fileSize, l.offsets[seed], l.counts[seed])
	if err != nil {
		return nil, fmt.Errorf("philips: read seed frame: %w", err)
	}
	if len(l.jpegTables) > 0 {
		spliced, err := jpeg.InsertTables(buf, l.jpegTables)
		if err != nil {
			return nil, fmt.Errorf("philips: splice tables for blank seed: %w", err)
		}
		buf = spliced
	}
	out, err := jpegturbo.FillFrame(buf, jpegturbo.DefaultBackgroundLuminance)
	if err != nil {
		return nil, fmt.Errorf("philips: FillFrame: %w", err)
	}
	return out, nil
}

// ceilDiv returns ⌈a/b⌉ for non-negative ints. Defined here rather than
// in wsireader core because the only Philips caller is the corrected-dim
// grid computation in newTiledImage.
func ceilDiv(a, b int) int {
	if b == 0 {
		return 0
	}
	q := a / b
	if a%b != 0 {
		q++
	}
	return q
}

// tiffCompressionToWSIReader maps TIFF tag 259 numeric values to the
// wsireader.Compression enum. Philips slides we've seen carry only
// JPEG (7) and uncompressed (1, label/macro). Unknown codes degrade
// gracefully to CompressionUnknown.
func tiffCompressionToWSIReader(tiffCode uint32) wsireader.Compression {
	switch tiffCode {
	case 1:
		return wsireader.CompressionNone
	case 7:
		return wsireader.CompressionJPEG
	}
	return wsireader.CompressionUnknown
}

// tileLocation reports where tile (x, y)'s stored body lives: the byte
// range TileBodyInto reads (#24). A sparse tile (no stored bytes) is a
// blank wsireader builds, so it has no location.
func (l *tiledImage) tileLocation(x, y int) (int64, int64, error) {
	if x < 0 || y < 0 || x >= l.grid.W || y >= l.grid.H {
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	idx := y*l.grid.W + x
	if l.counts[idx] == 0 {
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileNotStored}
	}
	off, n, err := tiff.Location(l.fileSize, l.offsets[idx], l.counts[idx])
	if err != nil {
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return off, n, nil
}
