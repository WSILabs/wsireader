package dicom_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

func leica4(t *testing.T) string {
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	dir := filepath.Join(base, "dicom", "Leica-4")
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	return dir
}

func TestOpenLeica4Directory(t *testing.T) {
	s, err := wsireader.OpenFile(leica4(t))
	if err != nil {
		t.Fatalf("OpenFile(dir): %v", err)
	}
	defer s.Close()
	if s.Format() != wsireader.FormatDICOM {
		t.Fatalf("Format = %v", s.Format())
	}
	levels := s.Default().Levels
	if len(levels) != 3 {
		t.Fatalf("levels = %d, want 3", len(levels))
	}
	if levels[0].Size != (wsireader.Size{W: 23374, H: 22079}) {
		t.Errorf("L0 size = %+v", levels[0].Size)
	}
	// A center tile decodes (slow-path JPEG) to the tile size.
	img, err := mustLevel(t, s, 2).DecodedTile(3, 3)
	if err != nil {
		testutil.SkipIfNoDecode(t, err)
		t.Fatalf("DecodedTile: %v", err)
	}
	if img.Width != 256 || img.Height != 256 {
		t.Errorf("decoded tile = %dx%d, want 256x256", img.Width, img.Height)
	}
}

func TestOpenSingleDcmExpandsToSeries(t *testing.T) {
	dir := leica4(t)
	one, _ := filepath.Glob(filepath.Join(dir, "*.dcm"))
	s, err := wsireader.OpenFile(one[0]) // any one instance
	if err != nil {
		t.Fatalf("OpenFile(.dcm): %v", err)
	}
	defer s.Close()
	if len(s.Default().Levels) != 3 {
		t.Errorf("sibling-scan levels = %d, want 3", len(s.Default().Levels))
	}
}
