package dicom_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/formats/dicom"
)

// levelReport opens the slide at path and describes each level: whether
// its largest tile was known at open, that bound, and a digest of every
// tile, one line per level.
func levelReport(path string) (string, error) {
	s, err := wsireader.OpenFile(path)
	if err != nil {
		return "", err
	}
	defer s.Close()
	var b strings.Builder
	for i, l := range s.Default().Levels {
		_, known := l.KnownTileMaxSize()
		h := sha256.New()
		for y := 0; y < l.Grid.H; y++ {
			for x := 0; x < l.Grid.W; x++ {
				t, err := l.Tile(x, y)
				if err != nil {
					return "", fmt.Errorf("level %d tile (%d, %d): %w", i, x, y, err)
				}
				h.Write(t)
			}
		}
		fmt.Fprintf(&b, "level %d known %v max %d tiles %x\n", i, known, l.TileMaxSize(), h.Sum(nil)[:8])
	}
	return b.String(), nil
}

// Leica-4's indexes, written to the disk cache by this process, are used
// by another that names the folder only in WSIREADER_DICOM_INDEX_CACHE_DIR:
// every level's largest tile is known at open there, and its tiles read
// the same (#220).
func TestIndexDiskAcrossProcesses(t *testing.T) {
	if os.Getenv("WSIREADER_TEST_INDEXDISK_CHILD") != "" {
		r, err := levelReport(os.Getenv("WSIREADER_TEST_INDEXDISK_SLIDE"))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Print("REPORT\n" + r + "END\n")
		return
	}
	slide := leica4(t)
	dir := filepath.Join(t.TempDir(), "index-cache")
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", "")
	if err := dicom.SetIndexCacheDir(dir); err != nil {
		t.Fatal(err)
	}
	dicom.ClearIndexCache()
	t.Cleanup(func() {
		dicom.ClearIndexCache()
		dicom.SetIndexCacheDir("")
	})

	first, err := levelReport(slide)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(first, "known true") {
		t.Fatalf("a level was known before this process indexed it:\n%s", first)
	}
	entries, _ := filepath.Glob(filepath.Join(dir, "*.wsiidx"))
	levels := strings.Count(first, "\n")
	if len(entries) < levels {
		t.Errorf("%d entry files for %d levels", len(entries), levels)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestIndexDiskAcrossProcesses$", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"WSIREADER_TEST_INDEXDISK_CHILD=1",
		"WSIREADER_TEST_INDEXDISK_SLIDE="+slide,
		"WSIREADER_DICOM_INDEX_CACHE_DIR="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	s := string(out)
	i, j := strings.Index(s, "REPORT\n"), strings.Index(s, "END\n")
	if i < 0 || j < i {
		t.Fatalf("child printed no report:\n%s", s)
	}
	got := s[i+len("REPORT\n") : j]
	want := strings.ReplaceAll(first, "known false", "known true")
	if got != want {
		t.Errorf("the other process:\n%s\nwant:\n%s", got, want)
	}
}
