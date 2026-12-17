package dicom

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// chanLevel is a fluorescence VOLUME level of optical path id: one
// unsigned 16-bit MONOCHROME2 native instance of w×h in 256-px tiles.
func chanLevel(id string, w, h int) levelInfo {
	in := idicom.Instance{
		Path: "path" + id, TotalCols: w, TotalRows: h, TileCols: 256, TileRows: 256,
		SamplesPerPixel: 1, Photometric: "MONOCHROME2", BitsAllocated: 16, BitsStored: 16,
		TransferSyntax: "1.2.840.10008.1.2.1", NumOpticalPaths: 1,
		OpticalPathIDs: []string{id},
		OpticalPaths:   []idicom.OpticalPath{{ID: id, Description: "marker " + id, IlluminationTypes: []string{idicom.IlluminationEpifluorescence}, WavelengthNM: 485}},
	}
	return levelInfo{inst: in, parts: []idicom.Instance{in}}
}

// series2x2 is paths ids at two levels, largest first (as assembleSeries
// sorts them).
func seriesOf(ids ...string) []levelInfo {
	var out []levelInfo
	for _, id := range ids {
		out = append(out, chanLevel(id, 1000, 800))
	}
	for _, id := range ids {
		out = append(out, chanLevel(id, 500, 400))
	}
	return out
}

func TestChannelPlanesOrderAndGeometry(t *testing.T) {
	planes, paths, err := channelPlanes(seriesOf("10", "2", "0", "1"))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i, p := range paths {
		ids = append(ids, p.ID)
		if len(planes[i]) != 2 || planes[i][0].inst.TotalCols != 1000 || planes[i][1].inst.TotalCols != 500 {
			t.Errorf("plane %d levels wrong", i)
		}
		if planes[i][0].inst.OpticalPaths[0].ID != p.ID {
			t.Errorf("plane %d holds path %s, want %s", i, planes[i][0].inst.OpticalPaths[0].ID, p.ID)
		}
	}
	if want := []string{"0", "1", "2", "10"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("order %v, want %v (numeric)", ids, want)
	}
	ch := channelsOf(paths, 16)
	if ch[3].Name != "marker 10" || ch[3].BitsStored != 16 || ch[3].Samples != 1 || ch[3].Color != nil ||
		ch[3].Properties["dicom.optical_path_id"] != "10" || ch[3].Properties["dicom.illumination_wavelength_nm"] != "485" {
		t.Errorf("channel 3 = %+v", ch[3])
	}
}

