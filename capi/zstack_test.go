package main

import (
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

// API 2.0's focal plane entry points on a real Z-stack (#42 step 5): the
// retina_large crop, 2 channels × 64 focal planes (and a second pyramid of
// 2 × 32), Gray8, the middle plane nominal.

const retinaFixture = "ome-tiff/retina_large_crop.ome.tiff"

func TestFocalPlanes(t *testing.T) {
	s, h := openSlide(t, retinaFixture)
	for pi, want := range []struct{ z, nominal int }{{64, 31}, {32, 15}} {
		n, nominal, st := testPyramidInfo(h, int32(pi))
		if st != statusOK || n != want.z || nominal != want.nominal {
			t.Fatalf("pyramid %d: wr_pyramid_info_get = %d focal planes, nominal %d, status %d; want %d, %d",
				pi, n, nominal, st, want.z, want.nominal)
		}
		pyr, _ := s.Pyramid(pi)
		for z := 0; z < n; z++ {
			off, st := testFocalPlaneInfo(h, int32(pi), int32(z))
			if st != statusOK || off != pyr.FocalPlanes[z].OffsetMicrons {
				t.Errorf("pyramid %d z %d: offset %v status %d, want %v", pi, z, off, st, pyr.FocalPlanes[z].OffsetMicrons)
			}
		}
		if _, st := testFocalPlaneInfo(h, int32(pi), int32(n)); st != errRange {
			t.Errorf("pyramid %d: focal plane %d status %d, want WR_ERR_RANGE", pi, n, st)
		}
		if _, st := testPlaneGet(h, int32(pi), 0, int32(n)); st != errRange {
			t.Errorf("pyramid %d: wr_plane_get(0, %d) status %d, want WR_ERR_RANGE", pi, n, st)
		}
	}

	// A plane away from the nominal one reads its own pixels, as the core.
	pl, st := testPlaneGet(h, 0, 1, 63)
	if st != statusOK {
		t.Fatalf("wr_plane_get(1, 63): %d", st)
	}
	if c, z, st := testPlaneZ(pl); st != statusOK || c != 1 || z != 63 {
		t.Errorf("wr_plane_info_get: c %d z %d status %d", c, z, st)
	}
	lv, st := testLevelGet(pl, 0)
	if st != statusOK {
		t.Fatalf("wr_level_get: %d", st)
	}
	got := testReadRegion(lv, 100, 50, 300, 200, nil, tightSize(300, 200, 1))
	if got.status != statusOK || got.samples != 1 || got.bits != 8 {
		t.Fatalf("wr_read_region: status %d, %d × %d bits", got.status, got.samples, got.bits)
	}
	pyr, _ := s.Pyramid(0)
	core, _ := pyr.Plane(1, 63)
	clv, _ := core.Level(0)
	want, err := clv.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: 100, Y: 50}, Size: wsireader.Size{W: 300, H: 200}})
	if err != nil || want.Format != decoder.Gray8 {
		t.Fatalf("core ReadRegion: %v", err)
	}
	if string(got.rows()) != string(pixRows(want)) {
		t.Error("wr_read_region of plane (1, 63) differs from the core's")
	}

	def, st := testDefaultPlane(h)
	if c, z, st2 := testPlaneZ(def); st != statusOK || st2 != statusOK || c != 0 || z != 31 {
		t.Errorf("wr_default_plane is (%d, %d), want (0, 31)", c, z)
	}
}
