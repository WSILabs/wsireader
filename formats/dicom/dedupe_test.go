package dicom

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

func dupInst(path, sop, series string, cols int) idicom.Instance {
	return idicom.Instance{
		Path: path, SOPInstanceUID: sop, SeriesUID: series,
		SOPClassUID: idicom.WSMStorageUID, ImageType: []string{"ORIGINAL", "PRIMARY", "VOLUME", "NONE"},
		TotalCols: cols, TotalRows: 100, TileCols: 256, TileRows: 256, NumFrames: 4,
		Photometric: "YBR_FULL_422", SamplesPerPixel: 3, TransferSyntax: "1.2.840.10008.1.2.4.50",
		DimOrg: "TILED_FULL",
	}
}

func paths(insts []idicom.Instance) []string {
	var out []string
	for _, in := range insts {
		out = append(out, in.Path)
	}
	return out
}

func TestDedupeInstances(t *testing.T) {
	t.Run("no duplicates", func(t *testing.T) {
		in := []idicom.Instance{dupInst("a", "1", "S", 100), dupInst("b", "2", "S", 50)}
		r := dedupeInstances(in)
		if !reflect.DeepEqual(paths(r.kept), []string{"a", "b"}) || len(r.duplicates) != 0 || len(r.conflicts) != 0 {
			t.Errorf("got %+v", r)
		}
	})
	t.Run("copies keep the first by path", func(t *testing.T) {
		in := []idicom.Instance{dupInst("a", "1", "S", 100), dupInst("b", "2", "S", 50), dupInst("c", "1", "S", 100), dupInst("d", "1", "S", 100)}
		r := dedupeInstances(in)
		if !reflect.DeepEqual(paths(r.kept), []string{"a", "b"}) || r.duplicates["S"] != 2 || len(r.conflicts) != 0 {
			t.Errorf("kept %v duplicates %v conflicts %v", paths(r.kept), r.duplicates, r.conflicts)
		}
	})
	t.Run("a decodable copy wins", func(t *testing.T) {
		a, b := dupInst("a", "1", "S", 100), dupInst("b", "1", "S", 100)
		a.TransferSyntax = "1.2.840.10008.1.2.4.201" // HTJ2K
		b.TransferSyntax = "1.2.840.10008.1.2.4.90"  // JPEG 2000
		want := "a"
		if !wsireader.CodecAvailable(wsireader.CompressionHTJ2K) && wsireader.CodecAvailable(wsireader.CompressionJP2K) {
			want = "b"
		}
		r := dedupeInstances([]idicom.Instance{a, b})
		if !reflect.DeepEqual(paths(r.kept), []string{want}) || r.duplicates["S"] != 1 {
			t.Errorf("kept %v duplicates %v, want [%s]", paths(r.kept), r.duplicates, want)
		}
	})
	t.Run("different geometry is a conflict", func(t *testing.T) {
		in := []idicom.Instance{dupInst("a", "1", "S", 100), dupInst("b", "1", "S", 99), dupInst("c", "2", "S", 50)}
		r := dedupeInstances(in)
		want := []Conflict{{SOPInstanceUID: "1", Paths: []string{"a", "b"}}}
		if !reflect.DeepEqual(paths(r.kept), []string{"a", "c"}) || !reflect.DeepEqual(r.conflicts["S"], want) || r.duplicates["S"] != 0 {
			t.Errorf("kept %v conflicts %v duplicates %v", paths(r.kept), r.conflicts, r.duplicates)
		}
	})
	t.Run("one UID in two series is a conflict in both", func(t *testing.T) {
		in := []idicom.Instance{dupInst("a", "1", "S1", 100), dupInst("b", "1", "S2", 100)}
		r := dedupeInstances(in)
		if !reflect.DeepEqual(paths(r.kept), []string{"a", "b"}) || len(r.conflicts["S1"]) != 1 || len(r.conflicts["S2"]) != 1 {
			t.Errorf("kept %v conflicts %v", paths(r.kept), r.conflicts)
		}
	})
	t.Run("instances without a UID are all kept", func(t *testing.T) {
		in := []idicom.Instance{dupInst("a", "", "S", 100), dupInst("b", "", "S", 100)}
		if r := dedupeInstances(in); len(r.kept) != 2 || len(r.duplicates) != 0 {
			t.Errorf("got %+v", r)
		}
	})
}