func TestOrderPathIDs(t *testing.T) {
	for _, tc := range []struct{ in, want []string }{
		{[]string{"10", "9", "1"}, []string{"1", "9", "10"}},
		{[]string{"b", "10", "a"}, []string{"10", "a", "b"}}, // not all numbers: as strings
		{[]string{"01", "2"}, []string{"01", "2"}},           // "01" isn't canonical: as strings
		{[]string{"-1", "3"}, []string{"-1", "3"}},
	} {
		got := append([]string(nil), tc.in...)
		orderPathIDs(got)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("orderPathIDs(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestIsFluorescence(t *testing.T) {
	if fl, err := isFluorescence(seriesOf("0", "1")); !fl || err != nil {
		t.Errorf("fluorescence series: %v, %v", fl, err)
	}
	bf := chanLevel("0", 1000, 800)
	bf.inst.OpticalPaths[0].IlluminationTypes = []string{idicom.IlluminationBrightfield}
	if fl, err := isFluorescence([]levelInfo{bf}); fl || err != nil {
		t.Errorf("brightfield: %v, %v", fl, err)
	}
	none := chanLevel("0", 1000, 800)
	none.inst.OpticalPaths[0].IlluminationTypes = nil
	if fl, err := isFluorescence([]levelInfo{none}); fl || err != nil {
		t.Errorf("no illumination code: %v, %v", fl, err)
	}
	if _, err := isFluorescence(append(seriesOf("0"), bf)); !errors.Is(err, wsireader.ErrUnsupportedFormat) {
		t.Errorf("mixed: err %v, want ErrUnsupportedFormat", err)
	}
}

// TestChannelPlanesRefusals: layouts no sample has, refused naming what is
// missing.
func TestChannelPlanesRefusals(t *testing.T) {
	edit := func(f func(ls []levelInfo) []levelInfo) []levelInfo { return f(seriesOf("0", "1")) }
	for _, tc := range []struct {
		name   string
		levels []levelInfo
		want   string
	}{
		{"two paths in one instance", edit(func(ls []levelInfo) []levelInfo {
			ls[0].inst.OpticalPaths = append(ls[0].inst.OpticalPaths, ls[1].inst.OpticalPaths[0])
			return ls
		}), "holds 2 optical paths"},
		{"focal planes", edit(func(ls []levelInfo) []levelInfo { ls[0].inst.FocalPlanes = 3; return ls }), "holds 3 focal planes"},
		{"signed", edit(func(ls []levelInfo) []levelInfo { ls[1].inst.PixelRepresentation = 1; return ls }), "signed samples"},
		{"12 of 16 bits", edit(func(ls []levelInfo) []levelInfo { ls[2].inst.BitsStored = 12; return ls }), "12 of 16 bits stored"},
		{"mixed depths", edit(func(ls []levelInfo) []levelInfo {
			ls[3].inst.BitsAllocated, ls[3].inst.BitsStored = 8, 8
			return ls
		}), "8-bit samples where others have 16"},
		{"RGB", edit(func(ls []levelInfo) []levelInfo {
			ls[0].inst.SamplesPerPixel, ls[0].inst.Photometric = 3, "RGB"
			return ls
		}), "want one MONOCHROME2 sample"},
		{"HTJ2K", edit(func(ls []levelInfo) []levelInfo {
			ls[0].inst.TransferSyntax = "1.2.840.10008.1.2.4.201"
			ls[0].inst.PixelData.Encapsulated = true
			return ls
		}), "doesn't decode to gray"},
		{"16-bit JPEG baseline", edit(func(ls []levelInfo) []levelInfo {
			ls[0].inst.TransferSyntax = "1.2.840.10008.1.2.4.50"
			ls[0].inst.PixelData.Encapsulated = true
			return ls
		}), "doesn't decode to gray"},
		{"levels differ", edit(func(ls []levelInfo) []levelInfo {
			return ls[:3] // path 1 has no 500×400 level
		}), "channels whose levels differ"},
		{"tile sizes differ", edit(func(ls []levelInfo) []levelInfo { ls[3].inst.TileCols = 512; return ls }), "channels whose levels differ"},
	} {
		_, _, err := channelPlanes(tc.levels)
		if !errors.Is(err, wsireader.ErrUnsupportedFormat) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want ErrUnsupportedFormat mentioning %q", tc.name, err, tc.want)
		}
	}
	// Two instances of one path at the same size: ambiguous, as for
	// brightfield.
	dup := append(seriesOf("0"), chanLevel("0", 1000, 800))
	dup[1], dup[2] = dup[2], dup[1]
	if _, _, err := channelPlanes(dup); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("duplicate level: err %v, want ambiguous", err)
	}
}

// TestSinglePathFallback: a fluorescence series with one optical path opens
// as a channel plane when the channel checks pass. When they fail (here 12
// of 16 bits stored), it opens as one plane as it did before #42 step 4,
// instead of being refused. With several paths, the failure stands.
func TestSinglePathFallback(t *testing.T) {
	insts := func(ids []string, edit func(*idicom.Instance)) []idicom.Instance {
		var out []idicom.Instance
		for _, l := range seriesOf(ids...) {
			in := l.inst
			in.SOPClassUID = idicom.WSMStorageUID
			in.ImageType = []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"}
			in.DimOrg = "TILED_FULL"
			if edit != nil {
				edit(&in)
			}
			out = append(out, in)
		}
		return out
	}
	twelve := func(in *idicom.Instance) { in.BitsStored = 12 }

	s, err := assembleSeries(insts([]string{"7"}, nil))
	if err != nil || !s.pyrs[0].channels || len(s.pyrs[0].planes) != 1 || len(s.pyrs[0].planes[0]) != 2 {
		t.Errorf("one path: channels %v, %d planes, err %v; want one channel plane of 2 levels", s.pyrs[0].channels, len(s.pyrs[0].planes), err)
	}
	s, err = assembleSeries(insts([]string{"7"}, twelve))
	if err != nil || s.pyrs[0].channels || len(s.pyrs[0].planes) != 1 || len(s.levels()) != 2 {
		t.Errorf("one path, 12 of 16 bits: channels %v, %d planes, err %v; want one plane as before", s.pyrs[0].channels, len(s.pyrs[0].planes), err)
	}
	if _, err := assembleSeries(insts([]string{"7", "8"}, twelve)); !errors.Is(err, wsireader.ErrUnsupportedFormat) || !strings.Contains(err.Error(), "12 of 16 bits stored") {
		t.Errorf("two paths, 12 of 16 bits: err %v, want the refusal", err)
	}
}
