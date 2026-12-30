package dicom

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/WSILabs/dicom/pkg/tag"
)

// UndefinedLength is the DICOM value length 0xFFFFFFFF: an encapsulated
// Pixel Data element, or a sequence/item closed by a delimiter.
const UndefinedLength = 0xFFFFFFFF

// PixelData locates an instance's top-level Pixel Data element (7FE0,0010)
// and the offset tables that precede it. Offsets are file offsets.
type PixelData struct {
	// Offset is the offset of the element's tag; 0 means not located (the
	// tag can never be at 0, which holds the 128-byte preamble).
	Offset int64
	// ValueOffset is the first byte of the value: the Basic Offset Table
	// item tag when Encapsulated, the pixel bytes otherwise.
	ValueOffset int64
	// Length is the value length; UndefinedLength when Encapsulated.
	Length       uint32
	Encapsulated bool
	// ExtendedOffsets / ExtendedLengths are the Extended Offset Table
	// (7FE0,0001) and Extended Offset Table Lengths (7FE0,0002); nil when
	// absent. Each offset is relative to the first item tag after the Basic
	// Offset Table item.
	ExtendedOffsets []uint64
	ExtendedLengths []uint64
}

// Located reports whether the Pixel Data element was found.
func (p PixelData) Located() bool { return p.Offset > 0 }

var (
	errNotDICM             = errors.New("dicom: no DICM magic at offset 128")
	errNoPixelData         = errors.New("dicom: no top-level Pixel Data element (7FE0,0010)")
	errUnsupportedEncoding = errors.New("dicom: header walk supports little-endian, non-deflated transfer syntaxes only")
)

// maxNesting bounds sequence nesting so a malformed file can't recurse
// without limit.
const maxNesting = 64

// LocatePixelData walks the data elements of the DICOM file in r (size
// bytes) without reading their values, and returns where Pixel Data is.
// It reads the preamble, the file meta group and one small header per
// element; values are skipped by offset, so the cost doesn't depend on the
// size of the pixel data. Explicit and Implicit VR Little Endian are
// supported (every WSM transfer syntax is one of them); Deflated and Big
// Endian return an error.
func LocatePixelData(r io.ReaderAt, size int64) (PixelData, error) {
	h, err := walkHeader(r, size)
	if err != nil {
		return PixelData{}, err
	}
	return h.pixelData, nil
}

// elementSpan is where one top-level data element sits in the file.
type elementSpan struct {
	start      int64 // first byte of the tag; 0 when absent
	valueStart int64
	end        int64 // first byte after the value
	el         element
}

// headerLayout is what walkHeader finds: Pixel Data and the top-level
// elements ParseInstance keeps away from the dataset parser (cut). The
// Per-Frame Functional Groups Sequence (5200,9230) is most of the parse on a
// large sparse instance, and readFramePositions reads the last one
// (perFrame, #27); every one is cut. The others cut are the Extended Offset
// Table and its lengths, which the walk reads itself, any element whose VR
// the parser reads with another header layout (parserAgrees, #202) and a
// private UN of undefined length (#203), which holds nothing wsireader reads.
type headerLayout struct {
	pixelData PixelData
	perFrame  elementSpan
	cut       []elementSpan // in file order
	implicit  bool          // Implicit VR Little Endian data set
}

