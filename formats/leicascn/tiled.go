package leicascn

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"
	"sort"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// compositeLevel is the public Level impl for Leica SCN. Wraps N
// tiledRegion slots (one per main scan) and serves one channel of them:
// channel 0 of a brightfield slide, or one fluorescence channel plane.
//
// A slide of one region has the grid ceil(Size / TileSize): the region
// sits at (0, 0), and a cell it doesn't cover (Size comes from the nm
// extents and can round wider than the region) reads as a synthesized
// blank tile.
//
// A slide of several regions is stitched (#152), the way BIF and MRXS
// levels are: Size is the union of the regions, but the grid stacks the
// regions' own tile grids, one band of rows per region in region order,
// so every stored tile is served byte for byte and no two regions share
// a cell. A cell of a band past its region's width holds no tile
// (ErrSparseTile). Region reads place each region at its own offset
// through the compositing layout (stitched.go); the gaps between regions
// read as background.
type compositeLevel struct {
	index       int
	pyrIndex    int
	size        wsireader.Size // composite/union pixel extent
	tileSize    wsireader.Size // uniform across all regions per Q5
	grid        wsireader.Size // one region: ceil(size / tileSize); several: the stacked bands
	compression wsireader.Compression
	sizeC       int
	channel     int // the channel this level serves, in [0, sizeC)
	maxTile     int // the largest stored tile with its splice prefix
	blanks      *blankTiles

	regions      []*tiledRegion
	regionBounds []regionBound // each region's place in the level

	// stitched is set when the level has several regions. bandRow[r] is
	// the first row of region r's band in the stacked grid.
	stitched bool
	bandRow  []int
}

// newCompositeLevel constructs a compositeLevel from a CompositeLevel
// (the value-typed result of ComposePyramid) plus the corresponding
// per-region tiledRegion slots, serving channel ch. blanks is the
// slide's blank-tile cache.
//
// The tile size is taken from the first region (Q5 invariant: all
// regions share tile size at any given level). One region gets the
// grid ceil(size / tileSize); several get the stacked grid (see
// compositeLevel).
func newCompositeLevel(idx, pyrIdx, ch int, cl CompositeLevel, regions []*tiledRegion, blanks *blankTiles) (*compositeLevel, error) {
	if len(regions) == 0 {
		return nil, fmt.Errorf("leicascn: compositeLevel %d has no regions", idx)
	}
	if len(regions) != len(cl.Regions) {
		return nil, fmt.Errorf("leicascn: compositeLevel %d has %d regions for %d region levels", idx, len(regions), len(cl.Regions))
	}
	if ch < 0 || ch >= cl.SizeC {
		return nil, fmt.Errorf("leicascn: compositeLevel %d channel %d of %d: %w", idx, ch, cl.SizeC, errChannelOutOfRange)
	}
	tileSize := regions[0].tileSize
	for i, r := range regions[1:] {
		if r.tileSize != tileSize {
			return nil, fmt.Errorf("leicascn: composite L%d region %d tileSize %v != region 0 %v",
				idx, i+1, r.tileSize, tileSize)
		}
	}

	maxTile := 0
	for _, r := range regions {
		if mt := r.maxTileSize(); mt > maxTile {
			maxTile = mt
		}
	}
	// Each region at its offset from ComposePyramid: the <view offsetX/Y>
	// (nm) at the level's resolution, rounded. A slide of one region has
	// it at (0, 0).
	bounds := make([]regionBound, len(cl.Regions))
	for i, rl := range cl.Regions {
		bounds[i] = regionBound{
			OffsetX:    rl.OffsetX,
			OffsetY:    rl.OffsetY,
			PixelSizeX: rl.PixelSizeX,
			PixelSizeY: rl.PixelSizeY,
		}
	}

	l := &compositeLevel{
		index:        idx,
		pyrIndex:     pyrIdx,
		size:         wsireader.Size{W: cl.PixelSizeX, H: cl.PixelSizeY},
		tileSize:     tileSize,
		grid:         wsireader.Size{W: ceilDiv(cl.PixelSizeX, tileSize.W), H: ceilDiv(cl.PixelSizeY, tileSize.H)},
		compression:  wsireader.CompressionJPEG, // SCN tiles + blank tiles are always JPEG
		sizeC:        cl.SizeC,
		channel:      ch,
		maxTile:      maxTile,
		blanks:       blanks,
		regions:      regions,
		regionBounds: bounds,
	}
	if len(regions) > 1 {
		// The stacked grid: as wide as the widest region, as tall as all
		// of them. Each region's grid comes from its tile table, which the
		// file bounds.
		l.stitched = true
		l.bandRow = make([]int, len(regions))
		l.grid = wsireader.Size{}
		for i, r := range regions {
			l.bandRow[i] = l.grid.H
			l.grid.W = max(l.grid.W, r.grid.W)
			l.grid.H += r.grid.H
		}
	}
	return l, nil
}

func ceilDiv(a, b int) int {
	if b <= 0 {
		return 0
	}
	return (a + b - 1) / b
}

