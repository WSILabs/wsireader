package ife

import (
	"context"
	"io"
	"iter"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// openIFE is the real construction entry point. It parses every metadata
// block once, builds the level slice (native-first, inverted from
// the file's coarsest-first storage), and returns a format.Reader that
// fields Tile requests via direct ReadAt to the cached
// per-tile (offset, size) entries.
func openIFE(r io.ReaderAt, size int64, _ *format.Config) (format.Reader, error) {
	hdr, err := readFileHeader(r, size)
	if err != nil {
		return nil, err
	}
	tt, err := readTileTable(r, hdr.TileTableOffset, size)
	if err != nil {
		return nil, err
	}
	compression, err := compressionFromEncoding(tt.Encoding)
	if err != nil {
		return nil, err
	}
	fileOrder, err := readLayerExtents(r, tt.LayerExtentsOffset, size)
	if err != nil {
		return nil, err
	}

	var totalTiles uint64
	cumulative := make([]uint64, len(fileOrder))
	for i, le := range fileOrder {
		cumulative[i] = totalTiles
		totalTiles += uint64(le.XTiles) * uint64(le.YTiles)
	}
	tiles, err := readTileOffsets(r, tt.TileOffsetsOffset, totalTiles, size)
	if err != nil {
		return nil, err
	}

	// Native-first API order. Reverse the file-storage slice without
	// mutating the underlying memory.
	apiOrder := make([]LayerExtent, len(fileOrder))
	for i, le := range fileOrder {
		apiOrder[len(fileOrder)-1-i] = le
	}

	// Optional metadata block; absent on minimal synthetic files. The
	// finest layer's scale (max_scale = api[0].Scale, the largest scale)
	// lets readMetadata resolve the header's scale-relative magnification /
	// MPP into full-resolution values.
	var maxScale float64
	if len(apiOrder) > 0 {
		maxScale = float64(apiOrder[0].Scale)
	}
	var md Metadata
	var assoc []wsireader.AssociatedImage
	var icc []byte
	if hdr.MetadataOffset != NullOffset && hdr.MetadataOffset != 0 {
		md, assoc, icc, err = readMetadata(r, hdr.MetadataOffset, size, maxScale)
		if err != nil {
			return nil, err
		}
	}

	levelImpls := make([]*levelImpl, len(apiOrder))
	valueLevels := make([]wsireader.Level, len(apiOrder))
	sizes, downs := ifeGeometry(apiOrder, tt)
	for i := range apiOrder {
		// Compute TileMaxSize for this level: walk the per-level
		// slice of TILE_OFFSETS entries and find the maximum byte
		// length. Sparse entries (Offset == NullTile) carry Size == 0
		// and don't move the max.
		fi := len(apiOrder) - 1 - i
		ext := fileOrder[fi]
		base := cumulative[fi]
		levelTileCount := uint64(ext.XTiles) * uint64(ext.YTiles)
		var maxSize uint32
		for k := uint64(0); k < levelTileCount; k++ {
			if s := tiles[base+k].Size; s > maxSize {
				maxSize = s
			}
		}
		impl := &levelImpl{apiIndex: i, maxTileSize: int(maxSize)}
		levelImpls[i] = impl
		valueLevels[i] = wsireader.Level{
			Index:       i,
			Size:        sizes[i],
			TileSize:    wsireader.Size{W: TileSidePixels, H: TileSidePixels},
			Grid:        wsireader.Size{W: int(ext.XTiles), H: int(ext.YTiles)},
			Compression: compression,
			Downsample:  downs[i],
		}
	}
	images := []wsireader.Pyramid{{Name: "", Index: 0, Planes: []wsireader.Plane{{Levels: valueLevels}}}}
	t := &tiler{
		hdr:              hdr,
		tt:               tt,
		compression:      compression,
		layerExtentsFile: fileOrder,
		layerExtentsAPI:  apiOrder,
		layerCumulative:  cumulative,
		tileOffsets:      tiles,
		r:                r,
		size:             size,
		md:               md,
		associated:       assoc,
		icc:              icc,
		levelImpls:       levelImpls,
		images:           images,
	}
	// Wire the back-pointer to the tiler now that t is initialized.
	for _, impl := range levelImpls {
		impl.tiler = t
	}
	return t, nil
}

// tiler is the IFE implementation of format.Reader. All fields are
// populated at Open time and immutable thereafter; Tile reads via the
// parent r are concurrency-safe (io.ReaderAt's contract; *os.File
// satisfies it).
type tiler struct {
	hdr              FileHeader
	tt               TileTable
	compression      wsireader.Compression
	layerExtentsFile []LayerExtent // coarsest-first (storage order)
	layerExtentsAPI  []LayerExtent // native-first (API order)
	layerCumulative  []uint64      // prefix sum of x_tiles*y_tiles in FILE order
	tileOffsets      []TileEntry
	r                io.ReaderAt
	size             int64               // size of the source; tiles past its end fail when read
	levelImpls       []*levelImpl        // parallel to images[0].Planes[0].Levels; tile-read logic
	images           []wsireader.Pyramid // value-type pyramid/level metadata

	md         Metadata
	associated []wsireader.AssociatedImage
	icc        []byte
}

func (t *tiler) Format() wsireader.Format      { return wsireader.FormatIFE }
func (t *tiler) Pyramids() []wsireader.Pyramid { return t.images }

func (t *tiler) Level(image, level int) (wsireader.Level, error) {
	if image != 0 || image >= len(t.images) {
		return wsireader.Level{}, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levelImpls) {
		return wsireader.Level{}, wsireader.ErrLevelOutOfRange
	}
	return t.images[image].Planes[0].Levels[level], nil
}

func (t *tiler) AssociatedImages() []wsireader.AssociatedImage {
	out := make([]wsireader.AssociatedImage, len(t.associated))
	copy(out, t.associated)
	return out
}
func (t *tiler) Metadata() wsireader.Metadata { return t.md.Metadata }
func (t *tiler) ICCProfile() []byte {
	if len(t.icc) == 0 {
		return nil
	}
	out := make([]byte, len(t.icc))
	copy(out, t.icc)
	return out
}
func (t *tiler) Close() error { return nil }

func (t *tiler) WarmLevel(image, level int) error {
	if image != 0 {
		return wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levelImpls) {
		return wsireader.ErrLevelOutOfRange
	}
	return t.levelImpls[level].warm()
}

func (t *tiler) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	if image != 0 {
		return nil, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levelImpls) {
		return nil, wsireader.ErrLevelOutOfRange
	}
	return t.levelImpls[level].Tile(tx, ty)
}

