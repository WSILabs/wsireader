package codestream

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// JXLBox is a top-level box of a JPEG XL container (ISO/IEC 18181-2).
type JXLBox struct {
	Type    string // four characters
	Start   int    // offset of the box's header
	Payload []byte // its contents, cut at the end of the data
}

// JXLBoxes lists a container's top-level boxes, in order: none for a bare
// codestream. It stops at a malformed box header.
func JXLBoxes(data []byte) []JXLBox {
	if !bytes.HasPrefix(data, jxlContainer) {
		return nil
	}
	var boxes []JXLBox
	for off := 0; len(data)-off >= 8; {
		p := data[off:]
		size, hdr := uint64(binary.BigEndian.Uint32(p)), uint64(8)
		switch size {
		case 0: // the box runs to the end
			size = uint64(len(p))
		case 1: // a 64-bit size follows the type
			if len(p) < 16 {
				return boxes
			}
			size, hdr = binary.BigEndian.Uint64(p[8:]), 16
		}
		if size < hdr {
			return boxes
		}
		end := min(size, uint64(len(p)))
		boxes = append(boxes, JXLBox{Type: string(p[4:8]), Start: off, Payload: p[hdr:end]})
		if size >= uint64(len(p)) {
			return boxes
		}
		off += int(size)
	}
	return boxes
}

// JXLReconstructionData returns the JPEG reconstruction data libjxl would
// use (#156): the payload of a container's one top-level jbrd box, before
// the codestream is complete. libjxl's encoder puts it between the
// codestream's first jxlp box (the headers) and the rest. ok is false
// without one. libjxl decodes pixels instead when the box follows the
// whole codestream (a jxlc box, or the last jxlp box), fails on a second
// one, and doesn't look inside compressed brob boxes.
func JXLReconstructionData(data []byte) (jbrd []byte, ok bool) {
	complete := false
	for _, b := range JXLBoxes(data) {
		switch b.Type {
		case "jxlc":
			complete = true
		case "jxlp":
			if len(b.Payload) >= 4 && b.Payload[0]&0x80 != 0 {
				complete = true // the last part
			}
		case "jbrd":
			if ok || complete {
				return nil, false
			}
			jbrd, ok = b.Payload, true
		}
	}
	return jbrd, ok
}

// JBRDMarkerBytes bounds what JPEG reconstruction data (a jbrd box's
// payload) makes libjxl allocate for markers before it decodes any:
// the APP and COM markers' declared sizes, and 64 KiB for each run of
// data between markers, whose sizes come later in the data. libjxl
// allocates each declared size first, so a few bytes declaring thousands
// of 64 KiB markers took 500 MB. Its tail data is at most 4,260,096 bytes,
// which libjxl enforces.
//
// The fields are read as libjxl 0.11 and 0.12 read them (JPEGData's
// VisitFields): a gray flag; markers, 6 bits each plus 0xC0, through EOI,
// at most 16,384 (0xFF stands for data between markers); then each APP
// marker's type (a U32) and length (16 bits, plus 1), and each COM
// marker's length.
func JBRDMarkerBytes(jbrd []byte) (uint64, error) {
	r := &bitReader{data: jbrd}
	r.read(1) // gray
	var app, com, between int
	for n := 0; ; n++ {
		if n == 16384 {
			return 0, fmt.Errorf("JPEG reconstruction data: more than 16384 markers")
		}
		m := byte(r.read(6)) + 0xC0
		if r.short {
			return 0, fmt.Errorf("JPEG reconstruction data truncated in its marker list")
		}
		switch {
		case m&0xF0 == 0xE0:
			app++
		case m == 0xFE:
			com++
		case m == 0xFF:
			between++
		}
		if m == 0xD9 {
			break
		}
	}
	total := uint64(between) << 16
	for i := 0; i < app; i++ {
		// The type: U32(0, 1, 2 + 1 bit, 4 + 2 bits).
		switch r.read(2) {
		case 2:
			r.read(1)
		case 3:
			r.read(2)
		}
		total += r.read(16) + 1
	}
	for i := 0; i < com; i++ {
		total += r.read(16) + 1
	}
	if r.short {
		return 0, fmt.Errorf("JPEG reconstruction data truncated in its marker sizes")
	}
	return total, nil
}