// copyDir copies every .dcm of src into dst, prefixing the names.
func copyDir(t *testing.T, src, dst, prefix string) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(src, "*.dcm"))
	if len(files) == 0 {
		t.Skipf("fixture absent: %s", src)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, prefix+filepath.Base(f)), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func fixtureBase(t *testing.T) string {
	t.Helper()
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	return filepath.Join(base, "dicom")
}

// The 3DHISTECH JP2K and HTJ2K fixtures are lossless re-encodings of one
// scan sharing every SOP Instance UID. In one folder they are one series of
// 5 instances with 5 duplicates, and the copies with an offset table (HTJ2K)
// are kept when this build decodes HTJ2K.
func TestDuplicateSeriesFolder(t *testing.T) {
	base := fixtureBase(t)
	dir := t.TempDir()
	copyDir(t, filepath.Join(base, "3DHISTECH-JP2K"), dir, "jp2k-")
	copyDir(t, filepath.Join(base, "3DHISTECH-HTJ2K"), dir, "htj2k-")

	list, err := ListWSMSeries(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].InstanceCount != 5 || list[0].LevelCount != 5 || list[0].DuplicateCount != 5 || list[0].Conflicts != nil {
		t.Fatalf("list = %+v, want one series: 5 instances, 5 levels, 5 duplicates, no conflicts", list)
	}

	tl, err := OpenSeries(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	if tl.dmeta.DuplicateCount != 5 || tl.meta.Properties[PropDuplicateCount] != "5" {
		t.Errorf("DuplicateCount = %d, property %q", tl.dmeta.DuplicateCount, tl.meta.Properties[PropDuplicateCount])
	}
	wantPrefix := "htj2k-" // has a Basic Offset Table; the JP2K copies have none
	if !wsireader.CodecAvailable(wsireader.CompressionHTJ2K) && wsireader.CodecAvailable(wsireader.CompressionJP2K) {
		wantPrefix = "jp2k-"
	}
	for i, e := range tl.planes[0] {
		if got := filepath.Base(e.info.inst.Path); !strings.HasPrefix(got, wantPrefix) {
			t.Errorf("level %d opened from %s, want a %s copy", i, got, wantPrefix)
		}
		if _, err := tl.ImageRawTile(0, i, 0, 0); err != nil {
			t.Errorf("level %d tile: %v", i, err)
		}
	}
}

// A file with an existing SOP Instance UID but different geometry is a
// conflict: listing reports it, opening fails with ErrDICOMConflict.
func TestConflictingInstances(t *testing.T) {
	base := fixtureBase(t)
	dir := t.TempDir()
	copyDir(t, filepath.Join(base, "3DHISTECH-JP2K"), dir, "")
	b, err := os.ReadFile(filepath.Join(dir, "000014.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	// Total Pixel Matrix Columns (0048,0006), UL: change its value.
	el := []byte{0x48, 0x00, 0x06, 0x00, 'U', 'L', 4, 0}
	pos := bytes.Index(b, el)
	if pos < 0 {
		t.Fatal("setup: no Total Pixel Matrix Columns element")
	}
	v := pos + len(el)
	binary.LittleEndian.PutUint32(b[v:], binary.LittleEndian.Uint32(b[v:])+1)
	if err := os.WriteFile(filepath.Join(dir, "000014-altered.dcm"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	list, err := ListWSMSeries(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || len(list[0].Conflicts) != 1 || len(list[0].Conflicts[0].Paths) != 2 || list[0].DuplicateCount != 0 {
		t.Fatalf("list = %+v, want one series with one conflict of 2 files", list)
	}
	_, err = OpenSeries(dir)
	if !errors.Is(err, wsireader.ErrDICOMConflict) {
		t.Fatalf("OpenSeries err = %v, want ErrDICOMConflict", err)
	}
	if !strings.Contains(err.Error(), "000014-altered.dcm") {
		t.Errorf("error doesn't name the files: %v", err)
	}
	// Through the public API too.
	if _, err := wsireader.OpenFile(dir); !errors.Is(err, wsireader.ErrDICOMConflict) {
		t.Errorf("OpenFile err = %v, want ErrDICOMConflict", err)
	}
}
