package tileorder

// keyer is implemented by the package's strategies: a sort key whose
// order on a grid equals the order of Index, computed without building
// (and caching) the per-grid rank tables. Hilbert and Morton keys are the
// enclosing power-of-two curve index, whose rank is Index.
type keyer interface {
	key(x, y, tilesX, tilesY uint32) uint64
}

// Tile is a grid position, for InOrder.
type Tile struct{ X, Y uint32 }

// InOrder reports whether tiles, listed in the order a file stores them,
// follow s on a tilesX × tilesY grid: each tile's index is greater than
// the one before it. Tiles may be missing (a sparse level), so the indices
// need only increase, not be consecutive. Fewer than two tiles are in
// every order.
//
// For the package's own strategies InOrder builds no per-grid tables, so
// it is cheap on large grids and leaves nothing cached.
func InOrder(s OrderStrategy, tilesX, tilesY uint32, tiles []Tile) bool {
	k, ok := s.(keyer)
	key := func(t Tile) uint64 {
		if ok {
			return k.key(t.X, t.Y, tilesX, tilesY)
		}
		return uint64(s.Index(t.X, t.Y, tilesX, tilesY))
	}
	for i := 1; i < len(tiles); i++ {
		if key(tiles[i]) <= key(tiles[i-1]) {
			return false
		}
	}
	return true
}
