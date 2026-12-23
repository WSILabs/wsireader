package leicascn

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// compositeLevel is the public Level impl for Leica SCN. Wraps N
// tiledRegion slots (one per main scan) plus a synthesized blank
// tile for inter-region gaps. It serves one channel of those regions:
// channel 0 of a brightfield slide, or one fluorescence channel plane.
//
// Per sealed Q4 + Q6: the composite presents the slide as one
// coherent canvas; consumers never see the discontinuous-scanning
// detail. Tile dispatch translates (x, y) to slide-local coords,
// finds the region containing that point, and reads from that
// region's IFD. Coords outside any region return the cached blank
// JPEG.
type compositeLevel struct {
	index       int
	pyrIndex    int
	size        wsireader.Size // composite/union pixel extent
	tileSize    wsireader.Size // uniform across all regions per Q5
	grid        wsireader.Size // composite tile grid (ceil(size / tileSize))
	compression wsireader.Compression
	sizeC       int
	channel     int // the channel this level serves, in [0, sizeC)
	maxTile     int // the largest stored tile with its splice prefix
	blanks      *blankTiles

	regions      []*tiledRegion
	regionBounds []regionBound // composite-pixel-space bounds for each region
}

// newCompositeLevel constructs a compositeLevel from a CompositeLevel
// (the value-typed result of ComposePyramid) plus the corresponding
// per-region tiledRegion slots, serving channel ch. blanks is the
// slide's blank-tile cache.
//
// The tile size is taken from the first region (Q5 invariant: all
// regions share tile size at any given level). The composite grid
// is ceil(size / tileSize).
func newCompositeLevel(idx, pyrIdx, ch int, cl CompositeLevel, regions []*tiledRegion, blanks *blankTiles) (*compositeLevel, error) {
	if len(regions) == 0 {
		return nil, fmt.Errorf("leicascn: compositeLevel %d has no regions", idx)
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

	gx := ceilDiv(cl.PixelSizeX, tileSize.W)
	gy := ceilDiv(cl.PixelSizeY, tileSize.H)

	maxTile := 0
	for _, r := range regions {
		if mt := r.maxTileSize(); mt > maxTile {
			maxTile = mt
		}
	}
	// Tile-snap region offsets to the nearest tile boundary (rounded
	// down). Necessary because SCN's <view offsetX/Y> values are in
	// nm and don't generally align to our composite-pixel-space tile
	// grid (e.g., Leica-2 region 0 lands at composite px Y=24427 vs
	// nearest tile boundary Y=24064 = 363 px misalignment).
	//
	// Trade-off: the region appears in the composite at most
	// (tile_size - 1) pixels earlier than its true slide-physical
	// position. For 512×512 tiles at typical 250 nm/px scanner
	// resolution, that's ≤ 128 µm worst-case position error —
	// pathology-rendering-acceptable.
	//
	// Consumers needing pixel-perfect slide positioning can use
	// Metadata.Regions to read the original nm-space (offset, size)
	// and composite themselves. Documented in docs/formats/leicascn.md.
	bounds := make([]regionBound, len(cl.Regions))
	for i, rl := range cl.Regions {
		bounds[i] = regionBound{
			OffsetX:    (rl.OffsetX / tileSize.W) * tileSize.W,
			OffsetY:    (rl.OffsetY / tileSize.H) * tileSize.H,
			PixelSizeX: rl.PixelSizeX,
			PixelSizeY: rl.PixelSizeY,
		}
	}

	return &compositeLevel{
		index:        idx,
		pyrIndex:     pyrIdx,
		size:         wsireader.Size{W: cl.PixelSizeX, H: cl.PixelSizeY},
		tileSize:     tileSize,
		grid:         wsireader.Size{W: gx, H: gy},
		compression:  wsireader.CompressionJPEG, // SCN tiles + blank tiles are always JPEG
		sizeC:        cl.SizeC,
		channel:      ch,
		maxTile:      maxTile,
		blanks:       blanks,
		regions:      regions,
		regionBounds: bounds,
	}, nil
}

func ceilDiv(a, b int) int {
	if b <= 0 {
		return 0
	}
	return (a + b - 1) / b
}

// TileMaxSize returns the largest tile Tile or TileInto returns: the
// largest stored tile with its splice prefix, or the blank tile gap cells
// get, whichever is larger. A tile size too large for a blank tile
// (maxBlankTilePixels) leaves it out: gap cells then fail to read.
func (l *compositeLevel) TileMaxSize() int {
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

// TileBodyInto reads the on-disk tile bytes at composite-space (x, y)
// of the level's channel into dst WITHOUT applying the splice prefix. For
// inter-region gap tiles, the synthesized blank JPEG is returned as
// the body — it is a complete self-contained JPEG (per v0.13 spec Q4).
//
// Specialized in v0.13.
func (l *compositeLevel) TileBodyInto(x, y int, dst []byte) (int, error) {
	if x < 0 || y < 0 || x >= l.grid.W || y >= l.grid.H {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	px := x * l.tileSize.W
	py := y * l.tileSize.H
	regionIdx := l.findRegion(px, py)
	if regionIdx < 0 {
		// Inter-region gap: blank tile IS the body (complete self-contained JPEG).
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
	rb := l.regionBounds[regionIdx]
	rx := (px - rb.OffsetX) / l.tileSize.W
	ry := (py - rb.OffsetY) / l.tileSize.H
	n, err := l.regions[regionIdx].tileBodyInto(l.channel, rx, ry, dst)
	if err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return n, nil
}

// TileBodyMaxSize returns the upper bound on body (on-disk tile) bytes:
// the max across all region body sizes, or the blank tile size —
// whichever is larger.
//
// Specialized in v0.13.
func (l *compositeLevel) TileBodyMaxSize() int {
	maxBody := 0
	for _, r := range l.regions {
		if bm := r.bodyMaxSize(); bm > maxBody {
			maxBody = bm
		}
	}
	// Blank tile is a complete self-contained JPEG; include its size.
	if bt, err := l.blank(); err == nil && len(bt) > maxBody {
		maxBody = len(bt)
	}
	return maxBody
}

// regionBound is the per-region positioning info inside the
// composite level, kept alongside the tiledRegion slice for
// O(N)-per-tile dispatch (N ≤ 4 on our fixtures; quad-tree lookup
// is YAGNI until N grows).
type regionBound struct {
	OffsetX, OffsetY       int
	PixelSizeX, PixelSizeY int
}

// findRegion returns the index in l.regions of the region containing
// composite-pixel-space coords (px, py), or -1 if no region covers
// that point.
func (l *compositeLevel) findRegion(px, py int) int {
	for i, b := range l.regionBounds {
		if px >= b.OffsetX && px < b.OffsetX+b.PixelSizeX &&
			py >= b.OffsetY && py < b.OffsetY+b.PixelSizeY {
			return i
		}
	}
	return -1
}

// Tile returns the tile bytes at composite-space (x, y) of the level's
// channel.
func (l *compositeLevel) Tile(x, y int) ([]byte, error) {
	return l.tileChannel(l.channel, x, y)
}

// TileInto writes tile bytes at composite (x, y) of the level's channel
// into dst.
func (l *compositeLevel) TileInto(x, y int, dst []byte) (int, error) {
	return l.tileIntoChannel(l.channel, x, y, dst)
}

// tileChannel returns the tile bytes at composite-space (x, y) for
// channel c. A channel outside [0, sizeC) yields errChannelOutOfRange.
func (l *compositeLevel) tileChannel(c, x, y int) ([]byte, error) {
	if c < 0 || c >= l.sizeC {
		return nil, &wsireader.TileError{
			Level: l.index, X: x, Y: y,
			Err: errChannelOutOfRange,
		}
	}
	if x < 0 || y < 0 || x >= l.grid.W || y >= l.grid.H {
		return nil, &wsireader.TileError{
			Level: l.index, X: x, Y: y,
			Err: wsireader.ErrTileOutOfBounds,
		}
	}

	px := x * l.tileSize.W
	py := y * l.tileSize.H

	regionIdx := l.findRegion(px, py)
	if regionIdx < 0 {
		// Inter-region gap: return a defensive copy of the cached
		// blank JPEG. Cheap because the cache stores the bytes once;
		// the copy is one allocation per gap-tile read.
		bt, err := l.blank()
		if err != nil {
			return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		out := make([]byte, len(bt))
		copy(out, bt)
		return out, nil
	}

	rb := l.regionBounds[regionIdx]
	rx := (px - rb.OffsetX) / l.tileSize.W
	ry := (py - rb.OffsetY) / l.tileSize.H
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
	if x < 0 || y < 0 || x >= l.grid.W || y >= l.grid.H {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	px := x * l.tileSize.W
	py := y * l.tileSize.H
	regionIdx := l.findRegion(px, py)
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
	rb := l.regionBounds[regionIdx]
	rx := (px - rb.OffsetX) / l.tileSize.W
	ry := (py - rb.OffsetY) / l.tileSize.H
	n, err := l.regions[regionIdx].TileInto(c, rx, ry, dst)
	if err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return n, nil
}

// TileReader returns an io.ReadCloser over the tile bytes. Materializes
// through Tile() (multi-region splice + blank-fill paths can't be
// expressed as contiguous file regions in general).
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
// channel) lives:
// the byte range TileBodyInto reads (#24). An inter-region gap is a blank
// wsireader builds: no location.
func (l *compositeLevel) tileLocation(x, y int) (int64, int64, error) {
	if x < 0 || y < 0 || x >= l.grid.W || y >= l.grid.H {
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	px, py := x*l.tileSize.W, y*l.tileSize.H
	regionIdx := l.findRegion(px, py)
	if regionIdx < 0 {
		return 0, 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileNotStored}
	}
	rb := l.regionBounds[regionIdx]
	r := l.regions[regionIdx]
	idx, err := r.indexOf(l.channel, (px-rb.OffsetX)/l.tileSize.W, (py-rb.OffsetY)/l.tileSize.H)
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

// storedCells lists the cells tileLocation finds a region for: for each
// region, the cells whose top-left pixel it covers and findRegion gives it
// (an earlier region wins where two overlap). The work follows the
// regions' own tile grids, which their tile tables bound: past a region's
// grid by one cell at most, so a region whose declared size outruns its
// tiles still yields the error the full walk met first.
func (l *compositeLevel) storedCells() []wsireader.Point {
	var out []wsireader.Point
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
