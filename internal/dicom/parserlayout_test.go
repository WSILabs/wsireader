package dicom

import (
	"bytes"
	"encoding/binary"
	"io"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// standardVRs are the value representations of PS3.5 Table 6.2-1.
var standardVRs = []string{
	"AE", "AS", "AT", "CS", "DA", "DS", "DT", "FD", "FL", "IS", "LO", "LT",
	"OB", "OD", "OF", "OL", "OV", "OW", "PN", "SH", "SL", "SQ", "SS", "ST",
	"SV", "TM", "UC", "UI", "UL", "UN", "UR", "US", "UT", "UV",
}

// The linked parser reads every standard VR's header as the walk does, and
// "NA", which is no VR, with a 4-byte length where the walk reads 2.
func TestParserAgrees(t *testing.T) {
	for _, vr := range standardVRs {
		if !parserAgrees(vr) {
			t.Errorf("the parser reads VR %s with another header layout than PS3.5 Table 7.1-1", vr)
		}
	}
	if parserAgrees("NA") {
		t.Errorf(`the parser reads "NA" as the walk does; the cut and refusal tests below lose their case`)
	}
}

// eotInstance builds an Explicit VR TILED_FULL instance with an Extended
// Offset Table, after the elements extra writes, and encapsulated Pixel Data
// with two frames. The second offset's bytes, read by a parser that gives OV
// a 2-byte length, become a UT element declaring 64 MiB: the misread
// versions of the parser allocated that, then failed.
func eotInstance(t *testing.T, extra func(w *dsWriter)) []byte {
	t.Helper()
	w := dsWriter{}
	w.Write(fileMeta(explicitLE))
	w.str(0x0008, 0x0008, "CS", `ORIGINAL\PRIMARY\VOLUME\NONE`)
	w.str(0x0008, 0x0016, "UI", WSMStorageUID+"\x00")
	w.str(0x0020, 0x000E, "UI", "1.2.3.series\x00")
	w.str(0x0020, 0x9311, "CS", "TILED_FULL")
	w.u16(0x0028, 0x0002, 3)
	w.str(0x0028, 0x0004, "CS", "YBR_FULL_422")
	w.str(0x0028, 0x0008, "IS", "2")
	w.u16(0x0028, 0x0010, 256)
	w.u16(0x0028, 0x0011, 256)
	w.u32(0x0048, 0x0006, 512)
	w.u32(0x0048, 0x0007, 256)
	if extra != nil {
		extra(&w)
	}
	offsets := []uint64{0, 0x0400_0000_0000_5455} // "UT", 0x04000000 bytes
	lengths := []uint64{4, 6}
	var ot, lt []byte
	for i := range offsets {
		ot = binary.LittleEndian.AppendUint64(ot, offsets[i])
		lt = binary.LittleEndian.AppendUint64(lt, lengths[i])
	}
	w.el(0x7FE0, 0x0001, "OV", ot)
	w.el(0x7FE0, 0x0002, "OV", lt)
	w.openSeq(0x7FE0, 0x0010, "OB")
	w.tag(0xFFFE, 0xE000)
	w.u32raw(0)
	for _, f := range [][]byte{{0xFF, 0xD8, 0x01, 0x02}, {0xFF, 0xD8, 0x03, 0x04, 0x05, 0x06}} {
		w.tag(0xFFFE, 0xE000)
		w.u32raw(uint32(len(f)))
		w.Write(f)
	}
	w.endSeq()
	return w.Bytes()
}

// parseCounted runs ParseInstance and reports the bytes it allocated.
func parseCounted(t *testing.T, b []byte) (Instance, error, uint64) {
	t.Helper()
	p := writeTemp(t, b)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	in, err := ParseInstance(p)
	runtime.ReadMemStats(&after)
	return in, err, after.TotalAlloc - before.TotalAlloc
}

const parseAllocLimit = 16 << 20

// The Extended Offset Table never reaches the parser: the walk reads it
// itself, and parsers up to v1.1.0-wsilabs.2 lost sync on its VR, OV.
func TestParseInstanceExtendedOffsetTable(t *testing.T) {
	in, err, alloc := parseCounted(t, eotInstance(t, nil))
	if err != nil {
		t.Fatalf("ParseInstance: %v", err)
	}
	if alloc > parseAllocLimit {
		t.Errorf("ParseInstance allocated %d bytes", alloc)
	}
	if in.DimOrg != "TILED_FULL" || in.NumFrames != 2 || in.TotalCols != 512 || in.SeriesUID != "1.2.3.series" {
		t.Errorf("instance = %+v", in)
	}
	pd := in.PixelData
	if len(pd.ExtendedOffsets) != 2 || pd.ExtendedOffsets[1] != 0x0400_0000_0000_5455 || len(pd.ExtendedLengths) != 2 || pd.ExtendedLengths[1] != 6 {
		t.Errorf("Extended Offset Table = %v / %v", pd.ExtendedOffsets, pd.ExtendedLengths)
	}
}

// naElement writes an element with VR "NA" as the walk reads it, a 2-byte
// length. The parser gives "NA" a 4-byte length, so it reads the value's
// first four bytes as a length of 64 MiB.
func naElement(w *dsWriter, g, e uint16) {
	w.tag(g, e)
	w.WriteString("NA")
	binary.Write(&w.Buffer, binary.LittleEndian, uint16(8))
	w.Write([]byte{0, 0, 0, 4, 0, 0, 0, 0})
}

// noPixelDataInstance is an Explicit VR instance with the elements extra
// writes and no Pixel Data, which ParseInstance parses whole.
func noPixelDataInstance(extra func(w *dsWriter)) []byte {
	w := dsWriter{}
	w.Write(fileMeta(explicitLE))
	w.str(0x0008, 0x0016, "UI", WSMStorageUID+"\x00")
	w.str(0x0020, 0x000E, "UI", "1.2.3.series\x00")
	extra(&w)
	return w.Bytes()
}

// A top-level element whose VR the parser reads with another layout is cut
// from what it sees, and the elements after it still parse.
func TestParseInstanceCutsDisagreeingVR(t *testing.T) {
	seriesNumber := func(w *dsWriter) { w.str(0x0020, 0x0011, "IS", "7") }
	for _, c := range []struct {
		name string
		b    []byte
	}{
		{"top level", eotInstance(t, func(w *dsWriter) {
			naElement(w, 0x0009, 0x1020)
			seriesNumber(w)
		})},
		{"no Pixel Data", noPixelDataInstance(func(w *dsWriter) {
			naElement(w, 0x0009, 0x1020)
			seriesNumber(w)
		})},
		// Before #203 only the last Per-Frame Functional Groups Sequence,
		// in a file with Pixel Data, was kept from the parser.
		// TILED_FULL: a sparse instance would also have its positions read
		// from the sequence, which this one can't give.
		{"Per-Frame Functional Groups, no Pixel Data", noPixelDataInstance(func(w *dsWriter) {
			w.str(0x0020, 0x9311, "CS", "TILED_FULL")
			naElement(w, 0x5200, 0x9230)
			seriesNumber(w)
		})},
		{"two Per-Frame Functional Groups", eotInstance(t, func(w *dsWriter) {
			seriesNumber(w)
			naElement(w, 0x5200, 0x9230)
			w.openSeq(0x5200, 0x9230, "SQ")
			w.endSeq()
		})},
	} {
		t.Run(c.name, func(t *testing.T) {
			in, err, alloc := parseCounted(t, c.b)
			if err != nil {
				t.Fatalf("ParseInstance: %v", err)
			}
			if alloc > parseAllocLimit {
				t.Errorf("ParseInstance allocated %d bytes", alloc)
			}
			if in.SeriesNumber != "7" || in.SeriesUID != "1.2.3.series" {
				t.Errorf("instance = %+v", in)
			}
		})
	}
}

// The walk cuts the Extended Offset Table whatever the parser: this holds
// with a parser that reads OV correctly too, where parsing it would do no
// harm and the cut can't be seen from ParseInstance.
func TestWalkHeaderCutsExtendedOffsetTable(t *testing.T) {
	b := eotInstance(t, nil)
	h, err := walkHeader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	var tags []uint32
	for _, s := range h.cut {
		tags = append(tags, s.el.tag)
	}
	if !reflect.DeepEqual(tags, []uint32{0x7FE00001, 0x7FE00002}) {
		t.Fatalf("cut %08X, want the Extended Offset Table and its lengths", tags)
	}
	r, n := parserView(bytes.NewReader(b), h.pixelData.Offset, h.cut)
	got, err := io.ReadAll(r)
	if err != nil || int64(len(got)) != n {
		t.Fatalf("read %d bytes (%v), view length %d", len(got), err, n)
	}
	want := append(append([]byte(nil), b[:h.cut[0].start]...), b[h.cut[1].end:h.pixelData.Offset]...)
	if !bytes.Equal(got, want) {
		t.Errorf("the view isn't the header minus the two tables")
	}
}

// parserView keeps the bytes before end that no span covers, whatever the
// spans' order, nesting or overlap.
func TestParserView(t *testing.T) {
	src := make([]byte, 100)
	for i := range src {
		src[i] = byte(i)
	}
	sp := func(a, b int64) elementSpan { return elementSpan{start: a, end: b} }
	for _, c := range []struct {
		name string
		end  int64
		skip []elementSpan
	}{
		{"none", 100, nil},
		{"one", 100, []elementSpan{sp(10, 20)}},
		{"adjacent", 100, []elementSpan{sp(10, 20), sp(20, 30)}},
		{"unsorted", 100, []elementSpan{sp(60, 70), sp(10, 20)}},
		{"nested", 100, []elementSpan{sp(10, 50), sp(20, 30)}},
		{"overlapping", 100, []elementSpan{sp(10, 30), sp(20, 40)}},
		{"at 0", 100, []elementSpan{sp(0, 5)}},
		{"at the end", 100, []elementSpan{sp(90, 100)}},
		{"across the end", 50, []elementSpan{sp(40, 60)}},
		{"past the end", 50, []elementSpan{sp(60, 70)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var want []byte
			for i := int64(0); i < c.end; i++ {
				keep := true
				for _, s := range c.skip {
					if i >= s.start && i < s.end {
						keep = false
					}
				}
				if keep {
					want = append(want, src[i])
				}
			}
			r, n := parserView(bytes.NewReader(src), c.end, c.skip)
			got, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) || n != int64(len(want)) {
				t.Errorf("got %v (length %d), want %v", got, n, want)
			}
		})
	}
}

