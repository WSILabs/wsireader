//go:build parity

package mrxs

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Phase 3 oracle gate (-tags parity; needs WSIREADER_OPENSLIDE_PYTHON, a
// Python with openslide-python + openslide-bin): on every level of every
// sample, our composite registers with OpenSlide's read_region to within
// 0.6 px: half a pixel is inherent (an odd camera position lands on x.5 at
// level 1, where OpenSlide draws and an integer placement can't), plus
// 0.1 px for the shift estimator. Measured: mean 0.1 px, worst 0.51.
// Above level 0 OpenSlide draws at fractional positions with antialiasing,
// so pixels differ by resampling; their placement must not.
// (Level 0 is held to identical pixels by TestLayoutMatchesOpenSlide.)
func TestLevelsRegisterWithOpenSlide(t *testing.T) {
	py := os.Getenv("WSIREADER_OPENSLIDE_PYTHON")
	if py == "" {
		t.Skip("WSIREADER_OPENSLIDE_PYTHON not set")
	}
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	files, _ := filepath.Glob(filepath.Join(base, "mrxs", "*.mrxs"))
	script, _ := filepath.Abs(filepath.Join("testdata", "osregion.py"))
	ran := 0
	for _, path := range files {
		c, err := openContainer(path)
		if err != nil {
			continue // e.g. fluorescence, refused by design
		}
		ran++
		name := filepath.Base(path)
		rng := rand.New(rand.NewSource(13))
		for n := 1; n < len(c.levels); n++ {
			l, err := c.layoutLevel(n)
			if err != nil {
				t.Fatalf("%s level %d: %v", name, n, err)
			}
			minX, minY, maxX, maxY := math.MaxInt, math.MaxInt, math.MinInt, math.MinInt
			for _, u := range l.units {
				minX, minY = min(minX, u.x), min(minY, u.y)
				maxX, maxY = max(maxX, u.x+u.w), max(maxY, u.y+u.h)
			}
			size := min(192, (maxX-minX)/2, (maxY-minY)/2)
			if size < 48 {
				continue
			}
			for _, r := range tissueRegions(t, c, l, n, size, 2, rng) {
				out := filepath.Join(t.TempDir(), "o.raw")
				cmd := exec.Command(py, "-I", script, path, fmt.Sprint(n), fmt.Sprint(r[0]<<n), fmt.Sprint(r[1]<<n), fmt.Sprint(size), fmt.Sprint(size), out)
				if b, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("OpenSlide: %v\n%s", err, b)
				}
				oracle, err := os.ReadFile(out)
				if err != nil {
					t.Fatal(err)
				}
				ours, _ := composeRGBA(t, c, &c.levels[n], l, r[0], r[1], size, size)
				dx, dy, mad := shiftBetween(ours, oracle, size, size)
				t.Logf("%s level %d at (%d,%d): shift (%+.2f, %+.2f), MAD %.2f", name, n, r[0], r[1], dx, dy, mad)
				if math.Abs(dx) > 0.6 || math.Abs(dy) > 0.6 {
					t.Errorf("%s level %d at (%d,%d): shifted (%+.2f, %+.2f) px from OpenSlide", name, n, r[0], r[1], dx, dy)
				}
			}
		}
		c.close()
	}
	if ran == 0 {
		t.Skip("no MRXS samples")
	}
}
