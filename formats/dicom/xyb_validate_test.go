package dicom_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestValidateXYBLabel: a Whole Slide Microscopy instance labeled XYB is a
// provisional-value Warning, at its level or, for the thumbnail, at -1/-1
// (#189). The dcmjs sample is relabeled in a temp folder ("RGB " → "XYB ",
// the same length); the committed files, labeled RGB, give no such finding.
func TestValidateXYBLabel(t *testing.T) {
	src := filepath.Join("testdata", "jxl", "jxl-dcmjs-xyb")
	dir := t.TempDir()
	names, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	pi := []byte{0x28, 0x00, 0x04, 0x00, 'C', 'S', 0x04, 0x00}
	for _, e := range names {
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		from, to := append(append([]byte{}, pi...), "RGB "...), append(append([]byte{}, pi...), "XYB "...)
		if bytes.Count(b, from) != 1 {
			t.Fatalf("%s: Photometric Interpretation RGB not found once", e.Name())
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), bytes.Replace(b, from, to, 1), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	provisional := func(r *wsireader.Report) map[[2]int]wsireader.Finding {
		out := map[[2]int]wsireader.Finding{}
		for _, f := range r.Findings {
			if f.Code == wsireader.CheckProvisionalValue {
				out[[2]int{f.Pyramid, f.Level}] = f
			}
		}
		return out
	}

	r, err := wsireader.ValidateFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := provisional(r)
	for _, at := range [][2]int{{0, 0}, {0, 1}, {-1, -1}} {
		f, ok := got[at]
		if !ok {
			t.Errorf("no provisional-value finding at pyramid %d level %d; findings %+v", at[0], at[1], r.Findings)
			continue
		}
		if f.Severity != wsireader.Warning || !strings.Contains(f.Message, "CP 2693") || !strings.Contains(f.Message, "XYB") {
			t.Errorf("at %v: %v %q, want a Warning naming XYB and CP 2693", at, f.Severity, f.Message)
		}
	}
	if len(got) != 3 {
		t.Errorf("%d provisional-value findings, want 3: %+v", len(got), got)
	}
	if !r.OK() {
		t.Errorf("report not OK: %+v", r.Findings)
	}

	r, err = wsireader.ValidateFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := provisional(r); len(got) != 0 {
		t.Errorf("committed (RGB-labeled) series: %+v, want no provisional-value finding", got)
	}
}
