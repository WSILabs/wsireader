package dicom

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WSILabs/dicom"
)

// dsWriter builds a little-endian DICOM byte stream by hand, so the tests
// control every encoding detail (undefined lengths, UN, implicit VR).
type dsWriter struct {
	bytes.Buffer
	implicit bool
}

func (w *dsWriter) tag(g, e uint16) {
	binary.Write(&w.Buffer, binary.LittleEndian, g)
	binary.Write(&w.Buffer, binary.LittleEndian, e)
}

// el writes one element with a defined length.
func (w *dsWriter) el(g, e uint16, vr string, v []byte) {
	w.tag(g, e)
	w.header(vr, uint32(len(v)))
	w.Write(v)
}

func (w *dsWriter) header(vr string, l uint32) {
	switch {
	case w.implicit:
		binary.Write(&w.Buffer, binary.LittleEndian, l)
	case longVR(vr):
		w.WriteString(vr)
		w.Write([]byte{0, 0})
		binary.Write(&w.Buffer, binary.LittleEndian, l)
	default:
		w.WriteString(vr)
		binary.Write(&w.Buffer, binary.LittleEndian, uint16(l))
	}
}

func (w *dsWriter) str(g, e uint16, vr, s string) {
	if len(s)%2 == 1 {
		s += " "
	}
	w.el(g, e, vr, []byte(s))
}

func (w *dsWriter) u16(g, e uint16, v uint16) {
	w.el(g, e, "US", binary.LittleEndian.AppendUint16(nil, v))
}

func (w *dsWriter) u32(g, e uint16, v uint32) {
	w.el(g, e, "UL", binary.LittleEndian.AppendUint32(nil, v))
}

// openSeq / item / endItem / endSeq write an undefined-length sequence.
func (w *dsWriter) openSeq(g, e uint16, vr string) { w.tag(g, e); w.header(vr, UndefinedLength) }
func (w *dsWriter) item()                          { w.tag(0xFFFE, 0xE000); w.u32raw(UndefinedLength) }
func (w *dsWriter) endItem()                       { w.tag(0xFFFE, 0xE00D); w.u32raw(0) }
func (w *dsWriter) endSeq()                        { w.tag(0xFFFE, 0xE0DD); w.u32raw(0) }
func (w *dsWriter) u32raw(v uint32)                { binary.Write(&w.Buffer, binary.LittleEndian, v) }

// fileMeta writes the preamble and file meta group for transfer syntax ts.
func fileMeta(ts string) []byte {
	var g dsWriter
	g.str(0x0002, 0x0001, "OB", "\x00\x01")
	g.str(0x0002, 0x0002, "UI", WSMStorageUID+"\x00")
	g.str(0x0002, 0x0003, "UI", "1.2.3.4\x00")
	g.str(0x0002, 0x0010, "UI", ts+"\x00")
	var out dsWriter
	out.Write(make([]byte, 128))
	out.WriteString("DICM")
	out.u32(0x0002, 0x0000, uint32(g.Len()))
	out.Write(g.Bytes())
	return out.Bytes()
}

const explicitLE = "1.2.840.10008.1.2.1"

// sparseInstance builds a TILED_SPARSE WSM instance whose header holds every
// structure the walk must skip: nested undefined-length sequences and items,
// an undefined-length UN, an ICC profile, an Extended Offset Table, then
// encapsulated Pixel Data with an empty BOT and two frames.
func sparseInstance(t *testing.T, withUN bool) (b []byte, pixelDataOff int64, frames [][]byte) {
	t.Helper()
	w := dsWriter{}
	w.Write(fileMeta(explicitLE))
	w.str(0x0008, 0x0008, "CS", `DERIVED\PRIMARY\VOLUME\NONE`)
	w.str(0x0008, 0x0016, "UI", WSMStorageUID+"\x00")
	w.str(0x0008, 0x0070, "LO", "Acme")
	// Optical Path Sequence (undefined length) → item → ICC Profile.
	w.openSeq(0x0048, 0x0105, "SQ")
	w.item()
	w.el(0x0028, 0x2000, "OB", []byte("icc-profile-bytes!"))
	w.endItem()
	w.endSeq()
	w.str(0x0020, 0x000E, "UI", "1.2.3.series\x00")
	w.str(0x0020, 0x9311, "CS", "TILED_SPARSE")
	w.u16(0x0028, 0x0002, 3)
	w.str(0x0028, 0x0004, "CS", "YBR_FULL_422")
	w.str(0x0028, 0x0008, "IS", "2")
	w.u16(0x0028, 0x0010, 256)
	w.u16(0x0028, 0x0011, 256)
	w.u32(0x0048, 0x0006, 512)
	w.u32(0x0048, 0x0007, 256)
	// A private undefined-length UN: Implicit VR inside (PS3.5 §6.2.2). The
	// dataset parser can't read one, so only the walk tests use it.
	if withUN {
		w.openSeq(0x0009, 0x1010, "UN")
		w.item()
		w.implicit = true
		w.el(0x0009, 0x1011, "", []byte("priv"))
		w.implicit = false
		w.endItem()
		w.endSeq()
	}
	// Per-Frame Functional Groups → Plane Position (Slide) per frame.
	w.openSeq(0x5200, 0x9230, "SQ")
	for _, col := range []uint32{1, 257} {
		w.item()
		w.openSeq(0x0048, 0x021A, "SQ")
		w.item()
		w.el(0x0048, 0x021E, "SL", binary.LittleEndian.AppendUint32(nil, col))
		w.el(0x0048, 0x021F, "SL", binary.LittleEndian.AppendUint32(nil, 1))
		w.endItem()
		w.endSeq()
		w.endItem()
	}
	w.endSeq()
	frames = [][]byte{{0xFF, 0xD8, 0x01, 0x02}, {0xFF, 0xD8, 0x03, 0x04, 0x05, 0x06}}
	w.el(0x7FE0, 0x0001, "OV", binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(nil, 0), 12))
	w.el(0x7FE0, 0x0002, "OV", binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(nil, 4), 6))
	pixelDataOff = int64(w.Len())
	w.openSeq(0x7FE0, 0x0010, "OB")
	w.tag(0xFFFE, 0xE000)
	w.u32raw(0) // empty BOT
	for _, f := range frames {
		w.tag(0xFFFE, 0xE000)
		w.u32raw(uint32(len(f)))
		w.Write(f)
	}
	w.endSeq()
	w.WriteString(strings.Repeat("\x00", 16)) // trailing bytes after Pixel Data
	return w.Bytes(), pixelDataOff, frames
}

