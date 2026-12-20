package tiff

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// classicTIFF builds a little-endian classic TIFF: one IFD at offset 8
// holding entries (each tag, type, count, value-or-offset; in tag order),
// followed by data. It returns the file and the offset where data starts.
func classicTIFF(entries [][4]uint32, data []byte) ([]byte, int) {
	le := binary.LittleEndian
	b := []byte{'I', 'I', 42, 0, 8, 0, 0, 0}
	b = le.AppendUint16(b, uint16(len(entries)))
	for _, e := range entries {
		b = le.AppendUint16(b, uint16(e[0]))
		b = le.AppendUint16(b, uint16(e[1]))
		b = le.AppendUint32(b, e[2])
		b = le.AppendUint32(b, e[3])
	}
	b = le.AppendUint32(b, 0) // no next IFD
	return append(b, data...), len(b)
}

// PageAtOffset parses each IFD once: a repeated offset, or the offset of
// an IFD from the walk, returns the page already parsed (#110).
func TestPageAtOffsetCached(t *testing.T) {
	le := binary.LittleEndian
	sub := le.AppendUint16(nil, 1) // a one-entry IFD: ImageWidth 7
	sub = append(sub, 0, 1, 3, 0, 1, 0, 0, 0, 7, 0, 0, 0)
	sub = le.AppendUint32(sub, 0)
	file, dataAt := classicTIFF([][4]uint32{{256, 3, 1, 1}}, sub)
	f, err := Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	p1, err := f.PageAtOffset(uint64(dataAt))
	if err != nil {
		t.Fatal(err)
	}
	p2, err := f.PageAtOffset(uint64(dataAt))
	if err != nil || p2 != p1 {
		t.Errorf("second PageAtOffset = %p, %v; want the first page %p", p2, err, p1)
	}
	if w, _ := p1.ImageWidth(); w != 7 {
		t.Errorf("SubIFD ImageWidth = %d, want 7", w)
	}
	if p0, err := f.PageAtOffset(8); err != nil || p0 != f.Pages()[0] {
		t.Errorf("PageAtOffset(8) = %p, %v; want the walked page %p", p0, err, f.Pages()[0])
	}
}

// IFDs at different offsets over the same bytes (one entry table read
// again from each entry) are refused once their tables total more than
// the file, before they are parsed (#110).
func TestOverlappingIFDsRefused(t *testing.T) {
	le := binary.LittleEndian
	// A run of 1,200 entries whose tag field is 1000: an IFD read at any
	// entry's start counts 1,000 entries, overlapping the next one's.
	var run []byte
	for i := 0; i < 1200; i++ {
		run = le.AppendUint16(run, 1000)
		run = append(run, 3, 0, 1, 0, 0, 0, 0, 0, 0, 0)
	}
	file, dataAt := classicTIFF([][4]uint32{{256, 3, 1, 1}}, run)
	f, err := Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	var refused error
	n := testutil.AllocatedBytes(func() {
		for j := 0; j < 200 && refused == nil; j++ {
			_, refused = f.PageAtOffset(uint64(dataAt + 12*j))
		}
	})
	if !errors.Is(refused, ErrInvalidTIFF) {
		t.Fatalf("200 overlapping 1,000-entry IFDs in a %d-byte file: err = %v, want ErrInvalidTIFF", len(file), refused)
	}
	if n > 1<<20 {
		t.Errorf("allocated %d bytes before refusing, want ≤ %d", n, 1<<20)
	}
}

// Tags whose values point at the same bytes are decoded up to the file's
// size in total; the rest keep their number, type and count (#110).
func TestRawTagsBudget(t *testing.T) {
	const tags, count = 200, 4096 // SHORT values: 8 KiB each, all at one offset
	entries := [][4]uint32{{256, 3, 1, 1}}
	ifdEnd := 8 + 2 + 12*(tags+1) + 4
	for i := 0; i < tags; i++ {
		entries = append(entries, [4]uint32{uint32(65000 + i), 3, count, uint32(ifdEnd)})
	}
	file, _ := classicTIFF(entries, make([]byte, 2*count))
	f, err := Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	var raw []RawTag
	n := testutil.AllocatedBytes(func() { raw = f.Pages()[0].RawTags() })
	if len(raw) != tags+1 {
		t.Fatalf("RawTags returned %d tags, want %d", len(raw), tags+1)
	}
	decoded := 0
	for _, r := range raw[1:] {
		if r.Raw != nil {
			decoded++
		}
		if r.Count != count || r.Type != DTShort {
			t.Errorf("tag %d: type %d count %d, want SHORT × %d", r.Number, r.Type, r.Count, count)
		}
	}
	if decoded != 1 {
		t.Errorf("%d of %d same-offset 8 KiB values decoded in a %d-byte file, want 1", decoded, tags, len(file))
	}
	if n > 1<<20 {
		t.Errorf("RawTags allocated %d bytes, want ≤ %d", n, 1<<20)
	}
}
