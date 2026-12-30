package wsireader

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"sync"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/resample"
)

// StripIterator yields horizontal strips of a slide scaled to a
// target output resolution, in the plane's native pixel format
// (Plane.Format: RGB8 for brightfield). Not safe for concurrent use; one
// goroutine drives Next() per iterator. Close may also be called from
// another goroutine, as Slide.Close does for an iterator left open.
type StripIterator struct {
	// Construction-time constants.
	slide       *Slide
	imageIdx    int
	l0Rect      image.Rectangle
	outSize     image.Point
	stripHeight int
	cfg         stripConfig
	format      decoder.PixelFormat // the plane's native format: tiles, strips and fill

	// Resolved at init.
	sourceLevel Level // chosen pyramid level
	idctScale   int   // 1, 2, 4, or 8 codec-domain downscale; 1 if none
	stripsTotal int   // ceil(outSize.Y / stripHeight)

	// Effective (codec-scaled) source geometry. When idctScale = s, decoded
	// tiles are ceil(TileSize/s) and the assembled strip intermediate lives
	// at the level resolution / s. All strip geometry (region clip, tile
	// selection, blit) runs on this virtual s-times-coarser level so the
	// unscaled blit math stays correct for scaled tiles.
	effDownsample float64
	effLevelW     int
	effLevelH     int
	effTileW      int
	effTileH      int

	// The output's mapping onto the effective level (#211): output pixel
	// (x, y) reads around source coordinate (mapX, mapY) of it, whose
	// source index 0 is effective-level pixel (baseX, baseY). Every strip
	// resamples with this one mapping, so the strips join into exactly the
	// image a single resample of the region makes, whatever their height.
	// winX is the effective-level columns every strip reads.
	mapX, mapY   resample.Axis
	baseX, baseY int
	winX0, winX1 int

	// Runtime state.
	mu        sync.Mutex
	nextStrip int // 0-based index of the next strip to yield
	closed    bool
	closeOnce sync.Once // Close's teardown; a concurrent Close waits for it

	// Internal pipeline.
	cache     *tileCache
	cancelCtx context.Context // derived from cfg.ctx + iterator's own cancel
	cancelFn  context.CancelFunc

	// Tile dispatch channel — the lookahead goroutine and Next() push
	// (tx, ty) requests; workers pop them, decode, and put into cache.
	// Never closed: workers shut down via cancelCtx (see decodeWorker),
	// so a sender can never panic on a closed channel.
	tileReqs chan tileKey

	// Worker pool wait group.
	workersDone sync.WaitGroup

	// Lookahead goroutine wait group + signal channel.
	lookaheadDone sync.WaitGroup
	advance       chan struct{} // signaled when nextStrip advances

	// layout is non-nil for readers whose tile grid is not a regular
	// spatial partition of the level (BIF stitching, opentile-go#60). When present,
	// tile selection and blit placement use TilesIntersecting + TileOrigin
	// instead of the naive tx*tileW formula.
	layout regionLayout
}