func writeTemp(t *testing.T, b []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "i.dcm")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLocatePixelDataSynthetic(t *testing.T) {
	b, off, _ := sparseInstance(t, true)
	pd, err := LocatePixelData(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatalf("LocatePixelData: %v", err)
	}
	want := PixelData{
		Offset: off, ValueOffset: off + 12, Length: UndefinedLength, Encapsulated: true,
		ExtendedOffsets: []uint64{0, 12}, ExtendedLengths: []uint64{4, 6},
	}
	if !reflect.DeepEqual(pd, want) {
		t.Errorf("got %+v\nwant %+v", pd, want)
	}
}

// The header-only parse yields the same Instance as parsing the whole file,
// including the TILED_SPARSE frame positions and the nested ICC profile.
func TestParseInstanceSyntheticSparse(t *testing.T) {
	b, off, _ := sparseInstance(t, false)
	in, err := ParseInstance(writeTemp(t, b))
	if err != nil {
		t.Fatalf("ParseInstance: %v", err)
	}
	if in.PixelData.Offset != off {
		t.Errorf("PixelData.Offset = %d, want %d", in.PixelData.Offset, off)
	}
	if in.DimOrg != "TILED_SPARSE" || in.NumFrames != 2 || in.TotalCols != 512 || in.SeriesUID != "1.2.3.series" {
		t.Errorf("instance = %+v", in)
	}
	if want := []FramePos{{1, 1}, {257, 1}}; !reflect.DeepEqual(in.FramePositions, want) {
		t.Errorf("FramePositions = %v, want %v", in.FramePositions, want)
	}
	if string(in.ICCProfile) != "icc-profile-bytes!" {
		t.Errorf("ICCProfile = %q", in.ICCProfile)
	}
}

func TestLocatePixelDataImplicit(t *testing.T) {
	w := dsWriter{}
	w.Write(fileMeta("1.2.840.10008.1.2"))
	w.implicit = true
	w.str(0x0008, 0x0016, "", WSMStorageUID+"\x00")
	w.openSeq(0x0040, 0x0560, "") // undefined-length sequence in implicit VR
	w.item()
	w.str(0x0040, 0x0551, "", "SPEC-1")
	w.endItem()
	w.endSeq()
	off := int64(w.Len())
	w.el(0x7FE0, 0x0010, "", []byte{1, 2, 3, 4})
	b := w.Bytes()
	pd, err := LocatePixelData(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatalf("LocatePixelData: %v", err)
	}
	if pd.Offset != off || pd.ValueOffset != off+8 || pd.Length != 4 || pd.Encapsulated {
		t.Errorf("got %+v, want Offset %d native length 4", pd, off)
	}
}

