package wsireader

import (
	"math/rand"
	"strings"
	"testing"
)

// A pyramid made by reducing every level by the same step b, each level
// rounded down or up, maps level i by b^i along both axes, down to a
// pixel (#211). With steps that differ from level to level, a level at
// least twice its step wide fits only its own.
func TestPlaneFactorsFollowTheSteps(t *testing.T) {
	rng := rand.New(rand.NewSource(2113))
	reduce := func(n, b int) int {
		if rng.Intn(2) == 0 {
			return n / b
		}
		return (n + b - 1) / b
	}
	for trial := 0; trial < 2000; trial++ {
		w, h := 1000+rng.Intn(200000), 1000+rng.Intn(200000)
		same := trial%2 == 0
		b := 2 + 2*rng.Intn(2) // 2 or 4
		levels := []Level{{Size: Size{W: w, H: h}, Downsample: 1}}
		want := []int{1}
		for len(levels) < 40 {
			step := b
			if !same {
				step = 2 + rng.Intn(3)
			}
			last := levels[len(levels)-1].Size
			nw, nh := reduce(last.W, step), reduce(last.H, step)
			if nw < 1 || nh < 1 || (last.W == 1 && last.H == 1) {
				break
			}
			if !same && (nw < 2*step || nh < 2*step) {
				break
			}
			levels = append(levels, Level{Size: Size{W: nw, H: nh}, Downsample: float64(w) / float64(nw)})
			want = append(want, want[len(want)-1]*step)
		}
		fx, fy := planeFactors(levels)
		for i := range levels {
			if fx[i] != (axisFactor{num: want[i], den: 1}) || fy[i] != (axisFactor{num: want[i], den: 1}) {
				t.Fatalf("trial %d level %d (%v of %v): factors %+v × %+v, want %d", trial, i, levels[i].Size, levels[0].Size, fx[i], fy[i], want[i])
			}
		}
	}
}

// A region more than 2^50 pixels from the slide, or one whose end wrapped
// past the largest int, is refused before its mapping is made.
func TestRegionAxisRange(t *testing.T) {
	f := axisFactor{num: 4, den: 1}
	for _, c := range []struct{ lo, hi int }{
		{0, 1<<50 + 1}, {-(1<<50 + 1), 10}, {1 << 62, 1<<62 + 5}, {-(1 << 62), -5},
	} {
		if _, _, err := regionAxis(c.lo, c.hi, 1000, 250, f, 1, 10); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Errorf("region [%d, %d): err %v, want out of range", c.lo, c.hi, err)
		}
	}
	if _, _, err := regionAxis(-(1 << 50), 1<<50, 1000, 250, f, 1, 10); err != nil {
		t.Errorf("region [-2^50, 2^50): %v", err)
	}
}
