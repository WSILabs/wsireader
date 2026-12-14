package mrxs

import (
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shiftBetween returns the sub-pixel (dx, dy) that best aligns a onto b,
// b(x,y) ≈ a(x−dx, y−dy), by mean squared difference over pixels both cover
// (RGBA, alpha 255 = covered), searching ±3 px and refining with a parabola.
// It also returns the mean absolute difference at that integer offset.
func shiftBetween(a, b []byte, w, h int) (dx, dy, mad float64) {
	msd := func(ox, oy int) (float64, float64) {
		var s, m float64
		n := 0
		for y := 4; y < h-4; y++ {
			for x := 4; x < w-4; x++ {
				ia, ib := ((y-oy)*w+(x-ox))*4, (y*w+x)*4
				if a[ia+3] != 255 || b[ib+3] != 255 {
					continue
				}
				for c := 0; c < 3; c++ {
					d := float64(a[ia+c]) - float64(b[ib+c])
					s += d * d
					m += math.Abs(d)
				}
				n++
			}
		}
		if n == 0 {
			return math.Inf(1), 0
		}
		return s / float64(n), m / float64(3*n)
	}
	grid := map[[2]int]float64{}
	best, bx, by, bm := math.Inf(1), 0, 0, 0.0
	for oy := -3; oy <= 3; oy++ {
		for ox := -3; ox <= 3; ox++ {
			v, m := msd(ox, oy)
			grid[[2]int{ox, oy}] = v
			if v < best {
				best, bx, by, bm = v, ox, oy, m
			}
		}
	}
	parabola := func(m, z, p float64) float64 {
		if den := m - 2*z + p; den > 0 && !math.IsInf(m, 1) && !math.IsInf(p, 1) {
			return 0.5 * (m - p) / den
		}
		return 0
	}
	return float64(bx) + parabola(grid[[2]int{bx - 1, by}], best, grid[[2]int{bx + 1, by}]),
		float64(by) + parabola(grid[[2]int{bx, by - 1}], best, grid[[2]int{bx, by + 1}]), bm
}

// downsample2RGBA box-downsamples an RGBA region by 2; an output pixel is
// covered only when all four inputs are.
func downsample2RGBA(src []byte, w, h int) []byte {
	ow, oh := w/2, h/2
	out := make([]byte, ow*oh*4)
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			var sum [3]int
			all := true
			for _, d := range [4][2]int{{0, 0}, {1, 0}, {0, 1}, {1, 1}} {
				i := ((2*y+d[1])*w + 2*x + d[0]) * 4
				if src[i+3] != 255 {
					all = false
				}
				for c := 0; c < 3; c++ {
					sum[c] += int(src[i+c])
				}
			}
			o := (y*ow + x) * 4
			if all {
				for c := 0; c < 3; c++ {
					out[o+c] = byte((sum[c] + 2) / 4)
				}
				out[o+3] = 255
			}
		}
	}
	return out
}

// tissueRegions picks up to n regions of size s at level lvl, centered on
// scanned cameras (on a grid slide, on level-0 images), that our level-lvl
// composite covers at least 3/4 of.
func tissueRegions(t *testing.T, c *container, l *levelLayout, lvl, s, n int, rng *rand.Rand) [][2]int {
	var scanned []cameraPos
	for _, p := range c.positions {
		if p.scanned {
			scanned = append(scanned, p)
		}
	}
	if c.grid {
		l0 := c.levels[0]
		for _, im := range l0.images {
			scanned = append(scanned, cameraPos{x: im.x/c.base*l0.imageW + l0.imageW/2, y: im.y/c.base*l0.imageH + l0.imageH/2, scanned: true})
		}
	}
	var out [][2]int
	for tries := 0; len(out) < n && tries < 400; tries++ {
		p := scanned[rng.Intn(len(scanned))]
		x, y := roundShift(p.x, lvl)-s/2, roundShift(p.y, lvl)-s/2
		covered := 0
		for _, i := range l.intersecting(x, y, s, s) {
			u := l.units[i]
			cw := min(u.x+u.w, x+s) - max(u.x, x)
			ch := min(u.y+u.h, y+s) - max(u.y, y)
			covered += max(cw, 0) * max(ch, 0)
		}
		if covered >= s*s/2 { // overlaps count twice: a loose filter
			out = append(out, [2]int{x, y})
		}
	}
	return out
}