// TileMaxSize returns the largest tile Tile or TileInto returns: the
// largest stored tile with its splice prefix, or, on a level of one
// region, the blank tile its gap cells get, whichever is larger. A tile
// size too large for a blank tile (maxBlankTilePixels) leaves it out: gap
// cells then fail to read. A stitched level has no blank tile.
func (l *compositeLevel) TileMaxSize() int {
	if l.stitched {
		return l.maxTile
	}
	if bt, err := l.blank(); err == nil && len(bt) > l.maxTile {
		return len(bt)
	}
	return l.maxTile
}

// blank returns the level's blank tile, the bytes gap cells read as.
func (l *compositeLevel) blank() ([]byte, error) {
	return l.blanks.get(l.tileSize.W, l.tileSize.H)
}

// TilePrefix returns the per-level splice prefix shared by all regions
// (verified in v0.11 sealed Q5: all channels/regions at a level share
// the same JPEGTables). Returns nil if no regions exist or the first
// region carries no shared tables.
//
// Returns a defensive copy — caller may mutate the returned slice.
//
// Specialized in v0.13.
func (l *compositeLevel) TilePrefix() []byte {
	if len(l.regions) == 0 {
		return nil
	}
	first := l.regions[0]
	if l.channel >= len(first.perChannel) {
		return nil
	}
	sp := first.perChannel[l.channel].splicePrefix
	if len(sp) == 0 {
		return nil
	}
	out := make([]byte, len(sp))
	copy(out, sp)
	return out
}

// cell maps cell (x, y) of the level's grid to the region tile it holds:
// the region's index and the tile's coordinates in the region's own grid.
// On a level of one region, a cell the region doesn't cover yields region
// -1, a blank tile. On a stitched level, a cell of a band past its
// region's width is ErrSparseTile. Outside the grid is ErrTileOutOfBounds.
func (l *compositeLevel) cell(x, y int) (region, rx, ry int, err error) {
	if x < 0 || y < 0 || x >= l.grid.W || y >= l.grid.H {
		return 0, 0, 0, wsireader.ErrTileOutOfBounds
	}
	if l.stitched {
		// The band holding row y: the first whose end is past it (bands
		// are in row order; an empty one ends where it starts).
		r := sort.Search(len(l.regions), func(i int) bool { return l.bandRow[i]+l.regions[i].grid.H > y })
		if x >= l.regions[r].grid.W {
			return 0, 0, 0, wsireader.ErrSparseTile
		}
		return r, x, y - l.bandRow[r], nil
	}
	px, py := x*l.tileSize.W, y*l.tileSize.H
	r := l.findRegion(px, py)
	if r < 0 {
		return -1, 0, 0, nil
	}
	rb := l.regionBounds[r]
	return r, (px - rb.OffsetX) / l.tileSize.W, (py - rb.OffsetY) / l.tileSize.H, nil
}