func (t *tiler) ImageRawTileInto(image, level, tx, ty int, dst []byte) (int, error) {
	if image != 0 {
		return 0, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levelImpls) {
		return 0, wsireader.ErrLevelOutOfRange
	}
	return t.levelImpls[level].TileInto(tx, ty, dst)
}

func (t *tiler) ImageTileMaxSize(image, level int) int {
	if image != 0 || level < 0 || level >= len(t.levelImpls) {
		return 0
	}
	return t.levelImpls[level].TileMaxSize()
}

func (t *tiler) ImageTilePrefix(image, level int) []byte {
	if image != 0 || level < 0 || level >= len(t.levelImpls) {
		return nil
	}
	return t.levelImpls[level].TilePrefix()
}

func (t *tiler) ImageTileBodyMaxSize(image, level int) int {
	if image != 0 || level < 0 || level >= len(t.levelImpls) {
		return 0
	}
	return t.levelImpls[level].TileBodyMaxSize()
}

func (t *tiler) ImageTileBodyInto(image, level, tx, ty int, dst []byte) (int, error) {
	if image != 0 {
		return 0, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levelImpls) {
		return 0, wsireader.ErrLevelOutOfRange
	}
	return t.levelImpls[level].TileBodyInto(tx, ty, dst)
}

func (t *tiler) ImageTileReader(image, level, tx, ty int) (io.ReadCloser, error) {
	if image != 0 {
		return nil, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levelImpls) {
		return nil, wsireader.ErrLevelOutOfRange
	}
	return t.levelImpls[level].TileReader(tx, ty)
}