// walkHeader walks the data elements like LocatePixelData and also records
// the spans ParseInstance keeps from the parser. An element whose VR the
// parser reads with another header layout is refused in the file meta group
// or inside a sequence, where it can't be cut out. A file without Pixel Data
// returns errNoPixelData with the rest of the layout.
func walkHeader(r io.ReaderAt, size int64) (headerLayout, error) {
	c := &cursor{r: r, size: size}
	pre, err := c.read(132)
	if err != nil {
		return headerLayout{}, err
	}
	if string(pre[128:132]) != "DICM" {
		return headerLayout{}, errNotDICM
	}
	c.off = 132

	// File meta group (0002,xxxx): always Explicit VR Little Endian. The
	// dataset parser relies on two of its Type 1 elements (PS3.10 §7.1),
	// so they must be there and agree with this walk: File Meta
	// Information Group Length (0002,0000), first, is the bytes of the
	// group after it, which is how far the parser reads the group; and
	// Transfer Syntax UID (0002,0010) says how it reads the rest. A
	// parser that ended the group elsewhere, or found no UID in it, read
	// elements this walk never checked: without the UID it guesses the
	// syntax by reading an element under each, allocating the value's
	// declared length first (6 KB of input allocated 64 MB).
	var ts string
	sawTS := false
	groupLen, groupStart := int64(-1), int64(0)
	for n := 0; ; n++ {
		if c.off >= size {
			break
		}
		h, err := c.read(2)
		if err != nil {
			return headerLayout{}, fmt.Errorf("dicom: file meta group: %w", err)
		}
		if binary.LittleEndian.Uint16(h) != 0x0002 {
			break
		}
		el, err := c.header(false)
		if err != nil {
			return headerLayout{}, err
		}
		if err := c.parserReads(el, "in the file meta group"); err != nil {
			return headerLayout{}, err
		}
		if el.length == UndefinedLength {
			// No meta element is a sequence, and parsers up to
			// v1.1.0-wsilabs.4 read a UN's contents as Explicit VR where the
			// walk reads Implicit (#203).
			return headerLayout{}, fmt.Errorf("dicom: file meta group: element (%04X,%04X) has undefined length", el.tag>>16, el.tag&0xFFFF)
		}
		if n == 0 && el.tag == 0x00020000 && el.vr == "UL" && el.length == 4 {
			v, err := c.read(4)
			if err != nil {
				return headerLayout{}, err
			}
			groupLen, groupStart = int64(binary.LittleEndian.Uint32(v)), c.off+4
		}
		if el.tag == 0x00020010 {
			// The parser takes the first Transfer Syntax UID, trims both
			// ends and splits on backslashes; the walk must read the same
			// syntax, or every length it checked is read under another
			// (#203). A plain UID reads the same either way.
			if sawTS {
				return headerLayout{}, errors.New("dicom: file meta group: Transfer Syntax UID (0002,0010) appears twice")
			}
			sawTS = true
			v, err := c.read(int(el.length))
			if err != nil {
				return headerLayout{}, err
			}
			ts = strings.TrimRight(string(v), "\x00 ")
			if !plainUID(ts) {
				return headerLayout{}, fmt.Errorf("dicom: file meta group: Transfer Syntax UID %q isn't a plain UID", ts)
			}
		}
		if err := c.skipValue(el, false, 0); err != nil {
			return headerLayout{}, err
		}
	}
	switch {
	case groupLen < 0:
		return headerLayout{}, errors.New("dicom: file meta group: no File Meta Information Group Length (0002,0000) first")
	case c.off-groupStart != groupLen:
		return headerLayout{}, fmt.Errorf("dicom: file meta group: its length (0002,0000) is %d bytes, but the group holds %d after it", groupLen, c.off-groupStart)
	case ts == "":
		return headerLayout{}, errors.New("dicom: file meta group: no Transfer Syntax UID (0002,0010)")
	}

	implicit := false
	switch ts {
	case "1.2.840.10008.1.2":
		implicit = true
	// Deflated data sets and Big Endian, which the walk doesn't read. The
	// JPIP Referenced Deflate syntaxes deflate the data set too, and the
	// parser inflates them since v1.1.0-wsilabs.4, so the walk would check
	// bytes the parser never reads as elements.
	case "1.2.840.10008.1.2.1.99", "1.2.840.10008.1.2.4.95", "1.2.840.10008.1.2.4.205", "1.2.840.10008.1.2.2":
		return headerLayout{}, fmt.Errorf("%w (transfer syntax %s)", errUnsupportedEncoding, ts)
	}

	h := headerLayout{implicit: implicit}
	pd := &h.pixelData
	for c.off < size {
		start := c.off
		el, err := c.header(implicit)
		if err != nil {
			return headerLayout{}, err
		}
		if err := notItemTag(el, start, "at the top level"); err != nil {
			return headerLayout{}, err
		}
		switch el.tag {
		case 0x7FE00010:
			pd.Offset = start
			pd.ValueOffset = c.off
			pd.Length = el.length
			pd.Encapsulated = el.length == UndefinedLength
			return h, nil
		case 0x7FE00001, 0x7FE00002:
			if el.length == UndefinedLength || el.length%8 != 0 || int64(el.length) > size-c.off {
				return headerLayout{}, fmt.Errorf("dicom: bad offset table (%08X) length %d", el.tag, el.length)
			}
			v, err := c.read(int(el.length))
			if err != nil {
				return headerLayout{}, err
			}
			tbl := make([]uint64, len(v)/8)
			for i := range tbl {
				tbl[i] = binary.LittleEndian.Uint64(v[i*8:])
			}
			if el.tag == 0x7FE00001 {
				pd.ExtendedOffsets = tbl
			} else {
				pd.ExtendedLengths = tbl
			}
		}
		valueStart := c.off
		emptyUN := el.vr == "UN" && el.length == UndefinedLength && c.emptyItemsAhead()
		c.inPerFrame = el.tag == 0x52009230
		err = c.skipValue(el, implicit, 0)
		c.inPerFrame = false
		if err != nil {
			return headerLayout{}, err
		}
		span := elementSpan{start: start, valueStart: valueStart, end: c.off, el: el}
		switch {
		case el.tag == 0x52009230:
			// Every one is cut, whatever its VR; readFramePositions reads the
			// last.
			h.perFrame = span
			h.cut = append(h.cut, span)
		case el.tag == 0x7FE00001, el.tag == 0x7FE00002, el.vr != "" && !parserAgrees(el.vr):
			h.cut = append(h.cut, span)
		case el.vr == "UN" && el.length == UndefinedLength && !emptyUN:
			// Implicit VR inside (PS3.5 §6.2.2). A private one is cut
			// whatever the parser: it holds nothing wsireader reads, and
			// malformed private contents can't fail the open. A standard
			// one (Shared Functional Groups written as UN by an old
			// dictionary) is read when the parser reads it as Implicit VR
			// (parserReadsUN), and refused otherwise, since a parser that
			// reads it as the file's syntax misreads it and cutting it would
			// lose its contents.
			if el.tag>>16&1 == 1 {
				h.cut = append(h.cut, span)
			} else if !parserReadsUN() {
				return headerLayout{}, fmt.Errorf("dicom: element (%04X,%04X) is a UN of undefined length, Implicit VR inside, which the dataset parser can't read", el.tag>>16, el.tag&0xFFFF)
			}
		}
	}
	return h, errNoPixelData
}

