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
	// pieceOf maps a camera index (row-major, cols cameras per row) to its
	// unit at levels whose stored images hold several cameras (k > 1); nil
	// otherwise. closeSeams and the seam gate use it.
	pieceOf map[int]int
	cols    int
}

// layoutBinSize is the spatial index's bin size in level pixels: about one
// camera frame at full resolution.
const layoutBinSize = 1024

// baseDownsample returns the downsample of zoom level 0 relative to the
// scanner's full resolution: 1 for a full scan, 2^n for a quick save at
// 1/2^n. Level-0 images sit at grid coordinates that are multiples of it
// (measured: 2 for the 1/2 save, 16 for the 1/16 save).
// Computed once by openContainer (computeBase); this returns it.
func (c *container) baseDownsample() (int, error) { return c.base, nil }

func (c *container) computeBase() int {
	g := 0
	for _, im := range c.levels[0].images {
		if g = gcdInt(g, gcdInt(im.x, im.y)); g == 1 {
			break
		}
	}
	if g == 0 { // a single image at (0, 0)
		g = 1
	}
	if bits.OnesCount(uint(g)) != 1 {
		// Coordinates share a factor that isn't a power of two: take the
		// largest power of two dividing them.
		g &= -g
	}
	return g
}

// layoutLevel places the stored images of zoom level n.
//
// The model, measured against OpenSlide on every sample (bit-exact at
// level 0; within ±0.25 px above, where OpenSlide draws at fractional
// positions and we round):
//   - Camera photos are divided into div×div images (div =
//     CameraImageDivisionsPerSide). At a level whose downsample relative to
//     full resolution is D, a stored image covers D×D grid cells.
//   - When D ≤ div, a stored image lies inside one camera photo: it is one
//     unit, at the camera's position plus its offset within the photo,
//     ((x mod div)/D·W, (y mod div)/D·H).
//   - When D > div, a stored image holds k×k camera frames side by side,
//     unstitched (k = D/div; the 1/16 quick save's IMAGE_CONCAT_FACTOR 4,
//     and every level of a full scan from D = 8 up): each W/k×H/k piece is a
//     unit at its own camera's position. A non-integral piece (340/8 = 42.5)
//     is cut at rounded boundaries.
//   - Camera positions are in base-level pixels; at level n they are
//     divided by 2ⁿ and rounded to the nearest pixel (roundShift).
//   - Units of cameras not flagged as scanned are skipped (their positions
//     are zero).
//   - Draw order is ascending image index (row-major in the grid), then
//     pieces row-major; later units cover earlier ones.
func (c *container) layoutLevel(n int) (*levelLayout, error) {
	if n < 0 || n >= len(c.levels) {
		return nil, fmt.Errorf("mrxs: no zoom level %d", n)
	}
	return c.layoutLevelScaled(n, roundShift)
}

// roundShift maps a base-level coordinate to level n: v/2ⁿ rounded to the
// nearest pixel (halves up). OpenSlide draws at the exact fractional v/2ⁿ
// (antialiased); rounding stays within ±0.25 px of it on every level
// measured, where flooring is biased by up to +0.84 px.
func roundShift(v, n int) int {
	if n == 0 {
		return v
	}
	return floorDiv(v+1<<(n-1), 1<<n)
}

// layoutLevelScaled is layoutLevel with camera positions (base-level pixels)
// mapped to level n by scale.
func (c *container) layoutLevelScaled(n int, scale func(v, n int) int) (*levelLayout, error) {
	lv := c.levels[n]
	base, err := c.baseDownsample()
	if err != nil {
		return nil, err
	}
	d := base << n
	if c.grid {
		return c.layoutGrid(n, d)
	}
	div := c.divisions
	cols := c.imagesX / div
	k := 1
	if d > div {
		if d%div != 0 {
			return nil, fmt.Errorf("mrxs: level %d downsample %d isn't a multiple of %d camera divisions", n, d, div)
		}
		k = d / div
	}
	if k > lv.imageW || k > lv.imageH {
		return nil, fmt.Errorf("mrxs: level %d: %d×%d images can't hold %d×%d camera pieces", n, lv.imageW, lv.imageH, k, k)
	}
	// Piece s of k spans [edge(s), edge(s+1)) of the stored image: s·W/k
	// rounded to the nearest pixel, so pieces of a non-integral size (340/8 =
	// 42.5 at level 5) tile the image without gaps or drift (BIF's precise
	// subtile crop, opentile-go#68).
	edge := func(s, size int) int { return (2*s*size + k) / (2 * k) }

	l := &levelLayout{binSize: layoutBinSize, bins: map[[2]int][]int{}}
	var units []unit
	camOf := map[int]int{}         // camera index -> its unit (k > 1: one piece per camera)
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
				x0, y0 := edge(sx, lv.imageW), edge(sy, lv.imageH)
				u := unit{img: i, srcX: x0, srcY: y0, w: edge(sx+1, lv.imageW) - x0, h: edge(sy+1, lv.imageH) - y0, x: scale(p.x, n), y: scale(p.y, n)}
				if k == 1 {
					u.x += (im.x % div) / d * lv.imageW
					u.y += (im.y % div) / d * lv.imageH
				} else {
					camOf[cy*cols+cx] = len(units)
				}
				units = append(units, u)
			}
		}
	}
	closeSeams(units, camOf, cols, lv.imageW, lv.imageH)
	l.pieceOf, l.cols = camOf, cols
	for _, u := range units {
		l.add(u)
	}
	if len(l.units) == 0 {
		return nil, fmt.Errorf("mrxs: level %d has no images at scanned camera positions", n)
	}

	l.width, l.height = c.canvas(n)
	return l, nil
}

