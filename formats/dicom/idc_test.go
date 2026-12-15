package dicom

import (
	"os"
	"path/filepath"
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

// IDC htan_ohsu: 12 channels × 5 levels, one optical path per instance.
// Before, each instance became a level (60 one-channel levels in arbitrary
// order); now the series is refused, naming the channels.
func TestIDCMultichannelRefused(t *testing.T) {
	d := idcFixture(t, "IDC-HTAN-OHSU")
	_, err := openForHook(d)
	if err == nil || !strings.Contains(err.Error(), "12 optical paths (channels)") {
		t.Fatalf("err = %v, want the multichannel refusal", err)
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
	if n := len(tl.img.Planes[0].Levels); n != 1 || tl.img.Planes[0].Levels[0].Size != (wsireader.Size{W: 2040, H: 1536}) {
		t.Fatalf("levels = %+v, want only the 2040×1536 level", tl.img.Planes[0].Levels)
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
