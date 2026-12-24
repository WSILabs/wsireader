package bif

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/bifxml"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// openBIFPath opens a BIF for internal tests, skipping when it is absent.
func openBIFPath(t *testing.T, path string) *Tiler {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Skipf("%s not present", path)
	}
	t.Cleanup(func() { f.Close() })
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	tf, err := tiff.Open(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	tl, err := New().Open(tf, nil)
	if err != nil {
		t.Fatal(err)
	}
	return tl
}

// aoiCells lists each scanned AOI's image-grid cells, in document order,
// from the EncodeInfo itself: a DP AOI's <Frame> nodes; a legacy AOI's
// NumCols × NumRows grid at its AoiOrigin / tile size (paired with the
// AoiOrigin of the same position, as the legacy layout pairs them).
func aoiCells(tl *Tiler) [][][2]int {
	ei := tl.encodeInfo
	tw, th := tl.levelImpls[0].tileSize.W, tl.levelImpls[0].tileSize.H
	var out [][][2]int
	for i, ii := range ei.ImageInfos {
		var cells [][2]int
		if tl.gen == GenerationLegacyIScan {
			if !ii.AOIScanned || i >= len(ei.AoiOrigins) {
				continue
			}
			o := ei.AoiOrigins[i]
			for r := 0; r < ii.NumRows; r++ {
				for c := 0; c < ii.NumCols; c++ {
					cells = append(cells, [2]int{o.OriginX/tw + c, o.OriginY/th + r})
				}
			}
		} else {
			for _, f := range ii.Frames {
				cells = append(cells, [2]int{f.Col, f.Row})
			}
		}
		if len(cells) > 0 {
			out = append(out, cells)
		}
	}
	return out
}

// unitHull is the bounding box, at level li, of the compositing units the
// level draws for cells, clipped to the level: what a region read of the
// level shows of that AOI.
func unitHull(t *testing.T, tl *Tiler, li int, cells [][2]int) wsireader.Region {
	t.Helper()
	l := tl.levelImpls[li]
	uw, uh := l.unitSize()
	x0, y0, x1, y1 := math.MaxInt, math.MaxInt, math.MinInt, math.MinInt
	for _, c := range cells {
		x, y, ok := l.TileOrigin(c[0], c[1])
		if !ok {
			continue
		}
		x0, y0 = min(x0, x), min(y0, y)
		x1, y1 = max(x1, min(x+uw, l.size.W)), max(y1, min(y+uh, l.size.H))
	}
	if x0 == math.MaxInt {
		t.Fatalf("level %d: no cell of the AOI is placed", li)
	}
	return wsireader.Region{Origin: wsireader.Point{X: x0, Y: y0}, Size: wsireader.Size{W: x1 - x0, H: y1 - y0}}
}

// TestRegions checks the regions BIF reports (#145): one per scanned AOI,
// in document order, each the bounding box of its tiles at level 0; and at
// every reduced level the AOI's units sit within 1.5 px of that rectangle
// scaled by the level's size over level 0's on each axis (what
// Pyramid.Regions documents).
func TestRegions(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	reg := func(x, y, w, h int) wsireader.Region {
		return wsireader.Region{Origin: wsireader.Point{X: x, Y: y}, Size: wsireader.Size{W: w, H: h}}
	}
	seeds := filepath.Join("..", "..", "tests", "fuzz", "testdata", "seeds")
	cases := []struct {
		name, path string
		local      bool
		regions    int
		want       []wsireader.Region // nil: only the count
	}{
		// The fuzz seed: two scanned 2×2 AOIs and an unscanned one.
		{"bif-legacy.bif", filepath.Join(seeds, "bif-legacy.bif"), false, 2, nil},
		// The DP seed: one AOI of six frames, one of them empty.
		{"bif-dp200.bif", filepath.Join(seeds, "bif-dp200.bif"), false, 1, nil},
		// Local only. OS-2 has two scanned AOIs and an unscanned one; its
		// regions agree with where OpenSlide draws the AOIs (bif.md).
		{"OS-2.bif", filepath.Join(dir, "bif", "OS-2.bif"), true, 2,
			[]wsireader.Region{reg(0, 31472, 10171, 21389), reg(28274, 0, 86786, 76560)}},
		{"OS-1.bif", filepath.Join(dir, "bif", "OS-1.bif"), true, 1, nil},
		{"Ventana-1.bif", filepath.Join(dir, "bif", "Ventana-1.bif"), true, 1, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.local && dir == "" {
				t.Skip("WSIREADER_TESTDIR unset")
			}
			tl := openBIFPath(t, c.path)
			regions := tl.images[0].Regions
			if len(regions) != c.regions {
				t.Fatalf("%d regions (%v), want %d", len(regions), regions, c.regions)
			}
			for i, w := range c.want {
				if regions[i] != w {
					t.Errorf("region %d = %v, want %v", i, regions[i], w)
				}
			}
			aois := aoiCells(tl)
			if len(aois) != len(regions) {
				t.Fatalf("%d scanned AOIs in the EncodeInfo, %d regions", len(aois), len(regions))
			}
			l0 := tl.levelImpls[0].size
			worst := 0.0
			for li, l := range tl.levelImpls {
				if li > 0 && l.subtileL0 == nil {
					continue // a level not drawn from the level-0 frames
				}
				sx, sy := float64(l0.W)/float64(l.size.W), float64(l0.H)/float64(l.size.H)
				for a, cells := range aois {
					got, r := unitHull(t, tl, li, cells), regions[a]
					if li == 0 {
						if got != r {
							t.Errorf("region %d = %v, its tiles' bounding box %v", a, r, got)
						}
						continue
					}
					d := edgeDrift(r, got, sx, sy)
					worst = math.Max(worst, d)
					if d > 1.5 {
						t.Errorf("level %d AOI %d: drawn at %v, level-0 %v scaled by (%.3f, %.3f) is %.2f px away",
							li, a, got, r, sx, sy, d)
					}
				}
			}
			t.Logf("regions %v; worst edge %.2f px from level 0 scaled", regions, worst)
		})
	}
}

