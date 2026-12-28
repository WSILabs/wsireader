package svs_test

import (
	"encoding/binary"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestFuzzSeeds writes seeds for tests/fuzz (see testutil.FuzzSeedEnv): a
// small SVS with JPEG tiles sharing JPEGTables over two levels, a JPEG
// thumbnail, an LZW label, a JPEG macro and an ICC profile; the same
// layout without Aperio's description, which opens as generic TIFF; and the
// same with a GT450 banner and a time zone (#182, #186).
func TestFuzzSeeds(t *testing.T) {
	const aperio = "Aperio Image Library v12.0.15\r\n"
	build := func(svs bool, banner, l0Extra string) []byte {
		desc := func(s string) tg { return tg{num: 270, typ: 2, str: banner + s} }
		tables, _ := splitJPEG(t, testutil.JPEG(t, 8, 8, 0))
		level := func(w, h, seed int, d string) ifd {
			var tiles [][]byte
			for y := 0; y < h; y += 32 {
				for x := 0; x < w; x += 32 {
					_, body := splitJPEG(t, testutil.JPEG(t, 32, 32, seed+x+y))
					tiles = append(tiles, body)
				}
			}
			tags := append(ycbcr(w, h),
				tg{num: 322, typ: 3, vals: []uint32{32}},
				tg{num: 323, typ: 3, vals: []uint32{32}},
				tg{num: 347, typ: 7, str: string(tables)})
			if svs {
				tags = append(tags, desc(d))
			}
			return ifd{tags: tags, tiled: true, data: tiles}
		}
		strip := func(w, h, seed int, d string, subfile uint32) ifd {
			tags := append(ycbcr(w, h),
				tg{num: 254, typ: 4, vals: []uint32{subfile}},
				tg{num: 278, typ: 3, vals: []uint32{uint32(h)}})
			if svs {
				tags = append(tags, desc(d))
			}
			return ifd{tags: tags, data: [][]byte{testutil.JPEG(t, w, h, seed)}}
		}
		l0 := level(64, 48, 0, "64x48 [0,0 64x48] (32x32) JPEG/RGB Q=70|AppMag = 20|MPP = 0.4990"+l0Extra)
		l0.tags = append(l0.tags, tg{num: 34675, typ: 7, str: string(testutil.ICCProfile())})
		const w, h = 8, 6
		raw := make([]byte, w*h*3)
		for i := range raw {
			raw[i] = byte(i * 5)
		}
		label := ifd{tags: []tg{
			{num: 254, typ: 4, vals: []uint32{1}},
			{num: 256, typ: 3, vals: []uint32{w}},
			{num: 257, typ: 3, vals: []uint32{h}},
			{num: 258, typ: 3, vals: []uint32{8, 8, 8}},
			{num: 259, typ: 3, vals: []uint32{5}},
			{num: 262, typ: 3, vals: []uint32{2}},
			{num: 277, typ: 3, vals: []uint32{3}},
			{num: 278, typ: 3, vals: []uint32{h}},
		}, data: [][]byte{lzw(raw)}}
		if svs {
			label.tags = append(label.tags, desc("label 8x6"))
		}
		return buildTIFF([]ifd{
			l0,
			strip(16, 12, 1, "64x48 -> 16x12 - |AppMag = 20|MPP = 0.4990", 0),
			level(32, 24, 2, "64x48 -> 32x24 - |AppMag = 20|MPP = 0.4990"),
			label,
			strip(24, 8, 3, "macro 24x8", 9),
		})
	}
	testutil.WriteFuzzSeed(t, "svs-jpeg.svs", build(true, aperio, ""))
	testutil.WriteFuzzSeed(t, "generic-jpeg.tif", build(false, aperio, ""))
	testutil.WriteFuzzSeed(t, "svs-gt450.svs", build(true, "Aperio Leica Biosystems GT450 DX v1.2.4 \n",
		"|Date = 12/28/26|Time = 10:11:12|Time Zone = GMT+0200"))
}

// ycbcr is the tags of a w×h 8-bit YCbCr JPEG image, 4:2:0 as Go's
// encoder writes it.
func ycbcr(w, h int) []tg {
	return []tg{
		{num: 256, typ: 3, vals: []uint32{uint32(w)}},
		{num: 257, typ: 3, vals: []uint32{uint32(h)}},
		{num: 258, typ: 3, vals: []uint32{8, 8, 8}},
		{num: 259, typ: 3, vals: []uint32{7}},
		{num: 262, typ: 3, vals: []uint32{6}},
		{num: 277, typ: 3, vals: []uint32{3}},
		{num: 284, typ: 3, vals: []uint32{1}},
		{num: 530, typ: 3, vals: []uint32{2, 2}},
	}
}

// splitJPEG splits a JPEG into its tables (SOI, DQT, DHT, EOI) and the
// abbreviated stream that uses them (SOI, the other segments, the scan).
func splitJPEG(t *testing.T, full []byte) (tables, body []byte) {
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
