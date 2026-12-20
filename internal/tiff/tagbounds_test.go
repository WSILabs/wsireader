package tiff

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// A tag value whose count claims more than the file holds isn't allocated:
// a 26-byte TIFF whose ImageDescription count is 64 MiB.
func TestTagValuePastEOF(t *testing.T) {
	le := binary.LittleEndian
	b := []byte{'I', 'I', 42, 0, 8, 0, 0, 0}
	b = le.AppendUint16(b, 1)      // one entry
	b = le.AppendUint16(b, 270)    // ImageDescription
	b = le.AppendUint16(b, 2)      // ASCII
	b = le.AppendUint32(b, 64<<20) // count
	b = le.AppendUint32(b, 8)      // offset
	b = le.AppendUint32(b, 0)      // no next IFD
	f, err := Open(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	var ok bool
	n := testutil.AllocatedBytes(func() { _, ok = f.Pages()[0].ImageDescription() })
	if ok {
		t.Error("ImageDescription past the end of the file read as present")
	}
	if n > 1<<20 {
		t.Errorf("reading a 64 MiB ImageDescription in a %d-byte file allocated %d bytes, want ≤ %d", len(b), n, 1<<20)
	}
}

// A BigTIFF count whose value size overflows is an error, not an entry that
// "fits inline" because Count × size wrapped to a small number.
func TestValueSizeOverflow(t *testing.T) {
	b := newByteReader(bytes.NewReader(make([]byte, 64)), true).bounded(64)
	for _, e := range []Entry{
		{Tag: 273, Type: DTLong, Count: 1 << 62, inlineCap: 8},  // 2^64: wraps to 0
		{Tag: 273, Type: DTLong8, Count: 1 << 61, inlineCap: 8}, // 2^64
		{Tag: 282, Type: DTRational, Count: math.MaxUint64, inlineCap: 8},
		{Tag: 270, Type: DTASCII, Count: math.MaxUint64, inlineCap: 8},
	} {
		if e.fitsInline() {
			t.Errorf("type %d count %d fits inline", e.Type, e.Count)
		}
		if _, err := e.Values64(b); err == nil {
			t.Errorf("type %d count %d: Values64 succeeded", e.Type, e.Count)
		}
		if _, err := e.RawBytes(b); err == nil {
			t.Errorf("type %d count %d: RawBytes succeeded", e.Type, e.Count)
		}
		if _, err := e.decodeASCII(b, e.valueBytes[:]); err == nil {
			t.Errorf("type %d count %d: decodeASCII succeeded", e.Type, e.Count)
		}
	}
	if _, err := (Entry{Tag: 282, Type: DTRational, Count: 1 << 61, inlineCap: 8}).decodeRational(b); err == nil {
		t.Error("RATIONAL count 2^61: decodeRational succeeded")
	}
	if _, err := (Entry{Tag: 273, Type: DTLong, Count: 1 << 62, inlineCap: 8}).Values(b); err == nil {
		t.Error("LONG count 2^62: Values succeeded")
	}
}