// element is one data element header; the cursor sits on its value.
type element struct {
	tag    uint32 // group<<16 | element
	vr     string // "" when implicit, or for item / delimiter tags
	length uint32
}

// longVR lists the explicit VRs with a 2-byte reserved field and a 4-byte
// length (PS3.5 §7.1.2).
func longVR(vr string) bool {
	switch vr {
	case "OB", "OD", "OF", "OL", "OV", "OW", "SQ", "SV", "UC", "UN", "UR", "UT", "UV":
		return true
	}
	return false
}

// cursor reads a file through a small window, so walking many short
// headers costs few reads and skipping a value costs none.
type cursor struct {
	r      io.ReaderAt
	size   int64
	off    int64
	buf    []byte
	bufOff int64
	// end is the end of the defined-length sequence or item the cursor is
	// in; 0 at the top level, where the file's end bounds values.
	end int64
	// inPerFrame is set while the cursor walks a top-level Per-Frame
	// Functional Groups Sequence, which the parser never sees: what only the
	// parser would misread is allowed in it (#203).
	inPerFrame bool
}

// limit is the first byte past the cursor's container.
func (c *cursor) limit() int64 {
	if c.end > 0 {
		return c.end
	}
	return c.size
}

const windowSize = 64 << 10

// read returns the n bytes at the cursor without advancing it. The slice is
// valid until the next call.
func (c *cursor) read(n int) ([]byte, error) {
	if n < 0 || c.off+int64(n) > c.size {
		return nil, fmt.Errorf("dicom: read of %d bytes at %d overruns file (%d bytes): %w", n, c.off, c.size, io.ErrUnexpectedEOF)
	}
	if c.off >= c.bufOff && c.off+int64(n) <= c.bufOff+int64(len(c.buf)) {
		s := c.off - c.bufOff
		return c.buf[s : s+int64(n)], nil
	}
	want := max(n, windowSize)
	if rem := c.size - c.off; int64(want) > rem {
		want = int(rem)
	}
	if cap(c.buf) < want {
		c.buf = make([]byte, want)
	}
	c.buf = c.buf[:want]
	if got, err := c.r.ReadAt(c.buf, c.off); got < want {
		c.buf = c.buf[:0]
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return nil, fmt.Errorf("dicom: read at %d: %w", c.off, err)
	}
	c.bufOff = c.off
	return c.buf[:n], nil
}

