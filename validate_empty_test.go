package wsireader

import "testing"

// emptyLevelFindings runs Validate on s and returns its CheckEmptyLevel
// findings.
func emptyLevelFindings(s *Slide) []Finding {
	var out []Finding
	for _, f := range s.Validate().Findings {
		if f.Code == CheckEmptyLevel {
			out = append(out, f)
		}
	}
	return out
}

// TestCheckEmptyLevelFollowsListedCells: where the reader lists the cells
// holding stored tiles (DICOM, MRXS, Leica SCN), CheckEmptyLevel looks at
// those only, however large the grid the file declares (walking it took 6 s
// and 1.15 GB for an 8 KB DICOM file), and cells outside the list (the gaps
// between Leica SCN regions) don't keep a level from being empty.
func TestCheckEmptyLevelFollowsListedCells(t *testing.T) {
	cells := []Point{{999_999, 5}, {3, 0}, {7, 999_999}}
	for _, c := range []struct {
		name   string
		cells  []Point
		errs   map[Point]error
		stored []Point
		want   bool
		calls  int64
	}{
		{"listed cells all empty", cells, map[Point]error{
			{999_999, 5}: ErrSparseTile, {3, 0}: ErrSparseTile, {7, 999_999}: ErrSparseTile,
			{}: ErrTileNotStored, // a gap cell, unlisted
		}, nil, true, 3},
		{"one listed cell stored", cells, map[Point]error{
			{999_999, 5}: ErrSparseTile, {3, 0}: ErrSparseTile,
		}, []Point{{7, 999_999}}, false, 3},
		{"none listed, (0, 0) empty", nil, map[Point]error{{}: ErrSparseTile}, nil, true, 1},
		{"none listed, built tiles", nil, map[Point]error{{}: ErrTileNotStored}, nil, false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := &listingReader{orderReader: orderReader{grid: hugeGrid, locs: map[Point]TileLocation{}, errs: c.errs},
				cells: c.cells, listed: true}
			for _, p := range c.stored {
				r.locs[p] = TileLocation{Offset: 100, Length: 100}
			}
			got := emptyLevelFindings(&Slide{r: r})
			if (len(got) == 1) != c.want || len(got) > 1 {
				t.Errorf("CheckEmptyLevel findings %+v, want %v", got, c.want)
			}
			if n := r.calls.Load(); n > c.calls {
				t.Errorf("%d TileLocation calls, want at most %d (the listed cells)", n, c.calls)
			}
		})
	}
}

// sparseGridReader is a listingReader whose unlisted cells are empty, as in
// a DICOM TILED_SPARSE level.
type sparseGridReader struct{ listingReader }

func (r *sparseGridReader) ImageTileLocation(image, level, tx, ty int) (int, int64, int64, error) {
	r.calls.Add(1)
	if l, ok := r.locs[Point{X: tx, Y: ty}]; ok {
		return l.Source, l.Offset, l.Length, nil
	}
	return 0, 0, 0, &TileError{Level: level, X: tx, Y: ty, Err: ErrSparseTile}
}

// TestCheckEmptyLevelSparseGrid: a sparse grid whose only stored tile is in
// its last row costs one TileLocation per listed cell, not one per declared
// cell (9 million here; the walk of the declared grid visited them all).
func TestCheckEmptyLevelSparseGrid(t *testing.T) {
	last := Point{X: 2999, Y: 2999}
	r := &sparseGridReader{listingReader{orderReader: orderReader{grid: Size{W: 3000, H: 3000},
		locs: map[Point]TileLocation{last: {Offset: 100, Length: 100}}}, cells: []Point{last}, listed: true}}
	if got := emptyLevelFindings(&Slide{r: r}); len(got) != 0 {
		t.Errorf("findings %+v, want none: a tile is stored", got)
	}
	if n := r.calls.Load(); n != 1 {
		t.Errorf("%d TileLocation calls, want 1 (the listed cell)", n)
	}
}

// TestCheckEmptyLevelWalksTheTable: a reader that doesn't list cells (the
// TIFF readers, whose grid is their tile table) is walked cell by cell, and
// the walk stops at the first cell that isn't empty.
func TestCheckEmptyLevelWalksTheTable(t *testing.T) {
	grid := Size{W: 4, H: 3}
	all := map[Point]error{}
	for y := 0; y < grid.H; y++ {
		for x := 0; x < grid.W; x++ {
			all[Point{X: x, Y: y}] = ErrSparseTile
		}
	}
	r := &orderReader{grid: grid, locs: map[Point]TileLocation{}, errs: all}
	if got := emptyLevelFindings(&Slide{r: r}); len(got) != 1 || got[0].Level != 0 || got[0].Severity != Warning {
		t.Errorf("all empty: findings %+v, want one Warning at level 0", got)
	}

	some := map[Point]error{{0, 0}: ErrSparseTile}
	r = &orderReader{grid: grid, locs: map[Point]TileLocation{{1, 0}: {Offset: 100, Length: 10}}, errs: some}
	if got := emptyLevelFindings(&Slide{r: r}); len(got) != 0 {
		t.Errorf("one tile stored: findings %+v, want none", got)
	}
	if n := r.calls.Load(); n != 2 {
		t.Errorf("%d TileLocation calls, want 2: the walk stops at the first stored tile", n)
	}
}
