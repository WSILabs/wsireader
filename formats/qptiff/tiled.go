package qptiff

import (
	"context"
	"io"
	"iter"
	"math"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// tiledLevel is a pyramid directory stored in tiles. A raw tile is the
// stored bytes: classify accepts only self-contained JPEG tiles (no
// JPEGTables), LZW and uncompressed tiles, so there is nothing to splice
// and every stored tile has a byte location; an empty one (offset and byte
// count 0) is ErrSparseTile. Edge tiles are returned as stored.
type tiledLevel struct {
	index       int
	size        wsireader.Size
	tileSize    wsireader.Size
	grid        wsireader.Size
	compression wsireader.Compression

	offsets []uint64
	counts  []uint64
	maxSize int // max(counts)
	reader  io.ReaderAt
}

// newTiledLevel builds the level of a tiled directory of a file of
// fileSize bytes. Every tile must lie inside the file: a byte count is
// untrusted, and Tile allocates it.
func newTiledLevel(index int, p *tiff.Page, r io.ReaderAt, fileSize int64) (*tiledLevel, error) {
	size, err := pageSize(p)
	if err != nil {
		return nil, err
	}
	gx, gy, err := p.TileGrid()
	if err != nil {
		return nil, invalid("%v", err)
	}
	if gx > math.MaxInt/gy {
		return nil, invalid("a %dx%d tile grid", gx, gy)
	}
	offsets, err := p.TileOffsets64()
	if err != nil {
		return nil, invalid("TileOffsets: %v", err)
	}
	counts, err := p.TileByteCounts64()
	if err != nil {
		return nil, invalid("TileByteCounts: %v", err)
	}
	if len(offsets) != gx*gy || len(counts) != gx*gy {
		return nil, invalid("%d tile offsets and %d byte counts for a %dx%d grid", len(offsets), len(counts), gx, gy)
	}
	if err := checkInFile("tile", offsets, counts, fileSize); err != nil {
		return nil, err
	}
	comp, ok := p.Compression()
	if !ok {
		comp = compNone
	}
	var maxCount uint64
	for _, c := range counts {
		maxCount = max(maxCount, c)
	}
	return &tiledLevel{
		index:       index,
		size:        size,
		tileSize:    tileSizeOf(p),
		grid:        wsireader.Size{W: gx, H: gy},
		compression: compressionOf(comp),
		offsets:     offsets,
		counts:      counts,
		maxSize:     int(maxCount),
		reader:      r,
	}, nil
}

// checkInFile checks that every tile or strip (kind) of a data table lies
// inside a file of fileSize bytes, so no byte count read from the file
// makes a reader allocate more than the file holds.
func checkInFile(kind string, offsets, counts []uint64, fileSize int64) error {
	size := uint64(max(fileSize, 0))
	for i, n := range counts {
		if n > size || offsets[i] > size-n || n > math.MaxInt {
			return invalid("%s %d (%d bytes at offset %d) runs past the end of the file (%d bytes)", kind, i, n, offsets[i], fileSize)
		}
	}
	return nil
}

// stripTable reads a strip directory's StripOffsets and StripByteCounts,
// checked to match and to lie inside a file of fileSize bytes.
func stripTable(p *tiff.Page, fileSize int64) (offsets, counts []uint64, err error) {
	if offsets, err = p.ScalarArrayU64(tiff.TagStripOffsets); err != nil {
		return nil, nil, invalid("StripOffsets: %v", err)
	}
	if counts, err = p.ScalarArrayU64(tiff.TagStripByteCounts); err != nil {
		return nil, nil, invalid("StripByteCounts: %v", err)
	}
	if len(offsets) == 0 || len(offsets) != len(counts) {
		return nil, nil, invalid("%d strip offsets and %d byte counts", len(offsets), len(counts))
	}
	if err := checkInFile("strip", offsets, counts, fileSize); err != nil {
		return nil, nil, err
	}
	return offsets, counts, nil
}

// compressionOf maps the TIFF Compression values classify accepts.
func compressionOf(comp uint32) wsireader.Compression {
	switch comp {
	case compNone:
		return wsireader.CompressionNone
	case compLZW:
		return wsireader.CompressionLZW
	case compJPEG:
		return wsireader.CompressionJPEG
	}
	return wsireader.CompressionUnknown
}

// locate returns tile (x, y)'s byte range: out-of-grid positions are
// ErrTileOutOfBounds. An entry with offset and byte count 0 is an empty
// tile, ErrSparseTile, as in the other TIFF readers (#138; no Vectra scan
// has one); a byte count of 0 at any other offset is ErrCorruptTile.
func (l *tiledLevel) locate(x, y int) (int64, int, error) {
	if x < 0 || y < 0 || x >= l.grid.W || y >= l.grid.H {
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	i := y*l.grid.W + x
	switch {
	case tiff.Sparse(l.offsets[i], l.counts[i]):
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrSparseTile}
	case l.counts[i] == 0:
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrCorruptTile}
	}
	return int64(l.offsets[i]), int(l.counts[i]), nil
}

func (l *tiledLevel) Tile(x, y int) ([]byte, error) {
	off, n, err := l.locate(x, y)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, n)
	if err := tiff.ReadAtFull(l.reader, buf, off); err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return buf, nil
}

func (l *tiledLevel) TileInto(x, y int, dst []byte) (int, error) {
	off, n, err := l.locate(x, y)
	if err != nil {
		return 0, err
	}
	if len(dst) < n {
		return 0, io.ErrShortBuffer
	}
	if err := tiff.ReadAtFull(l.reader, dst[:n], off); err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return n, nil
}

func (l *tiledLevel) TileMaxSize() int                               { return l.maxSize }
func (l *tiledLevel) TilePrefix() []byte                             { return nil }
func (l *tiledLevel) TileBodyMaxSize() int                           { return l.maxSize }
func (l *tiledLevel) TileBodyInto(x, y int, dst []byte) (int, error) { return l.TileInto(x, y, dst) }

func (l *tiledLevel) TileReader(x, y int) (io.ReadCloser, error) {
	off, n, err := l.locate(x, y)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(io.NewSectionReader(l.reader, off, int64(n))), nil
}

func (l *tiledLevel) Tiles(ctx context.Context) iter.Seq2[wsireader.Point, wsireader.TileResult] {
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

// warm pre-faults the pages backing every tile of the level.
func (l *tiledLevel) warm() error {
	for i, off := range l.offsets {
		if err := tiff.TouchPages(l.reader, int64(off), int64(l.counts[i])); err != nil {
			return err
		}
	}
	return nil
}
