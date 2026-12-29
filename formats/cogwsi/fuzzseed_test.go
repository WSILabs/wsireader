package cogwsi_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/internal/tifflzw"
)

// TestFuzzSeeds writes seeds for tests/fuzz (see testutil.FuzzSeedEnv),
// synthetic COG-WSI files laid out as the spec says
// (docs/specs/2026-05-20-cog-wsi-format.md): the ghost area after the
// header; the IFDs, each followed by its out-of-line values; then the tile
// data, smallest level first, each tile 16-byte aligned with GDAL's size
// leader and repeated-last-4-bytes trailer; then the associated images.
//
//   - cogwsi-jpeg.tiff: classic TIFF, COG_WSI_VERSION 0.2, BLOCK_ORDER
//     ROW_MAJOR. Three levels (160×112, 80×56, 40×28) of 64-pixel JPEG
//     tiles sharing JPEGTables, with the WSI tags 65080–65087, source
//     metadata and an ICC profile on level 0; a JPEG thumbnail, an LZW
//     label (two strips, Predictor 2) and a JPEG macro stored as one
//     abbreviated JPEG per strip with JPEGTables.
//   - cogwsi-bigtiff.tiff: the same as BigTIFF (ghost area at 16, LONG8
//     offsets) with BLOCK_ORDER COLUMN_MAJOR and every level's tiles
//     stored column by column. The spec asks for classic TIFF below 2 GiB
//     (§3.1), so this one breaks that rule, and only that rule; the reader
//     accepts either.
func TestFuzzSeeds(t *testing.T) {
	testutil.WriteFuzzSeed(t, "cogwsi-jpeg.tiff", buildCOGWSISeed(t, false))
	testutil.WriteFuzzSeed(t, "cogwsi-bigtiff.tiff", buildCOGWSISeed(t, true))
}

func buildCOGWSISeed(t *testing.T, big bool) []byte { return buildCOGWSI(t, big, 7) }