// TileBodyInto reads the on-disk tile bytes at (x, y) of the level's
// channel into dst WITHOUT applying the splice prefix. For a gap cell of a
// level of one region, the synthesized blank JPEG is returned as the body
// — it is a complete self-contained JPEG (per v0.13 spec Q4).
//
// Specialized in v0.13.
func (l *compositeLevel) TileBodyInto(x, y int, dst []byte) (int, error) {
	regionIdx, rx, ry, err := l.cell(x, y)
	if err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	if regionIdx < 0 {
		// Gap: blank tile IS the body (complete self-contained JPEG).
		bt, err := l.blank()
		if err != nil {
			return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		if len(dst) < len(bt) {
			return 0, io.ErrShortBuffer
		}
		copy(dst, bt)
		return len(bt), nil
	}
	n, err := l.regions[regionIdx].tileBodyInto(l.channel, rx, ry, dst)
	if err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return n, nil
}

// TileBodyMaxSize returns the upper bound on body (on-disk tile) bytes:
// the max across all region body sizes, or, on a level of one region,
// the blank tile size — whichever is larger.
//
// Specialized in v0.13.
func (l *compositeLevel) TileBodyMaxSize() int {
	maxBody := 0
	for _, r := range l.regions {
		if bm := r.bodyMaxSize(); bm > maxBody {
			maxBody = bm
		}
	}
	if l.stitched {
		return maxBody
	}
	// Blank tile is a complete self-contained JPEG; include its size.
	if bt, err := l.blank(); err == nil && len(bt) > maxBody {
		maxBody = len(bt)
	}
	return maxBody
}

// regionBound is one region's place in the level: its offset and pixel
// extent, in level pixels.
type regionBound struct {
	OffsetX, OffsetY       int
	PixelSizeX, PixelSizeY int
}

// findRegion returns the index in l.regions of the region containing
// level-pixel coords (px, py), or -1 if no region covers that point.
// Used on a level of one region.
func (l *compositeLevel) findRegion(px, py int) int {
	for i, b := range l.regionBounds {
		if px >= b.OffsetX && px < b.OffsetX+b.PixelSizeX &&
			py >= b.OffsetY && py < b.OffsetY+b.PixelSizeY {
			return i
		}
	}
	return -1
}

// Tile returns the tile bytes at (x, y) of the level's channel.
func (l *compositeLevel) Tile(x, y int) ([]byte, error) {
	return l.tileChannel(l.channel, x, y)
}

// TileInto writes tile bytes at (x, y) of the level's channel into dst.
func (l *compositeLevel) TileInto(x, y int, dst []byte) (int, error) {
	return l.tileIntoChannel(l.channel, x, y, dst)
}

// tileChannel returns the tile bytes at (x, y) for channel c. A channel
// outside [0, sizeC) yields errChannelOutOfRange.
func (l *compositeLevel) tileChannel(c, x, y int) ([]byte, error) {
	if c < 0 || c >= l.sizeC {
		return nil, &wsireader.TileError{
			Level: l.index, X: x, Y: y,
			Err: errChannelOutOfRange,
		}
	}
	regionIdx, rx, ry, err := l.cell(x, y)
	if err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	if regionIdx < 0 {
		// Gap: return a defensive copy of the cached blank JPEG. Cheap
		// because the cache stores the bytes once; the copy is one
		// allocation per gap-tile read.
		bt, err := l.blank()
		if err != nil {
			return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		out := make([]byte, len(bt))
		copy(out, bt)
		return out, nil
	}
	b, err := l.regions[regionIdx].Tile(c, rx, ry)
	if err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return b, nil
}

func (l *compositeLevel) tileIntoChannel(c, x, y int, dst []byte) (int, error) {
	if c < 0 || c >= l.sizeC {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: errChannelOutOfRange}
	}
	regionIdx, rx, ry, err := l.cell(x, y)
	if err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	if regionIdx < 0 {
		bt, err := l.blank()
		if err != nil {
			return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		if len(dst) < len(bt) {
			return 0, io.ErrShortBuffer
		}
		copy(dst, bt)
		return len(bt), nil
	}
	n, err := l.regions[regionIdx].TileInto(c, rx, ry, dst)
	if err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return n, nil
}

// TileReader returns an io.ReadCloser over the tile bytes. Materializes
// through Tile() (the splice and blank-fill paths can't be expressed as
// contiguous file regions in general).
func (l *compositeLevel) TileReader(x, y int) (io.ReadCloser, error) {
	b, err := l.Tile(x, y)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// Tiles iterates all (x, y) in row-major order of the level's channel.
func (l *compositeLevel) Tiles(ctx context.Context) iter.Seq2[wsireader.Point, wsireader.TileResult] {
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

// warm pre-faults the page-cache pages backing every region's tile data
// of the level's channel.
func (l *compositeLevel) warm() error {
	for _, r := range l.regions {
		if err := r.warm(l.channel); err != nil {
			return err
		}
	}
	return nil
}

// tileLocation reports where tile (x, y)'s stored body (the level's
// channel) lives: the byte range TileBodyInto reads (#24). A gap cell of a
// level of one region is a blank wsireader builds: no location. A cell of
// a stitched level that holds no tile is ErrSparseTile, as for Tile.
func (l *compositeLevel) tileLocation(x, y int) (int64, int64, error) {
	regionIdx, rx, ry, err := l.cell(x, y)
	if err != nil {
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	if regionIdx < 0 {
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileNotStored}
	}
	r := l.regions[regionIdx]
	idx, err := r.indexOf(l.channel, rx, ry)
	if err != nil {
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	cd := &r.perChannel[l.channel]
	off, n, err := tiff.Location(r.fileSize, cd.offsets[idx], cd.counts[idx])
	if err != nil {
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return off, n, nil
}

// storedCells lists the cells tileLocation finds a region tile for.
//
// On a stitched level these are each band's cells within its region's
// width: every entry of the regions' tile tables, which the file bounds.
//
// On a level of one region, the cells whose top-left pixel the region
// covers. The work follows the region's own tile grid, which its tile
// table bounds: past it by one cell at most, so a region whose declared
// size outruns its tiles still yields the error the full walk met first.
func (l *compositeLevel) storedCells() []wsireader.Point {
	var out []wsireader.Point
	if l.stitched {
		for i, r := range l.regions {
			for y := 0; y < r.grid.H; y++ {
				for x := 0; x < r.grid.W; x++ {
					out = append(out, wsireader.Point{X: x, Y: l.bandRow[i] + y})
				}
			}
		}
		return out
	}
	tw, th := l.tileSize.W, l.tileSize.H
	for i, b := range l.regionBounds {
		if tw <= 0 || th <= 0 || b.PixelSizeX <= 0 || b.PixelSizeY <= 0 {
			continue
		}
		x0, y0 := max((b.OffsetX+tw-1)/tw, 0), max((b.OffsetY+th-1)/th, 0)
		rg := l.regions[i].grid
		x1 := min((b.OffsetX+b.PixelSizeX-1)/tw, l.grid.W-1, x0+rg.W)
		y1 := min((b.OffsetY+b.PixelSizeY-1)/th, l.grid.H-1, y0+rg.H)
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				if l.findRegion(x*tw, y*th) == i {
					out = append(out, wsireader.Point{X: x, Y: y})
				}
			}
		}
	}
	return out
}
