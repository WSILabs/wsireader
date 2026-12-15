package dicom_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/formats/dicom"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// jp2kDir returns the local 3DHISTECH-JP2K fixture (5 VOLUME instances, one
// series), skipping when absent.
func jp2kDir(t *testing.T) string {
	t.Helper()
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	dir := filepath.Join(base, "dicom", "3DHISTECH-JP2K")
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	return dir
}

// seriesUIDOf parses the Series Instance UID of dir's first .dcm.
func seriesUIDOf(t *testing.T, dir string) string {
	t.Helper()
	dcms, _ := filepath.Glob(filepath.Join(dir, "*.dcm"))
	if len(dcms) == 0 {
		t.Fatalf("no .dcm in %s", dir)
	}
	in, err := idicom.ParseInstance(dcms[0])
	if err != nil {
		t.Fatal(err)
	}
	return in.SeriesUID
}

// withLastDigit returns uid with its last character replaced by d — a
// same-length UID, so byte-patching a file keeps its element lengths.
func withLastDigit(uid string, d byte) string {
	b := []byte(uid)
	b[len(b)-1] = d
	return string(b)
}

// cloneSeries copies the first n (0 = all) .dcm files of src into dst as
// prefix+name, replacing every occurrence of oldUID with newUID (same
// length). With newUID == oldUID it is a plain copy.
func cloneSeries(t *testing.T, src, dst, prefix, oldUID, newUID string, n int) {
	t.Helper()
	if len(oldUID) != len(newUID) {
		t.Fatalf("UIDs differ in length: %q vs %q", oldUID, newUID)
	}
	dcms, _ := filepath.Glob(filepath.Join(src, "*.dcm"))
	if n > 0 && n < len(dcms) {
		dcms = dcms[:n]
	}
	for _, p := range dcms {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(b, []byte(oldUID)) {
			t.Fatalf("%s does not contain series UID %s", p, oldUID)
		}
		b = bytes.ReplaceAll(b, []byte(oldUID), []byte(newUID))
		if newUID != oldUID {
			// A different series needs its own SOP Instance UIDs: sharing the
			// originals' would make its files conflicting instances (#15).
			in, err := idicom.ParseInstance(p)
			if err != nil {
				t.Fatal(err)
			}
			sop := in.SOPInstanceUID
			d := sop[len(sop)-1]
			nd := '0' + (d-'0'+1)%10
			b = bytes.ReplaceAll(b, []byte(sop), []byte(withLastDigit(sop, nd)))
		}
		if err := os.WriteFile(filepath.Join(dst, prefix+filepath.Base(p)), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func listOrFail(t *testing.T, path string) []dicom.SeriesInfo {
	t.Helper()
	got, err := dicom.ListWSMSeries(path)
	if err != nil {
		t.Fatalf("ListWSMSeries(%s): %v", path, err)
	}
	return got
}

func openedSeriesUID(t *testing.T, tl *dicom.Tiler, err error) string {
	t.Helper()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer tl.Close()
	md, ok := dicom.MetadataOf(tl)
	if !ok {
		t.Fatal("MetadataOf: not a DICOM tiler")
	}
	return md.SeriesUID
}

func dominantOf(t *testing.T, list []dicom.SeriesInfo) string {
	t.Helper()
	uid := ""
	for _, s := range list {
		if s.Dominant {
			if uid != "" {
				t.Fatalf("two dominant series: %s and %s", uid, s.SeriesUID)
			}
			uid = s.SeriesUID
		}
	}
	if uid == "" {
		t.Fatal("no dominant series")
	}
	return uid
}

// TestTwoSeriesFolder: the original 5-VOLUME series plus a 3-VOLUME clone
// whose UID sorts first. The count wins over the UID order.
func TestTwoSeriesFolder(t *testing.T) {
	src := jp2kDir(t)
	orig := seriesUIDOf(t, src)
	low := withLastDigit(orig, '0') // sorts before orig, but fewer levels
	if low >= orig {
		t.Fatalf("test UID %s doesn't sort before %s", low, orig)
	}
	dir := t.TempDir()
	cloneSeries(t, src, dir, "a_", orig, orig, 0)
	cloneSeries(t, src, dir, "b_", orig, low, 3)

	list := listOrFail(t, dir)
	if len(list) != 2 || list[0].SeriesUID != low || list[1].SeriesUID != orig {
		t.Fatalf("list = %+v", list)
	}
	if list[0].LevelCount != 3 || list[1].LevelCount != 5 || list[1].InstanceCount != 5 {
		t.Errorf("level counts = %d/%d", list[0].LevelCount, list[1].LevelCount)
	}
	if dom := dominantOf(t, list); dom != orig {
		t.Errorf("dominant = %s, want %s (most VOLUME)", dom, orig)
	}
	for _, s := range list {
		if !filepath.IsAbs(s.OpenPath) || !reflect.DeepEqual(s.Roles, []string{"VOLUME"}) ||
			s.ContainerIdentifier != "826" || s.AccessionNumber != "A20210527083722" ||
			!reflect.DeepEqual(s.SpecimenIdentifiers, []string{"Unknown_0_20210527083722"}) ||
			s.HasSeriesNumber || s.SeriesDescription != "" || s.StudyUID == "" || s.FrameOfReferenceUID == "" {
			t.Errorf("series %s = %+v", s.SeriesUID, s)
		}
	}
	// open_path is the level-0 VOLUME file.
	if got, want := filepath.Base(list[1].OpenPath), "a_000010.dcm"; got != want {
		t.Errorf("open_path = %s, want %s", got, want)
	}

	// KEY INVARIANT: OpenSeries(dir) opens the series flagged dominant.
	tl, err := dicom.OpenSeries(dir)
	if got := openedSeriesUID(t, tl, err); got != dominantOf(t, list) {
		t.Errorf("OpenSeries(dir) opened %s, list says dominant %s", got, dominantOf(t, list))
	}

	for _, s := range list {
		tl, err := dicom.OpenSeries(s.OpenPath)
		if got := openedSeriesUID(t, tl, err); got != s.SeriesUID {
			t.Errorf("OpenSeries(open_path of %s) opened %s", s.SeriesUID, got)
		}
		tl, err = dicom.OpenSeriesUID(dir, s.SeriesUID)
		if got := openedSeriesUID(t, tl, err); got != s.SeriesUID {
			t.Errorf("OpenSeriesUID(dir, %s) opened %s", s.SeriesUID, got)
		}
		tl, err = dicom.OpenSeriesUID(s.OpenPath, s.SeriesUID)
		if got := openedSeriesUID(t, tl, err); got != s.SeriesUID {
			t.Errorf("OpenSeriesUID(open_path, own uid) opened %s", got)
		}
		// Single-file listing: one dominant entry, the same summary.
		one := listOrFail(t, s.OpenPath)
		if len(one) != 1 || !one[0].Dominant || one[0].SeriesUID != s.SeriesUID || one[0].LevelCount != s.LevelCount {
			t.Errorf("ListWSMSeries(%s) = %+v", s.OpenPath, one)
		}
	}
	if _, err := dicom.OpenSeriesUID(dir, "1.2.3.4"); !errors.Is(err, wsireader.ErrDICOMSeriesNotFound) {
		t.Errorf("unknown UID: err = %v, want ErrDICOMSeriesNotFound", err)
	}
	if _, err := dicom.OpenSeriesUID(list[0].OpenPath, orig); !errors.Is(err, wsireader.ErrDICOMSeriesNotFound) {
		t.Errorf(".dcm of another series: err = %v, want ErrDICOMSeriesNotFound", err)
	}

	// Repeated listings are identical.
	for i := 0; i < 3; i++ {
		if again := listOrFail(t, dir); !reflect.DeepEqual(again, list) {
			t.Fatalf("listing %d differs:\n%+v\n%+v", i, again, list)
		}
	}

	// Metadata of the opened slide.
	tl, err = dicom.OpenSeries(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	md, _ := dicom.MetadataOf(tl)
	if md.SeriesCount != 2 || md.Properties["dicom.series_count"] != "2" {
		t.Errorf("series count = %d / %q, want 2", md.SeriesCount, md.Properties["dicom.series_count"])
	}
}

// TestTwoSeriesTie: two 5-VOLUME series tie; the lexicographically first
// UID wins whichever side the original is on.
func TestTwoSeriesTie(t *testing.T) {
	src := jp2kDir(t)
	orig := seriesUIDOf(t, src)
	for _, c := range []struct {
		name  string
		clone string
		want  string
	}{
		{"clone sorts first", withLastDigit(orig, '0'), withLastDigit(orig, '0')},
		{"original sorts first", withLastDigit(orig, '9'), orig},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.clone == orig {
				t.Skip("clone UID equals the original")
			}
			dir := t.TempDir()
			cloneSeries(t, src, dir, "a_", orig, orig, 0)
			cloneSeries(t, src, dir, "b_", orig, c.clone, 0)
			list := listOrFail(t, dir)
			if dom := dominantOf(t, list); dom != c.want {
				t.Errorf("dominant = %s, want %s", dom, c.want)
			}
			tl, err := dicom.OpenSeries(dir)
			if got := openedSeriesUID(t, tl, err); got != c.want {
				t.Errorf("OpenSeries(dir) opened %s, want %s", got, c.want)
			}
		})
	}
}

// TestOpenFileDICOMSeriesUID covers the root option end to end.
func TestOpenFileDICOMSeriesUID(t *testing.T) {
	src := jp2kDir(t)
	orig := seriesUIDOf(t, src)
	low := withLastDigit(orig, '0')
	dir := t.TempDir()
	cloneSeries(t, src, dir, "a_", orig, orig, 0)
	cloneSeries(t, src, dir, "b_", orig, low, 3)

	for _, uid := range []string{orig, low, " " + low + "\x00"} {
		s, err := wsireader.OpenFile(dir, wsireader.WithDICOMSeriesUID(uid))
		if err != nil {
			t.Fatalf("OpenFile(dir, %q): %v", uid, err)
		}
		md, _ := dicom.MetadataOf(s)
		want := orig
		if uid != orig {
			want = low
		}
		if md.SeriesUID != want || s.Metadata().Properties["dicom.SeriesInstanceUID"] != want {
			t.Errorf("OpenFile(dir, %q) opened %s", uid, md.SeriesUID)
		}
		s.Close()
	}
	// Empty / blank UID: the default (dominant) series.
	s, err := wsireader.OpenFile(dir, wsireader.WithDICOMSeriesUID(" \x00"))
	if err != nil {
		t.Fatal(err)
	}
	if md, _ := dicom.MetadataOf(s); md.SeriesUID != orig {
		t.Errorf("blank UID opened %s, want dominant %s", md.SeriesUID, orig)
	}
	s.Close()

	if _, err := wsireader.OpenFile(dir, wsireader.WithDICOMSeriesUID("1.2")); !errors.Is(err, wsireader.ErrDICOMSeriesNotFound) {
		t.Errorf("unknown UID: %v", err)
	}
	if _, err := wsireader.OpenFile(filepath.Join(dir, "b_000010.dcm"), wsireader.WithDICOMSeriesUID(orig)); !errors.Is(err, wsireader.ErrDICOMSeriesNotFound) {
		t.Errorf(".dcm of another series: %v", err)
	}
	if _, err := wsireader.OpenFile(filepath.Join(dir, "nope"), wsireader.WithDICOMSeriesUID(orig)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing path: %v", err)
	}
	// A non-DICOM file is an unsupported format, not a fall-through.
	txt := filepath.Join(dir, "x.svs")
	if err := os.WriteFile(txt, []byte("not a slide"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := wsireader.OpenFile(txt, wsireader.WithDICOMSeriesUID("1.2")); !errors.Is(err, wsireader.ErrUnsupportedFormat) {
		t.Errorf("non-DICOM file: %v", err)
	}
	empty := t.TempDir()
	if _, err := wsireader.OpenFile(empty, wsireader.WithDICOMSeriesUID("1.2")); !errors.Is(err, wsireader.ErrUnsupportedFormat) {
		t.Errorf("non-DICOM folder: %v", err)
	}
}

// TestOpenFileSVSWithSeriesUID: a real non-DICOM slide with a UID set fails
// as unsupported instead of opening as SVS.
func TestOpenFileSVSWithSeriesUID(t *testing.T) {
	base := os.Getenv("WSIREADER_TESTDIR")
	svs := filepath.Join(base, "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(svs); base == "" || err != nil {
		t.Skip("CMU-1-Small-Region.svs absent")
	}
	if _, err := wsireader.OpenFile(svs, wsireader.WithDICOMSeriesUID("1.2")); !errors.Is(err, wsireader.ErrUnsupportedFormat) {
		t.Errorf("OpenFile(svs, uid): err = %v, want ErrUnsupportedFormat", err)
	}
	if _, err := dicom.ListWSMSeries(svs); !errors.Is(err, wsireader.ErrUnsupportedFormat) {
		t.Errorf("ListWSMSeries(svs): err = %v, want ErrUnsupportedFormat", err)
	}
}

// TestDICOMProperties: the dicom.* properties of the opened fixtures.
func TestDICOMProperties(t *testing.T) {
	s, err := wsireader.OpenFile(jp2kDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got := s.Metadata().Properties
	want := map[string]string{
		"dicom.SeriesInstanceUID":   "2.25.136442225281759786635460287190404012567",
		"dicom.StudyInstanceUID":    "2.25.229657274315044610913259338298080404914",
		"dicom.ContainerIdentifier": "826",
		"dicom.AccessionNumber":     "A20210527083722",
		"dicom.series_count":        "1",
		// No dicom.SeriesNumber (present but empty) or SeriesDescription.
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("properties\n got %v\nwant %v", got, want)
	}
	if md, _ := dicom.MetadataOf(s); md.SeriesCount != 1 {
		t.Errorf("SeriesCount = %d", md.SeriesCount)
	}
}

// TestListGrundiumRoles: a series with associated images lists every role
// in the fixed order, and its series number.
func TestListGrundiumRoles(t *testing.T) {
	base := os.Getenv("WSIREADER_TESTDIR")
	dir := filepath.Join(base, "dicom", "scan_621_grundium_dicom")
	if _, err := os.Stat(dir); base == "" || err != nil {
		t.Skip("scan_621_grundium_dicom absent")
	}
	list := listOrFail(t, dir)
	if len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
	s := list[0]
	if !reflect.DeepEqual(s.Roles, []string{"VOLUME", "LABEL", "OVERVIEW", "THUMBNAIL"}) ||
		s.LevelCount != 3 || s.InstanceCount != 6 || !s.HasSeriesNumber || s.SeriesNumber != 1 ||
		s.ContainerIdentifier != "scan_621_" || !reflect.DeepEqual(s.SpecimenIdentifiers, []string{"scan_621_"}) ||
		s.AccessionNumber != "" || !s.Dominant || filepath.Base(s.OpenPath) != "scan_621__pyr00.dcm" {
		t.Errorf("grundium = %+v", s)
	}
}

// TestRawTileOutOfBounds: a tile past the grid is ErrTileOutOfBounds (the
// C API's WR_ERR_RANGE), not an unclassified error.
func TestRawTileOutOfBounds(t *testing.T) {
	s, err := wsireader.OpenFile(jp2kDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l := &s.Default().Levels[0]
	for _, p := range [][2]int{{l.Grid.W, 0}, {0, l.Grid.H}, {-1, 0}} {
		if _, err := l.Tile(p[0], p[1]); !errors.Is(err, wsireader.ErrTileOutOfBounds) {
			t.Errorf("Tile(%d,%d): err = %v, want ErrTileOutOfBounds", p[0], p[1], err)
		}
	}
}
