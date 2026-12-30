package dicom

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestFuzzSeeds writes seeds for tests/fuzz's FuzzOpenDICOM (see
// testutil.FuzzSeedEnv), each a series of three instances:
//
//   - jpeg: a 64×64 TILED_FULL level in 32×32 JPEG frames, a 32×32 level
//     and a JPEG label;
//   - native: a 64×32 TILED_SPARSE level in uncompressed RGB frames placed
//     by Plane Position (Slide), a 32×16 level and an uncompressed overview;
//   - jxl: a 128×80 level in 64×40 JPEG XL frames (.112), a 64×40 level and
//     a JPEG XL thumbnail, every frame internal/codestream's flat 64×40
//     test file (#155);
//   - jxl-xyb: the jxl series labeled XYB, which Validate warns about
//     (#189);
//   - jpeg-eot: the jpeg series with an Extended Offset Table and its
//     lengths, VR OV, which parsers up to v1.1.0-wsilabs.2 misread (#202);
//   - jpeg-un-icon: the jpeg series with a private UN of undefined length,
//     Implicit VR inside, and an Icon Image Sequence holding native Pixel
//     Data, two structures the walk and the parser read differently
//     (#203).
//
// All values are invented.
func TestFuzzSeeds(t *testing.T) {
	const jpegTS, jxlTS = "1.2.840.10008.1.2.4.50", "1.2.840.10008.1.2.4.112"
	jxl, err := os.ReadFile(filepath.Join("..", "codestream", "testdata", "jxl", "64x40.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	jxlFrames := func(n int) [][]byte {
		out := make([][]byte, n)
		for i := range out {
			out[i] = jxl
		}
		return out
	}
	jpegFrames := func(n, w, h, seed int) [][]byte {
		var out [][]byte
		for i := 0; i < n; i++ {
			out = append(out, testutil.JPEG(t, w, h, seed+i*17))
		}
		return out
	}
	rgbFrames := func(n, w, h, seed int) [][]byte {
		var out [][]byte
		for i := 0; i < n; i++ {
			f := make([]byte, w*h*3)
			for j := range f {
				f[j] = byte(j*7 + seed + i*31)
			}
			out = append(out, f)
		}
		return out
	}
	for _, s := range []struct {
		name  string
		files [3][]byte
	}{
		{"jpeg", [3][]byte{
			seedInstance(seedSpec{ts: jpegTS, kind: "VOLUME", sop: "1.9.1", total: [2]int{64, 64}, tile: [2]int{32, 32},
				photometric: "YBR_FULL_422", dimOrg: "TILED_FULL", frames: jpegFrames(4, 32, 32, 0)}),
			seedInstance(seedSpec{ts: jpegTS, kind: "VOLUME", sop: "1.9.2", total: [2]int{32, 32}, tile: [2]int{32, 32},
				photometric: "YBR_FULL_422", dimOrg: "TILED_FULL", frames: jpegFrames(1, 32, 32, 5)}),
			seedInstance(seedSpec{ts: jpegTS, kind: "LABEL", sop: "1.9.3", total: [2]int{24, 16}, tile: [2]int{24, 16},
				photometric: "YBR_FULL_422", frames: jpegFrames(1, 24, 16, 9)}),
		}},
		{"native", [3][]byte{
			seedInstance(seedSpec{ts: explicitLE, kind: "VOLUME", sop: "1.8.1", total: [2]int{64, 32}, tile: [2]int{32, 32},
				photometric: "RGB", dimOrg: "TILED_SPARSE", positions: [][2]int{{1, 1}, {33, 1}}, frames: rgbFrames(2, 32, 32, 0)}),
			seedInstance(seedSpec{ts: explicitLE, kind: "VOLUME", sop: "1.8.2", total: [2]int{32, 16}, tile: [2]int{32, 16},
				photometric: "RGB", dimOrg: "TILED_FULL", frames: rgbFrames(1, 32, 16, 3)}),
			seedInstance(seedSpec{ts: explicitLE, kind: "OVERVIEW", sop: "1.8.3", total: [2]int{16, 8}, tile: [2]int{16, 8},
				photometric: "RGB", frames: rgbFrames(1, 16, 8, 7)}),
		}},
		{"jxl", [3][]byte{
			seedInstance(seedSpec{ts: jxlTS, kind: "VOLUME", sop: "1.7.1", total: [2]int{128, 80}, tile: [2]int{64, 40},
				photometric: "RGB", dimOrg: "TILED_FULL", frames: jxlFrames(4)}),
			seedInstance(seedSpec{ts: jxlTS, kind: "VOLUME", sop: "1.7.2", total: [2]int{64, 40}, tile: [2]int{64, 40},
				photometric: "RGB", dimOrg: "TILED_FULL", frames: jxlFrames(1)}),
			seedInstance(seedSpec{ts: jxlTS, kind: "THUMBNAIL", sop: "1.7.3", total: [2]int{64, 40}, tile: [2]int{64, 40},
				photometric: "RGB", frames: jxlFrames(1)}),
		}},
		{"jpeg-eot", [3][]byte{
			seedInstance(seedSpec{ts: jpegTS, kind: "VOLUME", sop: "1.5.1", total: [2]int{64, 64}, tile: [2]int{32, 32},
				photometric: "YBR_FULL_422", dimOrg: "TILED_FULL", eot: true, frames: jpegFrames(4, 32, 32, 0)}),
			seedInstance(seedSpec{ts: jpegTS, kind: "VOLUME", sop: "1.5.2", total: [2]int{32, 32}, tile: [2]int{32, 32},
				photometric: "YBR_FULL_422", dimOrg: "TILED_FULL", eot: true, frames: jpegFrames(1, 32, 32, 5)}),
			seedInstance(seedSpec{ts: jpegTS, kind: "LABEL", sop: "1.5.3", total: [2]int{24, 16}, tile: [2]int{24, 16},
				photometric: "YBR_FULL_422", frames: jpegFrames(1, 24, 16, 9)}),
		}},
		{"jpeg-un-icon", [3][]byte{
			seedInstance(seedSpec{ts: jpegTS, kind: "VOLUME", sop: "1.4.1", total: [2]int{64, 64}, tile: [2]int{32, 32},
				photometric: "YBR_FULL_422", dimOrg: "TILED_FULL", unIcon: true, frames: jpegFrames(4, 32, 32, 0)}),
			seedInstance(seedSpec{ts: jpegTS, kind: "VOLUME", sop: "1.4.2", total: [2]int{32, 32}, tile: [2]int{32, 32},
				photometric: "YBR_FULL_422", dimOrg: "TILED_FULL", unIcon: true, frames: jpegFrames(1, 32, 32, 5)}),
			seedInstance(seedSpec{ts: jpegTS, kind: "LABEL", sop: "1.4.3", total: [2]int{24, 16}, tile: [2]int{24, 16},
				photometric: "YBR_FULL_422", frames: jpegFrames(1, 24, 16, 9)}),
		}},
		{"jxl-xyb", [3][]byte{
			seedInstance(seedSpec{ts: jxlTS, kind: "VOLUME", sop: "1.6.1", total: [2]int{128, 80}, tile: [2]int{64, 40},
				photometric: "XYB", dimOrg: "TILED_FULL", frames: jxlFrames(4)}),
			seedInstance(seedSpec{ts: jxlTS, kind: "VOLUME", sop: "1.6.2", total: [2]int{64, 40}, tile: [2]int{64, 40},
				photometric: "XYB", dimOrg: "TILED_FULL", frames: jxlFrames(1)}),
			seedInstance(seedSpec{ts: jxlTS, kind: "THUMBNAIL", sop: "1.6.3", total: [2]int{64, 40}, tile: [2]int{64, 40},
				photometric: "XYB", frames: jxlFrames(1)}),
		}},
	} {
		for i, b := range s.files {
			testutil.WriteFuzzSeed(t, fmt.Sprintf("dicom/%s/%d.dcm", s.name, i), b)
		}
	}
}

// seedSpec describes one seed instance.
type seedSpec struct {
	ts          string // transfer syntax: encapsulated JPEG or explicit VR little endian
	kind        string // ImageType's third value: VOLUME, LABEL, OVERVIEW…
	sop         string // SOP Instance UID
	total, tile [2]int // Total Pixel Matrix and frame size (columns, rows)
	photometric string
	dimOrg      string   // Dimension Organization Type, or none
	positions   [][2]int // Plane Position (Slide) per frame (column, row), or none
	eot         bool     // an Extended Offset Table and its lengths (encapsulated only)
	unIcon      bool     // a private UN of undefined length and an Icon Image Sequence
	frames      [][]byte
}

// seedInstance writes a whole-slide instance in tag order.
func seedInstance(s seedSpec) []byte {
	w := dsWriter{}
	w.Write(fileMeta(s.ts))
	w.str(0x0008, 0x0008, "CS", `ORIGINAL\PRIMARY\`+s.kind+`\NONE`)
	w.str(0x0008, 0x0016, "UI", WSMStorageUID+"\x00")
	w.str(0x0008, 0x0018, "UI", s.sop+"\x00")
	w.str(0x0008, 0x0070, "LO", "Acme")
	if s.unIcon {
		// A private UN of undefined length: Implicit VR inside (PS3.5 §6.2.2).
		w.str(0x0009, 0x0010, "LO", "ACME 1")
		w.openSeq(0x0009, 0x1010, "UN")
		w.item()
		w.implicit = true
		w.el(0x0009, 0x1011, "", []byte("priv"))
		w.implicit = false
		w.endItem()
		w.endSeq()
	}
	w.str(0x0020, 0x000D, "UI", "1.9.100\x00")
	w.str(0x0020, 0x000E, "UI", "1.9.200\x00")
	w.str(0x0020, 0x0052, "UI", "1.9.300\x00")
	if s.dimOrg != "" {
		w.str(0x0020, 0x9311, "CS", s.dimOrg)
	}
	w.u16(0x0028, 0x0002, 3)
	w.str(0x0028, 0x0004, "CS", s.photometric)
	w.u16(0x0028, 0x0006, 0)
	w.str(0x0028, 0x0008, "IS", fmt.Sprint(len(s.frames)))
	w.u16(0x0028, 0x0010, uint16(s.tile[1]))
	w.u16(0x0028, 0x0011, uint16(s.tile[0]))
	w.u16(0x0028, 0x0100, 8)
	w.u16(0x0028, 0x0101, 8)
	w.u16(0x0028, 0x0102, 7)
	w.u16(0x0028, 0x0103, 0)
	w.u32(0x0048, 0x0006, uint32(s.total[0]))
	w.u32(0x0048, 0x0007, uint32(s.total[1]))
	if s.unIcon {
		// Icon Image Sequence: an 8 × 8 MONOCHROME2 icon in native Pixel Data.
		w.openSeq(0x0088, 0x0200, "SQ")
		w.item()
		w.u16(0x0028, 0x0002, 1)
		w.str(0x0028, 0x0004, "CS", "MONOCHROME2")
		w.u16(0x0028, 0x0010, 8)
		w.u16(0x0028, 0x0011, 8)
		w.u16(0x0028, 0x0100, 8)
		w.u16(0x0028, 0x0101, 8)
		w.u16(0x0028, 0x0102, 7)
		w.u16(0x0028, 0x0103, 0)
		icon := make([]byte, 64)
		for i := range icon {
			icon[i] = byte(i * 4)
		}
		w.el(0x7FE0, 0x0010, "OB", icon)
		w.endItem()
		w.endSeq()
	}
	// Shared Functional Groups → Pixel Measures → Pixel Spacing (mm).
	w.openSeq(0x5200, 0x9229, "SQ")
	w.item()
	w.openSeq(0x0028, 0x9110, "SQ")
	w.item()
	w.str(0x0028, 0x0030, "DS", `0.0005\0.0005`)
	w.endItem()
	w.endSeq()
	w.endItem()
	w.endSeq()
	if len(s.positions) > 0 {
		w.openSeq(0x5200, 0x9230, "SQ")
		for _, p := range s.positions {
			w.item()
			w.openSeq(0x0048, 0x021A, "SQ")
			w.item()
			w.el(0x0048, 0x021E, "SL", binary.LittleEndian.AppendUint32(nil, uint32(p[0])))
			w.el(0x0048, 0x021F, "SL", binary.LittleEndian.AppendUint32(nil, uint32(p[1])))
			w.endItem()
			w.endSeq()
			w.endItem()
		}
		w.endSeq()
	}
	if s.ts == explicitLE {
		var all []byte
		for _, f := range s.frames {
			all = append(all, f...)
		}
		if len(all)%2 == 1 {
			all = append(all, 0)
		}
		w.el(0x7FE0, 0x0010, "OB", all)
		return w.Bytes()
	}
	for i, f := range s.frames {
		if len(f)%2 == 1 {
			s.frames[i] = append(f, 0)
		}
	}
	if s.eot {
		// Each frame's item, from the first item after the Basic Offset
		// Table, and the frame's length (PS3.5 §A.4).
		var offsets, lengths []byte
		at := 0
		for _, f := range s.frames {
			offsets = binary.LittleEndian.AppendUint64(offsets, uint64(at))
			lengths = binary.LittleEndian.AppendUint64(lengths, uint64(len(f)))
			at += 8 + len(f)
		}
		w.el(0x7FE0, 0x0001, "OV", offsets)
		w.el(0x7FE0, 0x0002, "OV", lengths)
	}
	w.openSeq(0x7FE0, 0x0010, "OB")
	w.tag(0xFFFE, 0xE000)
	w.u32raw(0) // empty Basic Offset Table
	for _, f := range s.frames {
		w.tag(0xFFFE, 0xE000)
		w.u32raw(uint32(len(f)))
		w.Write(f)
	}
	w.endSeq()
	return w.Bytes()
}
