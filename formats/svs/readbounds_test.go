package svs_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"sort"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/internal/tifflzw"
)

// tg is one IFD entry: TIFF type 2 (ASCII, str), 3 (SHORT), 4 (LONG) or
// 7 (UNDEFINED, str's bytes).
type tg struct {
	num  uint16
	typ  uint16
	vals []uint32
	str  string
}

func (t tg) payload() []byte {
	le := binary.LittleEndian
	switch t.typ {
	case 2:
		return append([]byte(t.str), 0)
	case 7:
		return []byte(t.str)
	case 3:
		b := make([]byte, 2*len(t.vals))
		for i, v := range t.vals {
			le.PutUint16(b[2*i:], uint16(v))
		}
		return b
	default:
		b := make([]byte, 4*len(t.vals))
		for i, v := range t.vals {
			le.PutUint32(b[4*i:], v)
		}
		return b
	}
}

func (t tg) count() int {
	switch t.typ {
	case 2:
		return len(t.str) + 1
	case 7:
		return len(t.str)
	}
	return len(t.vals)
}

// ifd is one directory: its tags (without the data offsets and byte
// counts) and its tiles or strips. patch, when set, edits the data table
// once it is laid out.
type ifd struct {
	tags  []tg
	tiled bool
	data  [][]byte
	patch func(offs, cnts []uint32)
}

// buildTIFF writes a classic little-endian TIFF: each IFD followed by its
// out-of-line values and its data, the data tags added. (A copy of the
// QPTIFF tests' helper.)
func buildTIFF(ifds []ifd) []byte {
	le := binary.LittleEndian
	out := []byte{'I', 'I', 42, 0, 8, 0, 0, 0}
	for k, d := range ifds {
		offTag, cntTag := uint16(273), uint16(279)
		if d.tiled {
			offTag, cntTag = 324, 325
		}
		offs, cnts := make([]uint32, len(d.data)), make([]uint32, len(d.data))
		tags := append([]tg(nil), d.tags...)
		tags = append(tags, tg{num: offTag, typ: 4, vals: offs}, tg{num: cntTag, typ: 4, vals: cnts})
		sort.Slice(tags, func(i, j int) bool { return tags[i].num < tags[j].num })
		ifdOff := len(out)
		extra := ifdOff + 2 + 12*len(tags) + 4
		at := map[int]int{}
		for i, t := range tags {
			if n := len(t.payload()); n > 4 {
				at[i] = extra
				extra += n + n%2
			}
		}
		pos := extra
		for i, b := range d.data {
			offs[i], cnts[i] = uint32(pos), uint32(len(b))
			pos += len(b)
		}
		data := append([]uint32(nil), offs...)
		if d.patch != nil {
			d.patch(offs, cnts)
		}
		pos += pos % 2
		next := uint32(0)
		if k < len(ifds)-1 {
			next = uint32(pos)
		}
		buf := make([]byte, pos-ifdOff)
		le.PutUint16(buf, uint16(len(tags)))
		for i, t := range tags {
			e := buf[2+12*i:]
			le.PutUint16(e, t.num)
			le.PutUint16(e[2:], t.typ)
			le.PutUint32(e[4:], uint32(t.count()))
			if o, ok := at[i]; ok {
				le.PutUint32(e[8:], uint32(o))
				copy(buf[o-ifdOff:], t.payload())
			} else {
				copy(e[8:12], t.payload())
			}
		}
		le.PutUint32(buf[2+12*len(tags):], next)
		for i, b := range d.data {
			copy(buf[int(data[i])-ifdOff:], b)
		}
		out = append(out, buf...)
	}
	return out
}

func lzw(b []byte) []byte {
	var buf bytes.Buffer
	w := tifflzw.NewWriter(&buf, tifflzw.MSB, 8)
	w.Write(b)
	w.Close()
	return buf.Bytes()
}

