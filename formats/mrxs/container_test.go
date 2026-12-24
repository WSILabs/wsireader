package mrxs

import (
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// synthSlide describes a tiny synthetic MIRAX slide: an 8×4 image grid in
// 2×2-image camera frames (4×2 cameras), one zoom level, a label, and raw
// camera positions. Tests tweak it before writing.
type synthSlide struct {
	ini        map[string]map[string]string // section -> key -> value, written in sorted order
	images     []int                        // image indexes stored at zoom level 0
	positions  []cameraPos
	dataID     string // SLIDE_ID written into the data file header
	skipPosRec bool   // write no position record
	badImage   bool   // point the last image past the data file's end
	pictures   bool   // store JPEG pictures (images 100×80, label 30×20), not text
}

func newSynthSlide() *synthSlide {
	s := &synthSlide{
		ini: map[string]map[string]string{
			"GENERAL": {
				"SLIDE_ID": testSlideID, "CURRENT_SLIDE_VERSION": "1.9", "SLIDE_TYPE": "SLIDE_TYPE_BRIGHTFIELD",
				"IMAGENUMBER_X": "8", "IMAGENUMBER_Y": "4", "CameraImageDivisionsPerSide": "2",
			},
			"HIERARCHICAL": {
				"INDEXFILE": "Index.dat", "HIER_COUNT": "2", "NONHIER_COUNT": "2",
				"HIER_0_NAME": "Slide zoom level", "HIER_0_COUNT": "1", "HIER_0_VAL_0_SECTION": "L0",
				"HIER_1_NAME": "Slide filter level", "HIER_1_COUNT": "1", "HIER_1_VAL_0_SECTION": "F0",
				"NONHIER_0_NAME": "Scan data layer", "NONHIER_0_COUNT": "1",
				"NONHIER_0_VAL_0": "ScanDataLayer_SlideBarcode", "NONHIER_0_VAL_0_SECTION": "BC",
				"NONHIER_1_NAME": "VIMSLIDE_POSITION_BUFFER", "NONHIER_1_COUNT": "1", "NONHIER_1_VAL_0": "default",
			},
			"L0": {
				"DIGITIZER_WIDTH": "100", "DIGITIZER_HEIGHT": "80", "MICROMETER_PER_PIXEL_X": "0.25",
				"MICROMETER_PER_PIXEL_Y": "0.25", "OVERLAP_X": "10", "OVERLAP_Y": "10", "IMAGE_FORMAT": "JPEG",
			},
			"BC":       {"BARCODE_IMAGE_TYPE": "JPEG", "BARCODE_IMAGE_WIDTH": "30", "BARCODE_IMAGE_HEIGHT": "20"},
			"DATAFILE": {"FILE_COUNT": "1", "FILE_0": "Data0000.dat"},
		},
		images: []int{0, 1, 8, 9, 2, 3},
		dataID: testSlideID,
	}
	for i := 0; i < 8; i++ {
		s.positions = append(s.positions, cameraPos{x: (i % 4) * 190, y: (i / 4) * 150, scanned: i < 2})
	}
	return s
}

// write writes the slide into dir and returns the .mrxs path.
func (s *synthSlide) write(t *testing.T, dir string) string {
	t.Helper()
	folder := filepath.Join(dir, "S")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "S.mrxs"), []byte{0xFF, 0xD8, 0xFF, 0xD9}, 0o644)

	// Data file: header, then one blob per image, the label, the positions.
	data := []byte("01.01" + s.dataID + "000")
	data = append(data, make([]byte, 256)...)
	blob := func(b []byte) []uint32 {
		off := uint32(len(data))
		data = append(data, b...)
		return []uint32{off, uint32(len(b))}
	}
	var hier [][]uint32
	for _, im := range s.images {
		b := []byte(fmt.Sprintf("image %d", im))
		if s.pictures {
			b = testutil.JPEG(t, 100, 80, im*13)
		}
		r := blob(b)
		hier = append(hier, []uint32{uint32(im), r[0], r[1], 0})
	}
	if s.badImage {
		hier[len(hier)-1][1] = 1 << 30
	}
	labelBytes := []byte("label")
	if s.pictures {
		labelBytes = testutil.JPEG(t, 30, 20, 3)
	}
	label := blob(labelBytes)
	var posBytes []byte
	for _, p := range s.positions {
		f := byte(0)
		if p.scanned {
			f = 1
		}
		posBytes = append(posBytes, f)
		posBytes = binary.LittleEndian.AppendUint32(posBytes, uint32(int32(p.x)))
		posBytes = binary.LittleEndian.AppendUint32(posBytes, uint32(int32(p.y)))
	}
	pos := blob(posBytes)
	os.WriteFile(filepath.Join(folder, "Data0000.dat"), data, 0o644)

	posRecord := [][][]uint32{{{0, 0, pos[0], pos[1], 0}}}
	if s.skipPosRec {
		posRecord = nil
	}
	nonhier := [][][][]uint32{{{{0, 0, label[0], label[1], 0}}}, posRecord}
	os.WriteFile(filepath.Join(folder, "Index.dat"), buildIndex([][][][]uint32{{hier}, {}}, nonhier), 0o644)

	var ini strings.Builder
	ini.WriteString("\xEF\xBB\xBF")
	for _, sec := range []string{"GENERAL", "HIERARCHICAL", "DATAFILE", "L0", "BC"} {
		fmt.Fprintf(&ini, "[%s]\r\n", sec)
		for _, k := range slices.Sorted(maps.Keys(s.ini[sec])) {
			fmt.Fprintf(&ini, "%s = %s\r\n", k, s.ini[sec][k])
		}
	}
	os.WriteFile(filepath.Join(folder, "Slidedat.ini"), []byte(ini.String()), 0o644)
	return filepath.Join(dir, "S.mrxs")
}