// buildCOGWSI is buildCOGWSISeed's file with its levels' TIFF Compression
// set to comp; their tiles stay JPEG.
func buildCOGWSI(t *testing.T, big bool, comp uint64) []byte {
	order := "ROW_MAJOR"
	if big {
		order = "COLUMN_MAJOR"
	}
	tables, _ := splitJPEG(t, testutil.JPEG(t, 8, 8, 0))
	const tile = 64
	levels := []struct{ w, h int }{{160, 112}, {80, 56}, {40, 28}}
	var ifds []cogIFD
	for i, lv := range levels {
		gw, gh := (lv.w+tile-1)/tile, (lv.h+tile-1)/tile
		var tiles [][]byte
		for y := 0; y < gh; y++ {
			for x := 0; x < gw; x++ {
				_, body := splitJPEG(t, testutil.JPEG(t, tile, tile, 16*i+4*y+x))
				tiles = append(tiles, body)
			}
		}
		// The order the tiles are stored in (BLOCK_ORDER).
		stored := make([]int, 0, len(tiles))
		if big {
			for x := 0; x < gw; x++ {
				for y := 0; y < gh; y++ {
					stored = append(stored, y*gw+x)
				}
			}
		} else {
			for k := range tiles {
				stored = append(stored, k)
			}
		}
		subfile := uint64(1)
		if i == 0 {
			subfile = 0
		}
		tags := append(ycbcrJPEG(lv.w, lv.h),
			cogTag{num: 254, typ: 4, vals: []uint64{subfile}},
			cogTag{num: 322, typ: 3, vals: []uint64{tile}},
			cogTag{num: 323, typ: 3, vals: []uint64{tile}},
			cogTag{num: 347, typ: 7, str: string(tables)},
			cogTag{num: 65080, typ: 2, str: "pyramid"},
			cogTag{num: 65081, typ: 4, vals: []uint64{uint64(i)}},
			cogTag{num: 65082, typ: 4, vals: []uint64{uint64(len(levels))}})
		if i == 0 {
			tags = append(tags,
				cogTag{num: 270, typ: 2, str: "wsitools/0.0.0-fuzz convert source=svs"},
				cogTag{num: 271, typ: 2, str: "Aperio"},
				cogTag{num: 272, typ: 2, str: "SYNTH-1"},
				cogTag{num: 282, typ: 5, vals: []uint64{20040, 1}}, // px/cm
				cogTag{num: 283, typ: 5, vals: []uint64{20036, 1}},
				cogTag{num: 296, typ: 3, vals: []uint64{3}},
				cogTag{num: 305, typ: 2, str: "Aperio Image Library v12.0.15"},
				cogTag{num: 306, typ: 2, str: "2026:01:02 03:04:05"},
				cogTag{num: 34675, typ: 7, str: string(testutil.ICCProfile())},
				cogTag{num: 65083, typ: 2, str: "svs"},
				cogTag{num: 65084, typ: 2, str: "0.0.0-fuzz"},
				cogTag{num: 65085, typ: 12, f64: []float64{0.4990}},
				cogTag{num: 65086, typ: 12, f64: []float64{0.4991}},
				cogTag{num: 65087, typ: 12, f64: []float64{20}})
		}
		for k := range tags {
			if tags[k].num == 259 {
				tags[k].vals = []uint64{comp}
			}
		}
		ifds = append(ifds, cogIFD{tags: tags, tiled: true, data: tiles, stored: stored})
	}

	assoc := func(kind string, tags ...cogTag) []cogTag {
		return append(tags,
			cogTag{num: 254, typ: 4, vals: []uint64{1}},
			cogTag{num: 65080, typ: 2, str: kind})
	}
	// Thumbnail: one strip, a complete JPEG.
	ifds = append(ifds, cogIFD{
		tags: assoc("thumbnail", append(ycbcrJPEG(48, 32),
			cogTag{num: 278, typ: 3, vals: []uint64{32}})...),
		data: [][]byte{testutil.JPEG(t, 48, 32, 5)},
	})
	// Label: LZW RGB with horizontal differencing, two strips of 8 rows.
	const lw, lh, rows = 24, 16, 8
	var strips [][]byte
	for s := 0; s < lh/rows; s++ {
		raw := make([]byte, lw*rows*3)
		for i := range raw {
			raw[i] = byte(i/3*5 + i%3*60 + s*40)
		}
		for r := 0; r < rows; r++ { // Predictor 2: each sample minus its left neighbor
			row := raw[r*lw*3 : (r+1)*lw*3]
			for i := len(row) - 1; i >= 3; i-- {
				row[i] -= row[i-3]
			}
		}
		strips = append(strips, lzw(raw))
	}
	ifds = append(ifds, cogIFD{
		tags: assoc("label",
			cogTag{num: 256, typ: 4, vals: []uint64{lw}},
			cogTag{num: 257, typ: 4, vals: []uint64{lh}},
			cogTag{num: 258, typ: 3, vals: []uint64{8, 8, 8}},
			cogTag{num: 259, typ: 3, vals: []uint64{5}},
			cogTag{num: 262, typ: 3, vals: []uint64{2}},
			cogTag{num: 277, typ: 3, vals: []uint64{3}},
			cogTag{num: 278, typ: 3, vals: []uint64{rows}},
			cogTag{num: 284, typ: 3, vals: []uint64{1}},
			cogTag{num: 317, typ: 3, vals: []uint64{2}}),
		data: strips,
	})
	// Macro: two strips of 16 rows, each its own abbreviated JPEG, the
	// tables in JPEGTables.
	_, top := splitJPEG(t, testutil.JPEG(t, 64, 16, 6))
	_, bottom := splitJPEG(t, testutil.JPEG(t, 64, 16, 7))
	ifds = append(ifds, cogIFD{
		tags: assoc("macro", append(ycbcrJPEG(64, 32),
			cogTag{num: 278, typ: 3, vals: []uint64{16}},
			cogTag{num: 347, typ: 7, str: string(tables)})...),
		data: [][]byte{top, bottom},
	})

	ghost := "LAYOUT=IFDS_BEFORE_DATA\n" +
		"BLOCK_ORDER=" + order + "\n" +
		"BLOCK_LEADER=SIZE_AS_UINT4\n" +
		"BLOCK_TRAILER=LAST_4_BYTES_REPEATED\n" +
		"KNOWN_INCOMPATIBLE_EDITION=NO\n" +
		"COG_WSI_VERSION=0.2\n"
	ghost = fmt.Sprintf("GDAL_STRUCTURAL_METADATA_SIZE=%06d bytes\n", len(ghost)) + ghost
	return buildCOG(big, ghost, ifds)
}

