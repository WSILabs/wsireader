package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"unsafe"
)

// API 2.7 (#145): region_count and wr_region_info_get, on a three-region
// Leica SCN, a two-AOI BIF and a slide without regions (one covering
// level 0). A 2.6-sized wr_pyramid_info doesn't get region_count, and the
// metadata JSON lists the same regions.
func TestRegions(t *testing.T) {
	type rect struct{ x, y, w, h int }
	for _, c := range []struct {
		path string
		want []rect
	}{
		{filepath.Join("..", "formats", "leicascn", "testdata", "regions.scn"),
			[]rect{{0, 0, 150, 100}, {170, 37, 120, 88}, {100, 70, 80, 60}}},
		{filepath.Join("..", "tests", "fuzz", "testdata", "seeds", "bif-legacy.bif"),
			[]rect{{0, 2, 61, 78}, {58, 0, 62, 77}}},
		{filepath.Join("..", "formats", "leicascn", "testdata", "channels.scn"), nil},
	} {
		name := filepath.Base(c.path)
		s, h := openPath(t, c.path)
		pyr, _ := s.Pyramid(0)
		if c.want == nil { // one region covering level 0
			sz := pyr.Size()
			c.want = []rect{{0, 0, sz.W, sz.H}}
		}
		n, old, st := testPyramidRegionCount(h, 0)
		if st != statusOK || n != len(c.want) || old != 7 {
			t.Errorf("%s: region_count %d (2.6 struct: %d), status %d; want %d (untouched 7)", name, n, old, st, len(c.want))
		}
		for i, w := range c.want {
			x, y, rw, rh, st := testRegionInfo(h, 0, int32(i), 0)
			if st != statusOK || (rect{x, y, rw, rh}) != w {
				t.Errorf("%s region %d: %v, status %d; want %v", name, i, rect{x, y, rw, rh}, st, w)
			}
		}
		for _, r := range []int32{-1, int32(len(c.want))} {
			if _, _, _, _, st := testRegionInfo(h, 0, r, 0); st != errRange {
				t.Errorf("%s region %d: status %d, want WR_ERR_RANGE (%d)", name, r, st, errRange)
			}
		}
		if _, _, _, _, st := testRegionInfo(h, 1, 0, 0); st != errRange {
			t.Errorf("%s pyramid 1: status %d, want WR_ERR_RANGE", name, st)
		}
		// A struct_size short of the 2.7 layout is refused.
		if _, _, _, _, st := testRegionInfo(h, 0, 0, unsafe.Sizeof(uint32(0))); st != errArg {
			t.Errorf("%s: short struct_size: status %d, want WR_ERR_ARG (%d)", name, st, errArg)
		}

		jp, err := pyramidJSON(pyr)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(jp)
		var doc struct {
			Regions []struct{ X, Y, Width, Height int } `json:"regions"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc.Regions) != len(c.want) {
			t.Fatalf("%s: JSON regions %s, want %v", name, b, c.want)
		}
		for i, r := range doc.Regions {
			if (rect{r.X, r.Y, r.Width, r.Height}) != c.want[i] {
				t.Errorf("%s: JSON region %d = %+v, want %v", name, i, r, c.want[i])
			}
		}
	}
}
