package dicom

import (
	"fmt"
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
		SeriesUID: "B", LevelCount: 2 /* 500×400 and 1000×800 (b3, b4 share a size) */, InstanceCount: 5, Manufacturer: "Acme", Model: "X1", Magnification: 40,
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
	vol := func(uid string, w int) idicom.Instance {
		return idicom.Instance{SeriesUID: uid, ImageType: []string{"VOLUME"}, TotalCols: w, TotalRows: w}
	}
	lbl := func(uid string) idicom.Instance { return idicom.Instance{SeriesUID: uid, ImageType: []string{"LABEL"}} }
	// A fluorescence series: 3 optical paths × 2 levels, 6 instances.
	fl := []idicom.Instance{vol("f", 100), vol("f", 100), vol("f", 100), vol("f", 50), vol("f", 50), vol("f", 50)}
	cases := []struct {
		name  string
		insts []idicom.Instance
		want  string
	}{
		{"empty", nil, ""},
		{"most levels", []idicom.Instance{vol("1", 100), vol("2", 100), vol("2", 50), lbl("1"), lbl("1")}, "2"},
		{"tie first uid", []idicom.Instance{vol("2", 100), vol("1", 100)}, "1"},
		{"tie first uid reversed", []idicom.Instance{vol("1", 100), vol("2", 100)}, "1"},
		// Levels, not instances: 3 brightfield levels beat 2 fluorescence
		// levels of 3 optical paths each.
		{"levels not instances", append(fl, vol("z", 100), vol("z", 50), vol("z", 25)), "z"},
		{"no volumes", []idicom.Instance{lbl("b"), lbl("a")}, "a"},
	}
	for _, c := range cases {
		if got := dominantSeriesUID(c.insts, nil); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// Among series tied on levels, the first whose JPEG label, overview and
// thumbnail pass the marker walk opens (#89: 3DHISTECH's folder holds two
// complete copies, and the first UID's overview starts over after 1 MiB).
// Those images are read only on a tie, and every file read is closed.
func TestDominantSeriesUIDPrefersIntact(t *testing.T) {
	const (
		jpegOK      = "\xFF\xD8\xFF\xFE\x00\x04ok\xFF\xD9"
		jpegRestart = "\xFF\xD8\xFF\xFE\x00\x04ok\xFF\xD8" // a second SOI, no EOI
	)
	blobs := map[string][]byte{}
	series := func(uid, overview string, levels int) []idicom.Instance {
		var out []idicom.Instance
		for l, w := 0, 512; l < levels; l, w = l+1, w/2 {
			out = append(out, idicom.Instance{SeriesUID: uid, Path: fmt.Sprintf("%s-vol%d", uid, l),
				ImageType: []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"}, TotalCols: w, TotalRows: w})
		}
		if overview == "" {
			return out
		}
		path := fmt.Sprintf("%s-overview-%d", uid, len(blobs)) // unique across cases
		ov := idicom.Instance{SeriesUID: uid, Path: path, ImageType: []string{"ORIGINAL", "PRIMARY", "OVERVIEW", "NONE"},
			TransferSyntax: "1.2.840.10008.1.2.4.50", TotalCols: 4, TotalRows: 4, TileCols: 4, TileRows: 4, NumFrames: 1}
		if overview != "missing" {
			blobs[path] = append([]byte("X"), buildEncapsulated([][]byte{[]byte(overview)})...)
			ov.PixelData = locate(t, blobs[path])
		}
		return append(out, ov)
	}
	cat := func(ss ...[]idicom.Instance) []idicom.Instance {
		var out []idicom.Instance
		for _, s := range ss {
			out = append(out, s...)
		}
		return out
	}
	cases := []struct {
		name  string
		insts []idicom.Instance
		want  string
		reads int    // overview files opened
		first string // the first UID among the tied: what a nil opener picks
	}{
		{"damaged first copy loses", cat(series("A", jpegRestart, 2), series("B", jpegOK, 2)), "B", 2, "A"},
		{"unreadable first copy loses", cat(series("A", "missing", 2), series("B", jpegOK, 2)), "B", 2, "A"},
		{"both intact: first UID", cat(series("A", jpegOK, 2), series("B", jpegOK, 2)), "A", 1, "A"},
		{"both damaged: first UID", cat(series("A", jpegRestart, 2), series("B", jpegRestart, 2)), "A", 2, "A"},
		{"no associated images is intact", cat(series("A", jpegRestart, 2), series("B", "", 2)), "B", 1, "A"},
		{"no tie: no reads", cat(series("A", jpegRestart, 3), series("B", jpegOK, 2)), "A", 0, "A"},
		{"a damaged copy outside the tie isn't read", cat(series("A", jpegRestart, 1), series("B", jpegOK, 2), series("C", jpegOK, 2)), "B", 1, "B"},
	}
	for _, c := range cases {
		closed := map[string]int{}
		if got := dominantSeriesUID(c.insts, blobOpener(blobs, closed)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		n := 0
		for _, k := range closed {
			n += k
		}
		if n != c.reads {
			t.Errorf("%s: %d overview reads (closed %v), want %d", c.name, n, closed, c.reads)
		}
		if got := dominantSeriesUID(c.insts, nil); got != c.first {
			t.Errorf("%s: without an opener got %q, want %q", c.name, got, c.first)
		}
	}
}
