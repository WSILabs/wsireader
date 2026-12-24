package wsireader

import (
	"errors"
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
)

// compositeStitchedLoop blits every regionLayout tile intersecting the clipped
// rectangle [x0,y0,x1,y1) into dst, which represents the stitched-space
// rectangle whose top-left is (regionX, regionY) and whose extent is dst's
// dimensions. fetch returns the decoded raw tile for (col,row); callers supply
// either a fresh-decode-into-scratch fetch (ReadRegion) or a cache-backed fetch
// (StitchedTile). dst must already be background-initialized by the caller
// (fillBackground).
//
// Shared by imageReadRegionImpl and imageStitchedTile so the two compositing
// paths cannot drift.
func compositeStitchedLoop(rl regionLayout, level, regionX, regionY, x0, y0, x1, y1, tileW, tileH int, dst *decoder.Image, fetch func(col, row int) (*decoder.Image, error)) error {
	// Subtile layouts (BIF reduced levels) decompose each stored tile into
	// per-L0-frame subtiles. The compositing unit is then the subtile (smaller
	// than the stored tile), the source is a different (lower-res) tile, and the
	// blit reads from the source-tile's crop quadrant. Whole-tile layouts use
	// the stored tile directly (unit == tile, crop == 0).
	uw, uh := tileW, tileH
	sub, isSub := rl.(subtileLayout)
	if isSub {
		uw, uh = sub.UnitSize(level)
	}
	for _, tp := range rl.TilesIntersecting(level, x0, y0, x1-x0, y1-y0) {
		tileX, tileY, ok := rl.TileOrigin(level, tp.Col, tp.Row)
		if !ok {
			continue
		}
		ix0 := maxInt(tileX, x0)
		iy0 := maxInt(tileY, y0)
		ix1 := minInt(tileX+uw, x1)
		iy1 := minInt(tileY+uh, y1)
		if ix0 >= ix1 || iy0 >= iy1 {
			continue
		}
		srcCol, srcRow, cropX, cropY := tp.Col, tp.Row, 0, 0
		if isSub {
			srcCol, srcRow, cropX, cropY = sub.SubtileSource(level, tp.Col, tp.Row)
		}
		if sizer, ok := rl.(unitSizer); ok {
			w, h := sizer.UnitSizeAt(level, tp.Col, tp.Row)
			ix1 = minInt(ix1, tileX+w)
			iy1 = minInt(iy1, tileY+h)
		}
		src, err := fetch(srcCol, srcRow)
		if errors.Is(err, ErrSparseTile) {
			// An empty stored tile (a TIFF entry with offset and byte count 0,
			// #138) has no pixels: dst keeps its background there, as the
			// regular grid path and ScaledStrips draw it. BIF and MRXS list no
			// empty unit; a multi-region Leica SCN lists every tile of its
			// regions (#152).
			continue
		}
		if err != nil {
			return err
		}
		// A subtile unit may extend past its source tile's edge (the unit size is
		// rounded up, opentile-go#137); clip to the decoded pixels.
		ix1 = minInt(ix1, tileX+src.Width-cropX)
		iy1 = minInt(iy1, tileY+src.Height-cropY)
		if ix0 >= ix1 || iy0 >= iy1 {
			continue
		}
		if err := blitInto(src, cropX+(ix0-tileX), cropY+(iy0-tileY), ix1-ix0, iy1-iy0, dst, ix0-regionX, iy0-regionY); err != nil {
			return fmt.Errorf("wsireader: tile (%d,%d): %w", srcCol, srcRow, err)
		}
	}
	return nil
}

// minFrameCacheBytes floors the display-tile cache so a small or unset memory
// budget still retains a few source frames for the decode-once-blit-many win.
const minFrameCacheBytes = 64 << 20 // 64 MiB

// frameCacheFor lazily creates the per-Slide decoded-frame cache, sized from
// readBudget (floored at minFrameCacheBytes). Guarded by handlesMu.
func (s *Slide) frameCacheFor() *decodedFrameCache {
	s.handlesMu.Lock()
	defer s.handlesMu.Unlock()
	if s.frameCache == nil {
		budget := s.readBudget
		if budget < minFrameCacheBytes {
			budget = minFrameCacheBytes
		}
		s.frameCache = newDecodedFrameCache(budget)
	}
	return s.frameCache
}

