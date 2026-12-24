package leicascn

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"sync"
)

// blankTileQuality is the JPEG quality factor used to encode blank
// fill tiles: the cells of a single-region level that its region doesn't
// cover (a level of several regions is stitched and has none, #152). Real
// SCN tile bytes don't carry an ImageDescription quality marker (the JPEG
// comes from the scanner's libtiff encoder), so we pick a high-quality
// value that keeps the synthesized white tiles visually consistent when
// adjacent to real tissue in a viewer.
const blankTileQuality = 95

// maxBlankTilePixels bounds the blank tiles blankTiles synthesizes. The
// tile size comes from the file, and encoding takes time in proportion to
// its area: 4096 × 4096 takes about 0.8 s. Every SCN sample stores
// 512 × 512 tiles, so this is 64 times their area. BIF has the same bound
// (#118).
const maxBlankTilePixels = 4096 * 4096

// blankTileKey caches by tile size only (SCN has no per-slide
// white-point setting; gaps are pure white 255).
type blankTileKey struct{ w, h int }

// blankTiles synthesizes the blank tiles of one slide and caches them for
// the slide's lifetime. A slide's levels share one tile size, so it holds
// at most one.
type blankTiles struct {
	mu    sync.Mutex
	tiles map[blankTileKey][]byte
}

// get returns a JPEG-encoded tile of size w×h filled with pure-white
// pixels (R=G=B=255). The result is cached per (w, h): the first call
// encodes, later calls return the cached bytes.
//
// Returns an error if w or h is non-positive or the tile has more than
// maxBlankTilePixels pixels. The returned byte slice is read-only:
// callers must not mutate it (defensive copy happens in the consumer at
// the Tile boundary).
//
// Sealed Q6: a gap cell must look like normal tile bytes to consumers.
// Since #152 only a single-region level has gap cells; the gaps between
// the regions of a stitched level are background in region reads, and
// their raw cells hold no tile.
func (b *blankTiles) get(w, h int) ([]byte, error) {
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("leicascn: blank tile: invalid dimensions %dx%d", w, h)
	}
	if w > maxBlankTilePixels/h { // w × h > maxBlankTilePixels, without overflow
		return nil, fmt.Errorf("leicascn: blank tile: %dx%d is more than the %d pixels a blank tile may have",
			w, h, maxBlankTilePixels)
	}
	key := blankTileKey{w: w, h: h}

	b.mu.Lock()
	if t, ok := b.tiles[key]; ok {
		b.mu.Unlock()
		return t, nil
	}
	b.mu.Unlock()

	// A uniform image, not a filled raster: image/jpeg reads a raster it
	// has no fast path for through At anyway, so the bytes are the same
	// with nothing allocated per pixel.
	img := uniformImage{
		c: color.NRGBA{R: 255, G: 255, B: 255, A: 255},
		r: image.Rect(0, 0, w, h),
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: blankTileQuality}); err != nil {
		return nil, fmt.Errorf("leicascn: blank tile: jpeg.Encode: %w", err)
	}
	out := buf.Bytes()

	b.mu.Lock()
	defer b.mu.Unlock()
	// Re-check (another goroutine might have populated it while we encoded).
	if t, ok := b.tiles[key]; ok {
		return t, nil
	}
	if b.tiles == nil {
		b.tiles = map[blankTileKey][]byte{}
	}
	b.tiles[key] = out
	return out, nil
}

// uniformImage is an image of one color with finite bounds (image.Uniform's
// are infinite). c is held as a color.Color so At returns it without
// boxing it again for every pixel.
type uniformImage struct {
	c color.Color
	r image.Rectangle
}

func (u uniformImage) ColorModel() color.Model { return color.NRGBAModel }
func (u uniformImage) Bounds() image.Rectangle { return u.r }
func (u uniformImage) At(x, y int) color.Color { return u.c }
