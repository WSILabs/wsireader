package wsireader

import (
	"context"
	"errors"
	"iter"
	"sort"

	"github.com/wsilabs/wsireader/tileorder"
)

// StoredTile is one element of Level.TilesInFileOrder: a tile and where
// its stored bytes live.
type StoredTile struct {
	Tile     Point
	Location TileLocation
}

// TileOrder is the order a level's tiles are stored in the file, as
// measured by Level.TileOrder.
type TileOrder struct {
	// Strategy is the known order the stored tiles follow exactly, or nil
	// when none does. Most files written by scanners follow none: Philips,
	// both BIF generations and Iris write tiles in the order the scan or
	// the encoder produced them (docs/formats). Use TilesInFileOrder to
	// read those sequentially.
	//
	// A level can fit several strategies: with one stored tile it fits
	// all, and a 2×2 row-major level is also Morton. The first that fits
	// is reported, in the order RowMajor, ColumnMajor, HilbertCurve,
	// Morton.
	Strategy tileorder.OrderStrategy

	// Stored is the number of tiles with a stored byte range.
	Stored int
}

// strategies is the preference order for TileOrder.Strategy.
var strategies = []tileorder.OrderStrategy{
	tileorder.RowMajor, tileorder.ColumnMajor, tileorder.HilbertCurve, tileorder.Morton,
}

// storedCellLister is implemented by readers whose level grids aren't
// bounded by a table of stored tiles (a sparse grid, or a level wsireader
// builds) and that can list the cells holding stored tiles without
// visiting every cell. ok is false when the reader can't for that level,
// and its grid is walked.
//
// TilesInFileOrder must not walk a grid the file only declares: a 6 KB
// DICOM file declaring 23 million sparse cells took 12 s and 2.2 GB there,
// one error value per empty cell, and an MRXS or Leica SCN grid can be
// declared far larger.
type storedCellLister interface {
	ImageStoredCells(image, level int) (cells []Point, ok bool)
}

// storedLocations yields the TileLocation of the level's tiles in
// row-major order. Where the reader lists the cells holding stored tiles,
// only those are visited (an empty list visits (0, 0), so a level of built
// tiles still reports ErrTileNotStored); otherwise every cell of the grid.
func (l *Level) storedLocations(ctx context.Context) iter.Seq2[Point, TileLocationResult] {
	lister, ok := findInChain[storedCellLister](l.slide.r)
	if !ok {
		return l.TileLocations(ctx)
	}
	cells, ok := lister.ImageStoredCells(l.image(), l.Index)
	if !ok {
		return l.TileLocations(ctx)
	}
	if len(cells) == 0 {
		cells = []Point{{}}
	} else {
		cells = append([]Point(nil), cells...)
		sort.Slice(cells, func(i, j int) bool {
			if cells[i].Y != cells[j].Y {
				return cells[i].Y < cells[j].Y
			}
			return cells[i].X < cells[j].X
		})
	}
	return func(yield func(Point, TileLocationResult) bool) {
		for _, pt := range cells {
			if err := ctx.Err(); err != nil {
				yield(pt, TileLocationResult{Err: err})
				return
			}
			loc, err := l.TileLocation(pt.X, pt.Y)
			if !yield(pt, TileLocationResult{Location: loc, Err: err}) {
				return
			}
		}
	}
}

// levelKey keys a level: its plane's internal image id and its index.
type levelKey struct{ image, level int }

// TilesInFileOrder lists the level's stored tiles sorted by where their
// bytes live: by source (Slide.Sources index), then offset. Reading tiles
// in this order reads each file front to back, whatever order the writer
// used. Tiles at the same location (a writer may point several empty
// cells at one blank tile) are listed row-major.
//
// Empty cells of a sparse level (ErrSparseTile) are left out. When no tile
// of the level has a stored byte range (NDPI, OME-TIFF one-frame levels:
// wsireader builds those tiles) the error wraps ErrTileNotStored; any
// other TileLocation error is returned as is.
//
// The work follows the stored tiles, not the declared grid: a sparse
// level's empty cells and a level of built tiles aren't visited one by one.
func (l *Level) TilesInFileOrder(ctx context.Context) ([]StoredTile, error) {
	if _, ok := findInChain[tileLocator](l.slide.r); !ok {
		// The reader stores no tile as a byte range (NDPI, bare DZI).
		return nil, &TileError{Level: l.Index, Err: ErrTileNotStored}
	}
	var out []StoredTile
	notStored := false
	for pt, r := range l.storedLocations(ctx) {
		switch {
		case r.Err == nil:
			out = append(out, StoredTile{Tile: pt, Location: r.Location})
		case errors.Is(r.Err, ErrSparseTile):
		case errors.Is(r.Err, ErrTileNotStored):
			notStored = true
		default:
			return nil, r.Err
		}
	}
	if len(out) == 0 && notStored {
		return nil, &TileError{Level: l.Index, Err: ErrTileNotStored}
	}
	// TileLocations yields row-major, so a stable sort keeps ties
	// row-major.
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Location, out[j].Location
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		return a.Offset < b.Offset
	})
	return out, nil
}

// TileOrder measures the order the level's tiles are stored in: it lists
// them with TilesInFileOrder and tests each known tileorder strategy
// against that sequence. The result is cached per level; errors are not.
//
// It always measures. A format's documented order is not trusted: Leica
// GT450 DICOM, for one, stores its frames bottom row first. Orders differ
// between levels of one file (Aperio level 0 is column-major, the rest
// row-major), so ask per level.
//
// Tiles that share a location (see TilesInFileOrder) may be in either
// order. Errors are TilesInFileOrder's.
func (l *Level) TileOrder(ctx context.Context) (TileOrder, error) {
	key := levelKey{l.image(), l.Index}
	if v, ok := l.slide.tileOrders.Load(key); ok {
		return v.(TileOrder), nil
	}
	tiles, err := l.TilesInFileOrder(ctx)
	if err != nil {
		return TileOrder{}, err
	}
	W, H := uint32(l.Grid.W), uint32(l.Grid.H)
	res := TileOrder{Stored: len(tiles)}
	for _, s := range strategies {
		if inOrderAllowingTies(s, W, H, tiles) {
			res.Strategy = s
			break
		}
	}
	l.slide.tileOrders.Store(key, res)
	return res, nil
}

// inOrderAllowingTies is tileorder.InOrder over the sequence, except that
// tiles sharing a location may come in any order: each run of tiles at one
// location is put in s's order first.
func inOrderAllowingTies(s tileorder.OrderStrategy, W, H uint32, tiles []StoredTile) bool {
	seq := make([]tileorder.Tile, len(tiles))
	for i, t := range tiles {
		seq[i] = tileorder.Tile{X: uint32(t.Tile.X), Y: uint32(t.Tile.Y)}
	}
	for i := 0; i < len(tiles); {
		j := i + 1
		for j < len(tiles) && tiles[j].Location.Source == tiles[i].Location.Source &&
			tiles[j].Location.Offset == tiles[i].Location.Offset {
			j++
		}
		if j-i > 1 {
			run := seq[i:j]
			sort.Slice(run, func(a, b int) bool {
				return s.Index(run[a].X, run[a].Y, W, H) < s.Index(run[b].X, run[b].Y, W, H)
			})
		}
		i = j
	}
	return tileorder.InOrder(s, W, H, seq)
}
