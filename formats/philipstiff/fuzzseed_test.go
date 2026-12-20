package philipstiff_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/philipstiff"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestFuzzSeeds writes a synthetic Philips TIFF seed for tests/fuzz (see
// testutil.FuzzSeedEnv). All values are invented.
//
// philips-jpeg.tiff is a classic TIFF whose first page carries the
// "Philips DP" Software tag, an ICC profile and the DPUfsImport XML
// description: scanner identity, acquisition time, bit depths, lossy
// compression, a barcode and operator, and the DICOM_PIXEL_SPACING
// entries (the baseline calibration, then one per level, nested in
// PIM_DP_SCANNED_IMAGES) from which the reader corrects each level's
// size from its tile-padded page size. Three tiled JPEG levels share
// JPEGTables (96×64 on disk, 90×60 corrected, then 45×30 and 23×15); one
// level-0 tile is sparse (byte count 0), so it reads as the blank tile
// filled from the first stored one. Then single-strip JPEG Label, Macro
// and Thumbnail pages with JPEGTables.
func TestFuzzSeeds(t *testing.T) {
	data := philipsSeed(t)
	sl, err := wsireader.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	levels := sl.Default().Levels
	if sl.Format() != wsireader.FormatPhilipsTIFF || len(levels) != 3 ||
		levels[0].Size != (wsireader.Size{W: 90, H: 60}) || len(sl.AssociatedImages()) != 3 {
		t.Fatalf("opened as %s with levels %+v and %d associated images", sl.Format(), levels, len(sl.AssociatedImages()))
	}
	sl.Close()
	testutil.WriteFuzzSeed(t, "philips-jpeg.tiff", data)
}

func philipsSeed(t *testing.T) []byte {
	const tw, th = 32, 32
	// The first DICOM_PIXEL_SPACING calibrates page 0's on-disk 96×64 in
	// mm; each later one sizes a level: ceil(96·0.00025 / spacing).
	attr := func(name, value string) string {
		return fmt.Sprintf("<Attribute Name=%q PMSVR=\"IString\">%s</Attribute>\n", name, value)
	}
	var x strings.Builder
	x.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\" ?>\n<DataObject ObjectType=\"DPUfsImport\">\n")
	x.WriteString(attr("DICOM_ACQUISITION_DATETIME", "20260102030405.000000"))
	x.WriteString(attr("DICOM_MANUFACTURER", "FuzzCo"))
	x.WriteString(attr("DICOM_SOFTWARE_VERSIONS", `"9.1" "9.2"`))
	x.WriteString(attr("DICOM_DEVICE_SERIAL_NUMBER", "FUZZ-0003"))
	x.WriteString(attr("DICOM_PIXEL_SPACING", `"0.00025" "0.00025"`))
	x.WriteString(attr("PIM_DP_UFS_BARCODE", "U0VFRA=="))
	x.WriteString(attr("PIM_DP_SCANNER_OPERATOR_ID", `"seed"`))
	x.WriteString("<Attribute Name=\"PIM_DP_SCANNED_IMAGES\" PMSVR=\"IDataObjectArray\">\n<Array>\n")
	x.WriteString("<DataObject ObjectType=\"DPScannedImage\">\n")
	x.WriteString(attr("DICOM_BITS_ALLOCATED", "8"))
	x.WriteString(attr("DICOM_BITS_STORED", "8"))
	x.WriteString(attr("DICOM_HIGH_BIT", "7"))
	x.WriteString(attr("DICOM_PIXEL_REPRESENTATION", "0"))
	x.WriteString(attr("DICOM_LOSSY_IMAGE_COMPRESSION_METHOD", `"PHILIPS_DP_1_0" "PHILIPS_TIFF_1_0"`))
	x.WriteString(attr("DICOM_LOSSY_IMAGE_COMPRESSION_RATIO", `"12" "12"`))
	x.WriteString(attr("PIM_DP_IMAGE_TYPE", "WSI"))
	x.WriteString("<Attribute Name=\"PIIM_PIXEL_DATA_REPRESENTATION_SEQUENCE\" PMSVR=\"IDataObjectArray\">\n<Array>\n")
	for i, s := range []string{"0.000266666666667", "0.000533333333334", "0.001066666666668"} {
		x.WriteString("<DataObject ObjectType=\"PixelDataRepresentation\">\n")
		x.WriteString(attr("DICOM_PIXEL_SPACING", fmt.Sprintf("%q %q", s, s)))
		x.WriteString(attr("PIIM_PIXEL_DATA_REPRESENTATION_NUMBER", fmt.Sprint(i)))
		x.WriteString("</DataObject>\n")
	}
	x.WriteString("</Array>\n</Attribute>\n</DataObject>\n")
	for _, typ := range []string{"LABELIMAGE", "MACROIMAGE"} {
		x.WriteString("<DataObject ObjectType=\"DPScannedImage\">\n" + attr("PIM_DP_IMAGE_TYPE", typ) + "</DataObject>\n")
	}
	x.WriteString("</Array>\n</Attribute>\n</DataObject>\n")

	tables, _ := philipsSplitJPEG(t, testutil.JPEG(t, 16, 16, 0))
	ycbcr := func(w, h int) []philipsTag {
		return []philipsTag{
			{num: 256, typ: 4, vals: []uint32{uint32(w)}},
			{num: 257, typ: 4, vals: []uint32{uint32(h)}},
			{num: 258, typ: 3, vals: []uint32{8, 8, 8}},
			{num: 259, typ: 3, vals: []uint32{7}},
			{num: 262, typ: 3, vals: []uint32{6}},
			{num: 277, typ: 3, vals: []uint32{3}},
			{num: 284, typ: 3, vals: []uint32{1}},
			{num: 347, typ: 7, str: string(tables)},
			{num: 530, typ: 3, vals: []uint32{2, 2}},
		}
	}
	// level builds a tiled page of abbreviated JPEG tiles; tiles in sparse
	// are stored with byte count 0.
	level := func(n, w, h int, sparse map[int]bool) philipsIFD {
		var tiles [][]byte
		k := 0
		for y := 0; y < h; y += th {
			for x := 0; x < w; x += tw {
				if sparse[k] {
					tiles = append(tiles, nil)
				} else {
					_, body := philipsSplitJPEG(t, testutil.JPEG(t, tw, th, 30*n+x+y))
					tiles = append(tiles, body)
				}
				k++
			}
		}
		tags := append(ycbcr(w, h),
			philipsTag{num: 322, typ: 3, vals: []uint32{tw}},
			philipsTag{num: 323, typ: 3, vals: []uint32{th}})
		return philipsIFD{tags: tags, tiled: true, data: tiles}
	}
	// associated builds a single-strip JPEG page.
	associated := func(desc string, w, h, seed int) philipsIFD {
		_, body := philipsSplitJPEG(t, testutil.JPEG(t, w, h, seed))
		tags := append(ycbcr(w, h),
			philipsTag{num: 270, typ: 2, str: desc},
			philipsTag{num: 278, typ: 3, vals: []uint32{uint32(h)}})
		return philipsIFD{tags: tags, data: [][]byte{body}}
	}
	l0 := level(0, 3*tw, 2*th, map[int]bool{5: true})
	l0.tags = append(l0.tags,
		philipsTag{num: 270, typ: 2, str: x.String()},
		philipsTag{num: 305, typ: 2, str: "Philips DP v9.9.9"},
		philipsTag{num: 34675, typ: 7, str: string(testutil.ICCProfile())})
	return buildPhilipsTIFF([]philipsIFD{
		l0,
		level(1, 2*tw, th, nil),
		level(2, tw, th, nil),
		associated("Label", 32, 16, 7),
		associated("Macro", 48, 16, 8),
		associated("Thumbnail", 24, 16, 9),
	})
}