func newStripIterator(s *Slide, imageIdx int, l0Rect image.Rectangle, outSize image.Point, stripHeight int, cfg stripConfig) *StripIterator {
	it := &StripIterator{
		slide:       s,
		imageIdx:    imageIdx,
		l0Rect:      l0Rect,
		outSize:     outSize,
		stripHeight: stripHeight,
		cfg:         cfg,
		format:      s.planeFormat(imageIdx),
	}

	if outSize.X <= 0 || outSize.Y <= 0 || stripHeight <= 0 {
		it.stripsTotal = 0
		return it
	}

	it.stripsTotal = (outSize.Y + stripHeight - 1) / stripHeight

	// Select source level.
	level := s.bestLevelForRegion(imageIdx, l0Rect, outSize)
	it.sourceLevel = level

	// Select IDCT scale.
	if cfg.idctScale != 0 {
		it.idctScale = cfg.idctScale
	} else {
		it.idctScale = autoIDCTScale(level, l0Rect, outSize)
	}
	if it.idctScale == 0 {
		it.idctScale = 1
	}

	// Effective (s-times-coarser) source geometry for the scaled tiles.
	es := it.idctScale
	it.effDownsample = level.Downsample * float64(es)
	it.effLevelW = (level.Size.W + es - 1) / es
	it.effLevelH = (level.Size.H + es - 1) / es
	it.effTileW = (level.TileSize.W + es - 1) / es
	it.effTileH = (level.TileSize.H + es - 1) / es

	// The mapping (#211), each axis by the level's size over level 0's
	// (regionAxis).
	var l0Size Size
	if l0, err := s.r.Level(imageIdx, 0); err == nil {
		l0Size = l0.Size
	}
	it.mapX, it.baseX = regionAxis(l0Rect.Min.X, l0Rect.Max.X, l0Size.W, level.Size.W, es, outSize.X, level.Downsample)
	it.mapY, it.baseY = regionAxis(l0Rect.Min.Y, l0Rect.Max.Y, l0Size.H, level.Size.H, es, outSize.Y, level.Downsample)
	it.winX0, it.winX1 = it.columns()

	// Layout-aware compositing (opentile-go#60): if the reader implements regionLayout
	// (e.g. BIF, whose tile grid is not a regular spatial partition),
	// cache it for use in tilesForStrip and Next. The non-BIF formats don't
	// implement regionLayout, so they take the unchanged naive grid path.
	if rl, ok := regionLayoutOf(s.r); ok {
		it.layout = rl
	}

	// Cache size: byte-budget-derived, floored at max(workers,8) and
	// capped at the original count formula. The count formula
	// (workers × (lookahead+1) × tilesPerStripWidth) is the upper
	// bound; the byte budget shrinks it on wide levels so the C1
	// decoded-tile cache cannot balloon with slide width (v0.30).
	tilesPerStripWidth := 1
	if level.TileSize.W > 0 {
		tilesPerStripWidth = (level.Size.W + level.TileSize.W - 1) / level.TileSize.W
	}
	countFormulaCap := cfg.workers * (cfg.lookahead + 1) * tilesPerStripWidth
	if countFormulaCap < 8 {
		countFormulaCap = 8
	}
	// Per-tile bytes at the decoded (post-IDCT) resolution the workers
	// actually cache, in the plane's native format (3 bytes/px RGB8, 2
	// Gray16, 1 Gray8).
	// idctScale shrinks both dims.
	scale := it.idctScale
	if scale < 1 {
		scale = 1
	}
	bytesPerTile := int64((level.TileSize.W/scale)*(level.TileSize.H/scale)) * int64(it.format.BytesPerPixel())
	if bytesPerTile < 1 {
		bytesPerTile = 1
	}
	budget := s.readBudget
	if budget < 1 {
		budget = defaultReadMemoryBudget
	}
	cacheCapacity := stripCacheCapacity(budget, bytesPerTile, cfg.workers, countFormulaCap)
	it.cache = newTileCache(cacheCapacity)

	// Wire up cancellation.
	parentCtx := cfg.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	it.cancelCtx, it.cancelFn = context.WithCancel(parentCtx)

	// Start worker pool + lookahead.
	it.tileReqs = make(chan tileKey, cfg.workers*2)
	it.advance = make(chan struct{}, 1)

	// Slide.Close closes the iterator if the caller doesn't (#157). It
	// registers before its goroutines start, counted already, so a
	// Slide.Close running now waits for them; on a closed slide it starts
	// none, and Next returns io.ErrClosedPipe.
	it.workersDone.Add(cfg.workers)
	it.lookaheadDone.Add(1)
	if !s.trackIterator(it) {
		it.workersDone.Add(-cfg.workers)
		it.lookaheadDone.Add(-1)
		it.closed = true
		it.cancelFn()
		return it
	}

	// Start workers.
	for i := 0; i < cfg.workers; i++ {
		go it.decodeWorker()
	}

	// Start lookahead.
	go it.lookahead()

	return it
}