func (t *tiler) ImageRangeTiles(ctx context.Context, image, level int) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	if image != 0 || level < 0 || level >= len(t.levelImpls) {
		return func(yield func(wsireader.Point, wsireader.TileResult) bool) {}
	}
	return t.levelImpls[level].Tiles(ctx)
}

// levelImpl is the IFE implementation of wsireader.Level. apiIndex
// indexes layerExtentsAPI (0 = native, len-1 = coarsest); the
// underlying TILE_OFFSETS lookups use the file-storage index
// derived as len-1-apiIndex.
type levelImpl struct {
	tiler       *tiler
	apiIndex    int
	maxTileSize int // max(entry.Size) across this level's TILE_OFFSETS entries
}

func (l *levelImpl) extent() LayerExtent { return l.tiler.layerExtentsAPI[l.apiIndex] }

func (l *levelImpl) grid() wsireader.Size {
	e := l.extent()
	return wsireader.Size{W: int(e.XTiles), H: int(e.YTiles)}
}

// fileIndex maps an apiIndex to the file-storage index. Layers are
// stored coarsest-first; the API exposes native-first. fileIndex is
// always len(api)-1-apiIndex.
func (l *levelImpl) fileIndex() int {
	return len(l.tiler.layerExtentsAPI) - 1 - l.apiIndex
}

// linearIndex is the position of (col, row) into the global
// TILE_OFFSETS array. Iteration order in the file is layers in
// storage order, then row-major within each layer.
func (l *levelImpl) linearIndex(col, row int) (uint64, error) {
	fi := l.fileIndex()
	ext := l.tiler.layerExtentsFile[fi]
	if col < 0 || row < 0 || uint32(col) >= ext.XTiles || uint32(row) >= ext.YTiles {
		return 0, &wsireader.TileError{
			Level: l.apiIndex,
			X:     col,
			Y:     row,
			Err:   wsireader.ErrTileOutOfBounds,
		}
	}
	return l.tiler.layerCumulative[fi] + uint64(row)*uint64(ext.XTiles) + uint64(col), nil
}

func (l *levelImpl) TileMaxSize() int { return l.maxTileSize }

// TilePrefix returns nil — this Level type doesn't expose a separable
// per-level splice prefix in v0.13. T2-T4 specializations override
// for the splice-format levels.
//
// Added in v0.13.
func (l *levelImpl) TilePrefix() []byte { return nil }

// TileBodyInto delegates to TileInto (no separation between body
// bytes and full tile output for non-splice levels). T2-T4
// specializations override for the splice-format levels.
//
// Added in v0.13.
func (l *levelImpl) TileBodyInto(x, y int, dst []byte) (int, error) {
	return l.TileInto(x, y, dst)
}

// TileBodyMaxSize equals TileMaxSize for non-splice levels (the body
// IS the full tile output). T2-T4 specializations override.
//
// Added in v0.13.
func (l *levelImpl) TileBodyMaxSize() int { return l.TileMaxSize() }

// warm pre-faults the page-cache pages backing every tile entry on
// this level. Sparse entries (Offset == NullTile) carry no on-disk
// bytes and are skipped. Called via Tiler.WarmLevel.
func (l *levelImpl) warm() error {
	fi := l.fileIndex()
	ext := l.tiler.layerExtentsFile[fi]
	base := l.tiler.layerCumulative[fi]
	n := uint64(ext.XTiles) * uint64(ext.YTiles)
	for k := uint64(0); k < n; k++ {
		e := l.tiler.tileOffsets[base+k]
		if e.Offset == NullTile || e.Size == 0 {
			continue
		}
		if err := tiff.TouchPages(l.tiler.r, int64(e.Offset), int64(e.Size)); err != nil {
			return err
		}
	}
	return nil
}