// layoutGrid places the images of a grid slide (no camera layout; see
// container.grid): a level-n image covering grid cells from (x, y) goes
// whole at (x/d·W, y/d·H), d being the level's downsample in grid cells.
// Images tile the canvas edge to edge, so nothing overlaps and draw order
// doesn't matter. Measured bit-exact against OpenSlide on CMU-1-Exported.
func (c *container) layoutGrid(n, d int) (*levelLayout, error) {
	lv := c.levels[n]
	l := &levelLayout{binSize: layoutBinSize, bins: map[[2]int][]int{}, cols: c.imagesX}
	for i, im := range lv.images {
		if im.x%d != 0 || im.y%d != 0 {
			return nil, fmt.Errorf("mrxs: level %d: image at grid cell (%d,%d) isn't on the level's %d-cell grid", n, im.x, im.y, d)
		}
		l.add(unit{img: i, w: lv.imageW, h: lv.imageH, x: im.x / d * lv.imageW, y: im.y / d * lv.imageH})
	}
	if len(l.units) == 0 {
		return nil, fmt.Errorf("mrxs: level %d has no images", n)
	}
	l.width, l.height = c.canvas(n)
	return l, nil
}

// maxSeam is the widest rounding gap closeSeams fills, in pixels. Adjacent
// cameras overlap (by OVERLAP_X/Y, positive), so exact placement leaves no
// gap; rounding positions and piece sizes independently can leave one pixel.
const maxSeam = 2

// closeSeams widens a piece that stops short of its right or lower scanned
// neighbor by at most maxSeam pixels, so it reaches the neighbor. At deep
// levels pieces are a few pixels wide (CMU-1 level 9: 340/128 = 2.66 px per
// camera, cameras 2.42 px apart, overlap 0.23 px); a piece rounded down next
// to a position rounded up left a 1-px column uncovered, which composited as
// white seams through the tissue (openscope-qt, CMU-2 low-power view). The
// extra pixels come from the adjacent pixels of the stored image (the next
// camera's piece, which images the same edge to within the overlap); a piece
// at the stored image's edge shifts its crop inward instead. Only pixels no
// unit covered change, so level 0 stays bit-exact. camOf maps a camera index
// to its unit (pieces only: k > 1; whole images never leave gaps).
func closeSeams(units []unit, camOf map[int]int, cols, imageW, imageH int) {
	for cam, i := range camOf {
		u := &units[i]
		if j, ok := camOf[cam+1]; ok && (cam+1)%cols != 0 {
			if gap := units[j].x - (u.x + u.w); gap > 0 && gap <= maxSeam {
				u.w += gap
			}
		}
		if j, ok := camOf[cam+cols]; ok {
			if gap := units[j].y - (u.y + u.h); gap > 0 && gap <= maxSeam {
				u.h += gap
			}
		}
		if over := u.srcX + u.w - imageW; over > 0 {
			u.srcX = max(u.srcX-over, 0)
		}
		if over := u.srcY + u.h - imageH; over > 0 {
			u.srcY = max(u.srcY-over, 0)
		}
	}
}

// canvas returns level n's size, OpenSlide's: level 0 is
// (IMAGENUMBER_X/base)·W − (cols−1)·(OVERLAP_X/base), and the same in y;
// level n is that floored after halving n times (measured on every level of
// every sample). Exact for full scans and the 1/2 quick save; a few pixels
// over on the 1/16 save. Positions are absolute, so this only sets the blank
// margin. Units past it are clipped, as OpenSlide clips them.
func (c *container) canvas(n int) (w, h int) {
	base, _ := c.baseDownsample()
	l0 := c.levels[0]
	w = canvasSide(c.imagesX/base*l0.imageW, c.imagesX/c.divisions, l0.overlapX, base) >> n
	h = canvasSide(c.imagesY/base*l0.imageH, c.imagesY/c.divisions, l0.overlapY, base) >> n
	return w, h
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
