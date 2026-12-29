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
// whose index has its top bit set, once it has joined: jxlpJoin) is done,
// so a jbrd box after it is never seen and a second one there is
// harmless; it refuses a second one before that; it doesn't look inside
// compressed brob boxes; and it attaches the data when it reaches the
// first frame. A box placed after the start of the first frame is not
// detected here (that needs the image header and ICC profile decoded):
// libjxl then decodes pixels, and ReconstructJPEG reports no
// reconstruction data.
func JXLReconstructionData(data []byte) ([]byte, error) {
	boxes, _ := JXLBoxes(data)
	if len(boxes) < 2 {
		return nil, noJBRD("no jbrd box (not a JPEG XL container)")
	}
	if boxes[1].Type != "ftyp" {
		return nil, fmt.Errorf("JPEG XL container's second box is %q, not ftyp", boxes[1].Type)
	}
	j := jxlpJoin{data: data}
	_, _, _, whole, _ := jxlBoxAt(data, boxes[1].Start)
	j.ftyp(boxes[1].Payload, whole)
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
			if _, err := j.jxlp(b.Start, nil); err != nil {
				return nil, err
			}
			complete = j.done
		case "jbrd":
			if found {
				return nil, fmt.Errorf("two jbrd boxes before the codestream ends, which libjxl refuses")
			}
			jbrd, found = b.Payload, true
		}
	}
	if !complete {
		if err := j.finish(); err != nil {
			return nil, err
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

// jxlBoxAt reads the header of the box at data[off:], which holds at least
// 8 bytes (ISO/IEC 18181-2): its type, where its payload starts and ends,
// and whether it is whole: it declares its size (a size of 0 runs to the
// end of the file) and data holds all of it. A box declaring more bytes
// than follow ends at the end of data.
func jxlBoxAt(data []byte, off int) (typ []byte, start, end int, whole bool, err error) {
	p := data[off:]
	size, hdr := uint64(binary.BigEndian.Uint32(p)), uint64(8)
	sized := true
	switch size {
	case 0: // the box runs to the end
		size, sized = uint64(len(p)), false
	case 1: // a 64-bit size follows the type
		if len(p) < 16 {
			return nil, 0, 0, false, fmt.Errorf("JPEG XL box header truncated")
		}
		size, hdr = binary.BigEndian.Uint64(p[8:]), 16
	}
	if size < hdr {
		return nil, 0, 0, false, fmt.Errorf("JPEG XL box of %d bytes", size)
	}
	whole = sized && size <= uint64(len(p))
	size = min(size, uint64(len(p)))
	return p[4:8], off + int(hdr), off + int(size), whole, nil
}

// maxHeldJXLP is how many jxlp boxes libjxl holds for their turn at most
// (JxlDecoder::kNumBuffersLimit in decode.cc); it refuses one more.
const maxHeldJXLP = 1 << 20

// jxlpJoin joins a container's jxlp boxes into its codestream as libjxl
// 0.12 and 0.13 do (lib/jxl/decode.cc: HandleBoxes' kFtyp,
// kPartialCodestream and kBufferingJxlp stages, and
// InjectNextBufferedJxlpBox). Each box starts with a 4-byte index: a
// counter, the box's place in the codestream, and the top bit, set on the
// last box. The boxes come in file order:
//   - a box whose counter is the next one joins the codestream; one whose
//     counter has already joined is refused (a duplicate);
//   - a box whose counter comes later is held for its turn when the ftyp
//     box's minor version is 1 (libjxl 0.12's out-of-order boxes, which
//     its encoder writes with JXL_ENC_FRAME_SETTING_OUTPUT_MODE 2), and
//     refused otherwise. libjxl refuses a counter held twice and a box
//     beyond maxHeldJXLP held, and never finishes reading a held box that
//     isn't whole, so those are refused too;
//   - at the end of each whole box that joined, the held boxes whose turn
//     has come join after it, in counter order;
//   - the codestream is complete once the box flagged last has joined,
//     whether it came in turn or was held. libjxl reads no box after that
//     unless its codestream needs more, and then refuses a jxlp box, or
//     joins a held box past the last one. So a box still held then is
//     refused here, as is one still held at the end of the data (a box
//     missing before it).
//
// libjxl also refuses a container whose second box isn't a well-formed
// ftyp box; such a container is read with in-order boxes only.
type jxlpJoin struct {
	data    []byte
	reorder bool     // the ftyp box's minor version is 1
	next    uint32   // the counter whose turn it is
	held    []uint64 // boxes held for their turn: a min-heap of counter<<33 | the box's offset
	done    bool     // the box flagged last has joined
	early   bool     // a box was held: the join isn't in file order
}

// ftyp reads the ftyp box's payload, when it is the second box: the major
// brand, the minor version and the compatible brands. Boxes are held only
// under a box libjxl accepts with minor version 1; it refuses one that
// isn't whole, one under 12 bytes, a brand other than "jxl " and a version
// above 1.
func (j *jxlpJoin) ftyp(payload []byte, whole bool) {
	j.reorder = whole && len(payload) >= 12 && string(payload[:4]) == "jxl " && binary.BigEndian.Uint32(payload[4:]) == 1
}

// jxlp takes the jxlp box at off, the next in file order, and calls part,
// when not nil, with each payload (after its index) that joins the
// codestream: this box's, then those of held boxes whose turn comes after
// it. stop reports that part returned false or the codestream is complete.
func (j *jxlpJoin) jxlp(off int, part func([]byte) bool) (stop bool, err error) {
	_, start, end, whole, err := jxlBoxAt(j.data, off)
	if err != nil {
		return true, err
	}
	if end-start < 4 {
		return true, fmt.Errorf("JPEG XL jxlp box without its index")
	}
	index := binary.BigEndian.Uint32(j.data[start:])
	switch n := index & 0x7FFFFFFF; {
	case n < j.next:
		return true, fmt.Errorf("JPEG XL jxlp box %d repeated", n)
	case n > j.next:
		if !j.reorder {
			return true, fmt.Errorf("JPEG XL jxlp box %d out of order (want %d), which needs ftyp minor version 1", n, j.next)
		}
		return false, j.hold(n, off, whole)
	}
	for {
		j.next++
		if part != nil && !part(j.data[start+4:end]) {
			return true, nil
		}
		if index>>31 == 1 {
			j.done = true
			if len(j.held) > 0 {
				return true, fmt.Errorf("JPEG XL jxlp box %d after the last box, %d", j.held[0]>>33, j.next-1)
			}
			return true, nil
		}
		// libjxl joins held boxes once a box's payload has all been read,
		// so not after one cut short or running to the end of the file.
		if !whole || len(j.held) == 0 {
			return false, nil
		}
		switch n := uint32(j.held[0] >> 33); {
		case n < j.next:
			return true, fmt.Errorf("JPEG XL jxlp box %d repeated", n)
		case n > j.next:
			return false, nil
		}
		off = int(j.pop() & (1<<33 - 1))
		if _, start, end, whole, err = jxlBoxAt(j.data, off); err != nil {
			return true, err
		}
		index = binary.BigEndian.Uint32(j.data[start:])
	}
}

// finish checks the join at the end of the data, the codestream not
// complete: a box still held is past a missing one, or its turn came after
// a box that wasn't whole, which libjxl never finishes reading. (Without
// held boxes the codestream is read as far as it goes; the decoder fails
// on the rest.)
func (j *jxlpJoin) finish() error {
	switch {
	case len(j.held) == 0:
		return nil
	case uint32(j.held[0]>>33) == j.next:
		return fmt.Errorf("JPEG XL jxlp box %d can't join after box %d, cut short or running to the end of the file", j.next, j.next-1)
	}
	return fmt.Errorf("JPEG XL jxlp box %d missing (box %d follows it)", j.next, j.held[0]>>33)
}

// hold keeps the box at off for counter n's turn. The heap's array holds
// every jxlp box left in the data, allocated at the first box held, so it
// takes 8 bytes for each box of at least 12 (8 of header, 4 of index).
func (j *jxlpJoin) hold(n uint32, off int, whole bool) error {
	switch {
	case !whole:
		return fmt.Errorf("JPEG XL jxlp box %d out of order and cut short or running to the end of the file", n)
	case len(j.held) >= maxHeldJXLP:
		return fmt.Errorf("JPEG XL container holds more than %d jxlp boxes out of order", maxHeldJXLP)
	case uint64(off) >= 1<<33:
		return fmt.Errorf("JPEG XL jxlp box out of order at %d, past 8 GiB", off)
	}
	if j.held == nil {
		j.held = make([]uint64, 0, min(j.countJXLP(off), maxHeldJXLP))
	}
	j.early = true
	h := append(j.held, uint64(n)<<33|uint64(off))
	for i := len(h) - 1; i > 0; {
		p := (i - 1) / 2
		if h[p] <= h[i] {
			break
		}
		h[p], h[i] = h[i], h[p]
		i = p
	}
	j.held = h
	return nil
}

// pop removes the held box of the smallest counter.
func (j *jxlpJoin) pop() uint64 {
	h := j.held
	top, last := h[0], len(h)-1
	h[0] = h[last]
	h = h[:last]
	for i := 0; ; {
		c := 2*i + 1
		if c >= len(h) {
			break
		}
		if c+1 < len(h) && h[c+1] < h[c] {
			c++
		}
		if h[i] <= h[c] {
			break
		}
		h[i], h[c] = h[c], h[i]
		i = c
	}
	j.held = h
	return top
}

// countJXLP counts the jxlp boxes from off to the first malformed box
// header or the end of the data.
func (j *jxlpJoin) countJXLP(off int) int {
	n := 0
	for len(j.data)-off >= 8 {
		typ, _, end, _, err := jxlBoxAt(j.data, off)
		if err != nil {
			break
		}
		if string(typ) == "jxlp" {
			n++
		}
		off = end
	}
	return n
}

// jxlParts calls part with each piece of a container's codestream, in
// codestream order, until part returns false or the codestream is
// complete: the payload of its jxlc box, or of its jxlp boxes as
// jxlpJoin joins them. A jxlc box after jxlp boxes is refused: libjxl
// takes it as the rest of an unfinished codestream, which no writer is
// known to make. held is the join's heap, kept for another call on the
// same data.
func jxlParts(data []byte, held *[]uint64, part func([]byte) bool) error {
	j := jxlpJoin{data: data, held: (*held)[:0]}
	defer func() { *held = j.held[:0] }()
	return j.parts(part)
}

// JXLOutOfOrder reports whether data is a container whose jxlp boxes join
// in another order than the file's: a box came before its turn and was
// held (jxlpJoin). libjxl 0.11 and older read jxlp boxes in file order
// whatever their counters, so they would decode another codestream than
// the one read here. For a container the join refuses, it reports whether
// a box was held before the refusal.
func JXLOutOfOrder(data []byte) bool {
	if !bytes.HasPrefix(data, jxlContainer) {
		return false
	}
	j := jxlpJoin{data: data}
	_ = j.parts(func([]byte) bool { return true })
	return j.early
}

// parts is jxlParts on the join's data.
func (j *jxlpJoin) parts(part func([]byte) bool) error {
	data := j.data
	for off, box := 0, 0; len(data)-off >= 8; box++ {
		typ, start, end, whole, err := jxlBoxAt(data, off)
		if err != nil {
			return err
		}
		switch string(typ) {
		case "ftyp":
			if box == 1 {
				j.ftyp(data[start:end], whole)
			}
		case "jxlc":
			if j.next > 0 || len(j.held) > 0 {
				return fmt.Errorf("JPEG XL jxlc box after jxlp boxes")
			}
			part(data[start:end])
			return nil
		case "jxlp":
			if stop, err := j.jxlp(off, part); stop || err != nil {
				return err
			}
		}
		off = end
	}
	return j.finish()
}
