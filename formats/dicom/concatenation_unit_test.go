package dicom

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

func part(path string, n, offset, frames int) idicom.Instance {
	in := dupInst(path, path, "S", 1000)
	in.ConcatenationUID = "9.9"
	in.InConcatenationNumber = n
	in.ConcatenationFrameOffset = offset
	in.NumFrames = frames
	in.DimOrg = ""
	for i := 0; i < frames; i++ {
		in.FramePositions = append(in.FramePositions, idicom.FramePos{Col: 1 + 256*(offset+i), Row: 1})
	}
	return in
}

func TestMergeConcatenation(t *testing.T) {
	// Parts given out of order are put in In-concatenation Number order.
	li, err := mergeConcatenation([]idicom.Instance{part("b", 2, 3, 2), part("a", 1, 0, 3)})
	if err != nil {
		t.Fatal(err)
	}
	if li.inst.NumFrames != 5 || len(li.parts) != 2 || li.parts[0].Path != "a" || li.parts[1].Path != "b" {
		t.Fatalf("merged = %d frames, parts %v", li.inst.NumFrames, paths(li.parts))
	}
	var cols []int
	for _, p := range li.inst.FramePositions {
		cols = append(cols, p.Col)
	}
	if want := []int{1, 257, 513, 769, 1025}; !reflect.DeepEqual(cols, want) {
		t.Errorf("positions %v, want %v (part order)", cols, want)
	}

	total := func(in idicom.Instance, n int) idicom.Instance { in.InConcatenationTotal = n; return in }
	other := part("b", 2, 3, 2)
	other.TotalCols = 999
	for _, c := range []struct {
		name  string
		parts []idicom.Instance
		want  string
	}{
		{"a part is missing", []idicom.Instance{part("a", 1, 0, 3), part("c", 3, 5, 2)}, "starts at frame 5"},
		{"fewer parts than the total", []idicom.Instance{total(part("a", 1, 0, 3), 3), total(part("b", 2, 3, 2), 3)}, "2 of 3 parts"},
		{"sizes differ", []idicom.Instance{part("a", 1, 0, 3), other}, "doesn't match"},
		{"same number twice", []idicom.Instance{part("a", 1, 0, 3), part("b", 1, 3, 2)}, "same In-concatenation Number"},
	} {
		_, err := mergeConcatenation(c.parts)
		if err == nil || !strings.Contains(err.Error(), c.want) || !errors.Is(err, wsireader.ErrUnsupportedFormat) {
			t.Errorf("%s: err = %v, want %q wrapping ErrUnsupportedFormat", c.name, err, c.want)
		}
	}
}

// A level that isn't a concatenation is a level of its own even when
// another instance has the same size.
func TestVolumeLevelsGrouping(t *testing.T) {
	levels, err := volumeLevels([]idicom.Instance{part("a", 1, 0, 3), dupInst("x", "x", "S", 1000), part("b", 2, 3, 2)})
	if err != nil {
		t.Fatal(err)
	}
	if len(levels) != 2 || len(levels[0].parts) != 2 || len(levels[1].parts) != 1 {
		t.Errorf("levels = %d (parts %d, %d), want the concatenation and x", len(levels), len(levels[0].parts), len(levels[1].parts))
	}
}

func TestSparseRule(t *testing.T) {
	for dimOrg, want := range map[string]bool{"TILED_FULL": false, "TILED_SPARSE": true, "": true} {
		if got := (idicom.Instance{DimOrg: dimOrg}).Sparse(); got != want {
			t.Errorf("Sparse(%q) = %v, want %v", dimOrg, got, want)
		}
	}
}

// DICOM files are found by their DICM magic, not their name: a copy of the
// 3DHISTECH-JP2K series with its files renamed without an extension (as
// 3DHISTECH SlideMaster writes them) lists and opens the same (#28).
func TestExtensionlessFiles(t *testing.T) {
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	src := filepath.Join(base, "dicom", "3DHISTECH-JP2K")
	files, _ := filepath.Glob(filepath.Join(src, "*.dcm"))
	if len(files) == 0 {
		t.Skip("3DHISTECH-JP2K fixture absent")
	}
	dir := t.TempDir()
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(filepath.Base(f), ".dcm")
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not DICOM"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !IsDICOM(dir) {
		t.Fatal("IsDICOM(folder of extensionless DICOM files) = false")
	}
	list, err := ListWSMSeries(dir)
	if err != nil || len(list) != 1 || list[0].InstanceCount != 5 {
		t.Fatalf("list = %+v, %v; want one series of 5", list, err)
	}
	tl, err := OpenSeries(filepath.Join(dir, "000010")) // a single extensionless file
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	if n := len(tl.Pyramids()[0].Planes[0].Levels); n != 5 {
		t.Errorf("%d levels, want 5", n)
	}
}

// A sparse level (any Dimension Organization Type but TILED_FULL) needs a
// position for every frame; without them its frames' places are unknown,
// and the series doesn't open rather than guessing raster order (#28).
func TestSparseLevelNeedsPositions(t *testing.T) {
	full := dupInst("full", "1", "S", 1000) // TILED_FULL, no positions: fine
	none := dupInst("none", "2", "S", 500)
	none.DimOrg = ""
	short := dupInst("short", "3", "S", 250)
	short.DimOrg = "TILED_SPARSE"
	short.FramePositions = []idicom.FramePos{{Col: 1, Row: 1}} // 1 of 4
	if _, err := volumeLevels([]idicom.Instance{full}); err != nil {
		t.Errorf("TILED_FULL without positions: %v", err)
	}
	for _, in := range []idicom.Instance{none, short} {
		_, err := volumeLevels([]idicom.Instance{full, in})
		if err == nil || !errors.Is(err, wsireader.ErrUnsupportedFormat) || !strings.Contains(err.Error(), "Plane Position (Slide) per frame") {
			t.Errorf("%s: err = %v, want a missing-positions error wrapping ErrUnsupportedFormat", in.Path, err)
		}
	}
	// A concatenation part is held to the same rule.
	p := part("b", 2, 3, 2)
	p.FramePositions = nil
	if _, err := mergeConcatenation([]idicom.Instance{part("a", 1, 0, 3), p}); err == nil || !strings.Contains(err.Error(), "Plane Position (Slide) per frame") {
		t.Errorf("concatenation part without positions: err = %v", err)
	}
}
