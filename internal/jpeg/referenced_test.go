package jpeg

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	stdjpeg "image/jpeg"
	"testing"
)

// testSegment is one marker segment of a JPEG, raw.
type testSegment struct {
	marker byte
	raw    []byte // FF, marker, length, payload; for SOS, through the scan data
}

// splitJPEG cuts a JPEG Go encoded into its segments up to and including
// the scan (SOS header plus entropy-coded data, through EOI).
func splitJPEG(t *testing.T, j []byte) []testSegment {
	t.Helper()
	var segs []testSegment
	for i := 2; i < len(j); {
		m := j[i+1]
		n := int(binary.BigEndian.Uint16(j[i+2:]))
		if m == byte(SOS) {
			segs = append(segs, testSegment{m, j[i:]})
			return segs
		}
		segs = append(segs, testSegment{m, j[i : i+2+n]})
		i += 2 + n
	}
	t.Fatal("no SOS")
	return nil
}

// separateTables splits a DQT or DHT segment holding several tables into
// one segment per table, as Philips and ImageScope JPEGTables have them.
func separateTables(t *testing.T, s testSegment) [][]byte {
	t.Helper()
	tables, err := segmentTables(s.marker, s.raw[4:])
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for _, tb := range tables {
		body := s.raw[4+tb.start : 4+tb.end]
		seg := append([]byte{0xFF, s.marker}, binary.BigEndian.AppendUint16(nil, uint16(len(body)+2))...)
		out = append(out, append(seg, body...))
	}
	return out
}

// goJPEG encodes a 32×16 color image: Go writes DQT (Q0, Q1), SOF0 (the
// chroma components on Q1), DHT (D0, A0, D1, A1), SOS.
func goJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 32; x++ {
			img.Set(x, y, color.RGBA{uint8(8 * x), uint8(16 * y), 200, 255})
		}
	}
	var buf bytes.Buffer
	if err := stdjpeg.Encode(&buf, img, &stdjpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// abbreviate returns a TIFF-style tile (SOI, SOF, SOS...) and a prefix of
// the full JPEG's tables, one segment per table, plus extra.
func abbreviate(t *testing.T, full []byte, extra []byte) (body, prefix []byte) {
	t.Helper()
	body = []byte{0xFF, 0xD8}
	for _, s := range splitJPEG(t, full) {
		switch Marker(s.marker) {
		case DQT, DHT:
			for _, tb := range separateTables(t, s) {
				prefix = append(prefix, tb...)
			}
		default:
			body = append(body, s.raw...)
		}
	}
	return body, append(prefix, extra...)
}

// tablesOf lists the tables a prefix holds, in order.
func tablesOf(t *testing.T, prefix []byte) []tableRef {
	t.Helper()
	segs, err := prefixSegments(prefix)
	if err != nil {
		t.Fatal(err)
	}
	var refs []tableRef
	for _, s := range segs {
		for _, tb := range s.tables {
			refs = append(refs, tb.ref)
		}
	}
	return refs
}

// spliceBeforeSOS is SpliceJPEGTile's operation.
func spliceBeforeSOS(prefix, body []byte) []byte {
	sos := bytes.Index(body, []byte{0xFF, 0xDA})
	return append(append(append([]byte(nil), body[:sos]...), prefix...), body[sos:]...)
}

// setAllComponentsToTable0 points every component of body's frame and scan
// at quantization and Huffman tables 0, as Aperio-style and Philips tiles
// do.
func setAllComponentsToTable0(t *testing.T, body []byte) []byte {
	t.Helper()
	b := append([]byte(nil), body...)
	for i := 2; i < len(b); {
		m := b[i+1]
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		switch m {
		case 0xC0:
			for c := 0; c < int(b[i+9]); c++ {
				b[i+10+3*c+2] = 0
			}
		case 0xDA:
			for c := 0; c < int(b[i+4]); c++ {
				b[i+6+2*c] = 0
			}
			return b
		}
		i += 2 + n
	}
	return b
}

func TestReferencedTables(t *testing.T) {
	full := goJPEG(t)
	app14 := []byte{0xFF, 0xEE, 0x00, 0x0E, 'A', 'd', 'o', 'b', 'e', 0, 0x64, 0x80, 0, 0, 0, 0}
	q := func(id byte) tableRef { return tableRef{'Q', id} }
	d := func(id byte) tableRef { return tableRef{'D', id} }
	a := func(id byte) tableRef { return tableRef{'A', id} }

	t.Run("every table used", func(t *testing.T) {
		body, prefix := abbreviate(t, full, app14)
		got, err := ReferencedTables(prefix, body)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, prefix) {
			t.Errorf("prefix changed: %v, want %v", tablesOf(t, got), tablesOf(t, prefix))
		}
	})

	t.Run("unused tables dropped", func(t *testing.T) {
		body, prefix := abbreviate(t, full, app14)
		body = setAllComponentsToTable0(t, body)
		got, err := ReferencedTables(prefix, body)
		if err != nil {
			t.Fatal(err)
		}
		if refs := tablesOf(t, got); len(refs) != 3 || refs[0] != q(0) || refs[1] != d(0) || refs[2] != a(0) {
			t.Errorf("tables %v, want [Q0 D0 A0]", refs)
		}
		if !bytes.HasSuffix(got, app14) {
			t.Error("APP14 not kept")
		}
		// The segments left with no table are gone, not emptied.
		if segs, err := prefixSegments(got); err != nil || len(segs) != 4 {
			t.Errorf("%d segments (%v), want DQT, DHT, DHT and APP14", len(segs), err)
		}
	})

	t.Run("a table defined twice", func(t *testing.T) {
		// Only the last definition is in effect; the earlier one would be
		// an unused table, which libjxl can't keep reconstruction data for.
		body, prefix := abbreviate(t, full, nil)
		early := append([]byte{0xFF, 0xDB, 0x00, 0x43, 0x00}, bytes.Repeat([]byte{1}, 64)...)
		got, err := ReferencedTables(append(append([]byte(nil), early...), prefix...), body)
		if err != nil {
			t.Fatal(err)
		}
		want, err := ReferencedTables(prefix, body)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("tables %v, want %v (the later Q0 only)", tablesOf(t, got), tablesOf(t, want))
		}
	})

	t.Run("one segment of several tables", func(t *testing.T) {
		segs := splitJPEG(t, full)
		var prefix []byte
		body := []byte{0xFF, 0xD8}
		for _, s := range segs {
			if Marker(s.marker) == DQT || Marker(s.marker) == DHT {
				prefix = append(prefix, s.raw...) // Go's own: Q0+Q1, D0+A0+D1+A1
			} else {
				body = append(body, s.raw...)
			}
		}
		body = setAllComponentsToTable0(t, body)
		got, err := ReferencedTables(prefix, body)
		if err != nil {
			t.Fatal(err)
		}
		gs, err := prefixSegments(got)
		if err != nil {
			t.Fatal(err)
		}
		if len(gs) != 2 || len(gs[0].tables) != 1 || len(gs[1].tables) != 2 {
			t.Errorf("segments %+v, want a DQT of Q0 and a DHT of D0, A0", gs)
		}
	})

	t.Run("own tables before the frame header", func(t *testing.T) {
		// CMU-1.tiff's tiles: their own DQT before SOF, the level's
		// JPEGTables holding both quantization tables and all Huffman ones.
		segs := splitJPEG(t, full)
		body := []byte{0xFF, 0xD8}
		var prefix []byte
		for _, s := range segs {
			switch Marker(s.marker) {
			case DQT:
				body = append(body, s.raw...)
				for _, tb := range separateTables(t, s) {
					prefix = append(prefix, tb...)
				}
			case DHT:
				for _, tb := range separateTables(t, s) {
					prefix = append(prefix, tb...)
				}
			default:
				body = append(body, s.raw...)
			}
		}
		got, err := ReferencedTables(prefix, body)
		if err != nil {
			t.Fatal(err)
		}
		if refs := tablesOf(t, got); len(refs) != 4 || refs[0] != d(0) || refs[3] != a(1) {
			t.Errorf("tables %v, want the four Huffman tables only", refs)
		}
	})
}