// philipsTag is one IFD entry: TIFF type 2 (ASCII, str), 3 (SHORT), 4
// (LONG) or 7 (UNDEFINED, str's bytes).
type philipsTag struct {
	num  uint16
	typ  uint16
	vals []uint32
	str  string
}

func (t philipsTag) payload() []byte {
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

func (t philipsTag) count() int {
	switch t.typ {
	case 2:
		return len(t.str) + 1
	case 7:
		return len(t.str)
	}
	return len(t.vals)
}

// philipsIFD is one directory: its tags (without the data offsets and
// byte counts) and its tiles or strips. A nil tile is stored as offset 0,
// byte count 0.
type philipsIFD struct {
	tags  []philipsTag
	tiled bool
	data  [][]byte
}

// buildPhilipsTIFF writes a classic little-endian TIFF: each IFD followed
// by its out-of-line values and its data, the data tags added. (Like the
// SVS seed's buildTIFF.)
func buildPhilipsTIFF(ifds []philipsIFD) []byte {
	le := binary.LittleEndian
	out := []byte{'I', 'I', 42, 0, 8, 0, 0, 0}
	for k, d := range ifds {
		offTag, cntTag := uint16(273), uint16(279)
		if d.tiled {
			offTag, cntTag = 324, 325
		}
		offs, cnts := make([]uint32, len(d.data)), make([]uint32, len(d.data))
		tags := append([]philipsTag(nil), d.tags...)
		tags = append(tags, philipsTag{num: offTag, typ: 4, vals: offs}, philipsTag{num: cntTag, typ: 4, vals: cnts})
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
			if b != nil {
				offs[i], cnts[i] = uint32(pos), uint32(len(b))
				pos += len(b)
			}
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
			if b != nil {
				copy(buf[int(offs[i])-ifdOff:], b)
			}
		}
		out = append(out, buf...)
	}
	return out
}

// philipsSplitJPEG splits a JPEG into its tables (SOI, DQT, DHT, EOI) and
// the abbreviated stream that uses them (SOI, the other segments, the
// scan). (A copy of the SVS seed's splitJPEG.)
func philipsSplitJPEG(t *testing.T, full []byte) (tables, body []byte) {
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
