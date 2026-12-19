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

// API 2.2's extended_depth_of_field on the DICOM Z-stack of #85, as cropped
// in wsi-fixtures v16: an EDF pyramid, then a Z-stack of 5 planes 1 µm
// apart, nominal z = 2. A 2.0-sized wr_pyramid_info doesn't get the field.
// API 2.4 (#96): the EDF image was made from 5 focal planes 1 µm apart;
// a 2.2-sized struct doesn't get those fields.
func TestDICOMZStack(t *testing.T) {
	_, h := openSlide(t, "dicom/3DHISTECH-ZSTACK-crop")
	for pi, want := range []struct {
		edf, z, nominal, edfPlanes int
		edfSpacing                 float64
	}{{1, 1, 0, 5, 1}, {0, 5, 2, 0, 0}} {
		edf, old, st := testPyramidEDF(h, int32(pi))
		if st != statusOK || edf != want.edf || old != 7 {
			t.Errorf("pyramid %d: extended_depth_of_field %d (2.0 struct: %d), status %d; want %d (untouched 7)", pi, edf, old, st, want.edf)
		}
		n, d, edf22, nOld, dOld, st := testPyramidEDFProvenance(h, int32(pi))
		if st != statusOK || n != want.edfPlanes || d != want.edfSpacing || edf22 != want.edf || nOld != 7 || dOld != 7.5 {
			t.Errorf("pyramid %d: edf_focal_planes %d, spacing %g (2.2 struct: extended_depth_of_field %d, %d, %g), status %d; want %d, %g (%d, untouched 7, 7.5)",
				pi, n, d, edf22, nOld, dOld, st, want.edfPlanes, want.edfSpacing, want.edf)
		}
		n, nominal, st := testPyramidInfo(h, int32(pi))
		if st != statusOK || n != want.z || nominal != want.nominal {
			t.Errorf("pyramid %d: %d focal planes, nominal %d, status %d", pi, n, nominal, st)
		}
	}
	for z, want := range []float64{-2, -1, 0, 1, 2} {
		if off, st := testFocalPlaneInfo(h, 1, int32(z)); st != statusOK || off != want {
			t.Errorf("z %d: offset %v status %d, want %v", z, off, st, want)
		}
	}
	if pl, st := testDefaultPlane(h); st != statusOK {
		t.Errorf("wr_default_plane: %d", st)
	} else if c, z, st := testPlaneZ(pl); st != statusOK || c != 0 || z != 0 {
		t.Errorf("default plane c %d z %d status %d, want the EDF plane", c, z, st)
	}
}

// 3DHISTECH's thumbnail swaps its Total Pixel Matrix against its frame
// (2024 × 896 for an 896 × 2024 JPEG). Its size comes from the frame (#87),
// so a C caller that sizes its buffer from a size query, and keeps the
// query's stride, reads it: before, the query said 2024 wide and the decode
// failed with WR_ERR_BUFFER.
func TestDICOMThumbnailSize(t *testing.T) {
	_, h := openSlide(t, "dicom/3DHISTECH-ZSTACK-crop")
	for i := int32(0); ; i++ {
		typ, w, ht, st := testAssociatedInfo(h, i)
		if st != statusOK {
			t.Fatalf("no thumbnail (index %d: status %d)", i, st)
		}
		if typ != "thumbnail" {
			continue
		}
		if w != 896 || ht != 2024 {
			t.Errorf("wr_associated_info: %d × %d, want the frame's 896 × 2024", w, ht)
		}
		q := testAssociatedDecode(h, i, nil, -1, 0)
		if q.status != statusOK || q.width != 896 || q.height != 2024 {
			t.Fatalf("size query: status %d, %d × %d", q.status, q.width, q.height)
		}
		got := testAssociatedDecode(h, i, nil, q.stride*q.height, q.stride)
		if got.status != statusOK {
			t.Fatalf("decode with the query's stride: status %d", got.status)
		}
		if got.width != 896 || got.height != 2024 {
			t.Errorf("decoded %d × %d, want 896 × 2024", got.width, got.height)
		}
		return
	}
}
