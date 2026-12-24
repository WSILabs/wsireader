package generictiff

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// tiledImage is the generic-TIFF Level implementation. Mirrors
// SVS/Philips/OME/BIF tiled-level shape; key differences:
//
//   - No APP14 splice. Generic TIFFs aren't Aperio; JPEG tiles encode
//     standard YCbCr (or RGB without the Adobe colorspace marker).
//     Splice prefix is jpeg.BuildSplicePrefix(jpegTables, false).
//   - Compression mapping covers JPEG, JP2K, LZW, Deflate, None
//     per the v0.10 spec §4.6 whitelist.
//   - Generic doesn't carry MPP from any standard TIFF tag at the
//     level-here scope; MPP() returns zero. Resolution-derived MPP
//     is exposed at Tiler.Metadata() / generic.MetadataOf level (T9).
type tiledImage struct {
	index       int
	pyrIndex    int
	size        wsireader.Size
	tileSize    wsireader.Size
	grid        wsireader.Size
	compression wsireader.Compression
	predictor   int // TIFF tag 317 (0/1 none, 2 horizontal differencing); reversed on decode

	offsets    []uint64
	counts     []uint64
	jpegTables []byte // TIFF tag 347; nil for non-JPEG levels or JPEG-without-shared-tables
	reader     io.ReaderAt
	fileSize   int64 // size of the source; tiles past its end fail when read (#106)

	// maxTileSize is the cached upper bound for Tile/TileInto output.
	// max(counts) + len(splicePrefix) on the JPEG-splice path; just
	// max(counts) elsewhere.
	maxTileSize int

	// bodyMaxSize is the cached upper bound for on-disk tile bytes:
	//   max(counts). Strictly less than maxTileSize when the level
	// carries shared JPEGTables (splice path). Used by TileBodyMaxSize.
	bodyMaxSize int

	// splicePrefix is the constant per-level payload (DQT/DHT) inserted
	// between SOI and SOS on JPEG tiles. nil when no splice needed
	// (no JPEGTables tag, or non-JPEG compression).
	splicePrefix []byte
}

// newTiledImage constructs a generic-TIFF level from a tiff.Page
// the validator has already classified as a pyramid IFD. pyrIndex
// is the level's position in the validator-ordered Pyramid slice
// (0 = baseline / largest). fileSize is the size of the source r.
func newTiledImage(index, pyrIndex int, p *tiff.Page, r io.ReaderAt, fileSize int64) (*tiledImage, error) {
	iw, ok := p.ImageWidth()
	if !ok {
		return nil, fmt.Errorf("generic level=%d: ImageWidth missing", index)
	}
	il, ok := p.ImageLength()
	if !ok {
		return nil, fmt.Errorf("generic level=%d: ImageLength missing", index)
	}
	tw, ok := p.TileWidth()
	if !ok || tw == 0 {
		return nil, fmt.Errorf("generic level=%d: TileWidth missing or zero", index)
	}
	tl, ok := p.TileLength()
	if !ok || tl == 0 {
		return nil, fmt.Errorf("generic level=%d: TileLength missing or zero", index)
	}
	gx, gy, err := p.TileGrid()
	if err != nil {
		return nil, fmt.Errorf("generic level=%d: TileGrid: %w", index, err)
	}
	offsets, err := p.TileOffsets64()
	if err != nil {
		return nil, fmt.Errorf("generic level=%d: TileOffsets: %w", index, err)
	}
	counts, err := p.TileByteCounts64()
	if err != nil {
		return nil, fmt.Errorf("generic level=%d: TileByteCounts: %w", index, err)
	}
	if len(offsets) != len(counts) || len(offsets) != gx*gy {
		return nil, fmt.Errorf("generic level=%d: tile-table mismatch: offsets=%d counts=%d grid=%dx%d",
			index, len(offsets), len(counts), gx, gy)
	}

	comp, _ := p.Compression()
	ocomp := tiffCompressionToWSIReader(comp)
	pred, _ := p.Predictor()

	// JPEGTables: cached once per level. Only JPEG-compressed pages
	// can have shared tables; everything else carries self-contained
	// tile bytes.
	var jpegTables []byte
	if ocomp == wsireader.CompressionJPEG {
		if tb, ok := p.JPEGTables(); ok {
			jpegTables = tb
		}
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
			return nil, fmt.Errorf("generic level=%d: build splice prefix: %w", index, err)
		}
		maxTileSize += len(splicePrefix)
	}

	return &tiledImage{
		index:        index,
		pyrIndex:     pyrIndex,
		size:         wsireader.Size{W: int(iw), H: int(il)},
		tileSize:     wsireader.Size{W: int(tw), H: int(tl)},
		grid:         wsireader.Size{W: gx, H: gy},
		compression:  ocomp,
		predictor:    int(pred),
		offsets:      offsets,
		counts:       counts,
		jpegTables:   jpegTables,
		reader:       r,
		fileSize:     fileSize,
		maxTileSize:  maxTileSize,
		bodyMaxSize:  bodyMaxSize,
		splicePrefix: splicePrefix,
	}, nil
}