// edgeDrift is the largest distance between an edge of got and the same
// edge of r scaled down by (sx, sy).
func edgeDrift(r, got wsireader.Region, sx, sy float64) float64 {
	d := 0.0
	for _, e := range [4][2]float64{
		{float64(r.Origin.X) / sx, float64(got.Origin.X)},
		{float64(r.Origin.Y) / sy, float64(got.Origin.Y)},
		{float64(r.Origin.X+r.Size.W) / sx, float64(got.Origin.X + got.Size.W)},
		{float64(r.Origin.Y+r.Size.H) / sy, float64(got.Origin.Y + got.Size.H)},
	} {
		d = math.Max(d, math.Abs(e[0]-e[1]))
	}
	return d
}

// TestLayoutRegions pins Layout.Regions on hand-built layouts.
func TestLayoutRegions(t *testing.T) {
	reg := func(x, y, w, h int) wsireader.Region {
		return wsireader.Region{Origin: wsireader.Point{X: x, Y: y}, Size: wsireader.Size{W: w, H: h}}
	}
	// The naive grid knows no AOIs.
	if r := BuildLayout(StitchInput{Cols: 2, Rows: 2, TileW: 100, TileH: 100}).Regions(); r != nil {
		t.Errorf("naive layout: Regions = %v, want nil", r)
	}

	// Legacy: TestBuildLegacyLayoutMultiAOI's slide. AOI0 at Pos-X 0 and
	// AOI2 at Pos-X 5000, each two 1000-px tiles 900 px apart; AOI1 is
	// unscanned, so the regions are AOI0 and AOI2.
	mk := func(scanned bool, cols, posX, ox int) bifxml.ImageInfo {
		ii := bifxml.ImageInfo{AOIScanned: scanned, NumCols: cols, NumRows: 1, PosX: posX}
		if scanned {
			serp := func(c int) int { return imageToSerpentine(c, 0, cols, 1) + 1 }
			for c := 0; c+1 < cols; c++ {
				ii.Joints = append(ii.Joints, bifxml.TileJoint{FlagJoined: true, Direction: "RIGHT",
					Tile1: serp(c), Tile2: serp(c + 1), OverlapX: ox, Confidence: 100})
			}
		}
		return ii
	}
	legacy := &bifxml.EncodeInfo{Ver: 2,
		ImageInfos: []bifxml.ImageInfo{mk(true, 2, 0, 100), mk(false, 3, 0, 0), mk(true, 2, 5000, 100)},
		AoiOrigins: []bifxml.AoiOrigin{{Index: 0}, {Index: 1, OriginX: 2048}, {Index: 2, OriginX: 5120}},
	}
	l := BuildLayout(StitchInput{Cols: 7, Rows: 1, TileW: 1000, TileH: 1000, EncodeInfo: legacy, Generation: GenerationLegacyIScan})
	want := []wsireader.Region{reg(0, 0, 1900, 1000), reg(5000, 0, 1900, 1000)}
	if got := l.Regions(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("legacy: Regions = %v, want %v", got, want)
	}

	// DP: two AOIs of two frames each, each with a confident LEFT joint
	// that overlaps 100 px. No DP slide with several AOIs exists to show
	// how its frames and joints relate across AOIs, so this pins only the
	// bookkeeping: each region is the box of its own AOI's placements.
	// AOI0's joint compacts its second frame to x = 900. AOI1's frames sit
	// at image columns 2 and 3, which its joint (indices local to the AOI)
	// doesn't name, so they stay on the grid, moved down by its origin.
	dp := func(aoi, col0 int) bifxml.ImageInfo {
		return bifxml.ImageInfo{AOIScanned: true, AOIIndex: aoi, NumCols: 2, NumRows: 1,
			Frames: []bifxml.Frame{{Col: col0, Row: 0}, {Col: col0 + 1, Row: 0}},
			Joints: []bifxml.TileJoint{{FlagJoined: true, Direction: "LEFT", Tile1: 1, Tile2: 2, OverlapX: 100, Confidence: 100}}}
	}
	ei := &bifxml.EncodeInfo{Ver: 2,
		ImageInfos: []bifxml.ImageInfo{dp(0, 0), dp(1, 2)},
		AoiOrigins: []bifxml.AoiOrigin{{Index: 0}, {Index: 1, OriginY: 1000}},
	}
	l = BuildLayout(StitchInput{Cols: 4, Rows: 2, TileW: 1000, TileH: 1000, EncodeInfo: ei, Generation: GenerationSpecCompliant})
	want = []wsireader.Region{reg(0, 0, 1900, 1000), reg(2000, 1000, 2000, 1000)}
	if got := l.Regions(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("DP: Regions = %v, want %v (placements %+v)", got, want, l.Placements())
	}
}
