package wsireader

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/wsilabs/wsireader/tileorder"
)

// orderReader reports tile locations from a table, for TileOrder tests.
type orderReader struct {
	knownPixelReader
	grid  Size
	locs  map[Point]TileLocation
	errs  map[Point]error // per-tile errors; absent from locs too
	calls atomic.Int64
}

func (r *orderReader) Pyramids() []Pyramid {
	return []Pyramid{{Planes: []Plane{{Levels: []Level{{Index: 0, Size: Size{W: r.grid.W * 256, H: r.grid.H * 256},
		TileSize: Size{W: 256, H: 256}, Grid: r.grid, Compression: CompressionJPEG}}}}}}
}

func (r *orderReader) ImageTileLocation(image, level, tx, ty int) (int, int64, int64, error) {
	r.calls.Add(1)
	p := Point{X: tx, Y: ty}
	if err, ok := r.errs[p]; ok {
		return 0, 0, 0, &TileError{Level: level, X: tx, Y: ty, Err: err}
	}
	l := r.locs[p]
	return l.Source, l.Offset, l.Length, nil
}

// orderSlide stores a W×H grid's tiles in s's order, 100 bytes each.
func orderSlide(W, H int, s tileorder.OrderStrategy) (*Slide, *orderReader) {
	r := &orderReader{grid: Size{W: W, H: H}, locs: map[Point]TileLocation{}, errs: map[Point]error{}}
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			i := s.Index(uint32(x), uint32(y), uint32(W), uint32(H))
			r.locs[Point{X: x, Y: y}] = TileLocation{Offset: 1000 + int64(i)*100, Length: 100}
		}
	}
	return &Slide{r: r}, r
}

func level0(t *testing.T, s *Slide) *Level {
	t.Helper()
	l, err := s.Default().Level(0)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestTileOrderDetectsEachStrategy(t *testing.T) {
	for _, st := range []tileorder.OrderStrategy{tileorder.RowMajor, tileorder.ColumnMajor, tileorder.HilbertCurve, tileorder.Morton} {
		for _, g := range [][2]int{{8, 8}, {13, 9}, {24, 21}} {
			s, _ := orderSlide(g[0], g[1], st)
			got, err := level0(t, s).TileOrder(context.Background())
			if err != nil {
				t.Fatalf("%s %v: %v", st.Name(), g, err)
			}
			if got.Strategy != st || got.Stored != g[0]*g[1] {
				t.Errorf("%s %v: got %v stored %d", st.Name(), g, got.Strategy, got.Stored)
			}
		}
	}
}

func TestTileOrderNoStrategy(t *testing.T) {
	s, r := orderSlide(6, 5, tileorder.RowMajor)
	a, b := Point{X: 2, Y: 1}, Point{X: 3, Y: 1}
	r.locs[a], r.locs[b] = r.locs[b], r.locs[a] // two neighbors swapped
	got, err := level0(t, s).TileOrder(context.Background())
	if err != nil || got.Strategy != nil || got.Stored != 30 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestTileOrderSmallGridsPreferRowMajor(t *testing.T) {
	// 2x2 row-major is also Morton; one tile fits everything.
	for _, g := range [][2]int{{2, 2}, {1, 1}} {
		s, _ := orderSlide(g[0], g[1], tileorder.Morton)
		got, err := level0(t, s).TileOrder(context.Background())
		if err != nil || got.Strategy != tileorder.RowMajor {
			t.Errorf("%v: got %v, %v", g, got.Strategy, err)
		}
	}
}

func TestTileOrderSparseCellsSkipped(t *testing.T) {
	s, r := orderSlide(7, 6, tileorder.ColumnMajor)
	for _, p := range []Point{{0, 0}, {3, 2}, {6, 5}} {
		delete(r.locs, p)
		r.errs[p] = ErrSparseTile
	}
	got, err := level0(t, s).TileOrder(context.Background())
	if err != nil || got.Strategy != tileorder.ColumnMajor || got.Stored != 39 {
		t.Fatalf("got %v stored %d, %v", got.Strategy, got.Stored, err)
	}
}

func TestTileOrderNotStored(t *testing.T) {
	s, r := orderSlide(3, 3, tileorder.RowMajor)
	for p := range r.locs {
		r.errs[p] = ErrTileNotStored
	}
	_, err := level0(t, s).TileOrder(context.Background())
	if !errors.Is(err, ErrTileNotStored) {
		t.Fatalf("err = %v, want ErrTileNotStored", err)
	}
	// Not cached: the reader is asked again.
	before := r.calls.Load()
	level0(t, s).TileOrder(context.Background())
	if r.calls.Load() == before {
		t.Error("error result was cached")
	}
}

func TestTileOrderReadErrorReturned(t *testing.T) {
	s, r := orderSlide(3, 3, tileorder.RowMajor)
	boom := errors.New("boom")
	r.errs[Point{X: 1, Y: 1}] = boom
	if _, err := level0(t, s).TileOrder(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}

func TestTileOrderCanceled(t *testing.T) {
	s, _ := orderSlide(4, 4, tileorder.RowMajor)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := level0(t, s).TileOrder(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestTileOrderCached(t *testing.T) {
	s, r := orderSlide(5, 4, tileorder.HilbertCurve)
	l := level0(t, s)
	if _, err := l.TileOrder(context.Background()); err != nil {
		t.Fatal(err)
	}
	n := r.calls.Load()
	got, _ := l.TileOrder(context.Background())
	if r.calls.Load() != n || got.Strategy != tileorder.HilbertCurve {
		t.Errorf("second call: %d more reader calls, strategy %v", r.calls.Load()-n, got.Strategy)
	}
}

// Tiles sharing one location (a shared blank tile) may come in any order.
func TestTileOrderSharedLocation(t *testing.T) {
	s, r := orderSlide(4, 3, tileorder.ColumnMajor)
	// (1,0) and (0,2) share one location: row-major would list (1,0)
	// first, which breaks column-major unless ties are allowed.
	r.locs[Point{X: 1, Y: 0}] = r.locs[Point{X: 0, Y: 2}]
	got, err := level0(t, s).TileOrder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// (0,2) is column-major index 2 and (1,0) index 3, so the level is
	// column-major once the tie is ordered.
	if got.Strategy != tileorder.ColumnMajor {
		t.Errorf("got %v, want column-major", got.Strategy)
	}
	tiles, _ := level0(t, s).TilesInFileOrder(context.Background())
	if tiles[2].Tile != (Point{X: 1, Y: 0}) || tiles[3].Tile != (Point{X: 0, Y: 2}) {
		t.Errorf("ties not row-major: %v %v", tiles[2].Tile, tiles[3].Tile)
	}
}

func TestTilesInFileOrderSortsBySourceThenOffset(t *testing.T) {
	s, r := orderSlide(3, 2, tileorder.RowMajor)
	// Row 0 in source 1, row 1 in source 0 at higher offsets.
	for x := 0; x < 3; x++ {
		r.locs[Point{X: x, Y: 0}] = TileLocation{Source: 1, Offset: int64(10 + x), Length: 1}
		r.locs[Point{X: x, Y: 1}] = TileLocation{Source: 0, Offset: int64(500 - x), Length: 1}
	}
	tiles, err := level0(t, s).TilesInFileOrder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Point{{2, 1}, {1, 1}, {0, 1}, {0, 0}, {1, 0}, {2, 0}}
	for i, w := range want {
		if tiles[i].Tile != w {
			t.Fatalf("tile %d = %v, want %v (all: %v)", i, tiles[i].Tile, w, tiles)
		}
	}
}
