package main

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
)

// openPath opens a slide by path and registers a handle for it.
func openPath(t *testing.T, path string) (*wsireader.Slide, uint64) {
	t.Helper()
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatalf("OpenFile(%s): %v", path, err)
	}
	h := handles.addSlide(s)
	t.Cleanup(func() {
		if st := testClose(h); st != statusOK {
			t.Errorf("wr_close: %d", st)
		}
	})
	return s, h
}

// API 2.6 (#125): focal_plane_spacing_unknown on an OME-TIFF Z-stack
// without PhysicalSizeZ, and with it. Every offset is 0 when unknown, and
// a 2.4-sized struct doesn't get the field. The metadata JSON says the
// same.
func TestFocalPlaneSpacingUnknown(t *testing.T) {
	for _, c := range []struct {
		file    string
		unknown int
		offsets []float64
	}{
		{"rgb-zstack-nophysz.ome.tif", 1, []float64{0, 0, 0}},
		{"rgb-zstack.ome.tif", 0, []float64{-2, 0, 2}},
	} {
		s, h := openPath(t, filepath.Join("..", "formats", "ometiff", "testdata", c.file))
		unknown, old, st := testPyramidSpacingUnknown(h, 0)
		if st != statusOK || unknown != c.unknown || old != 7 {
			t.Errorf("%s: focal_plane_spacing_unknown %d (2.4 struct: %d), status %d; want %d (untouched 7)",
				c.file, unknown, old, st, c.unknown)
		}
		for z, want := range c.offsets {
			if off, st := testFocalPlaneInfo(h, 0, int32(z)); st != statusOK || off != want {
				t.Errorf("%s z %d: offset %v status %d, want %v", c.file, z, off, st, want)
			}
		}
		// The one-plane pyramid beside it has no spacing to know.
		if unknown, _, st := testPyramidSpacingUnknown(h, 1); st != statusOK || unknown != 0 {
			t.Errorf("%s pyramid 1: focal_plane_spacing_unknown %d, status %d; want 0", c.file, unknown, st)
		}
		pyr, _ := s.Pyramid(0)
		jp, err := pyramidJSON(pyr)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(jp)
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		if got := doc["focal_plane_spacing_unknown"]; got != (c.unknown == 1) {
			t.Errorf("%s: JSON focal_plane_spacing_unknown = %v", c.file, got)
		}
	}
}
