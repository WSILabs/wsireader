package bif

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"sync"
)

// blankTileQuality matches the JPEG quality factor used by VENTANA DP 200
// scanners on real tiles (per ImageDescription `quality=95`). Using the same
// quality keeps the synthesized blank tiles visually consistent with real tiles
// when adjacent in a viewer.
const blankTileQuality = 95

// maxBlankTilePixels bounds the blank tiles blankTiles synthesizes (#118).
// The tile size comes from the file, and encoding takes time in proportion
// to its area: 4096 × 4096 takes about 0.8 s. Real BIF tiles are
// 1024 × 1024 (DP 200) or 1024 × 1360 (legacy iScan), so this is about 12
// times the largest.
const maxBlankTilePixels = 4096 * 4096

// blankTileKey is the cache key for blankTiles. Tile dimensions are
// typically 1024x1024 (Ventana-1) or 1024x1360 (OS-1); white is the
// ScanWhitePoint XMP attribute (235 on Ventana-1) or 255 default for legacy
// iScan.
type blankTileKey struct {
	w, h  int
	white uint8
}

// blankTiles synthesizes the blank tiles of one slide and caches them for
// the slide's lifetime. A slide's levels usually share one tile size and
// white point, so it usually holds at most one.
type blankTiles struct {
	mu    sync.Mutex
	tiles map[blankTileKey][]byte
}

// get returns a JPEG-encoded tile of size w×h filled with the given
// white-point luminance value (R, G, B all set to white). The result is
// cached per (w, h, white): the first call encodes, later calls return the
// cached bytes.
//
// Returns an error if w or h is non-positive or the tile has more than
// maxBlankTilePixels pixels. The returned byte slice is read-only: callers
// must not mutate it.
func (b *blankTiles) get(w, h int, white uint8) ([]byte, error) {
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("bif: blank tile: invalid dimensions %dx%d", w, h)
	}
	if w > maxBlankTilePixels/h { // w × h > maxBlankTilePixels, without overflow
		return nil, fmt.Errorf("bif: blank tile: %dx%d is more than the %d pixels a blank tile may have",
			w, h, maxBlankTilePixels)
	}
	key := blankTileKey{w: w, h: h, white: white}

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
		c: color.NRGBA{R: white, G: white, B: white, A: 255},
		r: image.Rect(0, 0, w, h),
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: blankTileQuality}); err != nil {
		return nil, fmt.Errorf("bif: blank tile: jpeg.Encode: %w", err)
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
