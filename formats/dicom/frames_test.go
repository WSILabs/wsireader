package dicom

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
	"testing"

	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// pixelDataHeader is the 12-byte header of an encapsulated (OB, undefined
// length) Pixel Data element.
var pixelDataHeader = []byte{0xE0, 0x7F, 0x10, 0x00, 0x4F, 0x42, 0x00, 0x00, 0xFF, 0xFF, 0xFF, 0xFF}

func putItem(b *bytes.Buffer, data []byte) {
	b.Write([]byte{0xFE, 0xFF, 0x00, 0xE0})
	var l [4]byte
	binary.LittleEndian.PutUint32(l[:], uint32(len(data)))
	b.Write(l[:])
	b.Write(data)
}

// buildEncapsulatedBOT synthesizes an encapsulated PixelData: the 12-byte
// header, a Basic Offset Table item (filled in when withBOT), one item per
// frame, then the sequence delimiter.
func buildEncapsulatedBOT(frames [][]byte, withBOT bool) []byte {
	var b bytes.Buffer
	b.Write(pixelDataHeader)
	var bot []byte
	if withBOT {
		off := 0
		for _, f := range frames {
			bot = binary.LittleEndian.AppendUint32(bot, uint32(off))
			off += 8 + len(f)
		}
	}
	putItem(&b, bot)
	for _, f := range frames {
		putItem(&b, f)
	}
	b.Write([]byte{0xFE, 0xFF, 0xDD, 0xE0, 0x00, 0x00, 0x00, 0x00}) // seq delimiter
	return b.Bytes()
}

// buildEncapsulated is buildEncapsulatedBOT with an empty Basic Offset Table.
func buildEncapsulated(frames [][]byte) []byte { return buildEncapsulatedBOT(frames, false) }

// locate stands in for the header walk on a synthetic blob: the Pixel Data
// element is the last occurrence of its tag.
func locate(t *testing.T, blob []byte) idicom.PixelData {
	t.Helper()
	pos := bytes.LastIndex(blob, pixelDataHeader[:4])
	if pos <= 0 {
		t.Fatal("setup: no Pixel Data tag in blob")
	}
	l := binary.LittleEndian.Uint32(blob[pos+8:])
	return idicom.PixelData{Offset: int64(pos), ValueOffset: int64(pos + 12), Length: l, Encapsulated: l == idicom.UndefinedLength}
}

// blobOpener serves in-memory blobs by path and records which were closed.
func blobOpener(blobs map[string][]byte, closed map[string]int) instanceOpener {
	return func(p string) (*io.SectionReader, func() error, error) {
		b := blobs[p]
		return io.NewSectionReader(bytes.NewReader(b), 0, int64(len(b))), func() error {
			if closed != nil {
				closed[p]++
			}
			return nil
		}, nil
	}
}

func newIndex(t *testing.T, blob []byte, pd idicom.PixelData) *frameIndex {
	t.Helper()
	fi, err := newFrameIndex(bytes.NewReader(blob), int64(len(blob)), pd)
	if err != nil {
		t.Fatalf("newFrameIndex: %v", err)
	}
	return fi
}

func checkFrames(t *testing.T, fi *frameIndex, frames [][]byte) {
	t.Helper()
	for i, want := range frames {
		got, err := fi.frame(i)
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("frame %d = % x, want % x", i, got, want)
		}
	}
	if _, err := fi.frame(len(frames)); err == nil {
		t.Errorf("frame %d: no error past the last frame", len(frames))
	}
	if _, err := fi.frame(-1); err == nil {
		t.Error("frame -1: no error")
	}
}

var testFrames = [][]byte{{0xAA, 0xBB}, {0x01, 0x02, 0x03, 0x04, 0x05, 0x06}, {0xFF, 0xEE}}

// With no offset table the frames come from walking the item headers.
func TestFrameIndexWalk(t *testing.T) {
	blob := append([]byte("PREAMBLE-AND-DATASET"), buildEncapsulated(testFrames)...)
	fi := newIndex(t, blob, locate(t, blob))
	if fi.offsets != nil {
		t.Fatal("offsets set without an offset table")
	}
	checkFrames(t, fi, testFrames)
	if got := fi.maxLength(); got != 6 {
		t.Errorf("maxLength = %d, want 6", got)
	}
}

