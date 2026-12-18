package dicom_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/formats/dicom"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// 3DHISTECH-ZSTACK (DICOM WG-26 2025 Connectathon, CC BY 4.0; local-only,
// 6.8 GB): a Pannoramic MIDI scan stored as an EDF pyramid and a 5-plane
// Z-stack of the same 10 levels, twice over in two complete series, plus a
// partial copy whose UID sorts first, a lone label and a lone EDF level 0
// (#85).
func threeDHistechZ(t *testing.T) string {
	t.Helper()
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	dir := filepath.Join(base, "dicom", "3DHISTECH-ZSTACK")
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	return dir
}

const (
	zDamaged = "2.25.77166718037129182185324087107413672926" // complete; its overview is damaged
	zPartial = "2.25.184461097840001334315460978704709133950"
	zIntact  = "2.25.91079874586216225907992461759926770079" // the other complete copy, intact
)

func TestZStack3DHISTECH(t *testing.T) {
	dir := threeDHistechZ(t)

	list, err := dicom.ListWSMSeries(dir)
	if err != nil {
		t.Fatal(err)
	}
	levels := map[string]int{}
	for _, si := range list {
		levels[si.SeriesUID] = si.LevelCount
		// Two complete copies tie at 20 levels; ...672926 sorts first, but
		// its overview is damaged, so ...770079 opens (#89).
		if si.Dominant && si.SeriesUID != zIntact {
			t.Errorf("dominant series %s, want %s (the complete copy with intact images)", si.SeriesUID, zIntact)
		}
	}
	if levels[zDamaged] != 20 || levels[zIntact] != 20 || levels[zPartial] != 17 {
		t.Errorf("level counts: complete %d and %d, partial %d; want 20 (10 EDF + 10 Z) and 17 (level 0's Z-stack is missing a part)", levels[zDamaged], levels[zIntact], levels[zPartial])
	}

	s, err := wsireader.OpenFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pyrs := s.Pyramids()
	if len(pyrs) != 2 || !pyrs[0].ExtendedDepthOfField || pyrs[1].ExtendedDepthOfField {
		t.Fatalf("%d pyramids; want the EDF pyramid, then the Z-stack", len(pyrs))
	}
	edf, z := pyrs[0], pyrs[1]
	checkEDFProvenance(t, edf, z)
	wantZ := []wsireader.FocalPlane{{OffsetMicrons: -2}, {OffsetMicrons: -1}, {OffsetMicrons: 0}, {OffsetMicrons: 1}, {OffsetMicrons: 2}}
	if !reflect.DeepEqual(z.FocalPlanes, wantZ) || z.NominalFocalPlane != 2 || len(z.Planes) != 5 {
		t.Errorf("Z-stack: focal planes %v, nominal %d, %d planes", z.FocalPlanes, z.NominalFocalPlane, len(z.Planes))
	}
	for _, p := range pyrs {
		if n := p.LevelCount(); n != 10 || p.Size() != (wsireader.Size{W: 48128, H: 68608}) {
			t.Errorf("pyramid %d: %d levels, %v", p.Index, n, p.Size())
		}
	}
	if d := s.Default(); d.Pyramid().Index != 0 {
		t.Errorf("Default() is in pyramid %d, want the EDF pyramid", d.Pyramid().Index)
	}

	// Raw tiles against pydicom: each instance's frames read from its items
	// and placed by the TILED_FULL order (row, column, then focal plane from
	// the glass; PS3.3 C.7.6.17.3). All 25,494 tiles of each complete series
	// matched when this was written; these are pinned. Plane 3's tiles
	// (29,44) and (30,44) are level 0's frames 11544 and 11545: the last of
	// the concatenation's first part and the first of its second.
	for _, c := range []struct {
		pyr, z, level, tx, ty int
		sha                   string
	}{
		{0, 0, 0, 23, 33, "ef2be9260376392ffea3d93bde07b1ded81542e0f8fefc51d3ab1acda92585de"},
		{0, 0, 9, 0, 0, "7471eb053cedb83d2e1df9c9ec2c28f4f5a5156652fbb5d5f484ab52c5b601cf"},
		{1, 3, 0, 29, 44, "7203ec819d47c949ff0337a3c72fa4a8e4a5a15c1ee4e866b18f849b34a81b85"},
		{1, 3, 0, 30, 44, "4218af334649c160523127b92ff79fc75762b3cd9a244587b93d06d1e1c44a3d"},
		{1, 4, 0, 46, 66, "4ae5c657f85e7949c45c07e6dc3e6d0d90f8b7359b7cfdadd82feb32bb969b57"},
		{1, 2, 2, 5, 8, "8cd70ff6c99b9929947e703d01cfd0819449318f1ec959408255fd6d4ce4fd66"},
		{1, 0, 9, 0, 0, "90fca86e0456baa011f7a785664d04db3e42be902d028543b7ba534152244874"},
	} {
		q, err := pyrs[c.pyr].Plane(0, c.z)
		if err != nil {
			t.Fatal(err)
		}
		b, err := q.Levels[c.level].Tile(c.tx, c.ty)
		if err != nil {
			t.Errorf("pyramid %d z %d level %d (%d,%d): %v", c.pyr, c.z, c.level, c.tx, c.ty, err)
			continue
		}
		if h := sha256.Sum256(b); hex.EncodeToString(h[:]) != c.sha {
			t.Errorf("pyramid %d z %d level %d (%d,%d): sha256 %x, want %s", c.pyr, c.z, c.level, c.tx, c.ty, h, c.sha)
		}
	}

	// The EDF image and the in-focus plane show the same place: at level 3
	// (6016×8576), a tissue region of each is close, and far from the same
	// region shifted by a tile.
	at := func(p *wsireader.Pyramid, x int) *decoder.Image {
		q, _ := p.Plane(0, p.NominalFocalPlane)
		img, err := q.Levels[3].ReadRegion(wsireader.Region{Origin: wsireader.Point{X: x, Y: 4096}, Size: wsireader.Size{W: 512, H: 512}}, wsireader.WithFormat(decoder.RGB8))
		if err != nil {
			testutil.SkipIfNoDecode(t, err)
			t.Fatal(err)
		}
		return img
	}
	same, shifted := meanAbsDiff(at(edf, 2048).Pix, at(z, 2048)), meanAbsDiff(at(edf, 2048).Pix, at(z, 2560))
	t.Logf("EDF vs plane 2 at level 3: MAD %.1f, %.1f shifted by 512 px", same, shifted)
	if same > 8 || same*3 > shifted {
		t.Errorf("EDF vs plane 2: MAD %.1f (%.1f shifted): not the same place?", same, shifted)
	}

	// The partial series still doesn't open: a part of its level-0
	// Z-stack is missing.
	if _, err := wsireader.OpenFile(dir, wsireader.WithDICOMSeriesUID(zPartial)); err == nil || !strings.Contains(err.Error(), "a part is missing") {
		t.Errorf("partial series: %v, want the missing part refused", err)
	}

	// The folder opens ...770079 (#89); ...672926, the other complete
	// copy, has a damaged overview.
	checkZStackValidate(t, dir, false)
	checkZStackValidate(t, dir, true, wsireader.WithDICOMSeriesUID(zDamaged))
}