// Strips returns the total number of strips this iterator will yield.
func (it *StripIterator) Strips() int {
	return it.stripsTotal
}

// Next returns the next decoded strip image. Returns io.EOF when all
// strips have been consumed, and io.ErrClosedPipe after Close.
func (it *StripIterator) Next() (*decoder.Image, error) {
	it.mu.Lock()
	if it.closed {
		it.mu.Unlock()
		return nil, io.ErrClosedPipe
	}
	if it.nextStrip >= it.stripsTotal {
		it.mu.Unlock()
		return nil, io.EOF
	}
	// A cancelled context ends the iteration even when every tile this strip
	// needs is already decoded (then nothing below waits on it; #14).
	if err := it.cancelCtx.Err(); err != nil {
		it.mu.Unlock()
		return nil, err
	}
	stripIdx := it.nextStrip
	it.nextStrip++
	it.mu.Unlock()

	// Signal lookahead that consumer advanced.
	select {
	case it.advance <- struct{}{}:
	default:
	}

	// Compute output strip dimensions.
	outY0 := stripIdx * it.stripHeight
	outY1 := outY0 + it.stripHeight
	if outY1 > it.outSize.Y {
		outY1 = it.outSize.Y
	}
	stripH := outY1 - outY0
	stripImg := decoder.NewImageFormat(it.outSize.X, stripH, it.format)
	fillBackground(stripImg, it.format)

	// The effective-level pixels this strip reads (#211): what the
	// region's mapping needs for these output rows, so every kernel sees
	// the source it would in a single resample of the region. win may
	// reach past the level; those pixels stay background.
	win := it.stripWindow(outY0, outY1)
	clip := win.Intersect(image.Rect(0, 0, it.effLevelW, it.effLevelH))
	if clip.Empty() {
		// Entirely out of bounds; strip stays all background.
		return stripImg, nil
	}
	cx0, cy0, cx1, cy1 := clip.Min.X, clip.Min.Y, clip.Max.X, clip.Max.Y

	// The source window, at the EFFECTIVE (codec-scaled) level resolution:
	// tiles are blitted into it, then it is resampled to the strip.
	intermediate := decoder.NewImageFormat(win.Dx(), win.Dy(), it.format)
	fillBackground(intermediate, it.format)

	tileW := it.effTileW
	tileH := it.effTileH

	// blitOneTile is the shared blit helper used by both the naive and
	// layout-aware tile loop below. (cropX,cropY,unitW,unitH) select a sub-region
	// of the decoded tile to blit — for the openslide subtile model (BIF reduced
	// levels), where one stored tile is decomposed into per-frame subtiles. A
	// unitW < 0 means "whole tile" (crop ignored): the legacy/naive behavior.
	blitOneTile := func(k tileKey, tileLevelX, tileLevelY, cropX, cropY, unitW, unitH int) error {
		// Reserve-AND-pin atomically (reserveOrAcquire) so the entry can't be
		// evicted between here and waitGet/blit; release once we're done with
		// it. If newly reserved, hand the request to a worker. tileReqs is never
		// closed (workers exit via cancelCtx), so this send never races a close.
		created := it.cache.reserveOrAcquire(k)
		defer it.cache.release(k)
		if created {
			select {
			case it.tileReqs <- k:
			case <-it.cancelCtx.Done():
				return it.cancelCtx.Err()
			}
		}
		tileImg, err, _ := it.cache.waitGet(k, it.cancelCtx)
		if errors.Is(err, ErrSparseTile) {
			return nil // empty cell: background; intermediate is already filled
		}
		if err != nil {
			return fmt.Errorf("wsireader: ScaledStrips: decode tile (%d,%d) at level %d: %w", k.tx, k.ty, it.sourceLevel.Index, err)
		}
		if tileImg == nil {
			if err := it.cancelCtx.Err(); err != nil {
				return err
			}
			return fmt.Errorf("wsireader: ScaledStrips: tile (%d,%d) missing from cache", k.tx, k.ty)
		}
		// The compositing unit occupies [tileLevelX, tileLevelX+unitW) in the
		// effective domain. For whole tiles (unitW < 0) that's the decoded tile;
		// for subtiles it's the subtile's footprint and the source pixels start at
		// the (cropX,cropY) quadrant within the decoded tile.
		uw, uh := unitW, unitH
		if uw < 0 {
			uw, uh, cropX, cropY = tileImg.Width, tileImg.Height, 0, 0
		}
		ax0 := maxInt(tileLevelX, cx0)
		ay0 := maxInt(tileLevelY, cy0)
		// Clip to the decoded pixels too: a subtile unit may extend past its
		// source tile's edge (the unit size is rounded up, opentile-go#137).
		ax1 := minInt(minInt(tileLevelX+uw, cx1), tileLevelX+tileImg.Width-cropX)
		ay1 := minInt(minInt(tileLevelY+uh, cy1), tileLevelY+tileImg.Height-cropY)
		if ax0 >= ax1 || ay0 >= ay1 {
			return nil
		}
		return blitInto(tileImg, cropX+(ax0-tileLevelX), cropY+(ay0-tileLevelY), ax1-ax0, ay1-ay0,
			intermediate, ax0-win.Min.X, ay0-win.Min.Y)
	}

	// Layout-aware tile iteration (opentile-go#60): for readers with a non-regular tile
	// grid (BIF), use TilesIntersecting + TileOrigin rather than the naive
	// txMin..txMax grid. The effective-domain strip region must be converted
	// back to level coordinates (× idctScale) for the regionLayout query, and
	// each tile's level-resolution origin is divided by idctScale to land in
	// the effective domain for blitting.
	if rl := it.layout; rl != nil {
		es := it.idctScale
		if es < 1 {
			es = 1
		}
		sub, isSub := rl.(subtileLayout)
		lvlX0, lvlY0 := cx0*es, cy0*es
		lvlW, lvlH := (cx1-cx0)*es, (cy1-cy0)*es
		for _, tp := range rl.TilesIntersecting(it.sourceLevel.Index, lvlX0, lvlY0, lvlW, lvlH) {
			lx, ly, ok := rl.TileOrigin(it.sourceLevel.Index, tp.Col, tp.Row)
			if !ok {
				continue
			}
			// Scale down the level-resolution origin to the effective domain.
			effX := lx / es
			effY := ly / es
			if isSub {
				// Subtile model (BIF reduced levels): decode the SOURCE stored
				// tile and blit only this frame's quadrant, sized to the subtile
				// (all in the effective/idct-scaled domain).
				sc, sr, cropX, cropY := sub.SubtileSource(it.sourceLevel.Index, tp.Col, tp.Row)
				uw, uh := sub.UnitSize(it.sourceLevel.Index)
				if sizer, ok := rl.(unitSizer); ok { // per-unit sizes (MIRAX pieces)
					uw, uh = sizer.UnitSizeAt(it.sourceLevel.Index, tp.Col, tp.Row)
				}
				// Round the unit up so scaled units still meet (opentile-go#137); blitOneTile
				// clips the overhang to the decoded tile.
				if err := blitOneTile(tileKey{tx: sc, ty: sr}, effX, effY, cropX/es, cropY/es, ceilDiv(uw, es), ceilDiv(uh, es)); err != nil {
					return nil, err
				}
				continue
			}
			if err := blitOneTile(tileKey{tx: tp.Col, ty: tp.Row}, effX, effY, 0, 0, -1, -1); err != nil {
				return nil, err
			}
		}
	} else {
		txMin := cx0 / tileW
		tyMin := cy0 / tileH
		txMax := (cx1 - 1) / tileW
		tyMax := (cy1 - 1) / tileH
		for ty := tyMin; ty <= tyMax; ty++ {
			for tx := txMin; tx <= txMax; tx++ {
				if err := blitOneTile(tileKey{tx: tx, ty: ty}, tx*tileW, ty*tileH, 0, 0, -1, -1); err != nil {
					return nil, err
				}
			}
		}
	}

	if it.isIdentity() {
		// Output pixel (x, y) is source pixel (x, y) of the strip's region,
		// and win is exactly the strip's rows: the gathered pixels are the
		// strip, whatever the kernel (#14).
		return intermediate, nil
	}

	// Resample the window into the strip, placed in the whole output.
	if err := it.cancelCtx.Err(); err != nil {
		return nil, err
	}
	part := resample.Part{
		X: it.mapX, Y: it.mapY,
		SrcX: win.Min.X - it.baseX, SrcY: win.Min.Y - it.baseY,
		DstY: outY0,
	}
	if err := resample.PartIntoContext(it.cancelCtx, intermediate, stripImg, it.cfg.kernel, part); err != nil {
		return nil, fmt.Errorf("wsireader: ScaledStrips: resample: %w", err)
	}
	return stripImg, nil
}