func TestOpenSyntheticContainer(t *testing.T) {
	c, err := openContainer(newSynthSlide().write(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	lv := c.levels[0]
	if len(c.levels) != 1 || len(lv.images) != 6 || lv.imageW != 100 || lv.overlapX != 10 || lv.fillBGR != 0xFFFFFF {
		t.Fatalf("level 0 = %+v", lv)
	}
	if im := lv.images[2]; im.x != 2 || im.y != 0 { // sorted by image index: 0, 1, 2, 3, 8, 9
		t.Errorf("third image at (%d,%d), want (2,0)", im.x, im.y)
	}
	if b, err := c.read(lv.images[4].item); err != nil || string(b) != "image 8" {
		t.Errorf("image 8 bytes = %q, %v", b, err)
	}
	if len(c.associated) != 1 || c.associated[0].typ != wsireader.AssociatedLabel || c.associated[0].w != 30 {
		t.Errorf("associated = %+v", c.associated)
	}
	if b, _ := c.read(c.associated[0].item); string(b) != "label" {
		t.Errorf("label bytes = %q", b)
	}
	if len(c.positions) != 8 || !c.positions[1].scanned || c.positions[5].x != 190 {
		t.Errorf("positions = %+v", c.positions)
	}
	if c.otherLayers["Slide filter level"] != 0 {
		t.Errorf("otherLayers = %v", c.otherLayers)
	}
}

func TestOpenContainerRefusals(t *testing.T) {
	for _, c := range []struct {
		name   string
		edit   func(s *synthSlide)
		want   string
		format bool // the error wraps ErrUnsupportedFormat
	}{
		{"fluorescence", func(s *synthSlide) { s.ini["GENERAL"]["SLIDE_TYPE"] = "SLIDE_TYPE_FLUORESCENCE" }, "only brightfield", true},
		{"no SLIDE_ID", func(s *synthSlide) { delete(s.ini["GENERAL"], "SLIDE_ID") }, "SLIDE_ID", false},
		{"no divisions", func(s *synthSlide) { delete(s.ini["GENERAL"], "CameraImageDivisionsPerSide") }, "CameraImageDivisionsPerSide", false},
		{"grid not whole frames", func(s *synthSlide) { s.ini["GENERAL"]["IMAGENUMBER_X"] = "7" }, "doesn't divide", false},
		{"no zoom layer", func(s *synthSlide) { s.ini["HIERARCHICAL"]["HIER_0_NAME"] = "Something else" }, "no \"Slide zoom level\" layer", false},
		{"unknown image format", func(s *synthSlide) { s.ini["L0"]["IMAGE_FORMAT"] = "TIFF" }, "IMAGE_FORMAT", false},
		{"image outside the grid", func(s *synthSlide) { s.images = append(s.images, 99) }, "outside", false},
		{"image stored twice", func(s *synthSlide) { s.images = append(s.images, 0) }, "stored twice", false},
		{"data file of another slide", func(s *synthSlide) { s.dataID = strings.Repeat("F", 32) }, "another slide", false},
		{"no positions", func(s *synthSlide) { s.skipPosRec = true }, "no camera positions", false},
		{"positions miscounted", func(s *synthSlide) { s.positions = s.positions[:7] }, "7 entries", false},
		// File names stay in the slide folder; an unused data file's name
		// too, since Sources lists every one.
		{"index file ..", func(s *synthSlide) { s.ini["HIERARCHICAL"]["INDEXFILE"] = ".." }, "INDEXFILE \"..\": not a file name", false},
		{"index file in another folder", func(s *synthSlide) { s.ini["HIERARCHICAL"]["INDEXFILE"] = "../Index.dat" }, "INDEXFILE", false},
		{"unused data file outside", func(s *synthSlide) { s.ini["DATAFILE"]["FILE_1"] = "../Other.dat" }, "FILE_1 \"../Other.dat\": not a file name", false},
		{"data file ..", func(s *synthSlide) { s.ini["DATAFILE"]["FILE_0"] = ".." }, "FILE_0 \"..\": not a file name", false},
		// Layer counts: a negative one shrank the record total, and the
		// next value's record was out of range (a panic, found by
		// FuzzOpenMRXS, corpus 96ea4f23cc3902da); each value is a record
		// the index points to with 4 bytes, so a count can't exceed what
		// the index file could list.
		{"negative value count", func(s *synthSlide) { s.ini["HIERARCHICAL"]["NONHIER_1_COUNT"] = "-1" }, "NONHIER_1_COUNT = -1 is negative", false},
		{"negative layer count", func(s *synthSlide) { s.ini["HIERARCHICAL"]["HIER_COUNT"] = "-1" }, "HIER_COUNT = -1 is negative", false},
		{"more values than the index lists", func(s *synthSlide) { s.ini["HIERARCHICAL"]["HIER_1_COUNT"] = "1000" }, "HIER_1_COUNT = 1000: more HIER values than the", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSynthSlide()
			c.edit(s)
			_, err := openContainer(s.write(t, t.TempDir()))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want one mentioning %q", err, c.want)
			}
			if c.format != errors.Is(err, wsireader.ErrUnsupportedFormat) {
				t.Errorf("errors.Is(ErrUnsupportedFormat) = %v, want %v", !c.format, c.format)
			}
		})
	}
}

