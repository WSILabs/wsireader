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
		{
			path: filepath.Join(os.Getenv("WSIREADER_TESTDIR"), "scn", "Leica-2.scn"), // local
			// The <view> offsets at level 0; OpenSlide's openslide.region[i]
			// less its bounds offset agree within a pixel.
			want: []wsireader.Region{
				{Origin: wsireader.Point{X: 5382, Y: 24427}, Size: wsireader.Size{W: 39168, H: 26048}},
				{Origin: wsireader.Point{X: 5596, Y: 0}, Size: wsireader.Size{W: 39360, H: 23360}},
				{Origin: wsireader.Point{X: 214, Y: 88388}, Size: wsireader.Size{W: 39360, H: 23360}},
				{Origin: wsireader.Point{X: 0, Y: 113229}, Size: wsireader.Size{W: 39168, H: 26048}},
			},
		},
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

// TestRegionsClipped: ComposePyramid rounds a region's offset and the
// level's size separately, so a region at a half-pixel offset can end a
// pixel past level 0 (found in review). The level draws only what fits,
// and the region is reported clipped to it; unclipped, the Slide would
// refuse the file. Two mains of 36889 px over 11295856 nm, the second
// 5647928 nm (18444.5 px) to the right: level 0 is 55333 wide, the second
// region 18445..55334.
func TestRegionsClipped(t *testing.T) {
	mk := func(name string, offX uint64, ifd int) Image {
		return Image{Name: name, PixelsSizeX: 36889, PixelsSizeY: 1000,
			ViewSizeXNm: 11295856, ViewSizeYNm: 306210, ViewOffsetXNm: offX,
			IlluminationSource: "brightfield", Objective: 20,
			Dimensions: []Dimension{{R: 0, SizeX: 36889, SizeY: 1000, IFD: ifd}}}
	}
	comp, err := ComposePyramid([]Image{mk("a", 0, 1), mk("b", 5647928, 2)}, &Collection{})
	if err != nil {
		t.Fatal(err)
	}
	cl := comp[0]
	size := wsireader.Size{W: cl.PixelSizeX, H: cl.PixelSizeY}
	if r := cl.Regions[1]; size.W != 55333 || r.OffsetX+r.PixelSizeX != 55334 {
		t.Fatalf("level 0 %v, region 1 ends at %d: not the case this test is for", size, r.OffsetX+r.PixelSizeX)
	}
	got := regionsOf(cl, size)
	want := []wsireader.Region{
		{Size: wsireader.Size{W: 36889, H: 1000}},
		{Origin: wsireader.Point{X: 18445}, Size: wsireader.Size{W: 36888, H: 1000}},
	}
	if !equalRegions(got, want) {
		t.Errorf("regionsOf = %v, want %v", got, want)
	}
	// A region with nothing inside the level is left out.
	cl.Regions = append(cl.Regions, RegionLevel{OffsetX: 55333, PixelSizeX: 5, PixelSizeY: 5})
	if got := regionsOf(cl, size); len(got) != 2 {
		t.Errorf("a region past the level: %v", got)
	}
}