func (l *tiledImage) Index() int                         { return l.index }
func (l *tiledImage) Size() wsireader.Size               { return l.size }
func (l *tiledImage) TileSize() wsireader.Size           { return l.tileSize }
func (l *tiledImage) Grid() wsireader.Size               { return l.grid }
func (l *tiledImage) Compression() wsireader.Compression { return l.compression }

// MPP returns zero for generic-TIFF levels. Resolution-derived MPP
// is available via Tiler.Metadata() / generic.MetadataOf when the
// source TIFF carries XResolution / YResolution / ResolutionUnit
// tags; per-level MPP isn't a distinct concept in generic TIFFs.
func (l *tiledImage) MPP() wsireader.MPP           { return wsireader.MPP{} }
func (l *tiledImage) TileOverlap() wsireader.Point { return wsireader.Point{} }

func (l *tiledImage) TileMaxSize() int { return l.maxTileSize }

// TilePrefix returns the cached generic-TIFF splice prefix (DQT + DHT,
// no APP14) or nil if this level doesn't carry shared JPEGTables.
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

// TileBodyMaxSize returns max(counts) — the upper bound on on-disk tile
// body bytes. Strictly less than TileMaxSize when the level carries
// shared JPEGTables.
//
// Specialized in v0.13.
func (l *tiledImage) TileBodyMaxSize() int { return l.bodyMaxSize }

// indexOf computes the row-major tile index for (x, y) and validates
// the entry. Out-of-grid coords yield ErrTileOutOfBounds. An entry with
// offset and byte count 0 is an empty tile, ErrSparseTile (GDAL's
// SPARSE_OK layout, which wsitools' COG-WSI writer uses: #138, #148); a
// byte count of 0 at any other offset yields ErrCorruptTile. Every raw
// read and the tile location go through here.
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

// Tile returns the tile bytes at (x, y). Same shape as the SVS path
// but uses jpeg.InsertTables (no APP14) on the splice path. JPEG
// tiles without shared JPEGTables are passthrough; JP2K / LZW /
// Deflate / None all pass through verbatim.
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
		out, err := jpeg.InsertTables(buf, l.jpegTables)
		if err != nil {
			return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		return out, nil
	}
	return buf, nil
}

// TileInto writes tile bytes directly into dst with zero internal
// allocation. Splice path uses jpeg.InsertPrefixInPlace (the v0.9
// in-place splicer); no-splice path is a single ReadAt into dst.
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

// TileReader returns an io.ReadCloser over the tile bytes. For the
// no-splice path (JP2K / non-JPEG), backed by io.SectionReader for
// zero-copy streaming. For JPEG-splice tiles, materializes through
// Tile() and wraps a bytes.Reader (the splice can't be expressed as
// a contiguous file region).
func (l *tiledImage) TileReader(x, y int) (io.ReadCloser, error) {
	idx, err := l.indexOf(x, y)
	if err != nil {
		return nil, err
	}
	if l.splicePrefix != nil {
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

// warm pre-faults the page-cache pages backing every tile on this
// level, called via Tiler.WarmLevel.
func (l *tiledImage) warm() error {
	for i, off := range l.offsets {
		if err := tiff.TouchPages(l.reader, int64(off), int64(l.counts[i])); err != nil {
			return err
		}
	}
	return nil
}

// tiffCompressionToWSIReader maps the TIFF tag 259 value to wsireader's
// Compression enum.
//
//	1     None             → CompressionNone
//	5     LZW              → CompressionLZW
//	7     JPEG             → CompressionJPEG
//	8     Deflate          → CompressionDeflate (v0.10 addition)
//	32946 AdobeDeflate     → CompressionDeflate (same payload as 8)
//	33003 JP2K (Aperio YCbCr) → CompressionJP2K
//	33005 JP2K (Aperio RGB)   → CompressionJP2K (opentile-go#110)
//	34712 JP2K (registered)   → CompressionJP2K (v0.14 addition)
//	50001 WebP             → CompressionWebP   (v0.14 addition)
//	50002 JPEG XL          → CompressionJPEGXL (v0.14 addition)
//	60001 AVIF             → CompressionAVIF   (v0.14 addition)
//	60003 HTJ2K            → CompressionHTJ2K  (v0.14 addition)
//
// Other values map to CompressionUnknown — those IFDs would fail the
// validator's compression whitelist and not become pyramid candidates
// in the first place.
func tiffCompressionToWSIReader(comp uint32) wsireader.Compression {
	switch comp {
	case 1:
		return wsireader.CompressionNone
	case 5:
		return wsireader.CompressionLZW
	case 7:
		return wsireader.CompressionJPEG
	case 8, 32946:
		return wsireader.CompressionDeflate
	case 33003, 33005, 34712:
		return wsireader.CompressionJP2K
	case 50001:
		return wsireader.CompressionWebP
	case 50002:
		return wsireader.CompressionJPEGXL
	case 60001:
		return wsireader.CompressionAVIF
	case 60003:
		return wsireader.CompressionHTJ2K
	default:
		return wsireader.CompressionUnknown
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