// Inside a sequence, or in the file meta group, such an element can't be
// cut, so the instance is refused before the parser sees it.
func TestParseInstanceRefusesDisagreeingVR(t *testing.T) {
	nested := eotInstance(t, func(w *dsWriter) {
		w.openSeq(0x0040, 0x0560, "SQ")
		w.item()
		naElement(w, 0x0009, 0x1020)
		w.endItem()
		w.endSeq()
	})
	meta := eotInstance(t, nil)
	// Make (0002,0001) File Meta Information Version, "OB" 2 bytes, an
	// "NA" one, which the walk reads with a 2-byte length and the parser
	// with two reserved bytes and a 4-byte one.
	i := strings.Index(string(meta), "\x02\x00\x01\x00OB")
	if i < 0 {
		t.Fatal("no (0002,0001) in the file meta group")
	}
	m := append([]byte(nil), meta[:i]...)
	m = append(m, 0x02, 0x00, 0x01, 0x00, 'N', 'A', 0x02, 0x00, 0x00, 0x01)
	m = append(m, meta[i+14:]...)
	// (0002,0000) counts the group's bytes after it: 4 fewer now.
	binary.LittleEndian.PutUint32(m[140:], binary.LittleEndian.Uint32(m[140:])-4)
	for _, c := range []struct {
		name, want string
		b          []byte
	}{
		{"in a sequence", "(0009,1020) inside a sequence has VR NA", nested},
		{"in the file meta group", "(0002,0001) in the file meta group has VR NA", m},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err, alloc := parseCounted(t, c.b)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want one containing %q", err, c.want)
			}
			if alloc > parseAllocLimit {
				t.Errorf("ParseInstance allocated %d bytes", alloc)
			}
		})
	}
}

