package codestream

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// JXLBox is a top-level box of a JPEG XL container (ISO/IEC 18181-2).
type JXLBox struct {
	Type    string // four characters
	Start   int    // offset of the box's header
	Payload []byte // its contents, cut at the end of the data
}

// JXLBoxes lists a container's top-level boxes, in order: none for a bare
// codestream. It stops at a malformed box header, or at fewer bytes than a
// box header (DICOM pads an odd-length frame with a zero byte); unread is
// how many bytes it left, 0 when the boxes reach the end of the data. A
// box declaring more bytes than follow is listed, cut.
func JXLBoxes(data []byte) (boxes []JXLBox, unread int) {
	if !bytes.HasPrefix(data, jxlContainer) {
		return nil, len(data)
	}
	for off := 0; off < len(data); {
		p := data[off:]
		if len(p) < 8 {
			return boxes, len(p)
		}
		size, hdr := uint64(binary.BigEndian.Uint32(p)), uint64(8)
		switch size {
		case 0: // the box runs to the end
			size = uint64(len(p))
		case 1: // a 64-bit size follows the type
			if len(p) < 16 {
				return boxes, len(p)
			}
			size, hdr = binary.BigEndian.Uint64(p[8:]), 16
		}
		if size < hdr {
			return boxes, len(p)
		}
		end := min(size, uint64(len(p)))
		boxes = append(boxes, JXLBox{Type: string(p[4:8]), Start: off, Payload: p[hdr:end]})
		if size >= uint64(len(p)) {
			return boxes, 0
		}
		off += int(size)
	}
	return boxes, 0
}

// ErrNoJBRD matches JXLReconstructionData's errors for a container that
// is readable but has no JPEG reconstruction data libjxl would use; its
// other errors are for a container libjxl would refuse.
var ErrNoJBRD = errors.New("no JPEG reconstruction data")

// noJBRD is an error matching ErrNoJBRD whose text is only its reason.
type noJBRD string

func (e noJBRD) Error() string        { return string(e) }
func (e noJBRD) Is(target error) bool { return target == ErrNoJBRD }

// JXLReconstructionData returns the JPEG reconstruction data of a JPEG XL
// container (#156): the payload of its one top-level jbrd box before the
// codestream is complete, as libjxl looks for it. libjxl's encoder puts
// the box between the codestream's first jxlp box (the headers) and the
// rest.
//
// Measured on libjxl 0.11 and 0.12 and read in its decode.cc: libjxl
// stops reading boxes once the codestream (a jxlc box, or the jxlp box
// whose index has its top bit set) is done, so a jbrd box after it is
// never seen and a second one there is harmless; it refuses a second one
// before that; it doesn't look inside compressed brob boxes; and it
// attaches the data when it reaches the first frame. A box placed after
// the start of the first frame is not detected here (that needs the image
// header and ICC profile decoded): libjxl then decodes pixels, and
// ReconstructJPEG reports no reconstruction data.
func JXLReconstructionData(data []byte) ([]byte, error) {
	boxes, _ := JXLBoxes(data)
	if len(boxes) < 2 {
		return nil, noJBRD("no jbrd box (not a JPEG XL container)")
	}
	if boxes[1].Type != "ftyp" {
		return nil, fmt.Errorf("JPEG XL container's second box is %q, not ftyp", boxes[1].Type)
	}
	var jbrd []byte
	found, late, complete := false, false, false
	for _, b := range boxes[2:] {
		if complete {
			// libjxl reads no further; only for the error message.
			late = late || b.Type == "jbrd"
			continue
		}
		switch b.Type {
		case "jxlc":
			complete = true
		case "jxlp":
			if len(b.Payload) < 4 {
				return nil, fmt.Errorf("JPEG XL jxlp box of %d bytes, shorter than its index", len(b.Payload))
			}
			complete = b.Payload[0]&0x80 != 0 // the last part
		case "jbrd":
			if found {
				return nil, fmt.Errorf("two jbrd boxes before the codestream ends, which libjxl refuses")
			}
			jbrd, found = b.Payload, true
		}
	}
	switch {
	case found:
		return jbrd, nil
	case late:
		return nil, noJBRD("a jbrd box only after the codestream, where libjxl doesn't read")
	}
	return nil, noJBRD("no jbrd box")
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
