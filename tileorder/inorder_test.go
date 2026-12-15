package tileorder

import (
	"math/rand"
	"sort"
	"testing"
)

var all = []OrderStrategy{RowMajor, ColumnMajor, HilbertCurve, Morton}

// emit lists every tile of a W×H grid in s's order.
func emit(s OrderStrategy, W, H uint32) []Tile {
	out := make([]Tile, W*H)
	for i := uint32(0); i < W*H; i++ {
		x, y := s.IndexToXY(i, W, H)
		out[i] = Tile{x, y}
	}
	return out
}

// The key InOrder uses must order tiles exactly as Index does, on every
// grid shape, or detection and writing would disagree.
func TestKeyOrderEqualsIndexOrder(t *testing.T) {
	for _, s := range all {
		k := s.(keyer)
		for _, d := range [][2]uint32{{1, 1}, {2, 2}, {3, 5}, {7, 11}, {16, 16}, {15, 17}, {24, 21}, {100, 3}} {
			W, H := d[0], d[1]
			tiles := emit(s, W, H)
			if !sort.SliceIsSorted(tiles, func(i, j int) bool {
				return k.key(tiles[i].X, tiles[i].Y, W, H) < k.key(tiles[j].X, tiles[j].Y, W, H)
			}) {
				t.Errorf("%s %dx%d: key order differs from Index order", s.Name(), W, H)
			}
		}
	}
}

func TestInOrder(t *testing.T) {
	const W, H = 13, 9
	for _, s := range all {
		tiles := emit(s, W, H)
		if !InOrder(s, W, H, tiles) {
			t.Errorf("%s: its own order not InOrder", s.Name())
		}
		// Sparse: drop a random third; still in order.
		r := rand.New(rand.NewSource(1))
		var sparse []Tile
		for _, tl := range tiles {
			if r.Intn(3) != 0 {
				sparse = append(sparse, tl)
			}
		}
		if !InOrder(s, W, H, sparse) {
			t.Errorf("%s: sparse subsequence not InOrder", s.Name())
		}
		// Swap two neighbors: no longer in order.
		bad := append([]Tile(nil), tiles...)
		bad[5], bad[6] = bad[6], bad[5]
		if InOrder(s, W, H, bad) {
			t.Errorf("%s: swapped sequence reported InOrder", s.Name())
		}
		// Every other strategy rejects this full-grid order.
		for _, o := range all {
			if o != s && InOrder(o, W, H, tiles) {
				t.Errorf("%s order also InOrder for %s on %dx%d", s.Name(), o.Name(), W, H)
			}
		}
	}
	if !InOrder(Morton, W, H, nil) || !InOrder(Morton, W, H, []Tile{{3, 3}}) {
		t.Error("fewer than two tiles must be in every order")
	}
}

// A strategy from outside the package (no key) falls back to Index.
type reversed struct{}

func (reversed) Name() string { return "reversed" }
func (reversed) Index(x, y, W, H uint32) uint32 {
	return W*H - 1 - (y*W + x)
}
func (reversed) IndexToXY(i, W, H uint32) (uint32, uint32) {
	i = W*H - 1 - i
	return i % W, i / W
}

func TestInOrderForeignStrategy(t *testing.T) {
	tiles := emit(reversed{}, 5, 4)
	if !InOrder(reversed{}, 5, 4, tiles) || InOrder(RowMajor, 5, 4, tiles) {
		t.Error("foreign strategy: wrong InOrder result")
	}
}