// checkZStackValidate checks Validate on a 3DHISTECH Z-stack series: its
// thumbnail's Total Pixel Matrix is swapped against its frame (#87), and
// with damagedOverview its overview JPEG starts over from its first byte
// after 1 MiB (#88: series ...672926). It also checks that the thumbnail
// reports, and decodes to, the frame's size. opts pick the series.
// checkEDFProvenance checks how the EDF pyramid was made (#96): every EDF
// instance of the sample records Number of Focal Planes 5 and Distance
// Between Focal Planes 1 µm. The Z-stack, which isn't EDF, reports neither.
func checkEDFProvenance(t *testing.T, edf, z *wsireader.Pyramid) {
	t.Helper()
	if edf.EDFFocalPlanes != 5 || edf.EDFFocalPlaneSpacingMicrons != 1 {
		t.Errorf("EDF pyramid: %d focal planes %g µm apart; want 5, 1 µm", edf.EDFFocalPlanes, edf.EDFFocalPlaneSpacingMicrons)
	}
	if z.EDFFocalPlanes != 0 || z.EDFFocalPlaneSpacingMicrons != 0 {
		t.Errorf("Z-stack: EDF provenance %d, %g µm; want 0, 0", z.EDFFocalPlanes, z.EDFFocalPlaneSpacingMicrons)
	}
}

func checkZStackValidate(t *testing.T, dir string, damagedOverview bool, opts ...wsireader.Option) {
	t.Helper()
	s, err := wsireader.OpenFile(dir, opts...)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	want := map[wsireader.CheckCode]string{
		wsireader.CheckNonConformantFormat: "Total Pixel Matrix 2024 × 896, but its one frame is 896 × 2024",
	}
	if damagedOverview {
		want[wsireader.CheckCorruptData] = "(overview): jpeg: invalid bitstream: a second SOI marker at byte 1048576"
	}
	r := s.Validate()
	if len(r.Findings) != len(want) {
		t.Errorf("Validate: %+v, want %d finding(s)", r.Findings, len(want))
	}
	for _, f := range r.Findings {
		if w, ok := want[f.Code]; !ok || f.Severity != wsireader.Error || f.Pyramid != -1 || f.Level != -1 || !strings.Contains(f.Message, w) {
			t.Errorf("Validate: %+v, want an Error at -1/-1 naming %q", f, w)
		}
	}
	for _, a := range s.AssociatedImages() {
		if a.Type() != wsireader.AssociatedThumbnail {
			continue
		}
		if a.Size() != (wsireader.Size{W: 896, H: 2024}) {
			t.Errorf("thumbnail Size() = %v, want the frame's 896×2024", a.Size())
		}
		img, err := a.Decode(decoder.DecodeOptions{})
		if err != nil {
			testutil.SkipIfNoDecode(t, err)
			t.Fatal(err)
		}
		if img.Width != 896 || img.Height != 2024 {
			t.Errorf("thumbnail decodes to %d×%d, want 896×2024", img.Width, img.Height)
		}
		return
	}
	t.Error("no thumbnail")
}

