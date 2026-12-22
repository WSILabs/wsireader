package szi

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"iter"
	"sync"

	"github.com/wsilabs/wsireader"
	idzi "github.com/wsilabs/wsireader/internal/dzi"
)

// level is the wsireader.Level implementation for one SZI/DZI
// pyramid level.
//
// SZI tiles are self-contained JPEG / PNG files stored as
// uncompressed (zip.Store) ZIP entries. Each Tile call resolves
// (x, y) to a ZIP entry via idzi.TilePath + the Tiler's central-
// directory map, then reads the entry's bytes verbatim.
//
// SZI/DZI tiles do not carry a shared splice prefix (each tile is
// a complete bitstream), so TilePrefix returns nil and TileBodyInto
// is functionally equivalent to TileInto per the v0.13
// non-applicable convention.
type level struct {
	t            *Tiler
	dziLevel     int // DZI-side level index (0 = 1×1; MaxLevel = full)
	wsireaderIdx int // wsireader-side level index (0 = full resolution)
	pyrIndex     int // position in the pyramid (always equals wsireaderIdx for single-image SZI)

	width    int // pixel width at this level
	height   int // pixel height at this level
	cols     int
	rows     int
	tileSize int // standard tile dimension (manifest TileSize, typically 256 / 512)
	overlap  int // manifest Overlap; 0 = clean grid (fast path)

	compression wsireader.Compression

	maxOnce sync.Once
	maxTile int // the largest tile entry, found on the first TileMaxSize call
}

// Index returns the wsireader-side level index (0 = highest
// resolution).
func (l *level) Index() int { return l.wsireaderIdx }

// Size returns the level's pixel dimensions.
func (l *level) Size() wsireader.Size { return wsireader.Size{W: l.width, H: l.height} }

// TileSize returns the nominal tile dimension for this level.
// Border tiles encode smaller pixel regions, but TileSize is the
// upper bound and the value used to derive the grid.
func (l *level) TileSize() wsireader.Size { return wsireader.Size{W: l.tileSize, H: l.tileSize} }

// Grid returns the tile-grid dimensions (cols × rows).
func (l *level) Grid() wsireader.Size { return wsireader.Size{W: l.cols, H: l.rows} }

// TileOverlap returns the inter-tile pixel overlap from the manifest.
// Zero when Overlap=0 (clean grid); non-zero when Overlap>0 (bordered tiles).
func (l *level) TileOverlap() wsireader.Point {
	return wsireader.Point{X: l.overlap, Y: l.overlap}
}

// Compression reports the codec of the on-disk tile bitstream
// (JPEG or PNG, per the manifest's Format attribute).
func (l *level) Compression() wsireader.Compression { return l.compression }

// MPP returns zero. SZI surfaces resolution metadata at the
// Tiler.Metadata level (via scan-properties.xml), not per-level.
// T4 may revisit if scan-properties exposes a per-level MPP scale.
func (l *level) MPP() wsireader.MPP { return wsireader.MPP{} }

// TileMaxSize returns the size of the level's largest tile, the most
// Tile / TileInto produce. Every tile is a ZIP entry whose size the
// central directory gives (checked by entrySize), so this is exact; it is
// found on the first call, from the directory alone. It was tileSize² × 4,
// an uncompressed RGBA tile, which a tile with overlap holding noisy RGBA
// PNG exceeds. A tile whose entry is missing or impossible fails to read
// and isn't counted.
func (l *level) TileMaxSize() int {
	l.maxOnce.Do(func() {
		for y := 0; y < l.rows; y++ {
			for x := 0; x < l.cols; x++ {
				entry, ok := l.t.entries[idzi.TilePath(l.t.filesDir, l.dziLevel, x, y, l.t.manifest.Format)]
				if !ok {
					continue
				}
				if n, err := entrySize(entry, l.t.size); err == nil {
					l.maxTile = max(l.maxTile, n)
				}
			}
		}
	})
	return l.maxTile
}

// TilePrefix returns nil. SZI/DZI tiles are complete self-contained
// bitstreams; there is no shared per-level prefix to deduplicate.
func (l *level) TilePrefix() []byte { return nil }

// TileBodyInto delegates to TileInto (TilePrefix is nil; the
// "body" is the entire tile).
func (l *level) TileBodyInto(x, y int, dst []byte) (int, error) {
	return l.TileInto(x, y, dst)
}

// TileBodyMaxSize delegates to TileMaxSize (TilePrefix is nil).
func (l *level) TileBodyMaxSize() int { return l.TileMaxSize() }

// Tile returns the raw on-disk tile bytes (a complete JPEG or PNG
// file). Allocates a fresh slice; high-RPS callers should prefer
// TileInto with a pooled buffer.
func (l *level) Tile(x, y int) ([]byte, error) {
	entry, err := l.tileEntry(x, y)
	if err != nil {
		return nil, err
	}
	n, err := entrySize(entry, l.t.size)
	if err != nil {
		return nil, &wsireader.TileError{Level: l.wsireaderIdx, X: x, Y: y, Err: err}
	}
	rc, err := entry.Open()
	if err != nil {
		return nil, &wsireader.TileError{Level: l.wsireaderIdx, X: x, Y: y, Err: err}
	}
	defer rc.Close()
	buf := make([]byte, n)
	if err := readEntry(rc, buf, entry.Name); err != nil {
		return nil, &wsireader.TileError{Level: l.wsireaderIdx, X: x, Y: y, Err: err}
	}
	return buf, nil
}

