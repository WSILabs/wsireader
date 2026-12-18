package dicom

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

// Every EDF instance of the 3DHISTECH crop records Number of Focal Planes
// 5 and Distance Between Focal Planes 1 µm (#96); the others record
// neither. pydicom counts 11 EDF instances (10 VOLUME, the THUMBNAIL) and
// 13 others (11 VOLUME, the LABEL, the OVERVIEW).
func TestParseEDFProvenance(t *testing.T) {
	dir := localDICOM(t, "3DHISTECH-ZSTACK-crop")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var edf, other int
	for _, e := range entries {
		in, err := ParseInstance(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		n, d := in.EDFFocalPlanes, in.EDFFocalPlaneDistance
		if in.ExtendedDepthOfField {
			edf++
			if n != 5 || d != 1 {
				t.Errorf("%s (EDF): %d focal planes %g µm apart, want 5, 1", e.Name(), n, d)
			}
		} else {
			other++
			if n != 0 || d != 0 {
				t.Errorf("%s (not EDF): %d focal planes %g µm apart, want 0, 0", e.Name(), n, d)
			}
		}
	}
	if edf != 11 || other != 13 {
		t.Errorf("%d EDF and %d other instances, want 11 and 13", edf, other)
	}
}

func TestFloat32Decimal(t *testing.T) {
	for _, c := range []struct{ in, want float64 }{
		{float64(float32(0.3)), 0.3},
		{float64(float32(1)), 1},
		{float64(float32(2.5)), 2.5},
		{0.1, 0.1}, // not a float32 value (an FD): as is
		{0, 0},
		{math.Inf(1), math.Inf(1)},
	} {
		if got := float32Decimal(c.in); got != c.want {
			t.Errorf("float32Decimal(%v) = %v, want %v", c.in, got, c.want)
		}
	}
	if got := float32Decimal(math.NaN()); !math.IsNaN(got) {
		t.Errorf("float32Decimal(NaN) = %v", got)
	}
}
