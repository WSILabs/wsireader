package dicom_test

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// JPEG XL transfer syntaxes, as the samples store them.
const (
	ts110 = "1.2.840.10008.1.2.4.110"
	ts111 = "1.2.840.10008.1.2.4.111"
	ts112 = "1.2.840.10008.1.2.4.112"
)

// seriesEdit changes one file's bytes.
type seriesEdit func(t *testing.T, name string, b []byte) []byte

// editedSeries copies the series in testdata/jxl/dir to a temp folder,
// applying edits to each file, and returns the folder.
func editedSeries(t *testing.T, dir string, edits ...seriesEdit) string {
	t.Helper()
	src := filepath.Join("testdata", "jxl", dir)
	out := t.TempDir()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, edit := range edits {
			b = edit(t, e.Name(), b)
		}
		if err := os.WriteFile(filepath.Join(out, e.Name()), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// withPhotometric sets Photometric Interpretation (0028,0004) to pi,
// padded to even length with a space. Its explicit VR little endian
// element is rewritten in place; nothing in the samples records an offset
// past it.
func withPhotometric(pi string) seriesEdit {
	return func(t *testing.T, name string, b []byte) []byte {
		t.Helper()
		hdr := []byte{0x28, 0x00, 0x04, 0x00, 'C', 'S'}
		if bytes.Count(b, hdr) != 1 {
			t.Fatalf("%s: Photometric Interpretation found %d times", name, bytes.Count(b, hdr))
		}
		i := bytes.Index(b, hdr)
		end := i + 8 + int(binary.LittleEndian.Uint16(b[i+6:]))
		if len(pi)%2 == 1 {
			pi += " "
		}
		elem := binary.LittleEndian.AppendUint16(append([]byte{}, hdr...), uint16(len(pi)))
		elem = append(elem, pi...)
		return append(append(append([]byte{}, b[:i]...), elem...), b[end:]...)
	}
}

// withSyntax changes the transfer syntax from one JPEG XL syntax to
// another (the same length) in each file that has it.
func withSyntax(from, to string) seriesEdit {
	return func(t *testing.T, name string, b []byte) []byte {
		t.Helper()
		switch n := bytes.Count(b, []byte(from)); n {
		case 0:
			return b
		case 1:
			return bytes.Replace(b, []byte(from), []byte(to), 1)
		default:
			t.Fatalf("%s: %s found %d times", name, from, n)
		}
		return nil
	}
}

// The messages of TestPhotometricContradiction (photometric_mismatch_test.go).
const (
	vTail      = "; JPEG XL decoders ignore the label (PS3.5 8.2.15), so the frames read the same, but a copier that keeps the label passes on "
	vRGBasXYB  = "Photometric Interpretation (0028,0004) is RGB and the first frame is coded in XYB" + vTail + "RGB"
	vRGBasYCC  = "Photometric Interpretation (0028,0004) is RGB and the first frame is coded in YCbCr; PS3.3 C.8.12.4.1.5 says RGB \"is not used when the compressed components are actually YBR\"" + vTail + "RGB"
	vXYBasRGB  = "Photometric Interpretation (0028,0004) is XYB and the first frame is coded in RGB, not XYB" + vTail + "XYB"
	vXYBasYCC  = "Photometric Interpretation (0028,0004) is XYB and the first frame is coded in YCbCr, not XYB" + vTail + "XYB"
	vYBRasRGB  = "Photometric Interpretation (0028,0004) is YBR_FULL_422 and the first frame is coded in RGB, not YCbCr" + vTail + "YBR_FULL_422"
	vYBRasXYB  = "Photometric Interpretation (0028,0004) is YBR_FULL_422 and the first frame is coded in XYB, not YCbCr" + vTail + "YBR_FULL_422"
	vYBROnly   = ", and PS3.5 Table 8.2.15-1 allows YBR_FULL_422 for three samples only under 1.2.840.10008.1.2.4.111 (JPEG XL JPEG Recompression)"
	vYBRin112  = "Photometric Interpretation (0028,0004) is YBR_FULL_422 under transfer syntax 1.2.840.10008.1.2.4.112 (JPEG XL)" + vYBROnly + vTail + "YBR_FULL_422"
	vYBRin110R = "Photometric Interpretation (0028,0004) is YBR_FULL_422 under transfer syntax 1.2.840.10008.1.2.4.110 (JPEG XL Lossless)" + vYBROnly + "; the first frame is coded in RGB, not YCbCr" + vTail + "YBR_FULL_422"
)

// TestValidatePhotometricMismatch: a JPEG XL instance whose Photometric
// Interpretation contradicts how its first frame is coded, or YBR_FULL_422
// under .110 or .112, is one photometric-mismatch Warning, at its level or,
// for the thumbnail, at -1/-1. The samples (testdata/jxl/PROVENANCE.md)
// are relabeled, or their transfer syntax changed, in a temp folder; only
// the dcmjs series has the mismatch as committed (frames coded in XYB,
// labeled RGB). A label that matches its coding, a coding that is unknown
// and a syntax that isn't JPEG XL give none (photometric_mismatch_test.go
// has those the samples can't make).
func TestValidatePhotometricMismatch(t *testing.T) {
	committed := func(dir string) func(t *testing.T) string {
		return func(t *testing.T) string { return filepath.Join("testdata", "jxl", dir) }
	}
	edited := func(dir string, edits ...seriesEdit) func(t *testing.T) string {
		return func(t *testing.T) string { return editedSeries(t, dir, edits...) }
	}
	all3 := func(msg string) []string { return []string{"thumbnail", msg, "level 0", msg, "level 1", msg} }
	levels := func(msg string) []string { return []string{"level 0", msg, "level 1", msg} }
	for _, c := range []struct {
		name string
		dir  func(t *testing.T) string
		// want is where and what, in pairs: "thumbnail", "level 0" or
		// "level 1", then the message after the location.
		want []string
		// provisional counts the XYB labels on JPEG XL or JPEG
		// instances, each a provisional-value Warning (#189).
		provisional int
	}{
		{"(a) RGB coded XYB, as committed", committed("jxl-dcmjs-xyb"), all3(vRGBasXYB), 0},
		{"(b) RGB coded YCbCr", edited("jxl-jpeg", withPhotometric("RGB")), all3(vRGBasYCC), 0},
		{"(c) XYB coded RGB", edited("jxl-wsitools", withPhotometric("XYB")), levels(vXYBasRGB), 3}, // a JPEG thumbnail
		{"(c) XYB coded YCbCr", edited("jxl-jpeg", withPhotometric("XYB")), all3(vXYBasYCC), 3},
		{"(d) YBR_FULL_422 coded RGB", edited("jxl-lossless", withSyntax(ts110, ts111), withPhotometric("YBR_FULL_422")), all3(vYBRasRGB), 0},
		{"(d) YBR_FULL_422 coded XYB", edited("jxl-dcmjs-xyb", withSyntax(ts112, ts111), withPhotometric("YBR_FULL_422")), all3(vYBRasXYB), 0},
		{"(e) YBR_FULL_422 under .112", edited("jxl-jpeg", withSyntax(ts111, ts112)), all3(vYBRin112), 0},
		{"(e) and (d): YBR_FULL_422 under .110, coded RGB", edited("jxl-lossless", withPhotometric("YBR_FULL_422")), all3(vYBRin110R), 0},
		{"YBR_FULL_422 coded YCbCr under .111, as committed", committed("jxl-jpeg"), nil, 0},
		{"RGB coded RGB under .110, as committed", committed("jxl-lossless"), nil, 0},
		{"RGB coded RGB under .112, as committed", committed("jxl-wsitools"), nil, 0},
		{"XYB coded XYB", edited("jxl-dcmjs-xyb", withPhotometric("XYB")), nil, 3},
		{"JPEG, as committed", committed("jpeg"), nil, 0},
		{"JPEG labeled RGB", edited("jpeg", withPhotometric("RGB")), nil, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := c.dir(t)
			r, err := wsireader.ValidateFile(dir)
			if err != nil {
				t.Fatal(err)
			}
			file := map[string]string{"thumbnail": "thumbnail.dcm", "level 0": "level-0.dcm", "level 1": "level-1.dcm"}
			var want, got []string
			for i := 0; i < len(c.want); i += 2 {
				want = append(want, c.want[i]+" ("+filepath.Join(dir, file[c.want[i]])+"): "+c.want[i+1])
			}
			at := map[string][2]int{"thumbnail": {-1, -1}, "level 0": {0, 0}, "level 1": {0, 1}}
			provisional := 0
			for _, f := range r.Findings {
				switch f.Code {
				case wsireader.CheckPhotometricMismatch:
					got = append(got, f.Message)
					where, _, _ := strings.Cut(f.Message, " (")
					if f.Severity != wsireader.Warning || f.Count != 1 || at[where] != [2]int{f.Pyramid, f.Level} {
						t.Errorf("%s: %v ×%d at %d/%d, want one Warning at %v", where, f.Severity, f.Count, f.Pyramid, f.Level, at[where])
					}
				case wsireader.CheckProvisionalValue:
					provisional += f.Count
				default:
					t.Errorf("unexpected finding %+v", f)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("photometric-mismatch findings:\n got %q\nwant %q", got, want)
			}
			if provisional != c.provisional {
				t.Errorf("%d provisional-value findings, want %d", provisional, c.provisional)
			}
			if !r.OK() {
				t.Errorf("report not OK: %+v", r.Findings)
			}
		})
	}
}