// The largest frame length is known without a walk wherever an offset
// table or native Pixel Data gives it; with neither, only once the walk has
// run, on a frame read or a maxLength call (#213).
func TestFrameIndexKnownMaxLength(t *testing.T) {
	walked := func() *frameIndex {
		blob := append([]byte("HDR"), buildEncapsulated(testFrames)...)
		return newIndex(t, blob, locate(t, blob))
	}
	fi := walked()
	if n, ok := fi.knownMaxLength(); ok || n != 0 {
		t.Errorf("no table, before any read: %d, %v, want 0, false", n, ok)
	}
	if fi.walkOffsets != nil {
		t.Fatal("asking walked the items")
	}
	if _, err := fi.frame(1); err != nil {
		t.Fatal(err)
	}
	if n, ok := fi.knownMaxLength(); !ok || n != 6 {
		t.Errorf("no table, after a frame read: %d, %v, want 6, true", n, ok)
	}
	fi = walked()
	_ = fi.maxLength()
	if n, ok := fi.knownMaxLength(); !ok || n != 6 {
		t.Errorf("no table, after maxLength: %d, %v, want 6, true", n, ok)
	}

	blob := append([]byte("HDR"), buildEncapsulatedBOT(testFrames, true)...)
	fi = newIndex(t, blob, locate(t, blob))
	if n, ok := fi.knownMaxLength(); !ok || n != 6 || fi.walkOffsets != nil {
		t.Errorf("Basic Offset Table: %d, %v (walked %v), want 6, true without a walk", n, ok, fi.walkOffsets != nil)
	}
	lf := &levelFrames{parts: []*frameIndex{fi, walked()}, starts: []int{0, 3}}
	if _, ok := lf.knownMaxLength(); ok {
		t.Error("a concatenation with one part unindexed reports its length known")
	}
}

// With a Basic Offset Table the offsets come from it and no walk runs.
func TestFrameIndexBOT(t *testing.T) {
	blob := append([]byte("HDR"), buildEncapsulatedBOT(testFrames, true)...)
	fi := newIndex(t, blob, locate(t, blob))
	if len(fi.offsets) != 3 {
		t.Fatalf("offsets = %v, want 3", fi.offsets)
	}
	checkFrames(t, fi, testFrames)
	if got := fi.maxLength(); got != 6 {
		t.Errorf("maxLength = %d, want 6", got)
	}
	if fi.walkOffsets != nil {
		t.Error("BOT path walked the items")
	}
}

// With an Extended Offset Table the offsets and lengths come from it. A
// frame of odd length sits in an even-length item (one pad byte); the frame
// read returns the item value, pad included, as the walk always did.
func TestFrameIndexEOT(t *testing.T) {
	frames := [][]byte{{1, 2, 3, 0}, {4, 5}} // frame 0 is 3 bytes + pad
	blob := append([]byte("HDR"), buildEncapsulated(frames)...)
	pd := locate(t, blob)
	pd.ExtendedOffsets = []uint64{0, 12}
	pd.ExtendedLengths = []uint64{3, 2}
	fi := newIndex(t, blob, pd)
	checkFrames(t, fi, frames)
	if got := fi.maxLength(); got != 4 {
		t.Errorf("maxLength = %d, want 4", got)
	}
}

// An offset table entry that doesn't point at an item fails that read.
func TestFrameIndexBadOffset(t *testing.T) {
	blob := append([]byte("HDR"), buildEncapsulatedBOT(testFrames, true)...)
	pd := locate(t, blob)
	binary.LittleEndian.PutUint32(blob[pd.ValueOffset+8+4:], 3) // frame 1 → mid-item
	fi := newIndex(t, blob, pd)
	if _, err := fi.frame(1); err == nil || !strings.Contains(err.Error(), "item tag") {
		t.Fatalf("frame 1 err = %v, want an item-tag error", err)
	}
	if _, err := fi.frame(0); err != nil {
		t.Errorf("frame 0: %v", err)
	}
}