// 3DHISTECH-ZSTACK-crop (wsi-fixtures v16, CC BY 4.0): the same series cut
// to 8192×4096 px of level 0 at (0, 16384), every focal plane of every
// level, structure kept (scripts/make_dicom_zstack_crop.py). Levels 0–4
// keep the source's frames, including 3DHISTECH's canned blank tile (a
// progressive JPEG under the baseline transfer syntax) in column 0 of level
// 0; levels 5–9 are re-encoded. Level 0's Z-stack is a two-part
// concatenation (117 + 43 frames) split inside focal plane 3, without
// In-concatenation Total Number.
func TestZStackCrop(t *testing.T) {
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	dir := filepath.Join(base, "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	s, err := wsireader.OpenFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pyrs := s.Pyramids()
	if len(pyrs) != 2 || !pyrs[0].ExtendedDepthOfField || pyrs[1].ExtendedDepthOfField {
		t.Fatalf("%d pyramids; want the EDF pyramid, then the Z-stack", len(pyrs))
	}
	z := pyrs[1]
	checkEDFProvenance(t, pyrs[0], z)
	wantZ := []wsireader.FocalPlane{{OffsetMicrons: -2}, {OffsetMicrons: -1}, {OffsetMicrons: 0}, {OffsetMicrons: 1}, {OffsetMicrons: 2}}
	if !reflect.DeepEqual(z.FocalPlanes, wantZ) || z.NominalFocalPlane != 2 || len(z.Planes) != 5 {
		t.Errorf("Z-stack: focal planes %v, nominal %d, %d planes", z.FocalPlanes, z.NominalFocalPlane, len(z.Planes))
	}
	for _, p := range pyrs {
		if n := p.LevelCount(); n != 10 || p.Size() != (wsireader.Size{W: 8192, H: 4096}) {
			t.Errorf("pyramid %d: %d levels, %v", p.Index, n, p.Size())
		}
	}
	if d := s.Default(); d.Pyramid().Index != 0 {
		t.Errorf("Default() is in pyramid %d, want the EDF pyramid", d.Pyramid().Index)
	}

	// Raw tiles against pydicom's frames placed in TILED_FULL order (all
	// 294 matched when this was written). Plane 3's tiles (4,2) and (5,2)
	// are level 0's frames 116 and 117, either side of the concatenation
	// split; (0,0) at level 0 is the canned blank tile, in every plane.
	const canned = "4ae5c657f85e7949c45c07e6dc3e6d0d90f8b7359b7cfdadd82feb32bb969b57"
	for _, c := range []struct {
		pyr, z, level, tx, ty int
		sha                   string
	}{
		{0, 0, 0, 0, 0, canned},
		{1, 0, 0, 0, 3, canned},
		{0, 0, 0, 7, 1, "19c4d92632713898dd10f1a32b1228e3c482ad46ae9a92a03b7dcf6ea9a00eca"},
		{1, 3, 0, 4, 2, "c2b74443f20eb6708bb1d2949b4a766490faad77aa768387cc5468a122762a9d"},
		{1, 3, 0, 5, 2, "c19b77a258bcca9caf04c13d5eef6728defcd5b02cd76840d5f5250dacbb8d1d"},
		{1, 2, 1, 3, 1, "adf391836b19a8436a2308dc8f468e288674a3d2fcd4351ebf79133816d7f13f"},
		{1, 4, 5, 0, 0, "ae4f22e149900bb35539c4afa451f65ee9f5ade52efd4098cbb0b5e65364badd"},
		{0, 0, 9, 0, 0, "ddea6067303de23786e5d56fbdba09a9c9013c62765ecb3483d7e487d19b7037"},
		{1, 0, 9, 0, 0, "a85c704315607f8dbde787ba7b428d0c2bade32c1f7f963d604074bebfba41ce"},
	} {
		q, err := pyrs[c.pyr].Plane(0, c.z)
		if err != nil {
			t.Fatal(err)
		}
		b, err := q.Levels[c.level].Tile(c.tx, c.ty)
		if err != nil {
			t.Errorf("pyramid %d z %d level %d (%d,%d): %v", c.pyr, c.z, c.level, c.tx, c.ty, err)
			continue
		}
		if h := sha256.Sum256(b); hex.EncodeToString(h[:]) != c.sha {
			t.Errorf("pyramid %d z %d level %d (%d,%d): sha256 %x, want %s", c.pyr, c.z, c.level, c.tx, c.ty, h, c.sha)
		}
	}

	// The canned blank tile decodes (progressive, though the transfer syntax
	// says baseline) to white.
	q, _ := z.Plane(0, 0)
	img, err := q.Levels[0].DecodedTile(0, 0)
	if err != nil {
		testutil.SkipIfNoDecode(t, err)
		t.Fatal(err)
	}
	for i, v := range img.Pix {
		if v < 250 {
			t.Fatalf("canned blank tile: byte %d is %d, want white", i, v)
		}
	}

	checkZStackValidate(t, dir, false)
}