// TestReadPastEndOfFile: tile and strip byte counts that run past the end
// of the file fail when read, without allocating them first, and don't
// inflate TileMaxSize (#106). The file is a 32×16 LZW level of two tiles,
// the second's TileByteCounts 256 MiB, and a 1×1 LZW thumbnail and label
// whose StripByteCounts are 256 MiB.
func TestReadPastEndOfFile(t *testing.T) {
	const huge = 256 << 20
	const maxAlloc = 1 << 20
	rgb := []tg{
		{num: 258, typ: 3, vals: []uint32{8, 8, 8}}, // BitsPerSample
		{num: 259, typ: 3, vals: []uint32{5}},       // Compression: LZW
		{num: 262, typ: 3, vals: []uint32{2}},       // Photometric: RGB
		{num: 277, typ: 3, vals: []uint32{3}},       // SamplesPerPixel
	}
	tile0 := lzw(bytes.Repeat([]byte{200}, 16*16*3))
	tile1 := lzw(bytes.Repeat([]byte{100}, 16*16*3))
	level := ifd{
		tags: append([]tg{
			{num: 256, typ: 4, vals: []uint32{32}}, // ImageWidth
			{num: 257, typ: 4, vals: []uint32{16}}, // ImageLength
			{num: 270, typ: 2, str: "Aperio Image Library v12.0.15 \r\n32x16 [0,0 32x16] (16x16) LZW|AppMag = 20|MPP = 0.5"},
			{num: 322, typ: 3, vals: []uint32{16}}, // TileWidth
			{num: 323, typ: 3, vals: []uint32{16}}, // TileLength
		}, rgb...),
		tiled: true,
		data:  [][]byte{tile0, tile1},
		patch: func(_, cnts []uint32) { cnts[1] = huge },
	}
	strip := func() ifd {
		return ifd{
			tags: append([]tg{
				{num: 254, typ: 4, vals: []uint32{1}}, // NewSubfileType: reduced (not 9: a label)
				{num: 256, typ: 4, vals: []uint32{1}},
				{num: 257, typ: 4, vals: []uint32{1}},
				{num: 278, typ: 4, vals: []uint32{1}}, // RowsPerStrip
			}, rgb...),
			data:  [][]byte{lzw([]byte{1, 2, 3})},
			patch: func(_, cnts []uint32) { cnts[0] = huge },
		}
	}
	file := buildTIFF([]ifd{level, strip(), strip()})

	slide, err := wsireader.Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer slide.Close()
	l, err := slide.Default().Level(0)
	if err != nil {
		t.Fatal(err)
	}

	if got, err := l.Tile(0, 0); err != nil || !bytes.Equal(got, tile0) {
		t.Errorf("Tile(0, 0) = %d bytes, %v; want the %d stored bytes", len(got), err, len(tile0))
	}
	if got := l.TileMaxSize(); got != len(tile0) {
		t.Errorf("TileMaxSize = %d, want %d (the tile past the end doesn't count)", got, len(tile0))
	}
	if got := l.TileBodyMaxSize(); got != len(tile0) {
		t.Errorf("TileBodyMaxSize = %d, want %d", got, len(tile0))
	}

	check := func(what string, f func() error) {
		t.Helper()
		var err error
		n := testutil.AllocatedBytes(func() { err = f() })
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: err = %v, want io.ErrUnexpectedEOF", what, err)
		}
		if n > maxAlloc {
			t.Errorf("%s allocated %d bytes, want < %d", what, n, maxAlloc)
		}
	}
	check("Tile(1, 0)", func() error { _, err := l.Tile(1, 0); return err })
	dst := make([]byte, 1<<16)
	check("TileInto(1, 0)", func() error { _, err := l.TileInto(1, 0, dst); return err })
	check("TileBodyInto(1, 0)", func() error { _, err := l.TileBodyInto(1, 0, dst); return err })

	seen := map[wsireader.AssociatedType]bool{}
	for _, a := range slide.AssociatedImages() {
		seen[a.Type()] = true
		check(string(a.Type())+" Bytes", func() error { _, err := a.Bytes(); return err })
		check(string(a.Type())+" Decode", func() error {
			_, err := a.Decode(decoder.DecodeOptions{Format: decoder.RGB8})
			return err
		})
	}
	if !seen[wsireader.AssociatedThumbnail] || !seen[wsireader.AssociatedLabel] {
		t.Errorf("associated images %v, want a thumbnail and a label", seen)
	}
}

