package bif_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/formats/bif"
	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/internal/tifflzw"
)

// TestFuzzSeeds writes two synthetic BIF seeds for tests/fuzz (see
// testutil.FuzzSeedEnv). All values are invented.
//
// bif-dp200.bif is a spec-compliant (VENTANA DP) BigTIFF: an uncompressed
// multi-strip Label_Image carrying the <iScan> XMP, an LZW + Predictor 2
// Probability_Image, and a three-level pyramid of self-contained JPEG
// tiles. Level 0 carries the <EncodeInfo Ver="2"> XMP: a 3×2 frame grid
// in <Frame XY> nodes, confident LEFT/UP joints that overlap horizontally
// (so the DP stitcher compacts it and the reduced levels composite as
// subtiles), a skipped low-confidence joint, an AOI origin, an empty
// (offset 0) tile filled with ScanWhitePoint, an ICC profile and DateTime.
//
// bif-legacy.bif is a legacy iScan classic TIFF: a single-tile JPEG
// "Label Image" sharing JPEGTables, a single-tile JPEG "Thumbnail", and a
// three-level pyramid of 32×40 abbreviated JPEG tiles sharing JPEGTables.
// Level 0's EncodeInfo has no <Frame> nodes: two scanned 2×2 AOIs and an
// unscanned one, each placed by its AoiOrigin and Pos-X/Pos-Y, joined by a
// <TileJointInfo> graph with in-axis and cross-axis overlaps.
func TestFuzzSeeds(t *testing.T) {
	seeds := []struct {
		name       string
		data       []byte
		generation string
		l0         wsireader.Size // the stitched level-0 hull
	}{
		{"bif-dp200.bif", bifDP200(t), "spec-compliant", wsireader.Size{W: 87, H: 64}},
		{"bif-legacy.bif", bifLegacy(t), "legacy-iscan", wsireader.Size{W: 120, H: 80}},
	}
	// Each seed must reach its stitcher: level 0 compacted (overlapping),
	// the reduced levels composited as its subtiles.
	for _, s := range seeds {
		sl, err := wsireader.Open(bytes.NewReader(s.data), int64(len(s.data)))
		if err != nil {
			t.Fatalf("%s: Open: %v", s.name, err)
		}
		md, _ := bif.MetadataOf(sl)
		levels := sl.Default().Levels
		if sl.Format() != wsireader.FormatBIF || md == nil || md.Generation != s.generation ||
			len(levels) != 3 || levels[0].Size != s.l0 || !levels[0].Overlapping || !levels[2].Overlapping ||
			len(sl.AssociatedImages()) != 3 {
			t.Fatalf("%s: opened as %s (%+v) with levels %+v and %d associated images", s.name, sl.Format(), md, levels, len(sl.AssociatedImages()))
		}
		sl.Close()
	}
	for _, s := range seeds {
		testutil.WriteFuzzSeed(t, s.name, s.data)
	}
}