// header reads the element header at the cursor and advances past it.
func (c *cursor) header(implicit bool) (element, error) {
	b, err := c.read(8)
	if err != nil {
		return element{}, err
	}
	el := element{tag: uint32(binary.LittleEndian.Uint16(b))<<16 | uint32(binary.LittleEndian.Uint16(b[2:]))}
	// Items and delimiters (FFFE,xxxx) have no VR in either encoding.
	if implicit || el.tag>>16 == 0xFFFE {
		el.length = binary.LittleEndian.Uint32(b[4:])
		c.off += 8
		return el, nil
	}
	vr := string(b[4:6])
	if vr[0] < 'A' || vr[0] > 'Z' || vr[1] < 'A' || vr[1] > 'Z' {
		return element{}, fmt.Errorf("dicom: element (%04X,%04X) at %d has invalid VR % x", el.tag>>16, el.tag&0xFFFF, c.off, b[4:6])
	}
	el.vr = vr
	if longVR(vr) {
		b, err = c.read(12)
		if err != nil {
			return element{}, err
		}
		el.length = binary.LittleEndian.Uint32(b[8:])
		c.off += 12
		return el, nil
	}
	el.length = uint32(binary.LittleEndian.Uint16(b[6:]))
	if el.length == 0xFFFF {
		// The parser takes it for an undefined length (#203), and no value
		// has an odd length (PS3.5 §7.1.1).
		return element{}, fmt.Errorf("dicom: element (%04X,%04X) at %d has a 2-byte length of 0xFFFF", el.tag>>16, el.tag&0xFFFF, c.off)
	}
	c.off += 8
	return el, nil
}

// skipValue advances past the value of el, whose header was just read.
//
// Every value length is checked against its container: the file, or the
// defined-length sequence or item it sits in. The dataset parser
// (github.com/WSILabs/dicom) allocates each value at its declared length
// before reading it, so a length past its container made a 6 KB file
// allocate 32 MB, and up to 4 GB is possible. Defined-length sequences and
// items are therefore walked, not skipped: the parser descends into them,
// so their elements are checked too. A sequence is what the parser takes
// for one: VR SQ, or in Implicit VR a tag its dictionary lists as SQ.
func (c *cursor) skipValue(el element, implicit bool, depth int) error {
	if el.length != UndefinedLength {
		if int64(el.length) > c.limit()-c.off {
			return fmt.Errorf("dicom: element (%04X,%04X) length %d overruns its container: %w", el.tag>>16, el.tag&0xFFFF, el.length, io.ErrUnexpectedEOF)
		}
		if el.vr == "SQ" || (implicit && el.vr == "" && dictSequence(el.tag)) {
			return c.checkItems(c.off+int64(el.length), implicit, depth+1)
		}
		c.off += int64(el.length)
		return nil
	}
	// Undefined length: a sequence of items, which the parser must read as
	// one too. An explicit-VR UN of undefined length is encoded Implicit VR
	// inside (PS3.5 §6.2.2).
	if !parserReadsItems(el.tag, el.vr) {
		return fmt.Errorf("dicom: element (%04X,%04X) has undefined length, which the dataset parser doesn't read as a sequence of items", el.tag>>16, el.tag&0xFFFF)
	}
	if el.vr == "UN" {
		if depth > 0 && !c.inPerFrame && !parserReadsUN() && !c.emptyItemsAhead() {
			return fmt.Errorf("dicom: element (%04X,%04X) inside a sequence is a UN of undefined length, which the dataset parser reads as Explicit VR where PS3.5 §6.2.2 gives Implicit", el.tag>>16, el.tag&0xFFFF)
		}
		implicit = true
	} else if !implicit && el.vr != "SQ" {
		return fmt.Errorf("dicom: element (%04X,%04X) VR %s has undefined length", el.tag>>16, el.tag&0xFFFF, el.vr)
	}
	return c.skipItems(implicit, depth+1)
}

