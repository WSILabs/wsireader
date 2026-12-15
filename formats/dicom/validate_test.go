package dicom_test

import (
	"encoding/binary"
	"os"
	"path/filepath"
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