// bifDP200 is the spec-compliant seed (see TestFuzzSeeds).
func bifDP200(t *testing.T) []byte {
	const tw, th = 32, 32
	iscan := `<?xml version="1.0" encoding="utf-8"?><Metadata><iScan ` +
		`ScannerModel="VENTANA DP 200" Magnification="40" ScanRes="0.25" ScanWhitePoint="235" ` +
		`Z-layers="1" Z-spacing="1" BuildVersion="9.9.9.9" BuildDate="1/2/2026 3:04:05 AM" ` +
		`UnitNumber="FUZZ-0001" UserName="seed" Mode="Brightfield" ShowLabel="1">` +
		`<AOI0 Left="100" Top="900" Right="600" Bottom="400"/></iScan></Metadata>`

	// The joints' Tile1/Tile2 are 1-based serpentine stage indices over
	// the 3×2 grid: 1=(0,1) 2=(1,1) 3=(2,1) 4=(2,0) 5=(1,0) 6=(0,0).
	joint := func(dir string, a, b, ox, oy, conf int) string {
		return fmt.Sprintf(`<TileJointInfo FlagJoined="1" Direction="%s" Tile1="%d" Tile2="%d" OverlapX="%d" OverlapY="%d" Confidence="%d"/>`,
			dir, a, b, ox, oy, conf)
	}
	var enc strings.Builder
	enc.WriteString(`<?xml version="1.0" encoding="utf-8"?><EncodeInfo Ver="2">`)
	enc.WriteString(`<SlideInfo><AoiInfo XIMAGESIZE="32" YIMAGESIZE="32" NumRows="2" NumCols="3" Pos-X="0" Pos-Y="0"/></SlideInfo>`)
	enc.WriteString(`<SlideStitchInfo><ImageInfo AOIScanned="1" AOIIndex="0" NumRows="2" NumCols="3" Width="87" Height="64" Pos-X="0" Pos-Y="0">`)
	enc.WriteString(joint("LEFT", 1, 2, 4, 0, 100))
	enc.WriteString(joint("LEFT", 2, 3, 5, 0, 100))
	enc.WriteString(joint("LEFT", 4, 5, 5, 0, 100))
	enc.WriteString(joint("LEFT", 5, 6, 4, 0, 100))
	enc.WriteString(joint("UP", 1, 6, 0, 0, 100))
	enc.WriteString(joint("UP", 2, 5, 0, 0, 100))
	enc.WriteString(joint("UP", 3, 4, 2, 0, 90)) // not trusted: Confidence < 100
	enc.WriteString(`<TileJointInfo FlagJoined="0" Direction="UP" Tile1="3" Tile2="4" OverlapX="0" OverlapY="0" Confidence="0"/>`)
	enc.WriteString(`</ImageInfo><FrameInfo AOIIndex="0">`)
	for r := 0; r < 2; r++ {
		for c := 0; c < 3; c++ {
			fmt.Fprintf(&enc, `<Frame XY="%d,%d" Z="0"/>`, c, r)
		}
	}
	enc.WriteString(`</FrameInfo></SlideStitchInfo><AoiOrigin><AOI0 OriginX="0" OriginY="0"/></AoiOrigin></EncodeInfo>`)

	// Label_Image: 24×18 RGB, uncompressed, three strips.
	const lw, lh, lrows = 24, 18, 6
	var labelStrips [][]byte
	for y0 := 0; y0 < lh; y0 += lrows {
		s := make([]byte, lw*lrows*3)
		for i := range s {
			s[i] = byte(i*3 + y0*11)
		}
		labelStrips = append(labelStrips, s)
	}
	label := bifIFD{tags: []bifTag{
		{num: 256, typ: 3, vals: []uint64{lw}},
		{num: 257, typ: 3, vals: []uint64{lh}},
		{num: 258, typ: 3, vals: []uint64{8, 8, 8}},
		{num: 259, typ: 3, vals: []uint64{1}},
		{num: 262, typ: 3, vals: []uint64{2}},
		{num: 270, typ: 2, str: "Label_Image"},
		{num: 277, typ: 3, vals: []uint64{3}},
		{num: 278, typ: 3, vals: []uint64{lrows}},
		{num: 700, typ: 1, str: iscan},
	}, data: labelStrips}

	// Probability_Image: 24×18 gray, LZW with horizontal differencing.
	var probStrips [][]byte
	for y0 := 0; y0 < lh; y0 += lrows {
		s := make([]byte, lw*lrows)
		for y := 0; y < lrows; y++ {
			prev := byte(0)
			for x := 0; x < lw; x++ {
				v := byte((x + y0 + y) * 9)
				s[y*lw+x] = v - prev
				prev = v
			}
		}
		probStrips = append(probStrips, bifLZW(s))
	}
	prob := bifIFD{tags: []bifTag{
		{num: 256, typ: 3, vals: []uint64{lw}},
		{num: 257, typ: 3, vals: []uint64{lh}},
		{num: 258, typ: 3, vals: []uint64{8}},
		{num: 259, typ: 3, vals: []uint64{5}},
		{num: 262, typ: 3, vals: []uint64{1}},
		{num: 270, typ: 2, str: "Probability_Image"},
		{num: 277, typ: 3, vals: []uint64{1}},
		{num: 278, typ: 3, vals: []uint64{lrows}},
		{num: 317, typ: 3, vals: []uint64{2}},
	}, data: probStrips}

	// level builds a pyramid IFD of self-contained JPEG tiles; tiles in
	// empty are stored as offset 0, count 0 (unscanned).
	level := func(n, w, h, mag int, empty map[int]bool) bifIFD {
		var tiles [][]byte
		k := 0
		for y := 0; y < h; y += th {
			for x := 0; x < w; x += tw {
				if empty[k] {
					tiles = append(tiles, nil)
				} else {
					tiles = append(tiles, testutil.JPEG(t, tw, th, 40*n+x+y))
				}
				k++
			}
		}
		tags := append(bifYCbCr(w, h, tw, th),
			bifTag{num: 270, typ: 2, str: fmt.Sprintf("level=%d mag=%d quality=95", n, mag)})
		return bifIFD{tags: tags, tiled: true, data: tiles}
	}
	l0 := level(0, 3*tw, 2*th, 40, map[int]bool{2: true})
	l0.tags = append(l0.tags,
		bifTag{num: 306, typ: 2, str: "2026:01:02 03:04:05"},
		bifTag{num: 700, typ: 1, str: enc.String()},
		bifTag{num: 34675, typ: 7, str: string(testutil.ICCProfile())})
	return buildBIFTIFF(true, []bifIFD{
		label,
		prob,
		l0,
		level(1, 48, 32, 20, nil),
		level(2, 24, 16, 10, nil),
	})
}

