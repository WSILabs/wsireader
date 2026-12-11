package dicom

import (
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

func TestSeriesInfoFromInstances(t *testing.T) {
	wsm := idicom.WSMStorageUID
	// Sorted by path, as scanWSMInstances returns them.
	insts := []idicom.Instance{
		{Path: "a1.dcm", SeriesUID: "A", SOPClassUID: wsm, ImageType: []string{"VOLUME"}, TotalCols: 600, TotalRows: 600, Manufacturer: "Beta", Model: "Y2", ObjectivePower: 20, SeriesNumber: "x7"},
		{Path: "b1.dcm", SeriesUID: "B", SOPClassUID: wsm, ImageType: []string{"THUMBNAIL"}, TotalCols: 100, TotalRows: 80},
		{Path: "b2.dcm", SeriesUID: "B", SOPClassUID: wsm, ImageType: []string{"VOLUME"}, TotalCols: 500, TotalRows: 400, Manufacturer: "wrong"},
		{Path: "b3.dcm", SeriesUID: "B", SOPClassUID: wsm, ImageType: []string{"VOLUME"}, TotalCols: 1000, TotalRows: 800,
			Manufacturer: "Acme", Model: "X1", ObjectivePower: 40, StudyUID: "S", FrameOfReferenceUID: "F",
			ContainerIdentifier: "C", SpecimenIdentifiers: []string{"s1", "s2"}, AccessionNumber: "ACC",
			SeriesDescription: "desc", SeriesNumber: "3"},
		{Path: "b4.dcm", SeriesUID: "B", SOPClassUID: wsm, ImageType: []string{"VOLUME"}, TotalCols: 1000, TotalRows: 800, Manufacturer: "tie loses"},
		{Path: "b5.dcm", SeriesUID: "B", SOPClassUID: wsm, ImageType: []string{"LABEL"}, TotalCols: 100, TotalRows: 80},
		{Path: "c1.dcm", SeriesUID: "C", SOPClassUID: wsm, ImageType: []string{"OVERVIEW"}, TotalCols: 100, TotalRows: 80, ContainerIdentifier: "overview only"},
	}
	got := seriesInfosFromInstances(insts, "B")
	sort.Slice(got, func(i, j int) bool { return got[i].SeriesUID < got[j].SeriesUID })
	if len(got) != 3 {
		t.Fatalf("got %d series, want 3", len(got))
	}
	abs := func(p string) string { a, _ := filepath.Abs(p); return a }

	a := got[0]
	if a.SeriesUID != "A" || a.LevelCount != 1 || a.InstanceCount != 1 || a.Manufacturer != "Beta" ||
		a.Magnification != 20 || a.HasSeriesNumber || a.Dominant || a.OpenPath != abs("a1.dcm") ||
		!reflect.DeepEqual(a.Roles, []string{"VOLUME"}) {
		t.Errorf("series A = %+v", a)
	}

	want := SeriesInfo{
		SeriesUID: "B", LevelCount: 3, InstanceCount: 5, Manufacturer: "Acme", Model: "X1", Magnification: 40,
		StudyUID: "S", FrameOfReferenceUID: "F", ContainerIdentifier: "C", SpecimenIdentifiers: []string{"s1", "s2"},
		AccessionNumber: "ACC", SeriesDescription: "desc", SeriesNumber: 3, HasSeriesNumber: true,
		Roles: []string{"VOLUME", "LABEL", "THUMBNAIL"}, OpenPath: abs("b3.dcm"), Dominant: true,
	}
	if !reflect.DeepEqual(got[1], want) {
		t.Errorf("series B\n got %+v\nwant %+v", got[1], want)
	}

	c := got[2]
	if c.LevelCount != 0 || c.ContainerIdentifier != "overview only" || c.OpenPath != abs("c1.dcm") ||
		!reflect.DeepEqual(c.Roles, []string{"OVERVIEW"}) || c.Dominant {
		t.Errorf("series C = %+v", c)
	}
}

func TestDominantSeriesUID(t *testing.T) {
	vol := func(uid string) idicom.Instance {
		return idicom.Instance{SeriesUID: uid, ImageType: []string{"VOLUME"}}
	}
	lbl := func(uid string) idicom.Instance { return idicom.Instance{SeriesUID: uid, ImageType: []string{"LABEL"}} }
	cases := []struct {
		name  string
		insts []idicom.Instance
		want  string
	}{
		{"empty", nil, ""},
		{"most volumes", []idicom.Instance{vol("1"), vol("2"), vol("2"), lbl("1"), lbl("1")}, "2"},
		{"tie first uid", []idicom.Instance{vol("2"), vol("1")}, "1"},
		{"tie first uid reversed", []idicom.Instance{vol("1"), vol("2")}, "1"},
		{"no volumes", []idicom.Instance{lbl("b"), lbl("a")}, "a"},
	}
	for _, c := range cases {
		if got := dominantSeriesUID(c.insts); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