// parserReadsItems reports whether the dataset parser reads an element of
// undefined length as a sequence of items, as the walk does (#203). It asks
// the parser's own tag.GetVRKind, with the VR read from the file in
// Explicit VR (vr) or, in Implicit VR (vr ""), the one its readVR takes:
// the first its dictionary lists, OW for Pixel Data and Overlay Data, UN
// for a tag it doesn't know (parserImplicitVR). A sequence or a UN is read
// as items. Pixel Data is read by tag whatever the VR; OB, OW, OV, SV and UV
// as raw items 8 bytes at a time, which lose sync on a value that looks like
// an item header; anything else as one value of 0xFFFFFFFF bytes (a DA
// allocated 4 GiB).
func parserReadsItems(t uint32, vr string) bool {
	tg := tag.Tag{Group: uint16(t >> 16), Element: uint16(t)}
	if vr == "" {
		vr = parserImplicitVR(t)
	}
	k := tag.GetVRKind(tg, vr)
	return k == tag.VRSequence || k == tag.VRUnknown
}

// parserImplicitVR is the VR the parser's readVR gives an Implicit VR
// element: the first its dictionary lists, OW for Pixel Data and Overlay
// Data, UN for a tag it doesn't know. TestParserImplicitVR checks it against
// the parser.
func parserImplicitVR(t uint32) string {
	info, err := tag.Find(tag.Tag{Group: uint16(t >> 16), Element: uint16(t)})
	switch {
	case err != nil:
		return tag.UnknownVR
	case info.Tag == tag.PixelData || info.Tag == tag.OverlayData:
		return "OW"
	case len(info.VRs) > 0:
		return info.VRs[0]
	}
	return tag.UnknownVR
}

// plainUID reports whether s is a UID of digits and dots only (PS3.5 §9.1).
func plainUID(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if (s[i] < '0' || s[i] > '9') && s[i] != '.' {
			return false
		}
	}
	return true
}

// emptyItemsAhead reports whether the undefined-length sequence whose value
// the cursor sits on holds only empty items. The parser reads a UN's
// contents as Explicit VR where the walk reads Implicit, but item and
// delimiter headers of length 0 read the same either way, so an empty UN
// needs neither a cut nor a refusal. The cursor doesn't move.
func (c *cursor) emptyItemsAhead() bool {
	off := c.off
	defer func() { c.off = off }()
	for {
		b, err := c.read(8)
		if err != nil {
			return false
		}
		t := uint32(binary.LittleEndian.Uint16(b))<<16 | uint32(binary.LittleEndian.Uint16(b[2:]))
		l := binary.LittleEndian.Uint32(b[4:])
		c.off += 8
		switch {
		case t == 0xFFFEE0DD && l == 0:
			return true
		case t == 0xFFFEE000 && l == 0:
		case t == 0xFFFEE000 && l == UndefinedLength:
			d, err := c.read(8)
			if err != nil || binary.LittleEndian.Uint16(d) != 0xFFFE || binary.LittleEndian.Uint16(d[2:]) != 0xE00D || binary.LittleEndian.Uint32(d[4:]) != 0 {
				return false
			}
			c.off += 8
		default:
			return false
		}
	}
}

// dictSequence reports whether the parser's dictionary gives tag t the VR
// SQ, which it reads an Implicit VR element as (its first listed VR).
func dictSequence(t uint32) bool {
	info, err := tag.Find(tag.Tag{Group: uint16(t >> 16), Element: uint16(t)})
	return err == nil && len(info.VRs) > 0 && info.VRs[0] == "SQ"
}

// checkItems walks the items of a defined-length sequence ending at end.
func (c *cursor) checkItems(end int64, implicit bool, depth int) error {
	if depth > maxNesting {
		return fmt.Errorf("dicom: sequences nested deeper than %d", maxNesting)
	}
	outer := c.end
	c.end = end
	defer func() { c.end = outer }()
	for c.off < end {
		it, err := c.header(true)
		if err != nil {
			return err
		}
		if it.tag != 0xFFFEE000 {
			return fmt.Errorf("dicom: expected an item tag at %d, got (%04X,%04X)", c.off-8, it.tag>>16, it.tag&0xFFFF)
		}
		if err := c.checkItem(it, implicit, depth); err != nil {
			return err
		}
	}
	if c.off != end {
		return fmt.Errorf("dicom: sequence items overrun its length by %d bytes", c.off-end)
	}
	return nil
}