// TestReferencedTablesSpliced: the result is the same for a tile and for
// that tile with its referenced tables spliced in, so a reconstructed JPEG
// gives back the prefix to take out again.
func TestReferencedTablesSpliced(t *testing.T) {
	full := goJPEG(t)
	for _, allTable0 := range []bool{false, true} {
		body, prefix := abbreviate(t, full, nil)
		if allTable0 {
			body = setAllComponentsToTable0(t, body)
		}
		ref, err := ReferencedTables(prefix, body)
		if err != nil {
			t.Fatal(err)
		}
		again, err := ReferencedTables(prefix, spliceBeforeSOS(ref, body))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(again, ref) {
			t.Errorf("table 0 only %v: from the spliced JPEG %v, from the tile %v", allTable0, tablesOf(t, again), tablesOf(t, ref))
		}
	}
}

func TestReferencedTablesErrors(t *testing.T) {
	full := goJPEG(t)
	body, prefix := abbreviate(t, full, nil)
	for name, tc := range map[string]struct{ prefix, jpg []byte }{
		"no SOI":                  {prefix, body[2:]},
		"prefix not a segment":    {append([]byte{0x00}, prefix...), body},
		"prefix length past end":  {prefix[:len(prefix)-1], body},
		"bad DQT Pq":              {[]byte{0xFF, 0xDB, 0x00, 0x03, 0x20}, body},
		"DHT counts past segment": {[]byte{0xFF, 0xC4, 0x00, 0x05, 0x00, 0x01, 0x01}, body},
		"truncated tile":          {prefix, body[:20]},
	} {
		if _, err := ReferencedTables(tc.prefix, tc.jpg); !errors.Is(err, ErrBadJPEG) {
			t.Errorf("%s: err = %v, want ErrBadJPEG", name, err)
		}
	}
}

func FuzzReferencedTables(f *testing.F) {
	full := func() []byte {
		img := image.NewGray(image.Rect(0, 0, 16, 16))
		var buf bytes.Buffer
		_ = stdjpeg.Encode(&buf, img, nil)
		return buf.Bytes()
	}()
	f.Add(full[2:300], full)
	f.Add([]byte{}, []byte{0xFF, 0xD8, 0xFF, 0xD9})
	f.Fuzz(func(t *testing.T, prefix, jpg []byte) {
		got, err := ReferencedTables(prefix, jpg)
		if err == nil && len(got) > len(prefix) {
			t.Errorf("result of %d bytes from a prefix of %d", len(got), len(prefix))
		}
	})
}
