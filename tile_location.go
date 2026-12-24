package wsireader

import (
	"context"
	"iter"
	"os"
	"path/filepath"
)

// TileLocation is where a stored tile's bytes live: Length bytes at Offset
// of the file Slide.Sources()[Source].
type TileLocation struct {
	Source int   // index into Slide.Sources()
	Offset int64 // byte offset in that file
	Length int64 // byte count
}

// TileLocationResult is one element of Level.TileLocations.
type TileLocationResult struct {
	Location TileLocation
	Err      error
}

// tileLocator is implemented by readers that can report where a tile's
// stored bytes live. Found through the UnwrapReader chain; a reader without
// it reports ErrTileNotStored for every tile.
//
// source indexes the reader's tileSourcer list, or is 0 for a single-file
// reader. The bytes, spliced with the level's TilePrefix, must equal the
// raw tile.
type tileLocator interface {
	ImageTileLocation(image, level, tx, ty int) (source int, offset, length int64, err error)
}

// tileSourcer is implemented by multi-file readers (DICOM, MRXS): the
// files, as opened, that ImageTileLocation's source indexes.
type tileSourcer interface {
	TileSources() []string
}

// findInChain walks the UnwrapReader chain from start for a T.
func findInChain[T any](start any) (T, bool) {
	cur := start
	for cur != nil {
		if v, ok := cur.(T); ok {
			return v, true
		}
		u, ok := cur.(interface{ UnwrapReader() any })
		if !ok {
			break
		}
		cur = u.UnwrapReader()
	}
	var zero T
	return zero, false
}

// TileLocation reports where tile (tx, ty)'s stored bytes live.
//
// When err is nil, the Length bytes at Offset of Slide.Sources()[Source],
// spliced with TilePrefix() by SpliceJPEGTile (or as they are when
// TilePrefix() is nil), equal Tile(tx, ty). A tile server can then fetch
// the tile with one range read, without parsing the slide at serve time.
//
// Errors, wrapped in TileError:
//   - ErrTileNotStored: wsireader builds this tile (a crop, a blank fill, a
//     decode), or the format doesn't report locations. Use Tile.
//   - ErrSparseTile: the cell is empty, as for Tile.
//   - ErrTileOutOfBounds, and read errors, as for Tile.
//
// On levels with OverlapMode OverlapStitched (BIF, MRXS, multi-region Leica
// SCN) the location is of the stored tile that Tile returns, not of a
// display tile.
func (l *Level) TileLocation(tx, ty int) (TileLocation, error) {
	loc, ok := findInChain[tileLocator](l.slide.r)
	if !ok {
		if tx < 0 || ty < 0 || tx >= l.Grid.W || ty >= l.Grid.H {
			return TileLocation{}, &TileError{Level: l.Index, X: tx, Y: ty, Err: ErrTileOutOfBounds}
		}
		return TileLocation{}, &TileError{Level: l.Index, X: tx, Y: ty, Err: ErrTileNotStored}
	}
	src, off, n, err := loc.ImageTileLocation(l.image(), l.Index, tx, ty)
	if err != nil {
		return TileLocation{}, err
	}
	return TileLocation{Source: src, Offset: off, Length: n}, nil
}

// TileLocations reports TileLocation for every tile of the level, in
// row-major order. It stops early when ctx is done (yielding ctx.Err()) or
// when the caller stops ranging.
func (l *Level) TileLocations(ctx context.Context) iter.Seq2[Point, TileLocationResult] {
	return func(yield func(Point, TileLocationResult) bool) {
		for y := 0; y < l.Grid.H; y++ {
			for x := 0; x < l.Grid.W; x++ {
				if err := ctx.Err(); err != nil {
					yield(Point{X: x, Y: y}, TileLocationResult{Err: err})
					return
				}
				loc, err := l.TileLocation(x, y)
				if !yield(Point{X: x, Y: y}, TileLocationResult{Location: loc, Err: err}) {
					return
				}
			}
		}
	}
}

// Sources lists the files that TileLocation's Source indexes: the slide
// file for single-file formats, and every file the reader may point at for
// multi-file formats (MRXS data files, DICOM instances).
//
// Paths are relative to the path given to OpenFile (to its directory when
// that path is a file), with forward slashes, so an index built from them
// stays valid when the slide moves. A slide opened from an io.ReaderAt has
// one source, "", meaning that reader.
func (s *Slide) Sources() []string {
	var files []string
	if ts, ok := findInChain[tileSourcer](s.r); ok {
		files = ts.TileSources()
	} else {
		files = []string{s.path}
	}
	if s.path == "" {
		return files
	}
	base := s.path
	if st, err := os.Stat(s.path); err != nil || !st.IsDir() {
		base = filepath.Dir(s.path)
	}
	out := make([]string, len(files))
	for i, f := range files {
		if rel, err := filepath.Rel(base, f); err == nil {
			f = rel
		}
		out[i] = filepath.ToSlash(f)
	}
	return out
}