// bifLegacy is the legacy iScan seed (see TestFuzzSeeds).
func bifLegacy(t *testing.T) []byte {
	const tw, th = 32, 40
	iscan := `<iScan Magnification="20" ScanRes="0.5" Z-layers="1" BuildVersion="3.9.9" ` +
		`BuildDate="2/3/2026" UnitNumber="FUZZ-0002" Mode="Brightfield">` +
		`<AOI0 Left="10" Top="80" Right="40" Bottom="50"/><AOI1 Left="45" Top="80" Right="75" Bottom="50"/>` +
		`<AOI2 Left="0" Top="0" Right="0" Bottom="0"/></iScan>`

	// Within each 2×2 AOI, Tile1/Tile2 are 1-based serpentine indices over
	// its own grid: 1=(0,1) 2=(1,1) 3=(1,0) 4=(0,0). Horizontal joints
	// carry a cross-axis OverlapY, vertical joints a cross-axis OverlapX.
	joint := func(dir string, a, b, ox, oy, conf int) string {
		return fmt.Sprintf(`<TileJointInfo FlagJoined="1" Direction="%s" Tile1="%d" Tile2="%d" OverlapX="%d" OverlapY="%d" Confidence="%d"/>`,
			dir, a, b, ox, oy, conf)
	}
	aoi := func(idx, posX, posY, ox, oy int) string {
		return fmt.Sprintf(`<ImageInfo AOIScanned="1" AOIIndex="%d" NumRows="2" NumCols="2" Width="61" Height="78" Pos-X="%d" Pos-Y="%d">`, idx, posX, posY) +
			joint("RIGHT", 1, 2, ox, 1, 99) +
			joint("LEFT", 3, 4, ox, 2, 100) +
			joint("UP", 1, 4, 1, oy, 98) +
			joint("UP", 2, 3, -1, oy, 99) +
			joint("UP", 2, 3, 9, 9, 50) + // below the confidence cutoff
			`</ImageInfo>`
	}
	enc := `<EncodeInfo Ver="2"><SlideInfo><AoiInfo XIMAGESIZE="32" YIMAGESIZE="40" NumRows="2" NumCols="4" Pos-X="0" Pos-Y="0"/></SlideInfo>` +
		`<SlideStitchInfo>` + aoi(0, 0, 0, 3, 4) + aoi(1, 58, 3, 2, 5) +
		`<ImageInfo AOIScanned="0" AOIIndex="2" NumRows="0" NumCols="0" Width="0" Height="0" Pos-X="0" Pos-Y="0"></ImageInfo>` +
		`</SlideStitchInfo><AoiOrigin><AOI0 OriginX="0" OriginY="0"/><AOI1 OriginX="64" OriginY="0"/><AOI2 OriginX="0" OriginY="0"/></AoiOrigin></EncodeInfo>`

	tables, _ := bifSplitJPEG(t, testutil.JPEG(t, 16, 16, 0))
	// level builds a pyramid IFD of abbreviated JPEG tiles sharing tables.
	level := func(n, w, h, mag int, empty map[int]bool) bifIFD {
		var tiles [][]byte
		k := 0
		for y := 0; y < h; y += th {
			for x := 0; x < w; x += tw {
				if empty[k] {
					tiles = append(tiles, nil)
				} else {
					_, body := bifSplitJPEG(t, testutil.JPEG(t, tw, th, 50*n+x+y))
					tiles = append(tiles, body)
				}
				k++
			}
		}
		tags := append(bifYCbCr(w, h, tw, th),
			bifTag{num: 270, typ: 2, str: fmt.Sprintf("level=%d mag=%d quality=90", n, mag)},
			bifTag{num: 347, typ: 7, str: string(tables)})
		return bifIFD{tags: tags, tiled: true, data: tiles}
	}
	l0 := level(0, 4*tw, 2*th, 20, map[int]bool{7: true})
	l0.tags = append(l0.tags, bifTag{num: 700, typ: 1, str: enc})

	// Associated images: single-tile JPEGs, the label with shared tables.
	_, labelBody := bifSplitJPEG(t, testutil.JPEG(t, 48, 32, 7))
	label := bifIFD{tags: append(bifYCbCr(48, 32, 48, 32),
		bifTag{num: 270, typ: 2, str: "Label Image"},
		bifTag{num: 347, typ: 7, str: string(tables)},
		bifTag{num: 700, typ: 1, str: iscan}),
		tiled: true, data: [][]byte{labelBody}}
	thumb := bifIFD{tags: append(bifYCbCr(32, 16, 32, 16),
		bifTag{num: 270, typ: 2, str: "Thumbnail"}),
		tiled: true, data: [][]byte{testutil.JPEG(t, 32, 16, 9)}}
	return buildBIFTIFF(false, []bifIFD{
		label,
		thumb,
		l0,
		level(1, 64, 40, 10, nil),
		level(2, 32, 20, 5, nil),
	})
}