func TestLocatePixelDataErrors(t *testing.T) {
	b, _, _ := sparseInstance(t, true)
	noPD := fileMeta(explicitLE)
	noPD = append(noPD, 0x08, 0x00, 0x70, 0x00, 'L', 'O', 4, 0, 'A', 'c', 'm', 'e')
	for _, c := range []struct {
		name string
		b    []byte
		want error
	}{
		{"no DICM", make([]byte, 200), errNotDICM},
		{"short", []byte("DICM"), io.ErrUnexpectedEOF},
		{"truncated in a sequence", b[:300], io.ErrUnexpectedEOF},
		{"no Pixel Data", noPD, errNoPixelData},
		{"deflated", fileMeta("1.2.840.10008.1.2.1.99"), errUnsupportedEncoding},
		{"big endian", fileMeta("1.2.840.10008.1.2.2"), errUnsupportedEncoding},
		{"JPIP Referenced Deflate", fileMeta("1.2.840.10008.1.2.4.95"), errUnsupportedEncoding},
		{"JPIP HTJ2K Referenced Deflate", fileMeta("1.2.840.10008.1.2.4.205"), errUnsupportedEncoding},
	} {
		if _, err := LocatePixelData(bytes.NewReader(c.b), int64(len(c.b))); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	// A corrupt VR fails cleanly.
	bad := append([]byte(nil), b...)
	copy(bad[len(fileMeta(explicitLE))+4:], "\x01\x02")
	if _, err := LocatePixelData(bytes.NewReader(bad), int64(len(bad))); err == nil || !strings.Contains(err.Error(), "invalid VR") {
		t.Errorf("corrupt VR: err = %v", err)
	}
}

// fullParse is the pre-#21 ParseInstance: the whole file, pixel data skipped.
func fullParse(t *testing.T, path string) Instance {
	t.Helper()
	ds, err := dicom.ParseFile(path, nil, dicom.SkipPixelData(), dicom.AllowMismatchPixelDataLength())
	if err != nil {
		t.Fatalf("full parse %s: %v", path, err)
	}
	return instanceFromDataset(ds, path, PixelData{})
}

// Every DICOM fixture parses to the same Instance from its header alone as
// from the whole file, and the located Pixel Data element is really there.
func TestParseInstanceHeaderOnlyMatchesFullParse(t *testing.T) {
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	files, _ := filepath.Glob(filepath.Join(base, "dicom", "*", "*.dcm"))
	if len(files) == 0 {
		t.Skip("no DICOM fixtures")
	}
	for _, p := range files {
		got, err := ParseInstance(p)
		if err != nil {
			t.Errorf("%s: ParseInstance: %v", p, err)
			continue
		}
		if !got.PixelData.Located() {
			t.Errorf("%s: Pixel Data not located", p)
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		var tagBytes [4]byte
		_, err = f.ReadAt(tagBytes[:], got.PixelData.Offset)
		f.Close()
		if err != nil || tagBytes != [4]byte{0xE0, 0x7F, 0x10, 0x00} {
			t.Errorf("%s: no Pixel Data tag at %d (% x)", p, got.PixelData.Offset, tagBytes)
		}
		want := fullParse(t, p)
		got.PixelData = PixelData{}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: header-only parse differs from full parse\n got %+v\nwant %+v", p, got, want)
		}
	}
}

// metaGroup writes the preamble and a file meta group like fileMeta's,
// with the Transfer Syntax UID left out when ts is "", and the group
// length (0002,0000) off by lenDelta, or left out.
func metaGroup(ts string, lenDelta int, withLen bool) []byte {
	var g dsWriter
	g.str(0x0002, 0x0001, "OB", "\x00\x01")
	g.str(0x0002, 0x0002, "UI", WSMStorageUID+"\x00")
	g.str(0x0002, 0x0003, "UI", "1.2.3.4\x00")
	if ts != "" {
		g.str(0x0002, 0x0010, "UI", ts+"\x00")
	}
	var out dsWriter
	out.Write(make([]byte, 128))
	out.WriteString("DICM")
	if withLen {
		out.u32(0x0002, 0x0000, uint32(g.Len()+lenDelta))
	}
	out.Write(g.Bytes())
	return out.Bytes()
}

// The dataset parser reads the file meta group as far as its length
// (0002,0000) says and takes the transfer syntax from it; with no UID
// there it guesses the syntax by reading an element under each, and
// allocates the value's declared length first (FuzzOpenDICOM, corpus
// 3aede972b120c678: 6 KB of input, 64 MB). So the walk refuses a group
// whose length is missing or isn't the group's, and one without a
// Transfer Syntax UID, both Type 1 in PS3.10 §7.1.
func TestFileMetaGroupChecks(t *testing.T) {
	b, _, _ := sparseInstance(t, false)
	dataset := b[len(fileMeta(explicitLE)):]
	if !bytes.Equal(metaGroup(explicitLE, 0, true), fileMeta(explicitLE)) {
		t.Fatal("metaGroup doesn't write fileMeta's group")
	}
	for _, c := range []struct {
		name string
		meta []byte
		want string // "" for none
	}{
		{"intact", metaGroup(explicitLE, 0, true), ""},
		{"no Transfer Syntax UID", metaGroup("", 0, true), "no Transfer Syntax UID (0002,0010)"},
		{"group length short", metaGroup(explicitLE, -8, true), "its length (0002,0000) is"},
		{"group length long", metaGroup(explicitLE, 8, true), "its length (0002,0000) is"},
		{"no group length", metaGroup(explicitLE, 0, false), "no File Meta Information Group Length (0002,0000)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := append(append([]byte(nil), c.meta...), dataset...)
			_, err := LocatePixelData(bytes.NewReader(f), int64(len(f)))
			_, perr := ParseInstance(writeTemp(t, f))
			for _, e := range []error{err, perr} {
				if c.want == "" && e != nil {
					t.Errorf("err = %v", e)
				}
				if c.want != "" && (e == nil || !strings.Contains(e.Error(), c.want)) {
					t.Errorf("err = %v, want one mentioning %q", e, c.want)
				}
			}
		})
	}
}