// checkItem walks the elements of the item whose header was just read: up
// to its length, or to its Item Delimitation Item.
func (c *cursor) checkItem(it element, implicit bool, depth int) error {
	if it.length == UndefinedLength {
		return c.skipItemDataset(implicit, depth)
	}
	if int64(it.length) > c.limit()-c.off {
		return fmt.Errorf("dicom: item length %d at %d overruns its container: %w", it.length, c.off, io.ErrUnexpectedEOF)
	}
	end := c.off + int64(it.length)
	outer := c.end
	c.end = end
	defer func() { c.end = outer }()
	for c.off < end {
		at := c.off
		el, err := c.header(implicit)
		if err != nil {
			return err
		}
		if el.tag == 0xFFFEE00D && el.length == 0 {
			// An Item Delimitation Item belongs only in an undefined-length
			// item (PS3.5 §7.5.1), but some writers end a defined-length one
			// with it, and the parser reads its 8 bytes as the walk does.
			continue
		}
		if err := notItemTag(el, at, "inside an item"); err != nil {
			return err
		}
		if err := c.parserReads(el, "inside a sequence"); err != nil {
			return err
		}
		if err := c.skipValue(el, implicit, depth); err != nil {
			return err
		}
	}
	if c.off != end {
		return fmt.Errorf("dicom: item elements overrun its length by %d bytes", c.off-end)
	}
	return nil
}

// skipItems skips a sequence's items up to and including its Sequence
// Delimitation Item.
func (c *cursor) skipItems(implicit bool, depth int) error {
	if depth > maxNesting {
		return fmt.Errorf("dicom: sequences nested deeper than %d", maxNesting)
	}
	for {
		it, err := c.header(true)
		if err != nil {
			return err
		}
		switch it.tag {
		case 0xFFFEE0DD: // Sequence Delimitation Item
			return delimiterLength(it, c.off-8)
		case 0xFFFEE000: // Item
			if err := c.checkItem(it, implicit, depth); err != nil {
				return err
			}
		default:
			return fmt.Errorf("dicom: expected an item tag at %d, got (%04X,%04X)", c.off-8, it.tag>>16, it.tag&0xFFFF)
		}
	}
}

// skipItemDataset skips an undefined-length item's elements up to and
// including its Item Delimitation Item.
func (c *cursor) skipItemDataset(implicit bool, depth int) error {
	for {
		b, err := c.read(4)
		if err != nil {
			return err
		}
		if binary.LittleEndian.Uint16(b) == 0xFFFE && binary.LittleEndian.Uint16(b[2:]) == 0xE00D {
			d, err := c.header(true)
			if err != nil {
				return err
			}
			return delimiterLength(d, c.off-8)
		}
		at := c.off
		el, err := c.header(implicit)
		if err != nil {
			return err
		}
		if err := notItemTag(el, at, "inside an item"); err != nil {
			return err
		}
		if err := c.parserReads(el, "inside a sequence"); err != nil {
			return err
		}
		if err := c.skipValue(el, implicit, depth); err != nil {
			return err
		}
	}
}

// notItemTag refuses an item or delimiter tag (FFFE,xxxx) where a data
// element belongs: the walk would skip its value, and the parser descends
// into an item or reads a delimiter's header as an element's (#203).
func notItemTag(el element, at int64, where string) error {
	if el.tag>>16 != 0xFFFE {
		return nil
	}
	return fmt.Errorf("dicom: item or delimiter tag (FFFE,%04X) at %d %s, where a data element belongs", el.tag&0xFFFF, at, where)
}

// delimiterLength refuses a Sequence or Item Delimitation Item whose length
// isn't 0, as PS3.5 §7.5 requires: the parser reads the length as a value's
// (#203).
func delimiterLength(d element, at int64) error {
	if d.length == 0 {
		return nil
	}
	return fmt.Errorf("dicom: delimiter (FFFE,%04X) at %d has length %d, not 0", d.tag&0xFFFF, at, d.length)
}

// parserReads refuses an element, just read, whose VR the dataset parser
// reads with another header layout than the walk (parserAgrees), where it
// can't be cut from what the parser sees.
func (c *cursor) parserReads(el element, where string) error {
	if el.vr == "" || c.inPerFrame || parserAgrees(el.vr) {
		return nil
	}
	return fmt.Errorf("dicom: element (%04X,%04X) %s has VR %s, which the linked dataset parser (github.com/WSILabs/dicom) reads with another length than PS3.5 Table 7.1-1 gives", el.tag>>16, el.tag&0xFFFF, where, el.vr)
}