// TileInto reads tile (x, y) into dst and returns the byte count.
// dst must be at least the entry's UncompressedSize64; if smaller,
// returns 0, io.ErrShortBuffer.
func (l *level) TileInto(x, y int, dst []byte) (int, error) {
	entry, err := l.tileEntry(x, y)
	if err != nil {
		return 0, err
	}
	size, err := entrySize(entry, l.t.size)
	if err != nil {
		return 0, &wsireader.TileError{Level: l.wsireaderIdx, X: x, Y: y, Err: err}
	}
	if len(dst) < size {
		return 0, io.ErrShortBuffer
	}
	rc, err := entry.Open()
	if err != nil {
		return 0, &wsireader.TileError{Level: l.wsireaderIdx, X: x, Y: y, Err: err}
	}
	defer rc.Close()
	if err := readEntry(rc, dst[:size], entry.Name); err != nil {
		return 0, &wsireader.TileError{Level: l.wsireaderIdx, X: x, Y: y, Err: err}
	}
	return size, nil
}

// readEntry reads an entry's declared bytes from rc into dst, then reads on
// to the end of the entry, where archive/zip checks its CRC-32. TileReader,
// read to the end, makes that check; Tile and TileInto stopped at the
// declared size and returned a tile whose CRC is wrong.
func readEntry(rc io.Reader, dst []byte, name string) error {
	if _, err := io.ReadFull(rc, dst); err != nil {
		return err
	}
	var one [1]byte
	switch _, err := io.ReadFull(rc, one[:]); {
	case err == io.EOF:
		return nil
	case err == nil:
		return fmt.Errorf("szi: entry %s holds more than its %d declared bytes", name, len(dst))
	default:
		return err
	}
}

// TileReader returns a streaming reader for tile (x, y). The
// underlying ZIP entry is uncompressed-stored, so this is a
// thin reader over the file region (no inflate).
func (l *level) TileReader(x, y int) (io.ReadCloser, error) {
	entry, err := l.tileEntry(x, y)
	if err != nil {
		return nil, err
	}
	// The entry check Tile and TileInto make: without it, an entry they
	// refuse streamed until archive/zip found it short.
	if _, err := entrySize(entry, l.t.size); err != nil {
		return nil, &wsireader.TileError{Level: l.wsireaderIdx, X: x, Y: y, Err: err}
	}
	rc, err := entry.Open()
	if err != nil {
		return nil, &wsireader.TileError{Level: l.wsireaderIdx, X: x, Y: y, Err: err}
	}
	return rc, nil
}

// Tiles iterates all tile positions in row-major order.
func (l *level) Tiles(ctx context.Context) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	return func(yield func(wsireader.Point, wsireader.TileResult) bool) {
		for y := 0; y < l.rows; y++ {
			for x := 0; x < l.cols; x++ {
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

// tileOrigin returns the content cell's top-left in level pixels.
// This supports the regionLayout composite path for Overlap>0 levels.
func (l *level) tileOrigin(col, row int) (x, y int, ok bool) {
	if col < 0 || row < 0 || col >= l.cols || row >= l.rows {
		return 0, 0, false
	}
	return col * l.tileSize, row * l.tileSize, true
}

// tilesIntersecting returns the content cells overlapping [x,y,x+w,y+h).
func (l *level) tilesIntersecting(x, y, w, h int) []struct{ Col, Row int } {
	if w <= 0 || h <= 0 {
		return nil
	}
	c0, r0 := x/l.tileSize, y/l.tileSize
	c1, r1 := (x+w-1)/l.tileSize, (y+h-1)/l.tileSize
	if c0 < 0 {
		c0 = 0
	}
	if r0 < 0 {
		r0 = 0
	}
	if c1 >= l.cols {
		c1 = l.cols - 1
	}
	if r1 >= l.rows {
		r1 = l.rows - 1
	}
	var out []struct{ Col, Row int }
	for r := r0; r <= r1; r++ {
		for c := c0; c <= c1; c++ {
			out = append(out, struct{ Col, Row int }{c, r})
		}
	}
	return out
}

// stitchedSize gates the composite path: ok only when this level has overlap.
func (l *level) stitchedSize() (w, h int, ok bool) {
	return l.width, l.height, l.overlap > 0
}

// unitSize is the content cell size (TileSize × TileSize). Edge clipping is
// handled by the compositor's region clamp.
func (l *level) unitSize() (w, h int) { return l.tileSize, l.tileSize }

// subtileSource maps a content cell to its (same) stored tile plus the overlap
// crop origin within the decoded tile.
func (l *level) subtileSource(col, row int) (srcCol, srcRow, cropX, cropY int) {
	ox, oy, _, _ := idzi.ContentRect(col, row, l.width, l.height, l.tileSize, l.overlap)
	return col, row, ox, oy
}

// tileEntry resolves (x, y) to the corresponding ZIP entry.
// Out-of-grid coords return ErrTileOutOfBounds wrapped in
// TileError. Missing entries within the addressable range
// return ErrCorruptArchive (per Q2: SZI spec forbids sparse
// images, so a missing tile in valid range is a corrupt file).
func (l *level) tileEntry(x, y int) (*zip.File, error) {
	if x < 0 || x >= l.cols || y < 0 || y >= l.rows {
		return nil, &wsireader.TileError{
			Level: l.wsireaderIdx,
			X:     x,
			Y:     y,
			Err:   wsireader.ErrTileOutOfBounds,
		}
	}
	path := idzi.TilePath(l.t.filesDir, l.dziLevel, x, y, l.t.manifest.Format)
	entry, ok := l.t.entries[path]
	if !ok {
		return nil, &wsireader.TileError{
			Level: l.wsireaderIdx,
			X:     x,
			Y:     y,
			Err:   fmt.Errorf("missing tile %s: %w", path, ErrCorruptArchive),
		}
	}
	return entry, nil
}
