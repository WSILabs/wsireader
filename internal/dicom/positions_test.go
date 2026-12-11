package dicom

import (
	"encoding/binary"
	"reflect"
	"testing"
)

// sparseWithPositions builds a TILED_SPARSE instance whose Per-Frame
// Functional Groups Sequence is encoded per the options: defined or
// undefined lengths, explicit or implicit VR. Its four frames cover the
// cases the reader handles: a position, a position plus other attributes
// around it, no Plane Position (Slide) at all, and an empty one.
func sparseWithPositions(t *testing.T, definedLengths, implicit bool) []byte {
	t.Helper()
	ts := explicitLE
	if implicit {
		ts = "1.2.840.10008.1.2"
	}
	w := dsWriter{}
	w.Write(fileMeta(ts))
	w.implicit = implicit
	w.str(0x0008, 0x0008, "CS", `DERIVED\PRIMARY\VOLUME\NONE`)
	w.str(0x0008, 0x0016, "UI", WSMStorageUID+"\x00")
	w.str(0x0020, 0x000E, "UI", "1.2.3.series\x00")
	w.str(0x0020, 0x9311, "CS", "TILED_SPARSE")
	w.str(0x0028, 0x0008, "IS", "4")
	w.u16(0x0028, 0x0010, 256)
	w.u16(0x0028, 0x0011, 256)
	w.u32(0x0048, 0x0006, 512)
	w.u32(0x0048, 0x0007, 512)

	sl := func(v int32) []byte { return binary.LittleEndian.AppendUint32(nil, uint32(v)) }
	// item encodes one item holding body (a dataset's bytes).
	item := func(body []byte) []byte {
		var b dsWriter
		b.tag(0xFFFE, 0xE000)
		if definedLengths {
			b.u32raw(uint32(len(body)))
			b.Write(body)
		} else {
			b.u32raw(UndefinedLength)
			b.Write(body)
			b.endItem()
		}
		return b.Bytes()
	}
	// seq encodes a sequence element holding items.
	seq := func(g, e uint16, items ...[]byte) []byte {
		var b dsWriter
		b.implicit = implicit
		var body []byte
		for _, it := range items {
			body = append(body, it...)
		}
		b.tag(g, e)
		if definedLengths {
			b.header("SQ", uint32(len(body)))
			b.Write(body)
		} else {
			b.header("SQ", UndefinedLength)
			b.Write(body)
			b.endSeq()
		}
		return b.Bytes()
	}
	ds := func(f func(d *dsWriter)) []byte {
		d := dsWriter{implicit: implicit}
		f(&d)
		return d.Bytes()
	}
	pos := func(col, row int32, extra bool) []byte {
		return item(ds(func(d *dsWriter) {
			if extra {
				d.str(0x0040, 0x072A, "DS", "1.5") // X Offset in Slide Coordinate System
			}
			d.el(0x0048, 0x021E, "SL", sl(col))
			d.el(0x0048, 0x021F, "SL", sl(row))
			if extra {
				d.str(0x0048, 0x0220, "DS", "0") // Z Offset
			}
		}))
	}
	frames := [][]byte{
		item(seq(0x0048, 0x021A, pos(1, 1, false))),
		item(ds(func(d *dsWriter) {
			d.Write(seq(0x0020, 0x9111, item(ds(func(d *dsWriter) { d.u32(0x0020, 0x9157, 7) })))) // Frame Content
			d.Write(seq(0x0048, 0x021A, pos(-257, 513, true)))
		})),
		item(seq(0x0020, 0x9111, item(nil))), // no Plane Position (Slide)
		item(seq(0x0048, 0x021A)),            // an empty one
	}
	w.Write(seq(0x5200, 0x9230, frames...))
	if !implicit {
		w.el(0x7FE0, 0x0010, "OB", []byte{1, 2, 3, 4})
	} else {
		w.el(0x7FE0, 0x0010, "", []byte{1, 2, 3, 4})
	}
	return w.Bytes()
}

// readFramePositions reads the same positions as the dataset parser's tree,
// for every sequence encoding.
func TestReadFramePositions(t *testing.T) {
	want := []FramePos{{1, 1}, {-257, 513}, {}, {}}
	for _, c := range []struct {
		name              string
		defined, implicit bool
	}{
		{"undefined lengths, explicit VR", false, false},
		{"defined lengths, explicit VR", true, false},
		{"undefined lengths, implicit VR", false, true},
		{"defined lengths, implicit VR", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := writeTemp(t, sparseWithPositions(t, c.defined, c.implicit))
			got, err := ParseInstance(p)
			if err != nil {
				t.Fatalf("ParseInstance: %v", err)
			}
			if !reflect.DeepEqual(got.FramePositions, want) {
				t.Errorf("FramePositions = %v, want %v", got.FramePositions, want)
			}
			if full := fullParse(t, p); !reflect.DeepEqual(full.FramePositions, want) {
				t.Errorf("dataset parser: FramePositions = %v, want %v (test fixture wrong?)", full.FramePositions, want)
			}
		})
	}
}