// columns is the effective-level columns [x0, x1) every strip reads: the
// region's columns at identity, else what the mapping needs for the whole
// output width with the iterator's kernel.
func (it *StripIterator) columns() (x0, x1 int) {
	if it.isIdentity() {
		return it.baseX, it.baseX + it.outSize.X
	}
	lo, hi, err := it.mapX.Needs(it.cfg.kernel, 0, it.outSize.X)
	if err != nil {
		return 0, 0 // an empty region: nothing to read
	}
	return it.baseX + lo, it.baseX + hi
}

// stripWindow is the effective-level pixels output rows [outY0, outY1)
// read (#211). Next gathers them, and the lookahead prefetches their
// tiles. Empty when the region is: then nothing is read.
func (it *StripIterator) stripWindow(outY0, outY1 int) image.Rectangle {
	if it.winX0 >= it.winX1 {
		return image.Rectangle{}
	}
	if it.isIdentity() {
		return image.Rect(it.winX0, it.baseY+outY0, it.winX1, it.baseY+outY1)
	}
	lo, hi, err := it.mapY.Needs(it.cfg.kernel, outY0, outY1)
	if err != nil {
		return image.Rectangle{}
	}
	return image.Rect(it.winX0, it.baseY+lo, it.winX1, it.baseY+hi)
}

// isIdentity reports whether the output is the source at scale 1: read from
// level 0 without codec scaling, at the region's own size.
func (it *StripIterator) isIdentity() bool {
	return it.effDownsample == 1 && it.outSize.X == it.l0Rect.Dx() && it.outSize.Y == it.l0Rect.Dy()
}

// Close releases the iterator's workers + cache, and returns once the
// workers have stopped. Safe to call multiple times, and from
// Slide.Close, which closes an iterator left open (#157): a Close
// running alongside another waits for it.
func (it *StripIterator) Close() error {
	it.closeOnce.Do(func() {
		it.mu.Lock()
		it.closed = true
		if it.cancelFn != nil {
			it.cancelFn()
		}
		// Signal lookahead to wake so it can observe closed.
		select {
		case it.advance <- struct{}{}:
		default:
		}
		it.mu.Unlock()
		// Wake a lookahead waiting for cache room: with the workers gone,
		// nothing else would.
		if it.cache != nil {
			it.cache.shutdown()
		}

		it.lookaheadDone.Wait()
		it.workersDone.Wait()

		if it.cache != nil {
			it.cache.close()
		}
		it.slide.untrackIterator(it)
	})
	return nil
}
