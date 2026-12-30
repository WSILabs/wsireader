package dicom

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

// The headers the walk and the parser read differently (#203). Each crafted
// value would make the parser allocate 64 MiB or more: ParseInstance must
// refuse the file, or cut the element, before the parser sees it.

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
		// a length: "OB", then 4 bytes from what follows.
		{"Item Delimitation Item with a length", "delimiter (FFFE,E00D)", explicitWith(func(w *dsWriter) {
			w.openSeq(0x0040, 0x0560, "SQ")
			w.item()
			w.str(0x0040, 0x0551, "LO", "SPEC-1")
			w.tag(0xFFFE, 0xE00D)
			w.WriteString("OB\x00\x00")
			w.Write(mib64)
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
		{"undefined-length UN inside a sequence", "UN of undefined length", explicitWith(func(w *dsWriter) {
			w.openSeq(0x0040, 0x0560, "SQ")
			w.item()
			w.openSeq(0x0009, 0x1010, "UN")
			w.item()
			w.implicit = true
			w.el(0x0009, 0x1011, "", []byte("priv"))
			w.implicit = false
			w.endItem()
			w.endSeq()
			w.endItem()
			w.endSeq()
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

// A top-level UN of undefined length holds Implicit VR (PS3.5 §6.2.2); the
// parser reads it as the file's syntax, so it is cut from what the parser
// sees and the rest parses.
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