// Phase 3 gate: every level above 0 registers with the level below it
// (downsampled 2×) to within 1 px (each level rounds positions by up to
// half a pixel; BIF's gate was the same), and every level's canvas is OpenSlide's
// level size. Errors can't hide in a level that happens to be exact: each
// is checked against its own neighbor (the BIF L5 lesson).
func TestLevelsRegister(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "oracle_regions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc oracleDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	ran := 0
	for name, s := range doc.Samples {
		path := filepath.Join(base, "mrxs", name+".mrxs")
		if !IsMRXS(path) {
			continue
		}
		ran++
		t.Run(name, func(t *testing.T) {
			c, err := openContainer(path)
			if err != nil {
				t.Fatal(err)
			}
			defer c.close()
			if len(s.Levels) != len(c.levels) {
				t.Fatalf("%d zoom levels, OpenSlide has %d", len(c.levels), len(s.Levels))
			}
			slack := 0
			if strings.HasSuffix(name, "Saved-1_16") {
				slack = 8 // known: a few px of extra blank margin
			}
			layouts := make([]*levelLayout, len(c.levels))
			for n := range c.levels {
				l, err := c.layoutLevel(n)
				if err != nil {
					t.Fatalf("level %d: %v", n, err)
				}
				layouts[n] = l
				want := s.Levels[n]
				if l.width < want[0] || l.height < want[1] || l.width-want[0] > slack || l.height-want[1] > slack {
					t.Errorf("level %d canvas %d×%d, OpenSlide's is %d×%d", n, l.width, l.height, want[0], want[1])
				}
			}
			rng := rand.New(rand.NewSource(11))
			for n := 1; n < len(c.levels); n++ {
				// Regions sized to the tissue's extent (deep levels are a few
				// hundred px, and scanned areas are irregular).
				minX, minY, maxX, maxY := math.MaxInt, math.MaxInt, math.MinInt, math.MinInt
				for _, u := range layouts[n].units {
					minX, minY = min(minX, u.x), min(minY, u.y)
					maxX, maxY = max(maxX, u.x+u.w), max(maxY, u.y+u.h)
				}
				size := min(192, (maxX-minX)/2, (maxY-minY)/2)
				if size < 48 {
					continue // too small for a meaningful shift estimate
				}
				// Up to 3 regions with texture: on blank glass the shift
				// estimator has nothing to lock onto and drifts to its ±3 px
				// window edge (CMU-3 levels 3-4: texture ≤ 0.3, MAD ≤ 0.73).
				regions := tissueRegions(t, c, layouts[n], n, size, 12, rng)
				measured := 0
				for _, r := range regions {
					if measured == 3 {
						break
					}
					hi, _ := composeRGBA(t, c, &c.levels[n], layouts[n], r[0], r[1], size, size)
					if tx := texture(hi); tx < minTexture {
						t.Logf("level %d at (%d,%d): texture %.1f, skipped (blank)", n, r[0], r[1], tx)
						continue
					}
					measured++
					lo, _ := composeRGBA(t, c, &c.levels[n-1], layouts[n-1], 2*r[0], 2*r[1], 2*size, 2*size)
					dx, dy, mad := shiftBetween(downsample2RGBA(lo, 2*size, 2*size), hi, size, size)
					t.Logf("level %d vs %d at (%d,%d): shift (%+.2f, %+.2f), MAD %.2f, texture %.1f", n, n-1, r[0], r[1], dx, dy, mad, texture(hi))
					if math.Abs(dx) > 1 || math.Abs(dy) > 1 {
						t.Errorf("level %d at (%d,%d) is shifted (%+.2f, %+.2f) px from level %d", n, r[0], r[1], dx, dy, n-1)
					}
				}
				if measured == 0 {
					t.Errorf("level %d: no textured tissue region found to register", n)
				}
			}
		})
	}
	if ran == 0 {
		t.Skip("no MRXS samples")
	}
}

// Seam gate: every pair of adjacent scanned cameras touches, on every level.
// Registration can't see a 1-px seam (it shifts nothing); at deep levels
// rounding piece sizes and positions separately left columns uncovered,
// white stripes through the tissue (CMU-1 level 9; openscope-qt CMU-2).
// Uncovered pixels next to an unscanned camera are real missing data
// (OpenSlide shows them too), so the gate is on camera pairs, not pixels.
func TestNoSeams(t *testing.T) {
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	files, _ := filepath.Glob(filepath.Join(base, "mrxs", "*.mrxs"))
	ran := 0
	for _, path := range files {
		c, err := openContainer(path)
		if err != nil {
			continue
		}
		ran++
		for n := range c.levels {
			l, err := c.layoutLevel(n)
			if err != nil {
				t.Fatal(err)
			}
			pairs, gaps := 0, 0
			for cam, i := range l.pieceOf {
				u := l.units[i]
				if j, ok := l.pieceOf[cam+1]; ok && (cam+1)%l.cols != 0 {
					pairs++
					if l.units[j].x > u.x+u.w {
						gaps++
					}
				}
				if j, ok := l.pieceOf[cam+l.cols]; ok {
					pairs++
					if l.units[j].y > u.y+u.h {
						gaps++
					}
				}
			}
			if gaps > 0 {
				t.Errorf("%s level %d: %d of %d adjacent camera pairs leave a gap", filepath.Base(path), n, gaps, pairs)
			}
		}
		c.close()
	}
	if ran == 0 {
		t.Skip("no MRXS samples")
	}
}

// minTexture is the least luminance standard deviation a region needs for
// its shift to be measured. Blank glass measures 0-0.6; tissue far more.
const minTexture = 2

// texture is the standard deviation of luminance over a composite's opaque
// pixels: near 0 on blank glass, where a shift can't be measured.
func texture(rgba []byte) float64 {
	var sum, sq float64
	n := 0
	for i := 0; i+3 < len(rgba); i += 4 {
		if rgba[i+3] != 255 {
			continue
		}
		v := 0.299*float64(rgba[i]) + 0.587*float64(rgba[i+1]) + 0.114*float64(rgba[i+2])
		sum += v
		sq += v * v
		n++
	}
	if n == 0 {
		return 0
	}
	m := sum / float64(n)
	return math.Sqrt(max(sq/float64(n)-m*m, 0))
}