// imageStitchedTile returns a clean, non-overlapping display tile from the
// canonical grid ceil(Size/TileSize). For readers that expose the regionLayout
// capability (overlapping formats such as stitched BIF) it composites the
// stitched-space rectangle [tx*TileW, ty*TileH, TileW, TileH] from the
// per-Slide decoded-frame cache. For every other reader it is exactly
// imageDecodedTile, so callers can use StitchedTile uniformly across formats.
//
// Scale > 1 is unsupported on overlapping levels (use ScaledStrips /
// ReadRegionScaled for scaled traversal); it returns decoder.ErrUnsupportedScale.
func (s *Slide) imageStitchedTile(image, level, tx, ty int, opts ...DecodeOption) (*decoder.Image, error) {
	if _, ok := regionLayoutOf(s.r); !ok {
		return s.imageDecodedTile(image, level, tx, ty, opts...)
	}
	lvl, err := s.r.Level(image, level)
	if err != nil {
		return nil, err
	}
	dst := decoder.NewImageFormat(lvl.TileSize.W, lvl.TileSize.H, s.readConfig(image, opts).format)
	if err := s.imageStitchedTileInto(image, level, tx, ty, dst, opts...); err != nil {
		return nil, err
	}
	return dst, nil
}

// imageStitchedTileInto is the allocation-free form of imageStitchedTile: it
// composites the display tile (tx,ty) into the caller-provided dst, which must
// be exactly the level's TileSize. dst is filled with the plane's background
// before compositing (overlaps/gaps and out-of-hull remainders stay
// background: white on an RGB plane, 0 on a single-sample plane). The cache,
// scale, and no-layout-delegation semantics are identical to
// imageStitchedTile; the composite is done in dst's own pixel format.
func (s *Slide) imageStitchedTileInto(image, level, tx, ty int, dst *decoder.Image, opts ...DecodeOption) error {
	if dst == nil {
		return fmt.Errorf("wsireader: StitchedTileInto: dst is nil")
	}
	rl, ok := regionLayoutOf(s.r)
	if !ok {
		return s.imageDecodedTileInto(image, level, tx, ty, dst, opts...)
	}
	lvl, err := s.r.Level(image, level)
	if err != nil {
		return err
	}
	if applyDecodeOptions(opts).scale > 1 {
		return decoder.ErrUnsupportedScale
	}
	// The display tile size is dst's own dimensions — the composite is
	// region-based, so a viewer can render uniform/square display tiles even
	// when the level stores non-square tiles (legacy BIF is 1024×1360). The
	// SOURCE compositing unit stays the level's TileSize (the frame cache is
	// keyed on stored-tile coords); only the output rectangle follows dst.
	dispW, dispH := dst.Width, dst.Height
	if dispW <= 0 || dispH <= 0 {
		return fmt.Errorf("wsireader: StitchedTileInto: dst is %dx%d", dispW, dispH)
	}
	x0, y0 := tx*dispW, ty*dispH
	x1, y1 := x0+dispW, y0+dispH
	if sw, sh, ok := rl.StitchedSize(level); ok {
		if x1 > sw {
			x1 = sw
		}
		if y1 > sh {
			y1 = sh
		}
	}
	fillBackground(dst, s.planeFormat(image))
	if x0 >= x1 || y0 >= y1 {
		return nil // fully outside the stitched hull → background tile
	}
	return compositeStitchedLoop(rl, level, x0, y0, x0, y0, x1, y1, lvl.TileSize.W, lvl.TileSize.H, dst,
		s.cachedFrameFetch(image, level, dst.Format, opts))
}

// cachedFrameFetch is the compositeStitchedLoop fetch backed by the per-Slide
// decoded-frame cache: each stored tile is decoded once (per pixel format) and
// shared by every subtile/display tile/region that composites from it. Frames
// are decoded in format, the format of the dst being composited (blitInto
// requires src and dst to match), from a copy of opts with the format pinned
// (full-slice cap so the caller's backing array is never mutated). The cache
// key has no scale, so frames are always full-resolution: both callers
// (imageStitchedTileInto, imageReadRegionImpl) reject scale > 1 with
// decoder.ErrUnsupportedScale before reaching here.
func (s *Slide) cachedFrameFetch(image, level int, format decoder.PixelFormat, opts []DecodeOption) func(col, row int) (*decoder.Image, error) {
	fc := s.frameCacheFor()
	loadOpts := append(opts[:len(opts):len(opts)], WithFormat(format))
	return func(col, row int) (*decoder.Image, error) {
		key := frameCacheKey{image: image, level: level, col: col, row: row, format: format}
		return fc.getOrLoad(key, func() (*decoder.Image, error) {
			t, err := s.imageDecodedTile(image, level, col, row, loadOpts...)
			if err != nil {
				return nil, fmt.Errorf("wsireader: decode tile (%d,%d) at level %d: %w", col, row, level, err)
			}
			return t, nil
		})
	}
}
