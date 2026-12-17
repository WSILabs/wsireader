package dicom

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// idcFixture returns an IDC series folder from wsi-fixtures v11, or skips.
func idcFixture(t *testing.T, name string) string {
	t.Helper()
	d := filepath.Join(fixtureBase(t), name)
	if _, err := os.Stat(d); err != nil {
		t.Skipf("%s not available (wsi-fixtures v11)", name)
	}
	return d
}

// IDC htan_ohsu: 12 channels × 5 levels, one optical path per instance,
// all epifluorescence. It opens as one pyramid of 12 Gray8 planes, ordered
// by Optical Path Identifier as numbers ("0" … "11"), named by Optical Path
// Description (#42 step 4). It used to be refused (and before #36, each
// instance became a level).
func TestIDCOHSUChannelPlanes(t *testing.T) {
	d := idcFixture(t, "IDC-HTAN-OHSU")
	r, err := openForHook(d)
	if err != nil {
		t.Fatal(err)
	}
	tl := r.(*Tiler)
	defer tl.Close()
	pyr := tl.pyrs[0]
	if len(pyr.Channels) != 12 || len(pyr.Planes) != 12 || len(pyr.FocalPlanes) != 1 {
		t.Fatalf("%d channels, %d planes, %d focal planes; want 12, 12, 1", len(pyr.Channels), len(pyr.Planes), len(pyr.FocalPlanes))
	}
	for c, want := range map[int]string{0: "NUCLEI", 1: "TRYPTASE", 2: "CD68", 3: "CSF1R", 11: "CD45"} {
		ch := pyr.Channels[c]
		if ch.Name != want || ch.Samples != 1 || ch.BitsStored != 8 || ch.Color != nil || ch.Properties["dicom.optical_path_id"] != strconv.Itoa(c) {
			t.Errorf("channel %d = %+v, want %q, 1 sample of 8 bits, no color, path id %d", c, ch, want, c)
		}
	}
	sizes := []wsireader.Size{{W: 3582, H: 1932}, {W: 1791, H: 966}, {W: 895, H: 483}, {W: 447, H: 241}, {W: 223, H: 120}}
	for c, p := range pyr.Planes {
		if len(p.Levels) != len(sizes) {
			t.Fatalf("plane %d: %d levels, want %d", c, len(p.Levels), len(sizes))
		}
		for i, l := range p.Levels {
			if l.Size != sizes[i] || l.Compression != wsireader.CompressionNone {
				t.Errorf("plane %d level %d: %v %v, want %v uncompressed", c, i, l.Size, l.Compression, sizes[i])
			}
		}
	}
	// Each plane reads its own instance.
	a, err := tl.ImageRawTile(0, 4, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := tl.ImageRawTile(11, 4, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if string(a) == string(b) {
		t.Error("planes 0 and 11 returned the same raw tile")
	}
}

// IDC tcga_hnsc: a 2040×1536 level 0 and a 144×54 uncompressed VOLUME
// instance imaging half its height at 14.17× its spacing. The stray instance
// is left out (one level, as wsidicom reads it) and Validate warns.
func TestIDCStrayInstanceLeftOut(t *testing.T) {
	d := idcFixture(t, "IDC-TCGA-HNSC")
	r, err := openForHook(d)
	if err != nil {
		t.Fatal(err)
	}
	tl := r.(*Tiler)
	defer tl.Close()
	if n := len(tl.pyrs[0].Planes[0].Levels); n != 1 || tl.pyrs[0].Planes[0].Levels[0].Size != (wsireader.Size{W: 2040, H: 1536}) {
		t.Fatalf("levels = %+v, want only the 2040×1536 level", tl.pyrs[0].Planes[0].Levels)
	}
	rep, err := wsireader.ValidateFile(d)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range rep.Findings {
		found = found || (f.Code == wsireader.CheckInconsistentPyramid && strings.Contains(f.Message, "not a level"))
	}
	if !found {
		t.Errorf("Validate findings %+v, want an inconsistent-pyramid warning", rep.Findings)
	}
}
