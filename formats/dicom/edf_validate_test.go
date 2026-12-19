package dicom

import (
	"reflect"
	"testing"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

const (
	edfNone     = ""
	edfBothMsg  = "Extended Depth of Field (0048,0012) is YES without Number of Focal Planes (0048,0013) or Distance Between Focal Planes (0048,0014), which PS3.3 C.8.12.4 then requires (Type 1C)"
	edfPlaneMsg = "Extended Depth of Field (0048,0012) is YES without Number of Focal Planes (0048,0013), which PS3.3 C.8.12.4 then requires (Type 1C)"
	edfDistMsg  = "Extended Depth of Field (0048,0012) is YES without Distance Between Focal Planes (0048,0014), which PS3.3 C.8.12.4 then requires (Type 1C)"
)

func TestMissingEDF(t *testing.T) {
	for _, c := range []struct {
		edf, hasN, hasD bool
		want            string
	}{
		{false, false, false, edfNone}, // not EDF: nothing required
		{true, true, true, edfNone},
		{true, false, false, edfBothMsg},
		{true, false, true, edfPlaneMsg},
		{true, true, false, edfDistMsg},
	} {
		in := idicom.Instance{ExtendedDepthOfField: c.edf, HasEDFFocalPlanes: c.hasN, HasEDFFocalPlaneDistance: c.hasD}
		if got := missingEDF(in); got != c.want {
			t.Errorf("EDF %v, present %v %v: %q, want %q", c.edf, c.hasN, c.hasD, got, c.want)
		}
	}
	// Only presence counts: 0 planes 0 µm apart, recorded, is reported by
	// neither Validate nor the standard (which gives no range).
	in := idicom.Instance{ExtendedDepthOfField: true, HasEDFFocalPlanes: true, HasEDFFocalPlaneDistance: true}
	if got := missingEDF(in); got != "" {
		t.Errorf("recorded zeros: %q, want nothing", got)
	}
}

// edfFindings reports each EDF level instance lacking either attribute,
// at its pyramid and level, concatenation parts included; never a non-EDF
// instance (the Z-stack's lack both, as they may).
func TestEDFFindings(t *testing.T) {
	record := func(in *idicom.Instance, n, d bool) {
		in.HasEDFFocalPlanes, in.HasEDFFocalPlaneDistance = n, d
	}
	for _, c := range []struct {
		name string
		edit func(insts []idicom.Instance) []idicom.Instance
		want []edfFinding
	}{
		{name: "both recorded", edit: func(in []idicom.Instance) []idicom.Instance {
			record(&in[1], true, true) // e1
			record(&in[4], true, true) // e0
			return in
		}},
		{name: "level 0 lacks both, level 1 the distance", edit: func(in []idicom.Instance) []idicom.Instance {
			record(&in[1], true, false)
			return in
		}, want: []edfFinding{
			{0, 0, "pyramid 0 level 0 (e0): " + edfBothMsg},
			{0, 1, "pyramid 0 level 1 (e1): " + edfDistMsg},
		}},
		{name: "EDF levels only", edit: func(in []idicom.Instance) []idicom.Instance {
			record(&in[4], true, true)
			return []idicom.Instance{in[1], in[4]} // e1 lacks both
		}, want: []edfFinding{{0, 1, "level 1 (e1): " + edfBothMsg}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			insts, blobs := zSeries(t)
			tl, err := openSeriesFromInstances(c.edit(insts), blobOpener(blobs, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer tl.Close()
			if got := tl.edfFindings(); !reflect.DeepEqual(got, c.want) {
				t.Errorf("findings:\n got %+v\nwant %+v", got, c.want)
			}
		})
	}
}

// An EDF level stored as a concatenation is checked part by part: the
// part that lacks the attributes is the one named.
func TestEDFFindingsConcatenation(t *testing.T) {
	blobs := map[string][]byte{}
	add := func(in idicom.Instance) idicom.Instance {
		var frames [][]byte
		for i := 0; i < in.NumFrames; i++ {
			frames = append(frames, zFrame(in.Path, i))
		}
		blob := append([]byte("header"), buildEncapsulated(frames)...)
		blobs[in.Path] = blob
		in.PixelData = locate(t, blob)
		return in
	}
	a := zInst("e0a", 4, 2, 1, true) // 2 tiles, one per part
	a.NumFrames, a.ConcatenationUID, a.InConcatenationNumber = 1, "9.8", 1
	b := zInst("e0b", 4, 2, 1, true)
	b.NumFrames, b.ConcatenationUID, b.InConcatenationNumber, b.ConcatenationFrameOffset = 1, "9.8", 2, 1
	a.HasEDFFocalPlanes, a.HasEDFFocalPlaneDistance = true, true
	b.HasEDFFocalPlanes = true
	e1 := zInst("e1", 2, 1, 1, true)
	e1.HasEDFFocalPlanes, e1.HasEDFFocalPlaneDistance = true, true

	tl, err := openSeriesFromInstances([]idicom.Instance{add(b), add(e1), add(a)}, blobOpener(blobs, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	want := []edfFinding{{0, 0, "level 0 (e0b): " + edfDistMsg}}
	if got := tl.edfFindings(); !reflect.DeepEqual(got, want) {
		t.Errorf("findings:\n got %+v\nwant %+v", got, want)
	}
}

// A label, overview or thumbnail that says it is EDF is checked too: the
// 3DHISTECH thumbnail is EDF.
func TestEDFMissingAssociated(t *testing.T) {
	insts, blobs := zSeries(t)
	for i := range insts {
		if insts[i].ExtendedDepthOfField {
			insts[i].HasEDFFocalPlanes, insts[i].HasEDFFocalPlaneDistance = true, true
		}
	}
	thumb := dupInst("thumb", "thumb", "S", 100)
	thumb.ImageType = []string{"DERIVED", "PRIMARY", "THUMBNAIL", "RESAMPLED"}
	thumb.NumFrames = 1
	thumb.ExtendedDepthOfField, thumb.HasEDFFocalPlanes = true, true
	blob := append([]byte("header"), buildEncapsulated([][]byte{[]byte("thumb")})...)
	blobs["thumb"] = blob
	thumb.PixelData = locate(t, blob)

	tl, err := openSeriesFromInstances(append(insts, thumb), blobOpener(blobs, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	if got := tl.edfFindings(); len(got) != 0 {
		t.Errorf("level findings %+v, want none", got)
	}
	var got []string
	for _, a := range tl.AssociatedImages() {
		got = append(got, a.(*associatedImage).edfMissing)
	}
	if want := []string{"thumbnail (thumb): " + edfDistMsg}; !reflect.DeepEqual(got, want) {
		t.Errorf("associated:\n got %q\nwant %q", got, want)
	}
}

// A channel pyramid's findings name the channel plane, as validateLevel's
// do; channels at one level share the pyramid and level.
func TestEDFFindingsChannels(t *testing.T) {
	eng := func(path string) *levelEngine {
		in := idicom.Instance{Path: path, ExtendedDepthOfField: true, HasEDFFocalPlanes: true}
		return &levelEngine{info: levelInfo{inst: in, parts: []idicom.Instance{in}}}
	}
	tl := &Tiler{
		pyrs:   []wsireader.Pyramid{{Planes: make([]wsireader.Plane, 2)}},
		planes: [][]*levelEngine{{eng("c0")}, {eng("c1")}},
	}
	want := []edfFinding{
		{0, 0, "plane 0 level 0 (c0): " + edfDistMsg},
		{0, 0, "plane 1 level 0 (c1): " + edfDistMsg},
	}
	if got := tl.edfFindings(); !reflect.DeepEqual(got, want) {
		t.Errorf("findings:\n got %+v\nwant %+v", got, want)
	}
}
