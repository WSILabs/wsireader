package ndpi_test

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"sort"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestFuzzSeeds writes seeds for tests/fuzz (see testutil.FuzzSeedEnv),
// synthetic NDPI files in the NDPI TIFF layout (8-byte IFD pointers, a
// high-bits word per entry) with Hamamatsu's vendor tags:
//
//   - ndpi-stripped.ndpi: two levels stored the way NDPI stores most levels,
//     one JPEG per level whose restart intervals are strips listed by
//     McuStarts (65426). Level 0 (1024×512) has 1024-pixel strips, wider
//     than its 512-pixel tiles, so raw tiles are cropped from a frame's DCT
//     coefficients (jpegturbo.Frame) and decoded tiles from a decoded
//     frame. Level 1 (500×250, not MCU-aligned) has 64-pixel strips, eight
//     to a row, which set the tile size; its one tile crosses the image
//     edge (white fill), and it carries McuStartsHighBytes (65432, zero).
//     Plus a JPEG overview (Magnification −1), which the label is cropped
//     from.
//   - ndpi-oneframe.ndpi: two levels stored as one JPEG each without
//     McuStarts (internal/oneframe), not MCU-aligned, so the frame is padded
//     and extended to whole tiles; an overview; and an uncompressed Map page
//     (Magnification −2).
func TestFuzzSeeds(t *testing.T) {
	overview := ndpiPage{
		tags:  ndpiTags(160, 56, -1, 1),
		strip: seedJPEG(t, seedImage(160, 56, 3), 70),
	}

	// Strip widths 1024 and 64: the tile size is 512 (AdjustTileSize of
	// the default 512 to the narrowest strip), so level 0's frames hold
	// two tiles.
	l0, starts0 := stripJPEG(t, seedImage(1024, 512, 0), 1024, 512, 1024)
	l1, starts1 := stripJPEG(t, seedImage(512, 256, 1), 500, 250, 64)
	stripped := buildNDPI([]ndpiPage{
		{tags: ndpiTags(1024, 512, 20, 1, mcuStarts(starts0), authCode(0x1F2E3D4C)), strip: l0},
		{tags: ndpiTags(500, 250, 10, 2, mcuStarts(starts1), mcuStartsHigh(len(starts1)), authCode(0x5A6B7C8D)), strip: l1},
		overview,
	})
	testutil.WriteFuzzSeed(t, "ndpi-stripped.ndpi", stripped)

	const mapW, mapH = 40, 16
	raster := make([]byte, mapW*mapH)
	for i := range raster {
		raster[i] = byte(i * 3)
	}
	mapPage := ndpiPage{
		tags: []ndpiTag{
			{num: 256, typ: 4, vals: []uint32{mapW}},
			{num: 257, typ: 4, vals: []uint32{mapH}},
			{num: 258, typ: 3, vals: []uint32{8}},
			{num: 259, typ: 3, vals: []uint32{1}}, // uncompressed
			{num: 262, typ: 3, vals: []uint32{1}}, // MinIsBlack
			{num: 271, typ: 2, str: "Hamamatsu"},
			{num: 277, typ: 3, vals: []uint32{1}},
			{num: 278, typ: 4, vals: []uint32{mapH}},
			{num: 65420, typ: 4, vals: []uint32{1}},
			{num: 65421, typ: 11, vals: []uint32{math.Float32bits(-2)}},
			{num: 65422, typ: 9, vals: []uint32{uint32(xOffsetNM)}},
			{num: 65423, typ: 9, vals: []uint32{uint32(yOffsetNM)}},
		},
		strip: raster,
	}
	oneframe := buildNDPI([]ndpiPage{
		{tags: ndpiTags(552, 72, 20, 1), strip: seedJPEG(t, seedImage(552, 72, 4), 70)},
		{tags: ndpiTags(276, 36, 10, 2), strip: seedJPEG(t, seedImage(276, 36, 5), 70)},
		overview,
		mapPage,
	})
	testutil.WriteFuzzSeed(t, "ndpi-oneframe.ndpi", oneframe)
}

// Invented slide-center offsets (nm), SLONG.
var xOffsetNM, yOffsetNM int32 = -1234567, 765432

