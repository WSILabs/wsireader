package mrxs

import (
	"fmt"
	"math"
	"math/bits"
	"sort"
)

// unit is one piece of a stored image placed on a level's canvas: the
// stored image (an index into the level's images), the crop within it, and
// where the crop's top-left pixel lands.
type unit struct {
	img        int
	srcX, srcY int
	w, h       int
	x, y       int
}

// levelLayout is where everything at one zoom level goes. units are in draw
// order: a later unit covers an earlier one where they overlap. The bins
// index units by canvas area for region queries.
type levelLayout struct {
	units         []unit
	width, height int // canvas, OpenSlide's level size where we match it
	binSize       int
	bins          map[[2]int][]int // bin (x/binSize, y/binSize) -> unit indexes, ascending
}

// layoutBinSize is the spatial index's bin size in level pixels: about one
// camera frame at full resolution.
const layoutBinSize = 1024

// baseDownsample returns the downsample of zoom level 0 relative to the
// scanner's full resolution: 1 for a full scan, 2^n for a quick save at
// 1/2^n. Level-0 images sit at grid coordinates that are multiples of it
// (measured: 2 for the 1/2 save, 16 for the 1/16 save).
func (c *container) baseDownsample() (int, error) {
	g := 0
	for _, im := range c.levels[0].images {
		g = gcdInt(g, gcdInt(im.x, im.y))
	}
	if g == 0 { // a single image at (0, 0)
		g = 1
	}
	if bits.OnesCount(uint(g)) != 1 {
		// Coordinates share a factor that isn't a power of two: take the
		// largest power of two dividing them.
		g &= -g
	}
	return g, nil
}

// layoutLevel places the stored images of zoom level n (only level 0 until
// Phase 3 measures how camera positions scale at higher levels).
//
// The model, measured exact against OpenSlide on every sample:
//   - Camera photos are divided into div×div images (div =
//     CameraImageDivisionsPerSide). At a level whose downsample relative to
//     full resolution is D, a stored image covers D×D grid cells.
//   - When D ≤ div, a stored image lies inside one camera photo: it is one
//     unit, at the camera's position plus its offset within the photo,
//     ((x mod div)/D·W, (y mod div)/D·H).
//   - When D > div, a stored image holds k×k camera frames side by side,
//     unstitched (k = D/div; the 1/16 quick save's IMAGE_CONCAT_FACTOR 4):
//     each W/k×H/k piece is a unit at its own camera's position.
//   - Units of cameras not flagged as scanned are skipped (their positions
//     are zero).
//   - Draw order is ascending image index (row-major in the grid), then
//     pieces row-major; later units cover earlier ones.
func (c *container) layoutLevel(n int) (*levelLayout, error) {
	if n != 0 {
		return nil, fmt.Errorf("mrxs: level %d layout isn't measured yet", n)
	}
	lv := c.levels[n]
	base, err := c.baseDownsample()
	if err != nil {
		return nil, err
	}
	d := base << n
	div := c.divisions
	cols := c.imagesX / div
	k := 1
	if d > div {
		if d%div != 0 {
			return nil, fmt.Errorf("mrxs: level %d downsample %d isn't a multiple of %d camera divisions", n, d, div)
		}
		k = d / div
	}
	if lv.imageW%k != 0 || lv.imageH%k != 0 {
		return nil, fmt.Errorf("mrxs: level %d: %d×%d images don't split into %d×%d camera pieces", n, lv.imageW, lv.imageH, k, k)
	}
	pw, ph := lv.imageW/k, lv.imageH/k

	l := &levelLayout{binSize: layoutBinSize, bins: map[[2]int][]int{}}
	maxX, maxY := 0, 0
	for i, im := range lv.images { // images are sorted by index: draw order
		for sy := 0; sy < k; sy++ {
			for sx := 0; sx < k; sx++ {
				cx, cy := im.x/div+sx, im.y/div+sy
				if cx >= cols || cy*cols+cx >= len(c.positions) {
					continue
				}
				p := c.positions[cy*cols+cx]
				if !p.scanned {
					continue
				}
				u := unit{img: i, srcX: sx * pw, srcY: sy * ph, w: pw, h: ph, x: p.x, y: p.y}
				if k == 1 {
					u.x += (im.x % div) / d * lv.imageW
					u.y += (im.y % div) / d * lv.imageH
				}
				l.add(u)
				maxX, maxY = max(maxX, u.x+u.w), max(maxY, u.y+u.h)
			}
		}
	}
	if len(l.units) == 0 {
		return nil, fmt.Errorf("mrxs: level %d has no images at scanned camera positions", n)
	}

	// Canvas: OpenSlide's level size, (IMAGENUMBER_X/D)·W − (cols−1)·(OVERLAP_X/D)
	// and the same in y. Exact for full scans and the 1/2 quick save; a few
	// pixels over on the 1/16 save. Coordinates match OpenSlide either way
	// (positions are absolute), so this only sets the blank margin; it is
	// never smaller than the content.
	rows := c.imagesY / div
	l.width = canvasSide(c.imagesX/d*lv.imageW, cols, lv.overlapX, base)
	l.height = canvasSide(c.imagesY/d*lv.imageH, rows, lv.overlapY, base)
	l.width, l.height = max(l.width, maxX), max(l.height, maxY)
	return l, nil
}

// canvasSide is images·size − (cameras−1)·overlap/base, floored.
func canvasSide(span, cameras int, overlap float64, base int) int {
	return int(math.Floor(float64(span) - float64(cameras-1)*overlap/float64(base)))
}

// add appends a unit and indexes it in every bin it touches.
func (l *levelLayout) add(u unit) {
	i := len(l.units)
	l.units = append(l.units, u)
	for by := floorDiv(u.y, l.binSize); by <= floorDiv(u.y+u.h-1, l.binSize); by++ {
		for bx := floorDiv(u.x, l.binSize); bx <= floorDiv(u.x+u.w-1, l.binSize); bx++ {
			l.bins[[2]int{bx, by}] = append(l.bins[[2]int{bx, by}], i)
		}
	}
}

// intersecting returns the units overlapping the rectangle (x, y, w, h), in
// draw order.
func (l *levelLayout) intersecting(x, y, w, h int) []int {
	if w <= 0 || h <= 0 {
		return nil
	}
	seen := map[int]bool{}
	var out []int
	for by := floorDiv(y, l.binSize); by <= floorDiv(y+h-1, l.binSize); by++ {
		for bx := floorDiv(x, l.binSize); bx <= floorDiv(x+w-1, l.binSize); bx++ {
			for _, i := range l.bins[[2]int{bx, by}] {
				u := l.units[i]
				if seen[i] || u.x >= x+w || u.y >= y+h || u.x+u.w <= x || u.y+u.h <= y {
					continue
				}
				seen[i] = true
				out = append(out, i)
			}
		}
	}
	sort.Ints(out)
	return out
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

func gcdInt(a, b int) int {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	for b != 0 {
		a, b = b, a%b
	}
	return a
}
