package leicascn

// stitchedTiler reads a slide of several regions (#152): the tiler, plus
// the compositing layout wsireader's region reads (ReadRegion,
// ReadRegionScaled, ScaledStrips, StitchedTile, thumbnails) use for a
// level whose grid is not a partition of its Size. Each region is drawn
// at its own offset at every level, without the padding of its last
// column and row of tiles, and the gaps between regions read as
// background.
//
// A slide of one region is read as a plain *tiler: it has no layout, so
// its region reads keep the regular tile grid.
//
// The layout's units are the cells of the stacked grid that hold a
// region tile, addressed by their cell (col, row): each is one stored
// tile, drawn from its top-left corner (SubtileSource is the cell itself,
// crop (0, 0)) and clipped by UnitSizeAt to the region's content. The
// MRXS layout numbers its units instead, because its units are pieces of
// stored images; here a unit is a whole tile, so its cell addresses it.
// The layout methods take a level but no plane: a slide's planes share
// their geometry, so plane 0's levels serve them all.
type stitchedTiler struct{ *tiler }

// UnwrapReader exposes the tiler, for MetadataOf.
func (s *stitchedTiler) UnwrapReader() any { return s.tiler }

// layoutLevel returns plane 0's level, or nil out of range.
func (s *stitchedTiler) layoutLevel(level int) *compositeLevel {
	if len(s.levelImpls) == 0 || level < 0 || level >= len(s.levelImpls[0]) {
		return nil
	}
	return s.levelImpls[0][level]
}

// TileOrigin returns where cell (col, row)'s tile lands in the level.
func (s *stitchedTiler) TileOrigin(level, col, row int) (x, y int, ok bool) {
	l := s.layoutLevel(level)
	if l == nil {
		return 0, 0, false
	}
	x, y, _, _, ok = l.unit(col, row)
	return x, y, ok
}

// TilesIntersecting returns the cells whose content overlaps
// [x, x+w) × [y, y+h), in draw order: the last region first, so that
// where regions overlap the first region wins.
func (s *stitchedTiler) TilesIntersecting(level, x, y, w, h int) []struct{ Col, Row int } {
	l := s.layoutLevel(level)
	if l == nil {
		return nil
	}
	return l.intersecting(x, y, w, h)
}

// StitchedSize returns the level's Size: the union of its regions.
func (s *stitchedTiler) StitchedSize(level int) (w, h int, ok bool) {
	l := s.layoutLevel(level)
	if l == nil {
		return 0, 0, false
	}
	return l.size.W, l.size.H, true
}

// UnitSize returns the level's tile size, the largest a unit can be.
func (s *stitchedTiler) UnitSize(level int) (w, h int) {
	l := s.layoutLevel(level)
	if l == nil {
		return 0, 0
	}
	return l.tileSize.W, l.tileSize.H
}

// UnitSizeAt returns the content of cell (col, row)'s tile: the whole
// tile, or less in its region's last column and row.
func (s *stitchedTiler) UnitSizeAt(level, col, row int) (w, h int) {
	l := s.layoutLevel(level)
	if l == nil {
		return 0, 0
	}
	_, _, w, h, _ = l.unit(col, row)
	return w, h
}

// SubtileSource returns the stored tile a unit comes from: the cell
// itself, drawn from its top-left corner.
func (s *stitchedTiler) SubtileSource(level, col, row int) (srcCol, srcRow, cropX, cropY int) {
	return col, row, 0, 0
}

// unit returns where cell (x, y)'s tile lands in a stitched level and the
// size of the content it draws there; ok is false for a cell holding no
// region tile. The content is the tile, less what lies past the region's
// pixel extent (the stored padding of its last column and row).
func (l *compositeLevel) unit(x, y int) (ox, oy, w, h int, ok bool) {
	r, rx, ry, err := l.cell(x, y)
	if err != nil || r < 0 {
		return 0, 0, 0, 0, false
	}
	b := l.regionBounds[r]
	tw, th := l.tileSize.W, l.tileSize.H
	w = max(0, min(tw, b.PixelSizeX-rx*tw))
	h = max(0, min(th, b.PixelSizeY-ry*th))
	return b.OffsetX + rx*tw, b.OffsetY + ry*th, w, h, true
}

// intersecting lists the cells of a stitched level whose content overlaps
// [x, x+w) × [y, y+h), the last region's first. Each region's range of
// tiles is computed from its offset, so the work follows the rectangle,
// not the number of tiles.
func (l *compositeLevel) intersecting(x, y, w, h int) []struct{ Col, Row int } {
	tw, th := l.tileSize.W, l.tileSize.H
	if w <= 0 || h <= 0 || tw <= 0 || th <= 0 {
		return nil
	}
	var out []struct{ Col, Row int }
	for r := len(l.regions) - 1; r >= 0; r-- {
		b, g := l.regionBounds[r], l.regions[r].grid
		// The region's content, no wider than its stored tiles.
		cw, ch := min(b.PixelSizeX, g.W*tw), min(b.PixelSizeY, g.H*th)
		x0, y0 := max(x, b.OffsetX), max(y, b.OffsetY)
		x1, y1 := min(x+w, b.OffsetX+cw), min(y+h, b.OffsetY+ch)
		if x0 >= x1 || y0 >= y1 {
			continue
		}
		for ty := (y0 - b.OffsetY) / th; ty <= (y1-1-b.OffsetY)/th; ty++ {
			for tx := (x0 - b.OffsetX) / tw; tx <= (x1-1-b.OffsetX)/tw; tx++ {
				out = append(out, struct{ Col, Row int }{tx, l.bandRow[r] + ty})
			}
		}
	}
	return out
}