// A truncated file fails the walk with an error, not a panic.
func TestFrameIndexTruncated(t *testing.T) {
	blob := append([]byte("HDR"), buildEncapsulated(testFrames)...)
	pd := locate(t, blob)
	blob = blob[:len(blob)-12] // cut into the last frame
	fi := newIndex(t, blob, pd)
	if _, err := fi.frame(0); err == nil {
		t.Fatal("frame 0 of a truncated file: no error")
	}
	if fi.maxLength() != 0 {
		t.Error("maxLength of a truncated file != 0")
	}
}

func TestFrameIndexNotLocated(t *testing.T) {
	if _, err := newFrameIndex(bytes.NewReader(nil), 0, idicom.PixelData{}); err == nil {
		t.Fatal("expected an error for Pixel Data not located")
	}
}

// buildNativePixelData synthesizes a native (uncompressed) PixelData element
// with VR OW (Explicit VR Little Endian): tag + VR + 2 reserved bytes + 4-byte
// length + payload. A few prefix bytes are prepended to exercise offset handling.
func buildNativePixelData(payload []byte) []byte {
	var b bytes.Buffer
	b.Write([]byte("PREFIX"))               // arbitrary dataset prefix bytes
	b.Write([]byte{0xE0, 0x7F, 0x10, 0x00}) // PixelData tag (7FE0,0010)
	b.Write([]byte{0x4F, 0x57})             // VR: OW
	b.Write([]byte{0x00, 0x00})             // 2 reserved bytes
	var l [4]byte
	binary.LittleEndian.PutUint32(l[:], uint32(len(payload)))
	b.Write(l[:])
	b.Write(payload)
	return b.Bytes()
}

func TestReadFirstFrameEncapsulated(t *testing.T) {
	frames := [][]byte{{0xAA, 0xBB, 0xCC, 0x00}, {0x01, 0x02}}
	for _, withBOT := range []bool{false, true} {
		blob := append([]byte("PREAMBLE"), buildEncapsulatedBOT(frames, withBOT)...)
		data, enc, err := readFirstFrame(bytes.NewReader(blob), int64(len(blob)), locate(t, blob), 2)
		if err != nil {
			t.Fatalf("BOT=%v: readFirstFrame: %v", withBOT, err)
		}
		if !enc {
			t.Fatal("encapsulated = false, want true")
		}
		if !bytes.Equal(data, frames[0]) {
			t.Errorf("BOT=%v: data = % x, want % x", withBOT, data, frames[0])
		}
	}
}

// A single-frame instance's frame may span several fragments (PS3.5 §A.4):
// readFirstFrame joins them; for a multi-frame instance each fragment is a
// frame, as before.
func TestReadFirstFrameFragments(t *testing.T) {
	parts := [][]byte{{0xFF, 0xD8, 0x01, 0x02}, {0x03, 0x04}, {0x05, 0xFF, 0xD9, 0x00}}
	whole := bytes.Join(parts, nil)
	blob := append([]byte("PREAMBLE"), buildEncapsulated(parts)...)
	for _, c := range []struct {
		numFrames int
		want      []byte
	}{{0, whole}, {1, whole}, {3, parts[0]}} {
		data, enc, err := readFirstFrame(bytes.NewReader(blob), int64(len(blob)), locate(t, blob), c.numFrames)
		if err != nil || !enc || !bytes.Equal(data, c.want) {
			t.Errorf("%d frames: % x (encapsulated %v, err %v), want % x", c.numFrames, data, enc, err, c.want)
		}
	}
}

func TestReadFirstFrameNative(t *testing.T) {
	payload := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60}
	blob := buildNativePixelData(payload)
	data, enc, err := readFirstFrame(bytes.NewReader(blob), int64(len(blob)), locate(t, blob), 1)
	if err != nil {
		t.Fatalf("readFirstFrame: %v", err)
	}
	if enc {
		t.Fatal("encapsulated = true, want false")
	}
	if !bytes.Equal(data, payload) {
		t.Errorf("data = % x, want % x", data, payload)
	}
}