// TestDeviceNamesRefused: on Windows, a device name opens the device in
// any folder (`<folder>\NUL` reads as an empty file, CON is the console),
// so Slidedat.ini may not name one.
func TestDeviceNamesRefused(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("device names are ordinary file names here")
	}
	for _, c := range []struct{ section, key, name string }{
		{"HIERARCHICAL", "INDEXFILE", "NUL"},
		{"HIERARCHICAL", "INDEXFILE", "CON"},
		{"DATAFILE", "FILE_0", "CON"},
		{"DATAFILE", "FILE_0", "COM1"},
	} {
		s := newSynthSlide()
		s.ini[c.section][c.key] = c.name
		_, err := openContainer(s.write(t, t.TempDir()))
		if want := fmt.Sprintf("%s %q: not a file name in the slide folder", c.key, c.name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %s: err = %v, want one mentioning %q", c.key, c.name, err, want)
		}
	}
}

func TestValidateSynthetic(t *testing.T) {
	path := newSynthSlide().write(t, t.TempDir())
	r, err := wsireader.ValidateFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range r.Findings {
		if f.Code == wsireader.CheckOffsetsOutOfBounds || f.Code == wsireader.CheckNonConformantFormat {
			t.Errorf("intact slide: %+v", f)
		}
	}
	s := newSynthSlide()
	s.badImage = true
	path = s.write(t, t.TempDir())
	r, err = wsireader.ValidateFile(path)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range r.Findings {
		found = found || (f.Code == wsireader.CheckOffsetsOutOfBounds && f.Level == 0 && f.Count == 1)
	}
	if !found {
		t.Errorf("image past the end: findings %+v", r.Findings)
	}
}
