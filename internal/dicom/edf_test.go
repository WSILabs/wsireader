package dicom

import (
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
		hasN, hasD := in.HasEDFFocalPlanes, in.HasEDFFocalPlaneDistance
		if in.ExtendedDepthOfField {
			edf++
			if n != 5 || d != 1 || !hasN || !hasD {
				t.Errorf("%s (EDF): %d focal planes %g µm apart, present %v %v; want 5, 1, both present", e.Name(), n, d, hasN, hasD)
			}
		} else {
			other++
			if n != 0 || d != 0 || hasN || hasD {
				t.Errorf("%s (not EDF): %d focal planes %g µm apart, present %v %v; want neither", e.Name(), n, d, hasN, hasD)
			}
		}
	}
	if edf != 11 || other != 13 {
		t.Errorf("%d EDF and %d other instances, want 11 and 13", edf, other)
	}
}