// TestOverlappingStrips: a label whose 1,024 strips each cover the whole
// file is refused before any strip is allocated. Each strip lies inside
// the file, but one image's strips don't share bytes, so together they
// can't hold more than the file; reading them anyway allocated 1,024 times
// the file (#106).
func TestOverlappingStrips(t *testing.T) {
	const maxAlloc = 1 << 20
	const rows = 1024
	rgb := []tg{
		{num: 258, typ: 3, vals: []uint32{8, 8, 8}},
		{num: 259, typ: 3, vals: []uint32{5}},
		{num: 262, typ: 3, vals: []uint32{2}},
		{num: 277, typ: 3, vals: []uint32{3}},
	}
	level := ifd{
		tags: append([]tg{
			{num: 256, typ: 4, vals: []uint32{16}},
			{num: 257, typ: 4, vals: []uint32{16}},
			{num: 270, typ: 2, str: "Aperio Image Library v12.0.15 \r\n16x16 [0,0 16x16] (16x16) LZW|AppMag = 20|MPP = 0.5"},
			{num: 322, typ: 3, vals: []uint32{16}},
			{num: 323, typ: 3, vals: []uint32{16}},
		}, rgb...),
		tiled: true,
		data:  [][]byte{lzw(bytes.Repeat([]byte{200}, 16*16*3))},
	}
	image := func(h int, patch func(offs, cnts []uint32)) ifd {
		data := make([][]byte, h)
		for i := range data {
			data[i] = lzw([]byte{byte(i), 2, 3})
		}
		return ifd{
			tags: append([]tg{
				{num: 254, typ: 4, vals: []uint32{1}},
				{num: 256, typ: 4, vals: []uint32{1}},
				{num: 257, typ: 4, vals: []uint32{uint32(h)}},
				{num: 278, typ: 4, vals: []uint32{1}},
			}, rgb...),
			data:  data,
			patch: patch,
		}
	}
	thumb := image(4, nil)
	// Every label strip becomes [0, end of the label's data): the whole
	// file up to its last byte or two.
	label := image(rows, func(offs, cnts []uint32) {
		end := offs[len(offs)-1] + cnts[len(cnts)-1]
		for i := range offs {
			offs[i], cnts[i] = 0, end
		}
	})
	file := buildTIFF([]ifd{level, thumb, label})

	slide, err := wsireader.Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer slide.Close()
	var found bool
	for _, a := range slide.AssociatedImages() {
		switch a.Type() {
		case wsireader.AssociatedThumbnail:
			// Its four strips don't overlap: read as before.
			if _, err := a.Decode(decoder.DecodeOptions{Format: decoder.RGB8}); err != nil {
				t.Errorf("thumbnail Decode: %v", err)
			}
		case wsireader.AssociatedLabel:
			found = true
			for what, f := range map[string]func() error{
				"Bytes": func() error { _, err := a.Bytes(); return err },
				"Decode": func() error {
					_, err := a.Decode(decoder.DecodeOptions{Format: decoder.RGB8})
					return err
				},
			} {
				var err error
				n := testutil.AllocatedBytes(func() { err = f() })
				if err == nil || !strings.Contains(err.Error(), "total more than") {
					t.Errorf("label %s: err = %v, want strips totaling more than the file", what, err)
				}
				if n > maxAlloc {
					t.Errorf("label %s on a %d-byte file allocated %d bytes, want < %d", what, len(file), n, maxAlloc)
				}
			}
		}
	}
	if !found {
		t.Fatal("no label")
	}
}
