package dicom_test

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/wsilabs/wsireader/formats/dicom"
)

func histech1(t *testing.T) string {
	t.Helper()
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	dir := filepath.Join(base, "dicom", "3DHISTECH-1")
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	return dir
}

func TestListWSMSeriesSingleSeries(t *testing.T) {
	got, err := dicom.ListWSMSeries(leica4(t))
	if err != nil {
		t.Fatalf("ListWSMSeries: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d series, want 1: %+v", len(got), got)
	}
	if got[0].SeriesUID == "" || got[0].LevelCount < 1 {
		t.Errorf("series = %+v", got[0])
	}
}

// linkOrCopy makes dst refer to src: a symlink, else a hard link (Windows
// without symlink rights), else a copy.
func linkOrCopy(t *testing.T, src, dst string) {
	t.Helper()
	if os.Symlink(src, dst) == nil || os.Link(src, dst) == nil {
		return
	}
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestListWSMSeriesMultiSeries links the .dcm of two different-series
// fixtures into one temp dir; the combined dir must report strictly more
// series than either fixture alone (i.e. the second series is detected).
func TestListWSMSeriesMultiSeries(t *testing.T) {
	a, b := leica4(t), histech1(t)
	soloA, err := dicom.ListWSMSeries(a)
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	n := 0
	for _, srcDir := range []string{a, b} {
		dcms, _ := filepath.Glob(filepath.Join(srcDir, "*.dcm"))
		for _, p := range dcms {
			abs, err := filepath.Abs(p)
			if err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(tmp, fmt.Sprintf("%04d.dcm", n))
			linkOrCopy(t, abs, link)
			n++
		}
	}
	got, err := dicom.ListWSMSeries(tmp)
	if err != nil {
		t.Fatalf("ListWSMSeries(combined): %v", err)
	}
	if len(got) <= len(soloA) {
		t.Fatalf("combined %d series not > leica-only %d: %+v", len(got), len(soloA), got)
	}
	if !sort.SliceIsSorted(got, func(i, j int) bool { return got[i].SeriesUID < got[j].SeriesUID }) {
		t.Errorf("not sorted by SeriesUID: %+v", got)
	}
}

func TestListWSMSeriesSingleFile(t *testing.T) {
	dcms, _ := filepath.Glob(filepath.Join(leica4(t), "*.dcm"))
	if len(dcms) == 0 {
		t.Skip("no .dcm in fixture")
	}
	got, err := dicom.ListWSMSeries(dcms[0])
	if err != nil {
		t.Fatalf("ListWSMSeries(file): %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("single-file got %d series, want 1: %+v", len(got), got)
	}
}

func TestListWSMSeriesNoWSM(t *testing.T) {
	got, err := dicom.ListWSMSeries(t.TempDir())
	if err != nil {
		t.Fatalf("empty dir should not error: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("empty dir got %d series, want 0", len(got))
	}
}
