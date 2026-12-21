package wsireader

import (
	"context"
	"errors"
	"testing"
	"time"
)

// listingReader is an orderReader that lists the cells holding stored
// tiles, as DICOM, MRXS and Leica SCN do for their declared grids.
type listingReader struct {
	orderReader
	cells  []Point
	listed bool
}

func (r *listingReader) ImageStoredCells(image, level int) ([]Point, bool) { return r.cells, r.listed }

// hugeGrid is 10^12 cells: a walk of every cell would not finish.
var hugeGrid = Size{W: 1_000_000, H: 1_000_000}

// soon is a context that ends in 5 s: a walk of hugeGrid stops with
// DeadlineExceeded, so a regression fails the test instead of hanging it.
func soon(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// TestTilesInFileOrderFollowsListedCells: where the reader lists the cells
// holding stored tiles, only those are visited, however large the grid
// the file declares. A 6 KB fuzzed DICOM file declaring 23 million sparse
// cells took 12 s and 2.2 GB when every cell was visited.
func TestTilesInFileOrderFollowsListedCells(t *testing.T) {
	r := &listingReader{orderReader: orderReader{grid: hugeGrid, locs: map[Point]TileLocation{}, errs: map[Point]error{}}, listed: true}
	for i, p := range []Point{{999_999, 5}, {3, 0}, {7, 999_999}} {
		r.locs[p] = TileLocation{Offset: int64(3-i) * 100, Length: 100}
		r.cells = append(r.cells, p)
	}
	l := level0(t, &Slide{r: r})
	got, err := l.TilesInFileOrder(soon(t))
	if err != nil {
		t.Fatal(err)
	}
	want := []Point{{7, 999_999}, {3, 0}, {999_999, 5}} // by offset: 100, 200, 300
	if len(got) != len(want) {
		t.Fatalf("%d tiles, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Tile != want[i] {
			t.Errorf("tile %d is %v, want %v", i, got[i].Tile, want[i])
		}
	}
	if n := r.calls.Load(); n != 3 {
		t.Errorf("%d TileLocation calls, want 3 (the listed cells)", n)
	}
	if o, err := l.TileOrder(soon(t)); err != nil || o.Stored != 3 {
		t.Errorf("TileOrder: %+v, %v", o, err)
	}
}

// TestTilesInFileOrderListedNone: an empty list is a level of built tiles
// (ErrTileNotStored, as when every cell was asked) or a sparse level with
// no stored tile (an empty list, no error), told apart by asking (0, 0).
func TestTilesInFileOrderListedNone(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		wantErr error
	}{
		{"built tiles", ErrTileNotStored, ErrTileNotStored},
		{"sparse, none stored", ErrSparseTile, nil},
	} {
		r := &listingReader{orderReader: orderReader{grid: hugeGrid, locs: map[Point]TileLocation{},
			errs: map[Point]error{{}: c.err}}, listed: true}
		got, err := level0(t, &Slide{r: r}).TilesInFileOrder(soon(t))
		if !errors.Is(err, c.wantErr) || (c.wantErr == nil && err != nil) || len(got) != 0 {
			t.Errorf("%s: %d tiles, %v; want none, %v", c.name, len(got), err, c.wantErr)
		}
		if n := r.calls.Load(); n != 1 {
			t.Errorf("%s: %d TileLocation calls, want 1", c.name, n)
		}
	}
}

// noLocationReader stores no tile as a byte range (NDPI, bare DZI): it
// reports no tile locations at all.
type noLocationReader struct {
	knownPixelReader
	grid Size
}

func (r *noLocationReader) Pyramids() []Pyramid {
	return []Pyramid{{Planes: []Plane{{Levels: []Level{{Index: 0, Size: Size{W: r.grid.W * 256, H: r.grid.H * 256},
		TileSize: Size{W: 256, H: 256}, Grid: r.grid, Compression: CompressionJPEG}}}}}}
}

// TestTilesInFileOrderWithoutLocations: a reader without tile locations
// stores no tile as a byte range, so no cell is visited. A 7.6 KB fuzzed
// NDPI declaring 8.4 million cells allocated 804 MB when each was asked.
func TestTilesInFileOrderWithoutLocations(t *testing.T) {
	l := level0(t, &Slide{r: &noLocationReader{grid: hugeGrid}})
	if _, err := l.TilesInFileOrder(soon(t)); !errors.Is(err, ErrTileNotStored) {
		t.Fatalf("err = %v, want ErrTileNotStored", err)
	}
	if _, err := l.TileOrder(soon(t)); !errors.Is(err, ErrTileNotStored) {
		t.Fatalf("TileOrder err = %v, want ErrTileNotStored", err)
	}
}
