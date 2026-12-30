package dicom

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"strings"
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

// The headers the walk and the parser read differently (#203). Each layout
// is one the walk accepted and the parser read another way; several made it
// allocate 64 MiB to 4 GiB. ParseInstance must refuse the file, or cut the
// element, before the parser sees it.

// mib64 is a little-endian 64 MiB length.
var mib64 = []byte{0, 0, 0, 4}

func TestParseInstanceRefusesMisreadHeaders(t *testing.T) {
	explicitWith := func(extra func(w *dsWriter)) []byte { return eotInstance(t, extra) }
	implicitWith := func(extra func(w *dsWriter)) []byte {
		w := dsWriter{}
		w.Write(fileMeta("1.2.840.10008.1.2"))
		w.implicit = true
		w.str(0x0008, 0x0016, "", WSMStorageUID+"\x00")
		extra(&w)
		w.el(0x7FE0, 0x0010, "", []byte{1, 2, 3, 4})
		return w.Bytes()
	}
	for _, c := range []struct {
		name, want string
		b          []byte
	}{
		{"Sequence Delimitation Item with a length", "delimiter (FFFE,E0DD)", implicitWith(func(w *dsWriter) {
			w.openSeq(0x0040, 0x0560, "")
			w.item()
			w.str(0x0040, 0x0551, "", "SPEC-1")
			w.endItem()
			w.tag(0xFFFE, 0xE0DD)
			w.Write(mib64)
			w.Write(make([]byte, 16))
		})},
		// In Explicit VR the parser reads a delimiter's length as a VR and
		// a length. "LO" and 16 make it read the Sequence Delimitation Item
		// and 8 more bytes as a value, and lose sync after; "OB" would take
		// the next tag as a 4-byte length, 3.7 GB.
		{"Item Delimitation Item with a length", "delimiter (FFFE,E00D)", explicitWith(func(w *dsWriter) {
			w.openSeq(0x0040, 0x0560, "SQ")
			w.item()
			w.str(0x0040, 0x0551, "LO", "SPEC-1")
			w.tag(0xFFFE, 0xE00D)
			w.WriteString("LO\x10\x00")
			w.endSeq()
		})},
		// The parser takes 0xFFFF for an undefined length. As DA it then
		// allocates 4 GiB; LO fails without allocating, so a regression
		// here fails the test without exhausting the machine.
		{"2-byte length 0xFFFF", "2-byte length of 0xFFFF", explicitWith(func(w *dsWriter) {
			w.tag(0x0008, 0x1030)
			w.WriteString("LO")
			binary.Write(&w.Buffer, binary.LittleEndian, uint16(0xFFFF))
			w.Write(bytes.Repeat([]byte{'1'}, 0xFFFF))
		})},
		// The parser descends into an item where an element belongs.
		{"item at the top level", "(FFFE,E000) at", explicitWith(func(w *dsWriter) {
			inner := []byte{0x09, 0x00, 0x10, 0x10, 'O', 'B', 0, 0}
			inner = append(inner, mib64...)
			w.tag(0xFFFE, 0xE000)
			w.u32raw(uint32(len(inner)))
			w.Write(inner)
		})},
		{"delimiter at the top level", "(FFFE,E00D) at", explicitWith(func(w *dsWriter) {
			value := append(append([]byte(nil), mib64...), make([]byte, 0x424F-4)...)
			w.tag(0xFFFE, 0xE00D)
			w.WriteString("OB\x00\x00") // the walk reads a length of 0x424F
			w.Write(value)
		})},
		{"item tag inside an item", "(FFFE,E000) at", explicitWith(func(w *dsWriter) {
			inner := []byte{0xFE, 0xFF, 0x00, 0xE0, 4, 0, 0, 0, 0, 0, 0, 4}
			w.tag(0x0040, 0x0560)
			w.header("SQ", uint32(8+len(inner)))
			w.tag(0xFFFE, 0xE000)
			w.u32raw(uint32(len(inner)))
			w.Write(inner)
		})},
		// Implicit VR: the parser takes the VR from its dictionary, so an
		// ICC Profile (OB) of undefined length is read as raw items, 8 bytes
		// at a time, and the value below as an item of 64 MiB.
		{"Implicit VR undefined length on an OB", "(0028,2000) has undefined length", implicitWith(func(w *dsWriter) {
			w.openSeq(0x0028, 0x2000, "")
			w.item()
			w.el(0x0009, 0x1011, "", []byte{0xFE, 0xFF, 0x00, 0xE0, 0, 0, 0, 4})
			w.endItem()
			w.endSeq()
		})},
		{"Implicit VR nested Pixel Data of undefined length", "(7FE0,0010) has undefined length", implicitWith(func(w *dsWriter) {
			w.openSeq(0x0088, 0x0200, "") // Icon Image Sequence
			w.item()
			w.openSeq(0x7FE0, 0x0010, "")
			w.item()
			w.el(0x0009, 0x1011, "", []byte{0xFE, 0xFF, 0xDD, 0xE0, 0, 0, 0, 0, 0x10, 0x00, 0x10, 0x00, 0, 0, 0, 4})
			w.endItem()
			w.endSeq()
			w.endItem()
			w.endSeq()
		})},
		// The parser reads (7FE0,0010) as Pixel Data whatever its VR.
		{"nested Pixel Data as an undefined-length SQ", "(7FE0,0010) has undefined length", explicitWith(func(w *dsWriter) {
			w.openSeq(0x0088, 0x0200, "SQ")
			w.item()
			w.openSeq(0x7FE0, 0x0010, "SQ")
			w.item()
			w.el(0x0009, 0x1011, "OB", []byte{0xFE, 0xFF, 0x00, 0xE0, 0, 0, 0, 4})
			w.endItem()
			w.endSeq()
			w.endItem()
			w.endSeq()
		})},
		{"UN of undefined length in the file meta group", "file meta group: element (0002,0102) has undefined length", metaWith(t, func(g *dsWriter) {
			g.openSeq(0x0002, 0x0102, "UN")
			g.item()
			g.implicit = true
			g.el(0x0009, 0x1011, "", []byte("priv"))
			g.implicit = false
			g.endItem()
			g.endSeq()
		})},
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

// A private top-level UN of undefined length holds Implicit VR (PS3.5
// §6.2.2). It is cut from what the parser sees whatever the parser, and the
// rest parses.
func TestParseInstanceCutsUndefinedLengthUN(t *testing.T) {
	sparse, _, _ := sparseInstance(t, true)
	crafted := eotInstance(t, func(w *dsWriter) {
		w.openSeq(0x0009, 0x1010, "UN")
		w.item()
		// Implicit VR: a 4-byte length 0x424F. Read as Explicit VR, "OB",
		// then a length of 64 MiB from the value.
		w.Write([]byte{0x09, 0x00, 0x11, 0x10, 'O', 'B', 0, 0})
		w.Write(mib64)
		w.Write(make([]byte, 0x424F-4))
		w.endItem()
		w.endSeq()
		w.str(0x0020, 0x0011, "IS", "7")
	})
	for _, c := range []struct {
		name string
		b    []byte
		ok   func(Instance) bool
	}{
		{"sparse instance", sparse, func(in Instance) bool {
			return in.DimOrg == "TILED_SPARSE" && len(in.FramePositions) == 2 && string(in.ICCProfile) == "icc-profile-bytes!"
		}},
		{"crafted", crafted, func(in Instance) bool { return in.SeriesNumber == "7" && in.NumFrames == 2 }},
	} {
		t.Run(c.name, func(t *testing.T) {
			in, err, alloc := parseCounted(t, c.b)
			if err != nil {
				t.Fatalf("ParseInstance: %v", err)
			}
			if alloc > parseAllocLimit {
				t.Errorf("ParseInstance allocated %d bytes", alloc)
			}
			if !c.ok(in) {
				t.Errorf("instance = %+v", in)
			}
		})
	}
}

// Pixel Data nested in a sequence isn't decoded: a zero-length native Icon
// Image declaring 256 frames of 8192 × 8192 made the parser allocate
// Rows × Columns (64 MiB) anyway.
func TestParseInstanceSkipsNestedPixelData(t *testing.T) {
	b := eotInstance(t, func(w *dsWriter) {
		w.openSeq(0x0088, 0x0200, "SQ") // Icon Image Sequence
		w.item()
		w.u16(0x0028, 0x0002, 1)
		w.str(0x0028, 0x0004, "CS", "MONOCHROME2")
		w.str(0x0028, 0x0008, "IS", "256")
		w.u16(0x0028, 0x0010, 8192)
		w.u16(0x0028, 0x0011, 8192)
		w.u16(0x0028, 0x0100, 8)
		w.u16(0x0028, 0x0101, 8)
		w.u16(0x0028, 0x0102, 7)
		w.u16(0x0028, 0x0103, 0)
		w.el(0x7FE0, 0x0010, "OB", nil)
		w.endItem()
		w.endSeq()
	})
	in, err, alloc := parseCounted(t, b)
	if err != nil {
		t.Fatalf("ParseInstance: %v", err)
	}
	if alloc > parseAllocLimit {
		t.Errorf("ParseInstance allocated %d bytes", alloc)
	}
	if in.NumFrames != 2 || in.SeriesUID != "1.2.3.series" {
		t.Errorf("instance = %+v", in)
	}
}

// metaWith is an Explicit VR TILED_FULL instance whose file meta group also
// holds the elements extra writes.
func metaWith(t *testing.T, extra func(g *dsWriter)) []byte {
	t.Helper()
	var g dsWriter
	g.str(0x0002, 0x0001, "OB", "\x00\x01")
	g.str(0x0002, 0x0002, "UI", WSMStorageUID+"\x00")
	g.str(0x0002, 0x0003, "UI", "1.2.3.4\x00")
	g.str(0x0002, 0x0010, "UI", explicitLE+"\x00")
	extra(&g)
	var out dsWriter
	out.Write(make([]byte, 128))
	out.WriteString("DICM")
	out.u32(0x0002, 0x0000, uint32(g.Len()))
	out.Write(g.Bytes())
	b := eotInstance(t, nil)
	return append(out.Bytes(), b[len(fileMeta(explicitLE)):]...)
}

// definedItemSeq writes a defined-length sequence of one defined-length item
// holding what item writes, as w encodes (Explicit or Implicit VR).
func definedItemSeq(w *dsWriter, g, e uint16, item func(w *dsWriter)) {
	in := dsWriter{implicit: w.implicit}
	item(&in)
	w.tag(g, e)
	if w.implicit {
		w.u32raw(uint32(8 + in.Len()))
	} else {
		w.header("SQ", uint32(8+in.Len()))
	}
	w.tag(0xFFFE, 0xE000)
	w.u32raw(uint32(in.Len()))
	w.Write(in.Bytes())
}

// Files the #203 refusals must still open: what the parser never sees, and
// what it reads as the walk does.
func TestParseInstanceAcceptsAfterRefusals(t *testing.T) {
	privateUN := func(w *dsWriter) {
		w.openSeq(0x0009, 0x1010, "UN")
		w.item()
		w.implicit = true
		w.el(0x0009, 0x1011, "", []byte("priv"))
		w.implicit = false
		w.endItem()
		w.endSeq()
	}
	// A UN of undefined length nested in the Per-Frame Functional Groups
	// Sequence, which is cut from the parser: a private functional group
	// written by a converter without the private dictionary (PS3.5 §6.2.2).
	perFrameUN := func(w *dsWriter) {
		w.openSeq(0x5200, 0x9230, "SQ")
		for range 2 {
			w.item()
			privateUN(w)
			w.endItem()
		}
		w.endSeq()
	}
	// An Item Delimitation Item of length 0 ending a defined-length item.
	delimitedSpecimen := func(w *dsWriter) {
		definedItemSeq(w, 0x0040, 0x0560, func(in *dsWriter) {
			in.str(0x0040, 0x0551, map[bool]string{false: "LO", true: ""}[in.implicit], "SPEC-1")
			in.tag(0xFFFE, 0xE00D)
			in.u32raw(0)
		})
	}
	implicitWith := func(extra func(w *dsWriter)) []byte {
		w := dsWriter{}
		w.Write(fileMeta("1.2.840.10008.1.2"))
		w.implicit = true
		w.str(0x0008, 0x0016, "", WSMStorageUID+"\x00")
		w.str(0x0020, 0x000E, "", "1.2.3.series\x00")
		extra(&w)
		w.el(0x7FE0, 0x0010, "", []byte{1, 2, 3, 4})
		return w.Bytes()
	}
	specimen := func(in Instance) bool { return reflect.DeepEqual(in.SpecimenIdentifiers, []string{"SPEC-1"}) }
	series := func(in Instance) bool { return in.SeriesUID == "1.2.3.series" }
	for _, c := range []struct {
		name string
		b    []byte
		ok   func(Instance) bool
	}{
		{"UN in the Per-Frame Functional Groups", eotInstance(t, perFrameUN), func(in Instance) bool { return in.NumFrames == 2 }},
		{"UN in the Per-Frame Functional Groups, no Pixel Data", noPixelDataInstance(perFrameUN), series},
		{"sparse, UN in each frame's functional groups", sparseWithUN(t), func(in Instance) bool {
			return reflect.DeepEqual(in.FramePositions, []FramePos{{1, 1}, {257, 1}})
		}},
		{"zero-length Item Delimitation Item, Explicit VR", eotInstance(t, delimitedSpecimen), specimen},
		{"zero-length Item Delimitation Item, Implicit VR", implicitWith(delimitedSpecimen), specimen},
	} {
		t.Run(c.name, func(t *testing.T) {
			in, err, alloc := parseCounted(t, c.b)
			if err != nil {
				t.Fatalf("ParseInstance: %v", err)
			}
			if alloc > parseAllocLimit {
				t.Errorf("ParseInstance allocated %d bytes", alloc)
			}
			if !c.ok(in) {
				t.Errorf("instance = %+v", in)
			}
		})
	}
}

// sparseWithUN is a TILED_SPARSE instance whose Per-Frame Functional Groups
// items each hold a Plane Position (Slide) and a private UN of undefined
// length, and a Pixel Measures functional group holding another: one level
// deeper, where readFramePositions' walk refuses a nested UN unless it knows
// it is in the Per-Frame sequence.
func sparseWithUN(t *testing.T) []byte {
	t.Helper()
	w := dsWriter{}
	w.Write(fileMeta(explicitLE))
	w.str(0x0008, 0x0008, "CS", `ORIGINAL\PRIMARY\VOLUME\NONE`)
	w.str(0x0008, 0x0016, "UI", WSMStorageUID+"\x00")
	w.str(0x0020, 0x000E, "UI", "1.2.3.series\x00")
	w.str(0x0020, 0x9311, "CS", "TILED_SPARSE")
	w.u16(0x0028, 0x0002, 3)
	w.str(0x0028, 0x0004, "CS", "YBR_FULL_422")
	w.str(0x0028, 0x0008, "IS", "2")
	w.u16(0x0028, 0x0010, 256)
	w.u16(0x0028, 0x0011, 256)
	w.u32(0x0048, 0x0006, 512)
	w.u32(0x0048, 0x0007, 256)
	w.openSeq(0x5200, 0x9230, "SQ")
	for _, col := range []uint32{1, 257} {
		w.item()
		w.openSeq(0x0009, 0x1010, "UN")
		w.item()
		w.implicit = true
		w.el(0x0009, 0x1011, "", []byte("priv"))
		w.implicit = false
		w.endItem()
		w.endSeq()
		w.openSeq(0x0028, 0x9110, "SQ") // Pixel Measures Sequence
		w.item()
		w.openSeq(0x0009, 0x1012, "UN")
		w.item()
		w.implicit = true
		w.el(0x0009, 0x1013, "", []byte("priv"))
		w.implicit = false
		w.endItem()
		w.endSeq()
		w.endItem()
		w.endSeq()
		w.openSeq(0x0048, 0x021A, "SQ")
		w.item()
		w.el(0x0048, 0x021E, "SL", binary.LittleEndian.AppendUint32(nil, col))
		w.el(0x0048, 0x021F, "SL", binary.LittleEndian.AppendUint32(nil, 1))
		w.endItem()
		w.endSeq()
		w.endItem()
	}
	w.endSeq()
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

// tsInstance is an Explicit VR TILED_FULL instance whose file meta group
// holds the Transfer Syntax UID values given, in order, byte for byte.
func tsInstance(t *testing.T, values ...string) []byte {
	t.Helper()
	var g dsWriter
	g.str(0x0002, 0x0001, "OB", "\x00\x01")
	g.str(0x0002, 0x0002, "UI", WSMStorageUID+"\x00")
	g.str(0x0002, 0x0003, "UI", "1.2.3.4\x00")
	for _, v := range values {
		g.str(0x0002, 0x0010, "UI", v)
	}
	var out dsWriter
	out.Write(make([]byte, 128))
	out.WriteString("DICM")
	out.u32(0x0002, 0x0000, uint32(g.Len()))
	out.Write(g.Bytes())
	b := eotInstance(t, nil)
	return append(out.Bytes(), b[len(fileMeta(explicitLE)):]...)
}

// The walk reads the transfer syntax the parser reads: the parser takes the
// first Transfer Syntax UID, trims both ends and splits on backslashes, so a
// value those change, or a second one, made it read the data set under
// another syntax than the walk checked.
func TestParseInstanceRefusesAmbiguousTransferSyntax(t *testing.T) {
	for _, c := range []struct {
		name, want string
		b          []byte
	}{
		{"leading space", "isn't a plain UID", tsInstance(t, " 1.2.840.10008.1.2")},
		{"leading NUL", "isn't a plain UID", tsInstance(t, "\x001.2.840.10008.1.2")},
		{"two values", "isn't a plain UID", tsInstance(t, "1.2.840.10008.1.2\\1.2.840.10008.1.2.1")},
		{"big endian, leading space", "isn't a plain UID", tsInstance(t, " 1.2.840.10008.1.2.2")},
		{"twice", "appears twice", tsInstance(t, "1.2.840.10008.1.2.1\x00", "1.2.840.10008.1.2\x00")},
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
	// The plain UID, NUL-padded as written, still opens.
	if _, err := ParseInstance(writeTemp(t, tsInstance(t, explicitLE+"\x00"))); err != nil {
		t.Errorf("plain UID: %v", err)
	}
}

// What the parser reads alike stays open: an empty UN of undefined length
// (standard or private, top level or nested), a nested VR the parser
// misreads inside the Per-Frame Functional Groups Sequence, and a sparse
// instance without Pixel Data, whose positions readFramePositions reads.
func TestParseInstanceAcceptsReadAlike(t *testing.T) {
	emptyUN := func(w *dsWriter, g, e uint16, items int) {
		w.openSeq(g, e, "UN")
		for range items {
			w.item()
			w.endItem()
		}
		w.endSeq()
	}
	sparseNoPixelData := noPixelDataInstance(func(w *dsWriter) {
		w.str(0x0020, 0x9311, "CS", "TILED_SPARSE")
		w.str(0x0028, 0x0008, "IS", "2")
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
	})
	frames := func(in Instance) bool { return in.NumFrames == 2 }
	for _, c := range []struct {
		name string
		b    []byte
		ok   func(Instance) bool
	}{
		{"empty standard UN, no items", eotInstance(t, func(w *dsWriter) { emptyUN(w, 0x0040, 0x0555, 0) }), frames},
		{"empty standard UN, an empty item", eotInstance(t, func(w *dsWriter) { emptyUN(w, 0x0040, 0x0555, 1) }), frames},
		{"empty private UN in a sequence", eotInstance(t, func(w *dsWriter) {
			w.openSeq(0x0040, 0x0560, "SQ")
			w.item()
			emptyUN(w, 0x0009, 0x1010, 1)
			w.str(0x0040, 0x0551, "LO", "SPEC-1")
			w.endItem()
			w.endSeq()
		}), func(in Instance) bool { return reflect.DeepEqual(in.SpecimenIdentifiers, []string{"SPEC-1"}) }},
		{"misread VR in the Per-Frame Functional Groups", eotInstance(t, func(w *dsWriter) {
			w.openSeq(0x5200, 0x9230, "SQ")
			w.item()
			naElement(w, 0x0009, 0x1020)
			w.endItem()
			w.endSeq()
		}), frames},
		{"sparse, no Pixel Data", sparseNoPixelData, func(in Instance) bool {
			return reflect.DeepEqual(in.FramePositions, []FramePos{{1, 1}, {257, 1}})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			in, err, alloc := parseCounted(t, c.b)
			if err != nil {
				t.Fatalf("ParseInstance: %v", err)
			}
			if alloc > parseAllocLimit {
				t.Errorf("ParseInstance allocated %d bytes", alloc)
			}
			if !c.ok(in) {
				t.Errorf("instance = %+v", in)
			}
		})
	}
}

// parserImplicitVR gives the VR the parser itself reads an Implicit VR
// element with, for each kind of tag the walk asks about.
func TestParserImplicitVR(t *testing.T) {
	w := dsWriter{}
	w.Write(fileMeta("1.2.840.10008.1.2"))
	w.implicit = true
	type probe struct {
		g, e  uint16
		value []byte
	}
	probes := []probe{
		{0x0008, 0x0000, []byte{0, 0, 0, 0}}, // group length
		{0x0008, 0x0020, []byte("20250101")}, // DA
		{0x0009, 0x1010, []byte{1, 2, 3, 4}}, // private
		{0x0028, 0x2000, []byte{1, 2, 3, 4}}, // ICC Profile, OB
		{0x0040, 0x0560, nil},                // Specimen Description Sequence, SQ
		{0x6000, 0x3000, []byte{1, 2}},       // Overlay Data
		{0x6002, 0x3000, []byte{1, 2}},       // a repeating overlay group
		{0x7FE0, 0x0010, []byte{1, 2, 3, 4}}, // Pixel Data
	}
	for _, p := range probes {
		w.el(p.g, p.e, "", p.value)
	}
	b := w.Bytes()
	ds, err := dicom.Parse(bytes.NewReader(b), int64(len(b)), nil, dicom.SkipPixelData())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for _, p := range probes {
		tg := uint32(p.g)<<16 | uint32(p.e)
		el, err := ds.FindElementByTag(tag.Tag{Group: p.g, Element: p.e})
		if err != nil {
			t.Errorf("(%04X,%04X): %v", p.g, p.e, err)
			continue
		}
		if got := parserImplicitVR(tg); got != el.RawValueRepresentation {
			t.Errorf("(%04X,%04X): parserImplicitVR %s, the parser %s", p.g, p.e, got, el.RawValueRepresentation)
		}
	}
}

// The linked parser reads a UN of undefined length as Implicit VR, as PS3.5
// 6.2.2 says (WSILabs/dicom v1.1.0-wsilabs.5): the gate for moving to a
// version that does, after which the walk neither cuts nor refuses one.
func TestParserReadsUN(t *testing.T) {
	if !parserReadsUN() {
		t.Error("the linked parser reads a UN of undefined length as the file's syntax")
	}
}

// A UN of undefined length nested in a sequence, or a standard sequence
// written as one at the top level: refused while the parser reads its
// contents as the file's syntax, read in full once it reads them as Implicit
// VR.
func TestParseInstanceUndefinedLengthUN(t *testing.T) {
	nested := eotInstance(t, func(w *dsWriter) {
		w.openSeq(0x0040, 0x0560, "SQ")
		w.item()
		w.openSeq(0x0009, 0x1010, "UN")
		w.item()
		w.implicit = true
		w.el(0x0009, 0x1011, "", []byte("priv"))
		w.implicit = false
		w.endItem()
		w.endSeq()
		w.str(0x0040, 0x0551, "LO", "SPEC-1")
		w.endItem()
		w.endSeq()
	})
	// Shared Functional Groups written as UN by a converter with an old
	// dictionary: its Pixel Spacing must be read, not lost to a cut.
	standard := eotInstance(t, func(w *dsWriter) {
		w.openSeq(0x5200, 0x9229, "UN")
		w.item()
		w.implicit = true
		w.openSeq(0x0028, 0x9110, "")
		w.item()
		w.str(0x0028, 0x0030, "", `0.0005\0.0005`)
		w.endItem()
		w.endSeq()
		w.implicit = false
		w.endItem()
		w.endSeq()
	})
	for _, c := range []struct {
		name, refusal string
		b             []byte
		ok            func(Instance) bool
	}{
		{"nested in a sequence", "UN of undefined length", nested, func(in Instance) bool {
			return reflect.DeepEqual(in.SpecimenIdentifiers, []string{"SPEC-1"})
		}},
		{"standard sequence as UN", "(5200,9229) is a UN of undefined length", standard, func(in Instance) bool {
			return in.PixelSpacingX == 0.0005 && in.PixelSpacingY == 0.0005
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			in, err, alloc := parseCounted(t, c.b)
			if alloc > parseAllocLimit {
				t.Errorf("ParseInstance allocated %d bytes", alloc)
			}
			if !parserReadsUN() {
				if err == nil || !strings.Contains(err.Error(), c.refusal) {
					t.Errorf("err = %v, want a refusal containing %q", err, c.refusal)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseInstance: %v", err)
			}
			if !c.ok(in) {
				t.Errorf("instance = %+v", in)
			}
		})
	}
}

// A standard attribute copied into a private sequence, which comes first in
// file order, doesn't win over the real one: the nested search skips private
// subtrees.
func TestParseInstancePrivateSequenceDoesNotShadow(t *testing.T) {
	b := eotInstance(t, func(w *dsWriter) {
		w.openSeq(0x0009, 0x1010, "SQ")
		w.item()
		w.str(0x0028, 0x0030, "DS", `9\9`)
		w.endItem()
		w.endSeq()
		w.openSeq(0x5200, 0x9229, "SQ")
		w.item()
		w.openSeq(0x0028, 0x9110, "SQ")
		w.item()
		w.str(0x0028, 0x0030, "DS", `0.0005\0.0005`)
		w.endItem()
		w.endSeq()
		w.endItem()
		w.endSeq()
	})
	in, err := ParseInstance(writeTemp(t, b))
	if err != nil {
		t.Fatal(err)
	}
	if in.PixelSpacingX != 0.0005 || in.PixelSpacingY != 0.0005 {
		t.Errorf("pixel spacing %v x %v, want the Shared Functional Groups' 0.0005", in.PixelSpacingX, in.PixelSpacingY)
	}
}

// A private top-level UN stays cut once the parser reads UNs as Implicit VR:
// malformed contents in it (an odd-length Rows, read by its dictionary VR)
// can't fail the open.
func TestParseInstanceKeepsCuttingPrivateUN(t *testing.T) {
	b := eotInstance(t, func(w *dsWriter) {
		w.openSeq(0x0009, 0x1010, "UN")
		w.item()
		w.implicit = true
		w.el(0x0028, 0x0010, "", []byte{1, 2, 3})
		w.implicit = false
		w.endItem()
		w.endSeq()
	})
	if _, err := ParseInstance(writeTemp(t, b)); err != nil {
		t.Errorf("ParseInstance: %v", err)
	}
}
