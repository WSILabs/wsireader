package leicascn

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
)

// regionDrift returns how far, in level pixels, a region's placement at a
// level (b) is from its level-0 rectangle r scaled down by (sx, sy): the
// largest difference over its four edges.
func regionDrift(r wsireader.Region, b regionBound, sx, sy float64) float64 {
	edges := [4][2]float64{
		{float64(r.Origin.X) / sx, float64(b.OffsetX)},
		{float64(r.Origin.Y) / sy, float64(b.OffsetY)},
		{float64(r.Origin.X+r.Size.W) / sx, float64(b.OffsetX + b.PixelSizeX)},
		{float64(r.Origin.Y+r.Size.H) / sy, float64(b.OffsetY + b.PixelSizeY)},
	}
	d := 0.0
	for _, e := range edges {
		d = math.Max(d, math.Abs(e[0]-e[1]))
	}
	return d
}

// TestRegions checks Pyramid.Regions (#145) on multi-region slides: the
// main scans at level 0, in document order, where the stitched level
// places them; and that at every other level each region sits within 1.5
// px of its level-0 rectangle scaled by the level's size over level 0's
// on each axis, as Pyramid.Regions documents. (Leica-2's Downsample, the
// width's ratio, is 1021.7 at level 5 and its height's ratio 1039.4: by
// Downsample alone, regions there are 3 px off.)
func TestRegions(t *testing.T) {
	cases := []struct {
		path string
		want []wsireader.Region // nil: only the placement checks
	}{
		{
			path: filepath.Join("testdata", "regions.scn"),
			// regionsSCN's level 0, pinned by hand from the XML.
			want: []wsireader.Region{
				{Origin: wsireader.Point{X: 0, Y: 0}, Size: wsireader.Size{W: 150, H: 100}},
				{Origin: wsireader.Point{X: 170, Y: 37}, Size: wsireader.Size{W: 120, H: 88}},
				{Origin: wsireader.Point{X: 100, Y: 70}, Size: wsireader.Size{W: 80, H: 60}},
			},
		},
		{path: filepath.Join(os.Getenv("WSIREADER_TESTDIR"), "scn", "Leica-2.scn")}, // local
	}
	for _, c := range cases {
		t.Run(filepath.Base(c.path), func(t *testing.T) {
			if _, err := os.Stat(c.path); err != nil {
				t.Skipf("%s not present", c.path)
			}
			s, st := openStitched(t, c.path)
			regions := s.Pyramids()[0].Regions
			if c.want != nil && !equalRegions(regions, c.want) {
				t.Fatalf("Regions = %v, want %v", regions, c.want)
			}
			levels := st.levelImpls[0]
			if len(regions) != len(levels[0].regionBounds) {
				t.Fatalf("%d regions, %d placed at level 0", len(regions), len(levels[0].regionBounds))
			}
			worst := 0.0
			lv := s.Default().Levels
			for li, cl := range levels {
				sx := float64(lv[0].Size.W) / float64(lv[li].Size.W)
				sy := float64(lv[0].Size.H) / float64(lv[li].Size.H)
				for i, r := range regions {
					b := cl.regionBounds[i]
					if li == 0 && (b != regionBound{r.Origin.X, r.Origin.Y, r.Size.W, r.Size.H}) {
						t.Errorf("region %d = %v, placed at level 0 as %+v", i, r, b)
					}
					d := regionDrift(r, b, sx, sy)
					worst = math.Max(worst, d)
					if d > 1.5 {
						t.Errorf("level %d region %d: placed %+v, level-0 %v scaled by (%.3f, %.3f) is %.2f px away",
							li, i, b, r, sx, sy, d)
					}
				}
			}
			t.Logf("%d regions; worst edge %.2f px from level 0 scaled", len(regions), worst)
		})
	}
}

func equalRegions(a, b []wsireader.Region) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
