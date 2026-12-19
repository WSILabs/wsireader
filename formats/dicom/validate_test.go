package dicom_test

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// Validate reports a zero-filled Basic Offset Table (as wsitools wrote before
// WSILabs/wsitools#49), while the slide still reads correctly. The fixture is
// a copy of Grundium's pyr04 instance, which has a correct 64-entry table.
func TestValidateZeroFilledBasicOffsetTable(t *testing.T) {
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	src := filepath.Join(base, "dicom", "scan_621_grundium_dicom", "scan_621__pyr04.dcm")
	orig, err := os.ReadFile(src)
	if err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	inst, err := idicom.ParseInstance(src)
	if err != nil {
		t.Fatal(err)
	}
	botLen := int64(binary.LittleEndian.Uint32(orig[inst.PixelData.ValueOffset+4:]))
	if botLen < 8 {
		t.Fatalf("setup: fixture BOT has %d bytes, want several entries", botLen)
	}

	validate := func(b []byte) (*wsireader.Report, [][]byte) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "pyr04.dcm"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := wsireader.ValidateFile(dir)
		if err != nil {
			t.Fatal(err)
		}
		s, err := wsireader.OpenFile(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		l := &s.Default().Levels[0]
		var tiles [][]byte
		for y := 0; y < l.Grid.H; y++ {
			for x := 0; x < l.Grid.W; x++ {
				b, err := l.Tile(x, y)
				if err != nil {
					t.Fatalf("tile (%d,%d): %v", x, y, err)
				}
				tiles = append(tiles, b)
			}
		}
		return r, tiles
	}
	nonConformant := func(r *wsireader.Report) []wsireader.Finding {
		var out []wsireader.Finding
		for _, f := range r.Findings {
			if f.Code == wsireader.CheckNonConformantFormat || f.Code == wsireader.CheckOffsetsOutOfBounds {
				out = append(out, f)
			}
		}
		return out
	}

	good, want := validate(orig)
	if f := nonConformant(good); len(f) != 0 {
		t.Errorf("original fixture: unexpected findings %+v", f)
	}

	zeroed := append([]byte(nil), orig...)
	clear(zeroed[inst.PixelData.ValueOffset+8 : inst.PixelData.ValueOffset+8+botLen])
	bad, got := validate(zeroed)
	f := nonConformant(bad)
	if len(f) != 1 || f[0].Code != wsireader.CheckNonConformantFormat ||
		!strings.Contains(f[0].Message, "Basic Offset Table is not increasing") || bad.OK() {
		t.Errorf("zeroed BOT: findings %+v, OK=%v; want one non-conformant-format error", bad.Findings, bad.OK())
	}
	if len(got) != len(want) {
		t.Fatalf("zeroed BOT: %d tiles, want %d", len(got), len(want))
	}
	for i := range want {
		if string(got[i]) != string(want[i]) {
			t.Fatalf("zeroed BOT: tile %d differs from the original", i)
		}
	}
}

// Validate reports an EDF instance that lacks Number of Focal Planes or
// Distance Between Focal Planes (Type 1C when Extended Depth of Field is
// YES, PS3.3 C.8.12.4), as a missing-metadata Warning. On a copy of the
// 3DHISTECH crop, where every EDF instance records both, (0048,0013) is
// cut from the EDF level 0 instance and (0048,0014) from the thumbnail
// (also EDF). The slide still opens; the EDF pyramid's plane count, no
// longer recorded on every level, is 0.
func TestValidateEDFMissing(t *testing.T) {
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	src := filepath.Join(base, "dicom", "3DHISTECH-ZSTACK-crop")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	// Explicit VR little endian headers of the two elements, and their
	// value lengths (US 2, FL 4).
	planes := []byte{0x48, 0, 0x13, 0, 'U', 'S', 2, 0}
	dist := []byte{0x48, 0, 0x14, 0, 'F', 'L', 4, 0}
	cut := func(b, hdr []byte, n int) []byte {
		t.Helper()
		if bytes.Count(b, hdr) != 1 {
			t.Fatalf("setup: element %x appears %d times", hdr[:4], bytes.Count(b, hdr))
		}
		i := bytes.Index(b, hdr)
		return append(b[:i:i], b[i+len(hdr)+n:]...)
	}

	dir := t.TempDir()
	var level0, thumb string
	level0Cols := 0
	for _, e := range entries {
		p := filepath.Join(src, e.Name())
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), b, 0o644); err != nil {
			t.Fatal(err)
		}
		in, err := idicom.ParseInstance(p)
		if err != nil {
			t.Fatal(err)
		}
		if !in.ExtendedDepthOfField || len(in.ImageType) < 3 {
			continue
		}
		switch in.ImageType[2] {
		case "THUMBNAIL":
			thumb = e.Name()
		case "VOLUME":
			if in.TotalCols > level0Cols {
				level0, level0Cols = e.Name(), in.TotalCols
			}
		}
	}
	if level0 == "" || thumb == "" {
		t.Fatalf("setup: EDF level 0 %q, thumbnail %q", level0, thumb)
	}
	patch := func(name string, hdr []byte, n int) {
		p := filepath.Join(dir, name)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, cut(b, hdr, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	patch(level0, planes, 2)
	patch(thumb, dist, 4)

	r, err := wsireader.ValidateFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	type want struct {
		pyr, level int
		msg        string
	}
	wants := []want{ // findings are ordered by level
		{-1, -1, "thumbnail (" + filepath.Join(dir, thumb) + "): Extended Depth of Field (0048,0012) is YES without Distance Between Focal Planes (0048,0014), which PS3.3 C.8.12.4 then requires (Type 1C)"},
		{0, 0, "pyramid 0 level 0 (" + filepath.Join(dir, level0) + "): Extended Depth of Field (0048,0012) is YES without Number of Focal Planes (0048,0013), which PS3.3 C.8.12.4 then requires (Type 1C)"},
	}
	var got []want
	for _, f := range r.Findings {
		if f.Code != wsireader.CheckMissingMetadata {
			continue
		}
		if f.Severity != wsireader.Warning || f.Count != 1 {
			t.Errorf("finding %+v: want one Warning", f)
		}
		got = append(got, want{f.Pyramid, f.Level, f.Message})
	}
	if !reflect.DeepEqual(got, wants) {
		t.Errorf("missing-metadata findings:\n got %+v\nwant %+v", got, wants)
	}

	s, err := wsireader.OpenFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if p := s.Pyramids()[0]; p.EDFFocalPlanes != 0 || p.EDFFocalPlaneSpacingMicrons != 1 {
		t.Errorf("EDF pyramid: %d planes %g µm apart; want 0 (not recorded on level 0), 1", p.EDFFocalPlanes, p.EDFFocalPlaneSpacingMicrons)
	}
}