// bifYCbCr is the tags of a w×h image of tw×th JPEG tiles, 8-bit YCbCr
// 4:2:0 as Go's encoder writes it.
func bifYCbCr(w, h, tw, th int) []bifTag {
	return []bifTag{
		{num: 256, typ: 4, vals: []uint64{uint64(w)}},
		{num: 257, typ: 4, vals: []uint64{uint64(h)}},
		{num: 258, typ: 3, vals: []uint64{8, 8, 8}},
		{num: 259, typ: 3, vals: []uint64{7}},
		{num: 262, typ: 3, vals: []uint64{6}},
		{num: 277, typ: 3, vals: []uint64{3}},
		{num: 284, typ: 3, vals: []uint64{1}},
		{num: 322, typ: 3, vals: []uint64{uint64(tw)}},
		{num: 323, typ: 3, vals: []uint64{uint64(th)}},
		{num: 530, typ: 3, vals: []uint64{2, 2}},
	}
}

// bifTag is one IFD entry: TIFF type 1 (BYTE) or 7 (UNDEFINED) holding
// str's bytes, 2 (ASCII, str), or 3 (SHORT), 4 (LONG) or 16 (LONG8)
// holding vals.
type bifTag struct {
	num  uint16
	typ  uint16
	vals []uint64
	str  string
}

func (t bifTag) payload() []byte {
	le := binary.LittleEndian
	switch t.typ {
	case 1, 7:
		return []byte(t.str)
	case 2:
		return append([]byte(t.str), 0)
	case 3:
		b := make([]byte, 2*len(t.vals))
		for i, v := range t.vals {
			le.PutUint16(b[2*i:], uint16(v))
		}
		return b
	case 16:
		b := make([]byte, 8*len(t.vals))
		for i, v := range t.vals {
			le.PutUint64(b[8*i:], v)
		}
		return b
	default:
		b := make([]byte, 4*len(t.vals))
		for i, v := range t.vals {
			le.PutUint32(b[4*i:], uint32(v))
		}
		return b
	}
}