// ndpiTags is the tags of a w×h JPEG page at Magnification mag (−1 for the
// overview) and downsample ds (resolution 22,011 × 21,987 px/cm at level
// 0, so X and Y differ as on Hamamatsu files), plus extra.
func ndpiTags(w, h int, mag float32, ds uint32, extra ...ndpiTag) []ndpiTag {
	tags := []ndpiTag{
		{num: 256, typ: 4, vals: []uint32{uint32(w)}},
		{num: 257, typ: 4, vals: []uint32{uint32(h)}},
		{num: 258, typ: 3, vals: []uint32{8, 8, 8}},
		{num: 259, typ: 3, vals: []uint32{7}}, // JPEG
		{num: 262, typ: 3, vals: []uint32{6}}, // YCbCr
		{num: 271, typ: 2, str: "Hamamatsu"},
		{num: 272, typ: 2, str: "SYNTH-0000"},
		{num: 277, typ: 3, vals: []uint32{3}},
		{num: 278, typ: 4, vals: []uint32{uint32(h)}},
		{num: 282, typ: 5, vals: []uint32{22011, ds}}, // XResolution
		{num: 283, typ: 5, vals: []uint32{21987, ds}}, // YResolution
		{num: 284, typ: 3, vals: []uint32{1}},
		{num: 296, typ: 3, vals: []uint32{3}}, // centimeters
		{num: 306, typ: 2, str: "2026:01:02 03:04:05"},
		{num: 530, typ: 3, vals: []uint32{2, 2}},                     // YCbCrSubsampling
		{num: 65420, typ: 4, vals: []uint32{1}},                      // FileFormat
		{num: 65421, typ: 11, vals: []uint32{math.Float32bits(mag)}}, // Magnification
		{num: 65422, typ: 9, vals: []uint32{uint32(xOffsetNM)}},      // XOffsetFromSlideCenter
		{num: 65423, typ: 9, vals: []uint32{uint32(yOffsetNM)}},      // YOffsetFromSlideCenter
		{num: 65424, typ: 9, vals: []uint32{0}},                      // ZOffsetFromSlideCenter
		{num: 65425, typ: 4, vals: []uint32{0}},                      // TissueIndex
		{num: 65427, typ: 2, str: "SYNTHETIC"},                       // SlideLabel
		{num: 65441, typ: 4, vals: []uint32{0}},                      // CaptureMode
		{num: 65442, typ: 2, str: "000000"},                          // Reference
	}
	return append(tags, extra...)
}

// mcuStarts is McuStarts (65426): each strip's offset in the level's JPEG.
func mcuStarts(starts []uint32) ndpiTag { return ndpiTag{num: 65426, typ: 4, vals: starts} }

// mcuStartsHigh is McuStartsHighBytes (65432), the high 32 bits of n
// McuStarts offsets (all 0: the file is under 4 GiB).
func mcuStartsHigh(n int) ndpiTag { return ndpiTag{num: 65432, typ: 4, vals: make([]uint32, n)} }

// authCode is AuthCode (65428), opaque, on every level with McuStarts.
func authCode(v uint32) ndpiTag { return ndpiTag{num: 65428, typ: 4, vals: []uint32{v}} }

// ndpiTag is one IFD entry: TIFF type 2 (ASCII, str), 3 (SHORT), 4 (LONG),
// 5 (RATIONAL, vals in pairs), 9 (SLONG) or 11 (FLOAT, vals the bits).
type ndpiTag struct {
	num, typ uint16
	vals     []uint32
	str      string
}

func (t ndpiTag) payload() []byte {
	le := binary.LittleEndian
	switch t.typ {
	case 2:
		return append([]byte(t.str), 0)
	case 3:
		b := make([]byte, 2*len(t.vals))
		for i, v := range t.vals {
			le.PutUint16(b[2*i:], uint16(v))
		}
		return b
	}
	b := make([]byte, 4*len(t.vals))
	for i, v := range t.vals {
		le.PutUint32(b[4*i:], v)
	}
	return b
}

func (t ndpiTag) count() int {
	switch t.typ {
	case 2:
		return len(t.str) + 1
	case 5:
		return len(t.vals) / 2
	}
	return len(t.vals)
}

// ndpiPage is one page: its tags, without StripOffsets/StripByteCounts,
// and its one strip.
type ndpiPage struct {
	tags  []ndpiTag
	strip []byte
}

// buildNDPI writes a little-endian NDPI: the classic TIFF header with an
// 8-byte first-IFD pointer, then each IFD (2-byte count, 12-byte entries,
// 8-byte next pointer, a 4-byte high-bits word per entry, all zero here)
// followed by its out-of-line values and its strip.
func buildNDPI(pages []ndpiPage) []byte {
	le := binary.LittleEndian
	out := []byte{'I', 'I', 42, 0, 12, 0, 0, 0, 0, 0, 0, 0}
	for k, p := range pages {
		tags := append([]ndpiTag(nil), p.tags...)
		tags = append(tags,
			ndpiTag{num: 273, typ: 4, vals: []uint32{0}},
			ndpiTag{num: 279, typ: 4, vals: []uint32{uint32(len(p.strip))}})
		sort.Slice(tags, func(i, j int) bool { return tags[i].num < tags[j].num })
		ifdOff := len(out)
		n := len(tags)
		extra := ifdOff + 2 + 12*n + 8 + 4*n
		at := map[int]int{}
		for i, tg := range tags {
			if m := len(tg.payload()); m > 4 {
				at[i] = extra
				extra += m + m%2
			}
		}
		stripOff := extra
		for i := range tags {
			if tags[i].num == 273 {
				tags[i].vals = []uint32{uint32(stripOff)}
			}
		}
		end := stripOff + len(p.strip)
		end += end % 2
		next := uint64(0)
		if k < len(pages)-1 {
			next = uint64(end)
		}
		buf := make([]byte, end-ifdOff)
		le.PutUint16(buf, uint16(n))
		for i, tg := range tags {
			e := buf[2+12*i:]
			le.PutUint16(e, tg.num)
			le.PutUint16(e[2:], tg.typ)
			le.PutUint32(e[4:], uint32(tg.count()))
			if o, ok := at[i]; ok {
				le.PutUint32(e[8:], uint32(o))
				copy(buf[o-ifdOff:], tg.payload())
			} else {
				copy(e[8:12], tg.payload())
			}
		}
		le.PutUint64(buf[2+12*n:], next)
		copy(buf[stripOff-ifdOff:], p.strip)
		out = append(out, buf...)
	}
	return out
}