// ycbcrJPEG is the tags of a w×h 8-bit YCbCr JPEG image, 4:2:0 as Go's
// encoder writes it.
func ycbcrJPEG(w, h int) []cogTag {
	return []cogTag{
		{num: 256, typ: 4, vals: []uint64{uint64(w)}},
		{num: 257, typ: 4, vals: []uint64{uint64(h)}},
		{num: 258, typ: 3, vals: []uint64{8, 8, 8}},
		{num: 259, typ: 3, vals: []uint64{7}},
		{num: 262, typ: 3, vals: []uint64{6}},
		{num: 277, typ: 3, vals: []uint64{3}},
		{num: 284, typ: 3, vals: []uint64{1}},
		{num: 530, typ: 3, vals: []uint64{2, 2}},
	}
}

// cogTag is one IFD entry: TIFF type 2 (ASCII, str), 3 (SHORT), 4 (LONG),
// 5 (RATIONAL, vals in pairs), 7 (UNDEFINED, str's bytes), 12 (DOUBLE,
// f64) or 16 (LONG8).
type cogTag struct {
	num, typ uint16
	vals     []uint64
	f64      []float64
	str      string
}

func (t cogTag) payload() []byte {
	le := binary.LittleEndian
	var b []byte
	switch t.typ {
	case 2:
		return append([]byte(t.str), 0)
	case 7:
		return []byte(t.str)
	case 3:
		for _, v := range t.vals {
			b = le.AppendUint16(b, uint16(v))
		}
	case 12:
		for _, v := range t.f64 {
			b = le.AppendUint64(b, math.Float64bits(v))
		}
	case 16:
		for _, v := range t.vals {
			b = le.AppendUint64(b, v)
		}
	default:
		for _, v := range t.vals {
			b = le.AppendUint32(b, uint32(v))
		}
	}
	return b
}

func (t cogTag) count() int {
	switch t.typ {
	case 2:
		return len(t.str) + 1
	case 7:
		return len(t.str)
	case 5:
		return len(t.vals) / 2
	case 12:
		return len(t.f64)
	}
	return len(t.vals)
}

// cogIFD is one directory: its tags without the data offsets and byte
// counts, its tiles (row-major) or strips, and for tiles the order they
// are stored in (indexes into data).
type cogIFD struct {
	tags   []cogTag
	tiled  bool
	data   [][]byte
	stored []int
}

