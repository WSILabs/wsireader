package wsireader_test

import (
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestAssociatedImageHasAccessors is a compile-time conformance check that
// the AssociatedImage interface includes the three v1.0 accessors added in
// the API breaking pass (Task 7).
func TestAssociatedImageHasAccessors(t *testing.T) {
	var ai wsireader.AssociatedImage
	var _ interface {
		Encoding() (wsireader.AssociatedEncoding, bool)
		TIFFTags() (wsireader.TIFFTags, bool)
		IFDOffset() (int64, bool)
	} = ai
	t.Log("AssociatedImage carries Encoding/TIFFTags/IFDOffset — compile-time check passed")
}

func TestLevelZeroValue(t *testing.T) {
	// Zero-value sanity check. Level still carries inspection-only
	// metadata fields readable on a zero value (the unexported back-ref
	// is nil — a metadata-only Level can't read pixels).
	var lvl wsireader.Level
	if lvl.Index != 0 {
		t.Errorf("zero Level.Index: got %d, want 0", lvl.Index)
	}
}

func TestLevelLiteralFields(t *testing.T) {
	// The exported metadata fields are still populatable via struct
	// literal (the v1.0 receiver-method restructure only added an
	// unexported back-ref; all exported fields remain readable/writable).
	lvl := wsireader.Level{
		Index:       2,
		Size:        wsireader.Size{W: 1024, H: 768},
		TileSize:    wsireader.Size{W: 256, H: 256},
		Grid:        wsireader.Size{W: 4, H: 3},
		Compression: wsireader.CompressionJPEG,
		MPP:         wsireader.MPP{X: 0.25, Y: 0.25},
		TileOverlap: wsireader.Point{},
	}
	if lvl.Size.W != 1024 || lvl.TileSize.H != 256 || lvl.Grid.H != 3 {
		t.Errorf("literal fields not preserved: %+v", lvl)
	}
	// A Level that didn't come from a Slide has no plane.
	if lvl.Plane() != nil {
		t.Errorf("literal Level.Plane() = %p, want nil", lvl.Plane())
	}
}

func TestPyramidLiteralFields(t *testing.T) {
	img := wsireader.Pyramid{
		Name:   "primary",
		Index:  0,
		Planes: []wsireader.Plane{{Levels: []wsireader.Level{{Index: 0}, {Index: 1}}}},
	}
	if img.Name != "primary" || len(img.Planes) != 1 || img.LevelCount() != 2 {
		t.Errorf("Pyramid literal not preserved: %+v", img)
	}
	// A Plane that didn't come from a Slide has no pyramid.
	if p := &img.Planes[0]; p.Pyramid() != nil {
		t.Errorf("literal Plane.Pyramid() = %p, want nil", p.Pyramid())
	}
}