// stripJPEG encodes img as NDPI stores a stripped level: one baseline
// 4:2:0 JPEG of w×h whose restart interval is one strip, stripW pixels
// wide and one 16-row MCU row tall, the strips in raster order; and its
// McuStarts table, each strip's offset in the JPEG. img covers the strips
// (ceil(w/stripW)·stripW × ceil(h/16)·16); w must lie in the last strip's
// last MCU column, so that the JPEG's MCU rows are whole strips.
//
// Go's encoder writes no restart markers, so each strip is encoded on its
// own (its DC predictions start at zero, as after a restart; its scan ends
// padded with 1-bits, as before one) and the scans are joined with RSTn
// markers under the strips' shared header, given the level's size and a
// DRI segment.
func stripJPEG(t *testing.T, img *image.RGBA, w, h, stripW int) ([]byte, []uint32) {
	t.Helper()
	gw, gh := img.Bounds().Dx()/stripW, img.Bounds().Dy()/16
	if (w+15)/16 != gw*stripW/16 || (h+15)/16 != gh {
		t.Fatalf("%dx%d does not fill %dx%d strips of %d", w, h, gw, gh, stripW)
	}
	var header []byte
	var scans [][]byte
	for y := 0; y < gh; y++ {
		for x := 0; x < gw; x++ {
			sub := img.SubImage(image.Rect(x*stripW, y*16, (x+1)*stripW, (y+1)*16))
			hdr, scan := splitScan(t, seedJPEG(t, sub, 70))
			if header == nil {
				header = hdr
			} else if !bytes.Equal(hdr, header) {
				t.Fatal("strips encoded with different headers")
			}
			scans = append(scans, scan)
		}
	}
	// The level's size in SOF0, and DRI (restart interval = MCUs per
	// strip) before SOS.
	out := append([]byte(nil), header...)
	sof := bytes.Index(out, []byte{0xFF, 0xC0})
	binary.BigEndian.PutUint16(out[sof+5:], uint16(h))
	binary.BigEndian.PutUint16(out[sof+7:], uint16(w))
	sos := bytes.LastIndex(out, []byte{0xFF, 0xDA})
	dri := []byte{0xFF, 0xDD, 0, 4, 0, 0}
	binary.BigEndian.PutUint16(dri[4:], uint16(stripW/16))
	out = append(out[:sos:sos], append(dri, out[sos:]...)...)

	starts := make([]uint32, len(scans))
	for i, scan := range scans {
		starts[i] = uint32(len(out))
		out = append(out, scan...)
		if i < len(scans)-1 {
			out = append(out, 0xFF, byte(0xD0+i%8))
		}
	}
	return append(out, 0xFF, 0xD9), starts
}

// splitScan splits a baseline JPEG into its header (SOI to the end of the
// SOS segment) and its entropy-coded scan (without EOI).
func splitScan(t *testing.T, b []byte) (header, scan []byte) {
	t.Helper()
	for i := 2; i+4 <= len(b); {
		if b[i] != 0xFF {
			t.Fatalf("no marker at %d", i)
		}
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if b[i+1] == 0xDA {
			end := i + 2 + n
			if !bytes.HasSuffix(b, []byte{0xFF, 0xD9}) {
				t.Fatal("JPEG does not end with EOI")
			}
			return b[:end], b[end : len(b)-2]
		}
		i += 2 + n
	}
	t.Fatal("no SOS")
	return nil, nil
}

// seedImage is a w×h picture of a slide: a pink blob of tissue with
// slow shading on near-white glass, cheap to compress.
func seedImage(w, h, seed int) *image.RGBA {
	tri := func(v, p int) int { // triangle wave between 0 and p
		v %= 2 * p
		if v > p {
			v = 2*p - v
		}
		return v
	}
	cx, cy := w*(3+seed%3)/8, h/2
	rx, ry := max(w/4, 1), max(h/3, 1)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{R: 238, G: 236, B: 240, A: 255}
			dx, dy := (x-cx)*256/rx, (y-cy)*256/ry
			if dx*dx+dy*dy < 256*256 {
				c = color.RGBA{
					R: byte(180 + tri(x/3+y/5+seed*7, 40)),
					G: byte(100 + tri(x/4+seed*13, 50)),
					B: byte(150 + tri(y/3, 40)),
					A: 255,
				}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

// seedJPEG is img as a baseline JPEG (Go's encoder: 4:2:0, standard
// Huffman tables).
func seedJPEG(t *testing.T, img image.Image, quality int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