// buildCOG writes a little-endian classic TIFF or BigTIFF: the header, the
// ghost area, each IFD followed by its out-of-line values, then the data
// blocks (the tiled IFDs' from the last to the first, then the others'),
// each block 16-byte aligned, after a 4-byte size and before a copy of its
// last 4 bytes.
func buildCOG(big bool, ghost string, ifds []cogIFD) []byte {
	le := binary.LittleEndian
	head := []byte{'I', 'I', 42, 0, 0, 0, 0, 0}
	countSize, entrySize, nextSize, inline, offType := 2, 12, 4, 4, uint16(4)
	if big {
		head = []byte{'I', 'I', 43, 0, 8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
		countSize, entrySize, nextSize, inline, offType = 8, 20, 8, 8, 16
	}
	pos := len(head) + len(ghost)
	pos += pos % 2

	// Lay out the IFDs, with data tables of the right length.
	type laid struct {
		tags       []cogTag
		off        int
		at         map[int]int
		offs, cnts []uint64
	}
	var dirs []laid
	for _, d := range ifds {
		offTag, cntTag := uint16(273), uint16(279)
		if d.tiled {
			offTag, cntTag = 324, 325
		}
		l := laid{off: pos, at: map[int]int{},
			offs: make([]uint64, len(d.data)), cnts: make([]uint64, len(d.data))}
		l.tags = append(append([]cogTag(nil), d.tags...),
			cogTag{num: offTag, typ: offType, vals: l.offs},
			cogTag{num: cntTag, typ: offType, vals: l.cnts})
		sort.Slice(l.tags, func(i, j int) bool { return l.tags[i].num < l.tags[j].num })
		pos += countSize + entrySize*len(l.tags) + nextSize
		for i, tg := range l.tags {
			if n := len(tg.payload()); n > inline {
				l.at[i] = pos
				pos += n + n%2
			}
		}
		dirs = append(dirs, l)
	}

	// Lay out the blocks.
	type block struct {
		at   int
		data []byte
	}
	var blocks []block
	place := func(k, i int) {
		b := ifds[k].data[i]
		pos += 4                  // leader
		pos += (16 - pos%16) % 16 // align the data
		dirs[k].offs[i], dirs[k].cnts[i] = uint64(pos), uint64(len(b))
		blocks = append(blocks, block{pos, b})
		pos += len(b) + 4 // trailer
	}
	for k := len(ifds) - 1; k >= 0; k-- {
		if ifds[k].tiled {
			for _, i := range ifds[k].stored {
				place(k, i)
			}
		}
	}
	for k := range ifds {
		if !ifds[k].tiled {
			for i := range ifds[k].data {
				place(k, i)
			}
		}
	}

	out := make([]byte, pos)
	copy(out, head)
	copy(out[len(head):], ghost)
	if big {
		le.PutUint64(out[8:], uint64(dirs[0].off))
	} else {
		le.PutUint32(out[4:], uint32(dirs[0].off))
	}
	for k, l := range dirs {
		e := out[l.off:]
		if big {
			le.PutUint64(e, uint64(len(l.tags)))
		} else {
			le.PutUint16(e, uint16(len(l.tags)))
		}
		e = e[countSize:]
		for i, tg := range l.tags {
			p := tg.payload()
			le.PutUint16(e, tg.num)
			le.PutUint16(e[2:], tg.typ)
			cell := e[8:]
			if big {
				le.PutUint64(e[4:], uint64(tg.count()))
				cell = e[12:]
			} else {
				le.PutUint32(e[4:], uint32(tg.count()))
			}
			if o, ok := l.at[i]; ok {
				if big {
					le.PutUint64(cell, uint64(o))
				} else {
					le.PutUint32(cell, uint32(o))
				}
				copy(out[o:], p)
			} else {
				copy(cell[:inline], p)
			}
			e = e[entrySize:]
		}
		next := 0
		if k < len(dirs)-1 {
			next = dirs[k+1].off
		}
		if big {
			le.PutUint64(e, uint64(next))
		} else {
			le.PutUint32(e, uint32(next))
		}
	}
	for _, b := range blocks {
		le.PutUint32(out[b.at-4:], uint32(len(b.data)))
		copy(out[b.at:], b.data)
		copy(out[b.at+len(b.data):], b.data[max(len(b.data)-4, 0):])
	}
	return out
}

// splitJPEG splits a JPEG into its tables (SOI, DQT, DHT, EOI) and the
// abbreviated stream that uses them (SOI, the other segments, the scan).
// (A copy of the SVS seed's helper.)
func splitJPEG(t *testing.T, full []byte) (tables, body []byte) {
	t.Helper()
	tables = []byte{0xFF, 0xD8}
	body = []byte{0xFF, 0xD8}
	for i := 2; i+4 <= len(full); {
		if full[i] != 0xFF {
			t.Fatalf("no marker at %d", i)
		}
		m := full[i+1]
		if m == 0xDA { // SOS: the rest is the scan
			body = append(body, full[i:]...)
			return append(tables, 0xFF, 0xD9), body
		}
		n := int(binary.BigEndian.Uint16(full[i+2:]))
		seg := full[i : i+2+n]
		if m == 0xDB || m == 0xC4 {
			tables = append(tables, seg...)
		} else {
			body = append(body, seg...)
		}
		i += 2 + n
	}
	t.Fatal("no SOS")
	return nil, nil
}

func lzw(b []byte) []byte {
	var buf bytes.Buffer
	w := tifflzw.NewWriter(&buf, tifflzw.MSB, 8)
	w.Write(b)
	w.Close()
	return buf.Bytes()
}
