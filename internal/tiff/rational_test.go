package tiff

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// XResolution as one RATIONAL: stored at an offset in classic TIFF (8 bytes
// don't fit its 4-byte cell), inline in BigTIFF's 8-byte cell, as in the
// LuCa QPTIFF scan. Both read the same pair, through XResolution and
// RawTags.
func TestRationalInlineAndExternal(t *testing.T) {
	const num, den = 4294967295, 214273
	le := binary.LittleEndian
	pair := make([]byte, 8)
	le.PutUint32(pair, num)
	le.PutUint32(pair[4:], den)

	var classic bytes.Buffer
	classic.Write([]byte{'I', 'I', 42, 0, 8, 0, 0, 0})
	_ = binary.Write(&classic, le, uint16(1))
	_ = binary.Write(&classic, le, [2]uint16{282, 5})
	_ = binary.Write(&classic, le, [2]uint32{1, 8 + 2 + 12 + 4})
	_ = binary.Write(&classic, le, uint32(0))
	classic.Write(pair)

	var big bytes.Buffer
	big.Write([]byte{'I', 'I', 43, 0, 8, 0, 0, 0})
	_ = binary.Write(&big, le, uint64(16))
	_ = binary.Write(&big, le, uint64(1))
	_ = binary.Write(&big, le, [2]uint16{282, 5})
	_ = binary.Write(&big, le, uint64(1))
	big.Write(pair)
	_ = binary.Write(&big, le, uint64(0))

	for name, data := range map[string][]byte{"classic": classic.Bytes(), "bigtiff": big.Bytes()} {
		f, err := Open(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		p := f.Pages()[0]
		if n, d, ok := p.XResolution(); !ok || n != num || d != den {
			t.Errorf("%s: XResolution = %d/%d %v, want %d/%d", name, n, d, ok, num, den)
		}
		raw := p.RawTags()
		if len(raw) != 1 || len(raw[0].Rationals) != 1 || raw[0].Rationals[0] != [2]uint32{num, den} {
			t.Errorf("%s: RawTags = %+v", name, raw)
		}
	}
}