// An offset table that is zero-filled (as some writers leave it) or that
// doesn't end at the sequence delimiter is ignored in favor of the walk.
func TestFrameIndexInconsistentTable(t *testing.T) {
	for _, c := range []struct {
		name  string
		patch func(bot []byte)
	}{
		{"zero-filled", func(bot []byte) { clear(bot) }},
		{"not increasing", func(bot []byte) { copy(bot[8:], bot[4:8]) }},
		{"last entry not at an item", func(bot []byte) { binary.LittleEndian.PutUint32(bot[8:], 12) }},
		{"not starting at 0", func(bot []byte) { binary.LittleEndian.PutUint32(bot[0:], 2) }},
	} {
		blob := append([]byte("HDR"), buildEncapsulatedBOT(testFrames, true)...)
		pd := locate(t, blob)
		c.patch(blob[pd.ValueOffset+8 : pd.ValueOffset+8+12])
		fi := newIndex(t, blob, pd)
		if fi.offsets != nil {
			t.Errorf("%s: table kept: %v", c.name, fi.offsets)
			continue
		}
		if !fi.malformed {
			t.Errorf("%s: malformed = false (%s); this breaks PS3.5 §A.4", c.name, fi.rejected)
		}
		checkFrames(t, fi, testFrames)
	}
}

// A Basic Offset Table whose last frame spans two fragments is valid DICOM,
// but the reader reads one fragment per frame, so it ignores the table
// without calling it malformed (Validate reports a Warning, not an Error).
func TestFrameIndexMultiFragmentLastFrame(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("HDR")
	b.Write(pixelDataHeader)
	// Two frames: frame 0 is fragment 0, frame 1 is fragments 1 and 2.
	putItem(&b, binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, 0), 10))
	for _, f := range testFrames {
		putItem(&b, f)
	}
	b.Write([]byte{0xFE, 0xFF, 0xDD, 0xE0, 0, 0, 0, 0})
	blob := b.Bytes()
	fi := newIndex(t, blob, locate(t, blob))
	if fi.offsets != nil || fi.malformed || !strings.Contains(fi.rejected, "leaves fragments after") {
		t.Errorf("offsets=%v malformed=%v rejected=%q; want ignored, not malformed", fi.offsets, fi.malformed, fi.rejected)
	}
}

// A rejected table records why, for Validate.
func TestFrameIndexRejectedReason(t *testing.T) {
	blob := append([]byte("HDR"), buildEncapsulatedBOT(testFrames, true)...)
	pd := locate(t, blob)
	clear(blob[pd.ValueOffset+8 : pd.ValueOffset+8+12])
	fi := newIndex(t, blob, pd)
	if want := "Basic Offset Table is not increasing"; !strings.HasPrefix(fi.rejected, want) {
		t.Errorf("rejected = %q, want prefix %q", fi.rejected, want)
	}
	if !fi.malformed {
		t.Error("zero-filled table: malformed = false")
	}
	if m, err := fi.tableMismatches(); err != nil || m != nil {
		t.Errorf("tableMismatches with no table in use = %v, %v", m, err)
	}

	pd.ExtendedOffsets = []uint64{0}
	if fi := newIndex(t, blob, pd); !strings.Contains(fi.rejected, "Lengths table has 0") || !fi.malformed {
		t.Errorf("EOT without lengths: rejected = %q", fi.rejected)
	}
}

// A table that passes the open-time check but points between items, or
// gives wrong lengths, is reported by tableMismatches.
func TestFrameIndexTableMismatches(t *testing.T) {
	frames := [][]byte{{1, 2, 3, 0}, {4, 5}, {6, 7}}
	blob := append([]byte("HDR"), buildEncapsulated(frames)...)
	pd := locate(t, blob)

	pd.ExtendedOffsets = []uint64{0, 12, 22}
	pd.ExtendedLengths = []uint64{3, 2, 2} // 3: item holds 4 with the pad byte
	if m, err := newIndex(t, blob, pd).tableMismatches(); err != nil || m != nil {
		t.Errorf("consistent table: %v, %v", m, err)
	}

	pd.ExtendedOffsets = []uint64{0, 14, 22} // entry 1 is inside an item
	pd.ExtendedLengths = []uint64{3, 2, 5}   // frame 2's item holds 2
	fi := newIndex(t, blob, pd)
	if fi.rejected != "" {
		t.Fatalf("table rejected at open: %s", fi.rejected)
	}
	m, err := fi.tableMismatches()
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 || !strings.Contains(m[0], "entry 1 (offset 14) is not at a fragment item") ||
		!strings.Contains(m[1], "gives 5 bytes for frame 2, but its item holds 2") {
		t.Errorf("mismatches = %q", m)
	}
}