// storedEntry returns the TILE_OFFSETS entry of the stored tile at (col,
// row): ErrSparseTile for an empty one, and an error wrapping
// io.ErrUnexpectedEOF for one that runs past the end of the file, so Tile,
// TileInto and TileReader fail alike before reading or allocating.
func (l *levelImpl) storedEntry(col, row int) (TileEntry, error) {
	idx, err := l.linearIndex(col, row)
	if err != nil {
		return TileEntry{}, err
	}
	entry := l.tiler.tileOffsets[idx]
	if entry.Offset == NullTile || entry.Size == 0 {
		return TileEntry{}, &wsireader.TileError{
			Level: l.apiIndex,
			X:     col,
			Y:     row,
			Err:   wsireader.ErrSparseTile,
		}
	}
	if err := tiff.CheckRange(l.tiler.size, entry.Offset, uint64(entry.Size)); err != nil {
		return TileEntry{}, &wsireader.TileError{Level: l.apiIndex, X: col, Y: row, Err: err}
	}
	return entry, nil
}

// Tile allocates a fresh []byte sized exactly to the entry's Size
// and reads tile bytes directly into it. High-RPS callers should
// switch to TileInto with a pooled buffer (no internal alloc; IFE
// tiles are self-contained — no splice needed).
func (l *levelImpl) Tile(col, row int) ([]byte, error) {
	entry, err := l.storedEntry(col, row)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, entry.Size)
	if _, err := l.tiler.r.ReadAt(buf, int64(entry.Offset)); err != nil {
		return nil, &wsireader.TileError{
			Level: l.apiIndex,
			X:     col,
			Y:     row,
			Err:   err,
		}
	}
	return buf, nil
}

func (l *levelImpl) TileInto(col, row int, dst []byte) (int, error) {
	entry, err := l.storedEntry(col, row)
	if err != nil {
		return 0, err
	}
	if len(dst) < int(entry.Size) {
		return 0, io.ErrShortBuffer
	}
	if _, err := l.tiler.r.ReadAt(dst[:entry.Size], int64(entry.Offset)); err != nil {
		return 0, &wsireader.TileError{
			Level: l.apiIndex,
			X:     col,
			Y:     row,
			Err:   err,
		}
	}
	return int(entry.Size), nil
}

func (l *levelImpl) TileReader(col, row int) (io.ReadCloser, error) {
	entry, err := l.storedEntry(col, row)
	if err != nil {
		return nil, err
	}
	sr := io.NewSectionReader(l.tiler.r, int64(entry.Offset), int64(entry.Size))
	return io.NopCloser(sr), nil
}

func (l *levelImpl) Tiles(ctx context.Context) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	return func(yield func(wsireader.Point, wsireader.TileResult) bool) {
		grid := l.grid()
		for r := 0; r < grid.H; r++ {
			for c := 0; c < grid.W; c++ {
				if ctx.Err() != nil {
					return
				}
				bytes, err := l.Tile(c, r)
				if !yield(wsireader.Point{X: c, Y: r}, wsireader.TileResult{Bytes: bytes, Err: err}) {
					return
				}
			}
		}
	}
}

// ImageTileLocation reports where a tile's bytes live in the file: its
// tile-table entry (#24). See wsireader.Level.TileLocation.
func (t *tiler) ImageTileLocation(image, level, tx, ty int) (int, int64, int64, error) {
	if image != 0 {
		return 0, 0, 0, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levelImpls) {
		return 0, 0, 0, wsireader.ErrLevelOutOfRange
	}
	l := t.levelImpls[level]
	idx, err := l.linearIndex(tx, ty)
	if err != nil {
		return 0, 0, 0, err
	}
	e := t.tileOffsets[idx]
	if e.Offset == NullTile || e.Size == 0 {
		return 0, 0, 0, &wsireader.TileError{Level: l.apiIndex, X: tx, Y: ty, Err: wsireader.ErrSparseTile}
	}
	return 0, int64(e.Offset), int64(e.Size), nil
}