// OV, SV and UV inside a sequence parse when the linked parser reads them as
// the standard says, and are refused when it doesn't.
func TestParseInstanceNestedVeryLongVRs(t *testing.T) {
	for _, vr := range []string{"OV", "SV", "UV"} {
		t.Run(vr, func(t *testing.T) {
			b := eotInstance(t, func(w *dsWriter) {
				w.openSeq(0x0040, 0x0560, "SQ")
				w.item()
				w.el(0x0072, 0x0081, vr, []byte{1, 0, 0, 0, 0, 0, 0, 0x80})
				w.str(0x0040, 0x0551, "LO", "SPEC-1")
				w.endItem()
				w.endSeq()
			})
			in, err, alloc := parseCounted(t, b)
			if parserAgrees(vr) {
				if err != nil {
					t.Errorf("ParseInstance: %v", err)
				} else if !reflect.DeepEqual(in.SpecimenIdentifiers, []string{"SPEC-1"}) {
					t.Errorf("SpecimenIdentifiers = %q, want the item's element after the %s one", in.SpecimenIdentifiers, vr)
				}
			} else if err == nil || !strings.Contains(err.Error(), "inside a sequence has VR "+vr) {
				t.Errorf("err = %v, want a refusal of VR %s", err, vr)
			}
			if alloc > parseAllocLimit {
				t.Errorf("ParseInstance allocated %d bytes", alloc)
			}
		})
	}
}