func (t bifTag) count() int {
	switch t.typ {
	case 1, 7:
		return len(t.str)
	case 2:
		return len(t.str) + 1
	}
	return len(t.vals)
}

// bifIFD is one directory: its tags (without the data offsets and byte
// counts) and its tiles or strips. A nil tile is stored as offset 0,
// count 0.
type bifIFD struct {
	tags  []bifTag
	tiled bool
	data  [][]byte
}

// buildBIFTIFF writes a little-endian TIFF, BigTIFF when big: each IFD
// followed by its out-of-line values and its data, the data tags added.
func buildBIFTIFF(big bool, ifds []bifIFD) []byte {
	le := binary.LittleEndian
	var out []byte
	countSize, entrySize, inline, offType := 2, 12, 4, uint16(4)
	if big {
		countSize, entrySize, inline, offType = 8, 20, 8, 16
		out = []byte{'I', 'I', 43, 0, 8, 0, 0, 0, 16, 0, 0, 0, 0, 0, 0, 0}
	} else {
		out = []byte{'I', 'I', 42, 0, 8, 0, 0, 0}
	}
	putUint := func(b []byte, v uint64, size int) {
		if size == 8 {
			le.PutUint64(b, v)
		} else if size == 4 {
			le.PutUint32(b, uint32(v))
		} else {
			le.PutUint16(b, uint16(v))
		}
	}
	for k, d := range ifds {
		offTag, cntTag := uint16(273), uint16(279)
		if d.tiled {
			offTag, cntTag = 324, 325
		}
		offs, cnts := make([]uint64, len(d.data)), make([]uint64, len(d.data))
		tags := append([]bifTag(nil), d.tags...)
		tags = append(tags, bifTag{num: offTag, typ: offType}, bifTag{num: cntTag, typ: offType})
		sort.Slice(tags, func(i, j int) bool { return tags[i].num < tags[j].num })
		ifdOff := len(out)
		extra := ifdOff + countSize + entrySize*len(tags) + inline
		// The data tables' sizes are known before their values.
		size := func(t bifTag) int {
			if t.num == offTag || t.num == cntTag {
				return len(d.data) * inline
			}
			return len(t.payload())
		}
		at := map[int]int{}
		for i, t := range tags {
			if n := size(t); n > inline {
				at[i] = extra
				extra += n + n%2
			}
		}
		pos := extra
		for i, b := range d.data {
			if b != nil {
				offs[i], cnts[i] = uint64(pos), uint64(len(b))
				pos += len(b)
			}
		}
		pos += pos % 2
		next := 0
		if k < len(ifds)-1 {
			next = pos
		}
		buf := make([]byte, pos-ifdOff)
		putUint(buf, uint64(len(tags)), countSize)
		for i, t := range tags {
			switch t.num {
			case offTag:
				t.vals = offs
			case cntTag:
				t.vals = cnts
			}
			e := buf[countSize+entrySize*i:]
			le.PutUint16(e, t.num)
			le.PutUint16(e[2:], t.typ)
			putUint(e[4:], uint64(t.count()), inline)
			if o, ok := at[i]; ok {
				putUint(e[4+inline:], uint64(o), inline)
				copy(buf[o-ifdOff:], t.payload())
			} else {
				copy(e[4+inline:4+2*inline], t.payload())
			}
		}
		putUint(buf[countSize+entrySize*len(tags):], uint64(next), inline)
		for i, b := range d.data {
			if b != nil {
				copy(buf[int(offs[i])-ifdOff:], b)
			}
		}
		out = append(out, buf...)
	}
	return out
}

func bifLZW(b []byte) []byte {
	var buf bytes.Buffer
	w := tifflzw.NewWriter(&buf, tifflzw.MSB, 8)
	w.Write(b)
	w.Close()
	return buf.Bytes()
}

// bifSplitJPEG splits a JPEG into its tables (SOI, DQT, DHT, EOI) and the
// abbreviated stream that uses them (SOI, the other segments, the scan).
// (A copy of the SVS seed's splitJPEG.)
func bifSplitJPEG(t *testing.T, full []byte) (tables, body []byte) {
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
