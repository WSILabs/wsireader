package codestream

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// colorVector reads one of the #181 files libjxl's encoder wrote
// (decoder/jpegxl/testdata/color/README.md).
func colorVector(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "decoder", "jpegxl", "testdata", "color", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// frameVector reads one of the #161 frame corpus's files
// (decoder/jpegxl/testdata/frames/README.md).
func frameVector(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "decoder", "jpegxl", "testdata", "frames", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// withoutFrames is h without its image size, its frame list and what is
// over every frame, which TestReadJXLHeaderFrames and
// TestReadJXLHeaderOverFrames check.
func withoutFrames(h JXLHeader) JXLHeader {
	h.XSize, h.YSize, h.FrameInfo = 0, 0, nil
	h.FrameFlags, h.SplinesFrame, h.SplinesFrameIndex = 0, JXLFrame{}, 0
	h.LargestFrame, h.LargestFrameIndex, h.LargestFrameArea = JXLFrame{}, 0, 0
	return h
}

// codestreamLen is the length of data's codestream, its boxes joined.
func codestreamLen(t testing.TB, data []byte) int {
	t.Helper()
	cs, err := jxlCodestream(data, -1)
	if err != nil {
		t.Fatal(err)
	}
	return len(cs)
}

// Chroma shifts in JPEG XL's channel order (Cb, Y, Cr).
var (
	shift420 = [3][2]uint8{{1, 1}, {0, 0}, {1, 1}}
	shift422 = [3][2]uint8{{1, 0}, {0, 0}, {1, 0}}
	shift440 = [3][2]uint8{{0, 1}, {0, 0}, {0, 1}}
)

// TestReadJXLHeaderVectors: what the headers of libjxl 0.13's output say,
// against what each file was made with, and the frames end where the
// codestream ends.
func TestReadJXLHeaderVectors(t *testing.T) {
	one := JXLHeader{Frames: 1}
	oneVarDCT := JXLHeader{Frames: 1, SingleVarDCT: true}
	recompressed := func(shift [3][2]uint8) JXLHeader {
		return JXLHeader{Frames: 1, YCbCrFrames: 1, ChromaShift: shift, SingleVarDCT: true}
	}
	for _, c := range []struct {
		name string
		want JXLHeader
	}{
		{"xyb.jxl", JXLHeader{XYB: true, Frames: 1, SingleVarDCT: true}},
		// An embedded ICC profile: an entropy-coded stream before the frames.
		{"xyb-icc.jxl", JXLHeader{XYB: true, Frames: 1, SingleVarDCT: true}},
		{"rgb-vardct.jxl", oneVarDCT},
		{"rgb-vardct-2100x24.jxl", oneVarDCT}, // two DC groups
		{"rgb-vardct-progressive-ac.jxl", oneVarDCT},
		// A DC frame (Modular) before the VarDCT frame.
		{"rgb-vardct-progressive-dc.jxl", JXLHeader{Frames: 2}},
		// DC frames of levels 2 and 1.
		{"rgb-vardct-progressive-dc2.jxl", JXLHeader{Frames: 3}},
		{"rgb-vardct-filters.jxl", oneVarDCT}, // no Gaborish, 3 EPF iterations
		// Center-first group order: a permuted, entropy-coded table of
		// contents.
		{"rgb-vardct-group-order.jxl", oneVarDCT},
		{"rgb-vardct-resampling2.jxl", oneVarDCT},
		{"rgb-modular-lossy.jxl", one},
		{"rgb-modular-epf.jxl", one},
		{"rgb-lossless.jxl", one}, // intrinsic size, tone mapping
		// A custom white point and primaries, a gamma, the perceptual intent.
		{"rgb-lossless-custom-color.jxl", one},
		{"rgb-lossless-group128.jxl", one},
		{"rgb-lossless-group1024.jxl", one},
		{"rgb16-lossless.jxl", one},
		{"rgb-lossless-icc.jxl", one},
		{"gray-lossless.jxl", JXLHeader{ColorSpace: JXLColorSpaceGray, Frames: 1}},
		{"gray-vardct.jxl", JXLHeader{ColorSpace: JXLColorSpaceGray, Frames: 1, SingleVarDCT: true}},
		{"gray-xyb.jxl", JXLHeader{XYB: true, ColorSpace: JXLColorSpaceGray, Frames: 1, SingleVarDCT: true}},
		{"animation.jxl", JXLHeader{Frames: 3}},
		{"animation-timecodes.jxl", JXLHeader{Frames: 3}},
		{"layers-alpha.jxl", JXLHeader{ExtraChannels: 1, Frames: 2}},   // cropped, blended, named
		{"layers-replace.jxl", JXLHeader{Frames: 2}},                   // cropped, replacing
		{"extra-channels.jxl", JXLHeader{ExtraChannels: 3, Frames: 1}}, // alpha, a named spot color and depth
		{"cmyk.jxl", JXLHeader{Black: true, ExtraChannels: 1, Frames: 1}},
		// ICC profiles of Lab and XYZ: libjxl records the color space as
		// unknown.
		{"lab-lossless-icc.jxl", JXLHeader{ColorSpace: JXLColorSpaceUnknown, Frames: 1}},
		{"xyz-lossless-icc.jxl", JXLHeader{ColorSpace: JXLColorSpaceUnknown, Frames: 1}},
		{"lab-vardct-icc.jxl", JXLHeader{ColorSpace: JXLColorSpaceUnknown, Frames: 1, SingleVarDCT: true}},
		{"jpeg-420.jxl", recompressed(shift420)},
		{"jpeg-422.jxl", recompressed(shift422)},
		{"jpeg-440.jxl", recompressed(shift440)},
		{"jpeg-444.jxl", recompressed([3][2]uint8{})},
		{"jpeg-420-nojbrd.jxl", recompressed(shift420)},
		// libjxl recompresses a grayscale JPEG with do_YCbCr set.
		{"jpeg-gray.jxl", JXLHeader{ColorSpace: JXLColorSpaceGray, Frames: 1, YCbCrFrames: 1, SingleVarDCT: true}},
		{"jpeg-rgb.jxl", oneVarDCT}, // an Adobe marker with transform 0
	} {
		data := colorVector(t, c.name)
		got, err := ReadJXLHeader(data)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		c.want.End = codestreamLen(t, data)
		if got := withoutFrames(got); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

// TestReadJXLHeaderOtherFiles: the frames of every other JPEG XL file in
// the repository end where its codestream ends; DICOM's odd-length pad
// byte is left over.
func TestReadJXLHeaderOtherFiles(t *testing.T) {
	var files []string
	for _, pattern := range []string{
		filepath.Join("testdata", "jxl", "*.jxl"),
		filepath.Join("..", "..", "decoder", "jpegxl", "testdata", "*.jxl"),
		filepath.Join("..", "..", "decoder", "jpegxl", "testdata", "*", "*.jxl"),
	} {
		m, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	if len(files) < 40 {
		t.Fatalf("found %d JPEG XL files", len(files))
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		n := codestreamLen(t, data)
		for _, pad := range []int{0, 1} {
			h, err := ReadJXLHeader(append(data[:len(data):len(data)], make([]byte, pad)...))
			if err != nil || h.End != n {
				t.Errorf("%s (+%d bytes): end %d of %d, %v", f, pad, h.End, n, err)
			}
		}
	}
}

// TestReadJXLHeaderContainer: a codestream split across jxlp boxes reads
// as it does bare.
func TestReadJXLHeaderContainer(t *testing.T) {
	bare := colorVector(t, "jpeg-420-nojbrd.jxl")
	if string(bare[:2]) != string(jxlSignature) {
		t.Fatal("not a bare codestream")
	}
	want, err := ReadJXLHeader(bare)
	if err != nil {
		t.Fatal(err)
	}
	cut1, cut2 := 7, len(bare)/2
	data := boxesOf(box("ftyp", []byte("jxl \x00\x00\x00\x00jxl ")),
		box("jxlp", jxlp(0, false, bare[:cut1])),
		box("jxlp", jxlp(1, false, bare[cut1:cut2])),
		box("jxlp", jxlp(2, true, bare[cut2:])))
	got, err := ReadJXLHeader(data)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("in jxlp boxes: %+v, %v; bare %+v", got, err, want)
	}
	// What follows the last jxlp box isn't read: a damaged box, or another
	// jxlp box.
	for name, after := range map[string][]byte{
		"a damaged box": {0, 0, 0, 3, 'x', 'x', 'x', 'x'},
		"a jxlp box":    box("jxlp", jxlp(3, true, bare)),
	} {
		got, err := ReadJXLHeader(append(slices.Clone(data), after...))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("then %s: %+v, %v; bare %+v", name, got, err, want)
		}
	}
}

// TestReadJXLHeaderTruncated: no proper prefix of a codestream reads.
func TestReadJXLHeaderTruncated(t *testing.T) {
	for _, name := range []string{"cmyk.jxl", "layers-alpha.jxl", "animation.jxl", "jpeg-420-nojbrd.jxl", "rgb-vardct-progressive-dc.jxl",
		"xyb-icc.jxl", "rgb-lossless-icc.jxl", "rgb-vardct-group-order.jxl"} {
		data := colorVector(t, name)
		for n := 0; n < len(data); n++ {
			if h, err := ReadJXLHeader(data[:n]); err == nil {
				t.Errorf("%s cut to %d of %d bytes: read %+v", name, n, len(data), h)
				break
			}
		}
	}
	// Nor of a container whose jxlp boxes are out of order.
	for _, name := range []string{"jxlp-out-of-order.jxl", "jxlp-out-of-order-icc.jxl"} {
		data := frameVector(t, name)
		for n := 0; n < len(data); n++ {
			if h, err := ReadJXLHeader(data[:n]); err == nil {
				t.Errorf("%s cut to %d of %d bytes: read %+v", name, n, len(data), h)
				break
			}
		}
	}
}

// TestReadJXLHeaderBuilt: a codestream written field by field, with a
// preview frame and an extension, which libjxl's encoder doesn't write.
func TestReadJXLHeaderBuilt(t *testing.T) {
	data := builtWithPreview(false)
	h, err := ReadJXLHeader(data)
	want := JXLHeader{Frames: 2, SingleVarDCT: true, End: len(data)}
	if err != nil || !reflect.DeepEqual(withoutFrames(h), want) {
		t.Fatalf("got %+v, %v; want %+v", h, err, want)
	}
	// libjxl refuses a preview that isn't a regular frame.
	if h, err := ReadJXLHeader(builtWithPreview(true)); err == nil {
		t.Errorf("a reference-only preview: read %+v", h)
	}
}

// builtWithPreview is an 8×8 image whose 264×264 preview is a regular
// frame, or a reference-only one.
func builtWithPreview(referenceOnly bool) []byte {
	var w jxlBits
	// SizeHeader: small, 8 high, ratio 1 (square).
	w.put(1, 1)
	w.put(0, 5)
	w.put(1, 3)
	// ImageMetadata.
	w.put(0, 1)  // not all_default
	w.put(1, 1)  // extra_fields
	w.put(0, 3)  // orientation 1
	w.put(0, 1)  // no intrinsic size
	w.put(1, 1)  // have_preview
	w.put(1, 1)  // preview div8
	w.put(3, 2)  // ysize_div8 BitsOffset(9, 33)
	w.put(0, 9)  //   = 33: 264 high
	w.put(1, 3)  // ratio 1
	w.put(0, 1)  // no animation
	w.put(0, 1)  // integer samples
	w.put(0, 2)  // 8 bits
	w.put(1, 1)  // modular_16_bit_buffer_sufficient
	w.put(0, 2)  // no extra channels
	w.put(0, 1)  // not XYB
	w.put(1, 1)  // color encoding all_default (sRGB)
	w.put(1, 1)  // tone mapping all_default
	w.put(1, 2)  // extensions: U64 selector 1, 1 + 4 bits
	w.put(0, 4)  //   = 1: extension 0
	w.put(1, 2)  // its size: U64 selector 1
	w.put(12, 4) //   = 13 bits
	w.put(0x1ABC, 13)
	w.put(1, 1) // CustomTransformData all_default
	w.align()
	frame := func(sections ...int) {
		w.put(1, 1) // FrameHeader all_default: regular, VarDCT, last
		w.put(0, 1) // TOC not permuted
		w.align()
		for _, n := range sections {
			w.put(0, 2) // Bits(10)
			w.put(uint64(n), 10)
		}
		w.align()
		for _, n := range sections {
			for range n {
				w.put(0x5A, 8)
			}
		}
	}
	if referenceOnly {
		w.put(0, 1) // FrameHeader not all_default
		w.put(2, 2) // frame_type Val(2): reference-only
		w.put(0, 64)
		w.align()
	}
	// The preview has 2×2 groups of 256 and one DC group: the DC global,
	// DC group, AC global and four AC group sections.
	frame(1, 2, 3, 1, 2, 3, 4)
	frame(5) // the 8×8 frame: one section
	return append([]byte{0xFF, 0x0A}, w.b...)
}

// TestReadJXLHeaderFrames: each frame's type, size and crop, on files
// whose frames are known from how they were made. Of the flags, only
// those these files are known to have or lack are compared (noise,
// patches, splines, an LF frame).
func TestReadJXLHeaderFrames(t *testing.T) {
	const known = JXLFlagNoise | JXLFlagPatches | JXLFlagSplines | JXLFlagUseLFFrame
	full := func(x, y uint64, last bool) JXLFrame {
		return JXLFrame{Upsampling: 1, IsLast: last, XSize: x, YSize: y, CodedXSize: x, CodedYSize: y}
	}
	lf := func(level uint8, x, y uint64) JXLFrame {
		return JXLFrame{Type: JXLFrameLF, LFLevel: level, Upsampling: 1, XSize: x, YSize: y, CodedXSize: x, CodedYSize: y}
	}
	fromLF := func(f JXLFrame) JXLFrame {
		f.Flags = JXLFlagUseLFFrame
		return f
	}
	main := full(300, 264, true)
	for _, c := range []struct {
		name string
		data []byte
		x, y uint64
		want []JXLFrame
	}{
		{"xyb.jxl", nil, 300, 264, []JXLFrame{main}},
		// The LF frames are 1/8 and 1/64 of the image, rounded up.
		{"rgb-vardct-progressive-dc.jxl", nil, 300, 264, []JXLFrame{lf(1, 38, 33), fromLF(main)}},
		{"rgb-vardct-progressive-dc2.jxl", nil, 300, 264, []JXLFrame{lf(2, 5, 5), fromLF(lf(1, 38, 33)), fromLF(main)}},
		{"rgb-vardct-resampling2.jxl", nil, 300, 264, []JXLFrame{{Upsampling: 2, IsLast: true, XSize: 300, YSize: 264, CodedXSize: 150, CodedYSize: 132}}},
		{"animation.jxl", nil, 64, 48, []JXLFrame{full(64, 48, false), full(64, 48, false), full(64, 48, true)}},
		// The second layer is 40×30 at (10, 12).
		{"layers-alpha.jxl", nil, 64, 48, []JXLFrame{full(64, 48, false),
			{Upsampling: 1, Cropped: true, IsLast: true, X0: 10, Y0: 12, XSize: 40, YSize: 30, CodedXSize: 40, CodedYSize: 30}}},
		// The preview is 264×264, the image 8×8.
		{"built with a preview", builtWithPreview(false), 8, 8, []JXLFrame{
			{Upsampling: 1, Preview: true, IsLast: true, XSize: 264, YSize: 264, CodedXSize: 264, CodedYSize: 264}, full(8, 8, true)}},
	} {
		data := c.data
		if data == nil {
			data = colorVector(t, c.name)
		}
		h, err := ReadJXLHeader(data)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got := slices.Clone(h.FrameInfo)
		for i := range got {
			got[i].Flags &= known
		}
		if h.XSize != c.x || h.YSize != c.y || h.Frames != len(c.want) || !slices.Equal(got, c.want) {
			t.Errorf("%s: %d×%d, %d frames:\n got %+v\nwant %+v", c.name, h.XSize, h.YSize, h.Frames, got, c.want)
		}
	}
}

// TestReadJXLHeaderFrameInfoCap: FrameInfo keeps the first
// MaxJXLFrameInfo frames, and Frames counts them all.
func TestReadJXLHeaderFrameInfoCap(t *testing.T) {
	for _, n := range []int{1, MaxJXLFrameInfo, MaxJXLFrameInfo + 1, 3 * MaxJXLFrameInfo} {
		data := builtFrames(n)
		h, err := ReadJXLHeader(data)
		if err != nil || h.End != len(data) || h.Frames != n || len(h.FrameInfo) != min(n, MaxJXLFrameInfo) {
			t.Errorf("%d frames: %d read, %d described, end %d of %d, %v", n, h.Frames, len(h.FrameInfo), h.End, len(data), err)
			continue
		}
		for i, f := range h.FrameInfo {
			if want := (JXLFrame{Upsampling: 1, IsLast: i == n-1, XSize: 8, YSize: 8, CodedXSize: 8, CodedYSize: 8}); f != want {
				t.Errorf("%d frames: frame %d is %+v, want %+v", n, i, f, want)
				break
			}
		}
	}
}

// TestReadJXLHeaderOverFrames: what JXLHeader reports over every frame
// counts the frames past MaxJXLFrameInfo too, and names the first frame of
// each kind.
func TestReadJXLHeaderOverFrames(t *testing.T) {
	frames := make([]builtFrame, 3*MaxJXLFrameInfo)
	frames[MaxJXLFrameInfo+10].flags = JXLFlagSplines | JXLFlagNoise
	frames[MaxJXLFrameInfo+20].flags = JXLFlagSplines // not the first
	frames[MaxJXLFrameInfo+30] = builtFrame{x: 16, y: 17}
	frames[MaxJXLFrameInfo+40] = builtFrame{refOnly: true, x: 16, y: 16}
	frames[MaxJXLFrameInfo+50] = builtFrame{x: 17, y: 16} // as large: not the first
	data := builtFrameList(frames)
	h, err := ReadJXLHeader(data)
	if err != nil || h.End != len(data) || h.Frames != len(frames) || len(h.FrameInfo) != MaxJXLFrameInfo {
		t.Fatalf("%d frames, %d described, end %d of %d, %v", h.Frames, len(h.FrameInfo), h.End, len(data), err)
	}
	full := JXLFrame{Upsampling: 1, XSize: 8, YSize: 8, CodedXSize: 8, CodedYSize: 8}
	splines := full
	splines.Flags = JXLFlagSplines | JXLFlagNoise
	largest := JXLFrame{Upsampling: 1, Cropped: true, XSize: 16, YSize: 17, CodedXSize: 16, CodedYSize: 17}
	if h.FrameFlags != JXLFlagSplines|JXLFlagNoise ||
		h.SplinesFrameIndex != MaxJXLFrameInfo+10 || h.SplinesFrame != splines ||
		h.LargestFrameIndex != MaxJXLFrameInfo+30 || h.LargestFrame != largest || h.LargestFrameArea != 16*17 {
		t.Errorf("flags %#x, splines frame %d %+v, largest frame %d %+v of %d px",
			h.FrameFlags, h.SplinesFrameIndex, h.SplinesFrame, h.LargestFrameIndex, h.LargestFrame, h.LargestFrameArea)
	}
	if f := h.FrameInfo[MaxJXLFrameInfo-1]; f != full {
		t.Errorf("frame %d: %+v", MaxJXLFrameInfo-1, f)
	}

	// One frame: it is the largest; no splines.
	h, err = ReadJXLHeader(builtFrames(1))
	full.IsLast = true
	if err != nil || h.FrameFlags != 0 || h.SplinesFrameIndex != 0 || h.SplinesFrame != (JXLFrame{}) ||
		h.LargestFrameIndex != 0 || h.LargestFrame != full || h.LargestFrameArea != 64 {
		t.Errorf("one frame: %+v, %v", h, err)
	}
	// A preview larger than the image: the largest frame, index 0.
	h, err = ReadJXLHeader(builtWithPreview(false))
	if err != nil || h.LargestFrameIndex != 0 || !h.LargestFrame.Preview || h.LargestFrameArea != 264*264 {
		t.Errorf("preview: largest frame %d %+v of %d px, %v", h.LargestFrameIndex, h.LargestFrame, h.LargestFrameArea, err)
	}
	// After an error, only the image fields.
	if h, err := ReadJXLHeader(data[:len(data)-1]); err == nil || !reflect.DeepEqual(h, JXLHeader{XYB: true, XSize: 8, YSize: 8}) {
		t.Errorf("truncated: %+v, %v", h, err)
	}
}

// builtFrame is a frame of builtFrameList: regular unless refOnly, with its
// flags, and its own size when x is not 0, at least the image's.
type builtFrame struct {
	refOnly bool
	flags   uint64
	x, y    uint64
}

// builtFrameList is an 8×8 XYB image of the frames given, each modular in
// groups of 1024, so of one TOC entry, of one byte. The last must be
// regular; it is marked last.
func builtFrameList(frames []builtFrame) []byte {
	var w jxlBits
	w.put(1, 1) // SizeHeader small
	w.put(0, 5) // 8 high
	w.put(1, 3) // ratio 1
	w.put(1, 1) // ImageMetadata all_default: XYB
	w.put(1, 1) // CustomTransformData all_default
	w.align()
	bit := func(b bool) uint64 {
		if b {
			return 1
		}
		return 0
	}
	dim := func(v uint64) { // U32(Bits(8), BitsOffset(11, 256), ...)
		if v < 256 {
			w.put(0, 2)
			w.put(v, 8)
		} else {
			w.put(1, 2)
			w.put(v-256, 11)
		}
	}
	for i, f := range frames {
		last := i == len(frames)-1
		w.put(0, 1) // FrameHeader not all_default
		if f.refOnly {
			w.put(2, 2) // reference-only
		} else {
			w.put(0, 2) // regular
		}
		w.put(1, 1) // modular
		putU64(&w, f.flags)
		w.put(0, 2) // upsampling 1
		w.put(3, 2) // group_size_shift 3: groups of 1024
		if !f.refOnly {
			w.put(0, 2) // one pass
		}
		w.put(bit(f.x != 0), 1) // custom_size_or_origin
		if f.x != 0 {
			if !f.refOnly {
				dim(0) // x0
				dim(0) // y0
			}
			dim(f.x)
			dim(f.y)
		}
		if !f.refOnly {
			w.put(0, 2) // blend mode replace, the whole image: no source
			w.put(bit(last), 1)
		}
		if !last {
			w.put(0, 2) // save_as_reference 0
			// save_before_color_transform; a reference-only frame smaller
			// than the image must set it.
			w.put(bit(f.refOnly), 1)
		}
		w.put(0, 2) // no name
		w.put(1, 1) // LoopFilter all_default
		w.put(0, 2) // no extensions
		w.put(0, 1) // TOC not permuted
		w.align()
		w.put(0, 2) // one entry of 1 byte
		w.put(1, 10)
		w.align()
		w.put(0x5A, 8)
	}
	return append([]byte{0xFF, 0x0A}, w.b...)
}

// builtFrames is an 8×8 XYB image of n regular VarDCT frames of one byte,
// the last one marked last.
func builtFrames(n int) []byte {
	var w jxlBits
	w.put(1, 1) // SizeHeader small
	w.put(0, 5) // 8 high
	w.put(1, 3) // ratio 1
	w.put(1, 1) // ImageMetadata all_default: XYB
	w.put(1, 1) // CustomTransformData all_default
	w.align()
	for i := range n {
		if i == n-1 {
			w.put(1, 1) // FrameHeader all_default: regular, VarDCT, last
		} else {
			w.put(0, 1) // FrameHeader not all_default
			w.put(0, 2) // regular
			w.put(0, 1) // VarDCT
			w.put(0, 2) // no flags
			w.put(0, 2) // upsampling 1
			w.put(0, 3) // x_qm_scale
			w.put(0, 3) // b_qm_scale
			w.put(0, 2) // one pass
			w.put(0, 1) // no custom size or origin
			w.put(0, 2) // blend mode replace
			w.put(0, 1) // not last
			w.put(0, 2) // save_as_reference 0
			w.put(0, 1) // save_before_color_transform
			w.put(0, 2) // no name
			w.put(1, 1) // LoopFilter all_default
			w.put(0, 2) // no extensions
		}
		w.put(0, 1) // TOC not permuted
		w.align()
		w.put(0, 2) // one entry of 1 byte
		w.put(1, 10)
		w.align()
		w.put(0x5A, 8)
	}
	return append([]byte{0xFF, 0x0A}, w.b...)
}

func (w *jxlBits) align() {
	for w.n%8 != 0 {
		w.put(0, 1)
	}
}

// TestReadJXLHeaderXYBColorSpace: a color encoding whose color space is
// XYB, without xyb_encoded (the review of #181), is reported as such: the
// channels are XYB values, not RGB.
func TestReadJXLHeaderXYBColorSpace(t *testing.T) {
	var w jxlBits
	w.put(1, 1) // SizeHeader small
	w.put(0, 5) // 8 high
	w.put(1, 3) // ratio 1
	w.put(0, 1) // ImageMetadata not all_default
	w.put(0, 1) // no extra_fields
	w.put(0, 1) // integer samples
	w.put(0, 2) // 8 bits
	w.put(1, 1) // modular_16_bit_buffer_sufficient
	w.put(0, 2) // no extra channels
	w.put(0, 1) // not xyb_encoded
	w.put(0, 1) // ColorEncoding not all_default
	w.put(0, 1) // no ICC profile
	w.put(2, 2) // color space: enum selector 2, BitsOffset(4, 2)
	w.put(0, 4) //   = 2: XYB (no white point, primaries or transfer function)
	w.put(0, 2) // rendering intent 0: perceptual
	w.put(0, 2) // no extensions
	w.put(1, 1) // CustomTransformData all_default
	w.align()
	w.put(1, 1) // FrameHeader all_default
	w.put(0, 1) // TOC not permuted
	w.align()
	w.put(0, 2) // one entry: Bits(10)
	w.put(3, 10)
	w.align()
	w.put(0x5A5A5A, 24)
	data := append([]byte{0xFF, 0x0A}, w.b...)
	h, err := ReadJXLHeader(data)
	want := JXLHeader{ColorSpace: JXLColorSpaceXYB, Frames: 1, SingleVarDCT: true, End: len(data)}
	if err != nil || !reflect.DeepEqual(withoutFrames(h), want) {
		t.Errorf("got %+v, %v; want %+v", h, err, want)
	}
}

// iccCodestream is an 8×8 RGB image whose color encoding wants an ICC
// profile, with the ICC stream stream writes, then one frame of 3 bytes.
func iccCodestream(stream func(w *jxlBits)) []byte {
	var w jxlBits
	w.put(1, 1) // SizeHeader small
	w.put(0, 5) // 8 high
	w.put(1, 3) // ratio 1
	w.put(0, 1) // ImageMetadata not all_default
	w.put(0, 1) // no extra_fields
	w.put(0, 1) // integer samples
	w.put(0, 2) // 8 bits
	w.put(1, 1) // modular_16_bit_buffer_sufficient
	w.put(0, 2) // no extra channels
	w.put(0, 1) // not xyb_encoded
	w.put(0, 1) // ColorEncoding not all_default
	w.put(1, 1) // want_icc
	w.put(0, 2) // color space RGB
	w.put(0, 2) // no extensions
	w.put(1, 1) // CustomTransformData all_default
	stream(&w)
	w.align()
	w.put(1, 1) // FrameHeader all_default
	w.put(0, 1) // TOC not permuted
	w.align()
	w.put(0, 2) // one entry of 3 bytes
	w.put(3, 10)
	w.align()
	w.put(0x5A5A5A, 24)
	return append([]byte{0xFF, 0x0A}, w.b...)
}

// iccZeros writes an ICC stream of n zero bytes: one cluster, whose prefix
// code has one symbol, which takes no bits.
func iccZeros(n uint64) func(*jxlBits) {
	return func(w *jxlBits) {
		putU64(w, n)
		w.put(0, 1) // no LZ77
		w.put(1, 1) // a simple context map, 0 bits per context
		w.put(0, 2)
		w.put(1, 1)  // prefix codes
		w.put(15, 4) // tokens are values
		putVarLen16(w, 0)
	}
}

// iccCopies writes an ICC stream of encSize bytes: 1 (the profile's
// size), 0 (the commands' size), then an LZ77 copy of zeros, which costs
// no bits.
func iccCopies(encSize uint64) func(*jxlBits) {
	return func(w *jxlBits) {
		putU64(w, encSize)
		w.put(1, 1) // LZ77, minimum symbol 224, minimum length 3
		w.put(0, 4)
		w.put(0, 4)  // lengths: hybrid uint of split exponent 0
		w.put(1, 1)  // a simple context map, 0 bits per context
		w.put(0, 2)  //   (the distance's too)
		w.put(1, 1)  // prefix codes
		w.put(15, 4) // tokens are values
		putVarLen16(w, 241)
		code := putSimpleCode(w, 242, 0, 1, 241)
		code.put(w, 1)
		code.put(w, 0)
		code.put(w, 241) // length token 17: 2^16 + 16 raw bits, plus 3
		w.put(0, 16)
		code.put(w, 0) // distance 0 + 1
	}
}

// iccCommands writes an ICC stream of 2000 bytes: the profile's size 1,
// the commands' size csize (128 to 16383), then zeros.
func iccCommands(csize int) func(*jxlBits) {
	return func(w *jxlBits) {
		putU64(w, 2000)
		w.put(0, 1) // no LZ77
		w.put(1, 1) // a simple context map, 0 bits per context
		w.put(0, 2)
		w.put(1, 1)
		w.put(15, 4)
		putVarLen16(w, 255)
		lo, hi := csize&0x7F|0x80, csize>>7
		code := putSimpleCode(w, 256, 0, 1, lo, hi)
		for _, b := range []int{1, lo, hi} {
			code.put(w, b)
		}
		for range 2000 - 3 {
			code.put(w, 0)
		}
	}
}

// TestReadJXLHeaderICC: an embedded ICC profile's stream is read to its
// end, and refused where libjxl's ICCReader refuses it.
func TestReadJXLHeaderICC(t *testing.T) {
	for _, x := range []struct {
		name    string
		stream  func(*jxlBits)
		refusal string // a part of the error, or "" to read
	}{
		{"5 zeros", iccZeros(5), ""},
		// A stream at most 64 KiB larger than the profile it decodes to.
		{"64 KiB of zeros", iccZeros(65536), ""},
		{"64 KiB and 1 of zeros", iccZeros(65537), "encoded in"},
		{"2^28 + 1 encoded bytes", iccZeros(1<<28 + 1), "encoded bytes"},
		// At most 256 symbols a byte, checked every 64 Ki symbols.
		{"64 KiB copied", iccCopies(65536), ""},
		{"64 KiB and 1 copied", iccCopies(65537), "65536 symbols in"},
		// The commands fit the first 1024 bytes.
		{"commands of 1000 bytes", iccCommands(1000), ""},
		{"commands of 1100 bytes", iccCommands(1100), "commands size"},
	} {
		data := iccCodestream(x.stream)
		h, err := ReadJXLHeader(data)
		if x.refusal != "" {
			if err == nil || !strings.Contains(err.Error(), x.refusal) {
				t.Errorf("%s: %+v, %v; want an error with %q", x.name, h, err, x.refusal)
			}
			continue
		}
		if want := (JXLHeader{Frames: 1, SingleVarDCT: true, End: len(data)}); err != nil || !reflect.DeepEqual(withoutFrames(h), want) {
			t.Errorf("%s: %+v, %v; want %+v", x.name, h, err, want)
		}
	}
}

// putFlatANS writes the rest of a stream's histograms after its context
// map, for one cluster: ANS of 32 slots with literal tokens, the flat
// histogram of 4 symbols. It returns the histogram's alias table.
func putFlatANS(t testing.TB, w *jxlBits) []aliasEntry {
	w.put(0, 1) // ANS
	w.put(0, 2) // log alpha size 5
	w.put(5, 3) // hybrid uint split at the alphabet
	w.put(0, 1) // not simple
	w.put(1, 1) // flat
	putVarLen8(w, 3)
	return aliasTable(t, flat(4), 5)
}

// iccANS writes an ICC stream of the bytes given, ANS-coded, with its
// state flipped in one bit when corrupt.
func iccANS(t testing.TB, bytes []uint32, corrupt bool) func(*jxlBits) {
	return func(w *jxlBits) {
		putU64(w, uint64(len(bytes)))
		w.put(0, 1) // no LZ77
		w.put(1, 1) // a simple context map, 0 bits per context
		w.put(0, 2)
		table := putFlatANS(t, w)
		state, chunks := ansEncode(table, 5, bytes)
		if corrupt {
			state ^= 1 << 19
		}
		putANSStream(w, state, chunks)
	}
}

// TestReadJXLHeaderICCANS: an ANS-coded ICC stream must end in its
// initial state.
func TestReadJXLHeaderICCANS(t *testing.T) {
	bytes := []uint32{3, 1, 0, 2, 2, 3, 0, 1, 1}
	data := iccCodestream(iccANS(t, bytes, false))
	if h, err := ReadJXLHeader(data); err != nil || h.End != len(data) {
		t.Errorf("%+v, %v", h, err)
	}
	if h, err := ReadJXLHeader(iccCodestream(iccANS(t, bytes, true))); err == nil || !strings.Contains(err.Error(), "ANS state") {
		t.Errorf("a corrupt stream: %+v, %v", h, err)
	}
}

// TestReadJXLHeaderICCContexts: an ICC stream whose context map gives two
// contexts their own clusters, each with its own prefix code. Past byte
// 128, a byte after 97 then 0 ('a', then a 0) has context 17, cluster 1;
// after 0 then 97, context 3, cluster 0. The bytes alternate, 0 first, so
// reading any byte with the other cluster's code loses the stream.
func TestReadJXLHeaderICCContexts(t *testing.T) {
	data := iccCodestream(iccAlternating(200))
	if h, err := ReadJXLHeader(data); err != nil || h.End != len(data) || h.Frames != 1 {
		t.Errorf("%+v, %v", h, err)
	}
}

// iccAlternating writes TestReadJXLHeaderICCContexts's stream of n bytes,
// 0 and 97 in turn.
func iccAlternating(n int) func(*jxlBits) {
	return func(w *jxlBits) {
		putU64(w, uint64(n))
		w.put(0, 1) // no LZ77
		w.put(1, 1) // a simple context map, 1 bit per context
		w.put(1, 2)
		for ctx := range iccContexts {
			w.put(map[bool]uint64{true: 1}[ctx == 17], 1)
		}
		w.put(1, 1) // prefix codes
		w.put(15, 4)
		w.put(15, 4)
		putVarLen16(w, 97)
		putVarLen16(w, 97)
		codes := []prefixCode{
			putSimpleCode(w, 98, 0, 97),    // 0: 1 bit, 0; 97: 1 bit, 1
			putSimpleCode(w, 98, 97, 0, 5), // 97: 1 bit, 0; 0: 2 bits, 1 0
		}
		// The preamble: a profile of 0 bytes, 97 bytes of commands.
		for i := range n {
			b := []int{0, 97}[i%2]
			cluster := 0
			if i > 128 && i%2 == 0 {
				cluster = 1
			}
			codes[cluster].put(w, b)
		}
	}
}

// TestReadJXLHeaderICCCheck: ReadJXLHeaderCheckICC's check sees the image
// fields and an embedded ICC profile's encoded size before its stream is
// read, and its error ends the walk.
func TestReadJXLHeaderICCCheck(t *testing.T) {
	stop := errors.New("over budget")
	var sizes []uint64
	var images []JXLHeader
	check := func(image JXLHeader, encSize uint64) error {
		sizes, images = append(sizes, encSize), append(images, image)
		return stop
	}
	// The stream after enc_size is cut off: only the check can end it
	// without an error of its own.
	data := iccCodestream(func(b *jxlBits) { putU64(b, 1<<28) })
	data = data[:len(data)-5]
	// The image fields are read: an 8×8 RGB image.
	image := JXLHeader{XSize: 8, YSize: 8}
	if h, err := ReadJXLHeaderCheckICC(data, check); !errors.Is(err, stop) || !reflect.DeepEqual(h, image) ||
		!slices.Equal(sizes, []uint64{1 << 28}) || !reflect.DeepEqual(images, []JXLHeader{image}) {
		t.Errorf("%+v, %v, sizes %v, images %+v", h, err, sizes, images)
	}
	// On a file of libjxl's: called once, and the walk goes on without an
	// error.
	sizes, images = nil, nil
	data = colorVector(t, "xyb-icc.jxl")
	h, err := ReadJXLHeaderCheckICC(data, func(image JXLHeader, encSize uint64) error {
		sizes, images = append(sizes, encSize), append(images, image)
		return nil
	})
	if err != nil || h.End != len(data) || len(sizes) != 1 || sizes[0] == 0 || sizes[0] > uint64(len(data))*8 {
		t.Errorf("xyb-icc.jxl: %+v, %v, sizes %v", h, err, sizes)
	}
	if want := (JXLHeader{XYB: true, XSize: h.XSize, YSize: h.YSize}); h.XSize == 0 || !reflect.DeepEqual(images, []JXLHeader{want}) {
		t.Errorf("xyb-icc.jxl: the check saw %+v, want %+v", images, want)
	}
	sizes = nil
	if h, err := ReadJXLHeaderCheckICC(data, check); !errors.Is(err, stop) || !h.XYB || h.Frames != 0 {
		t.Errorf("xyb-icc.jxl, stopped: %+v, %v", h, err)
	}
}

// TestReadJXLHeaderICCStream: ReadJXLHeaderICC returns the ICC stream's
// bytes as they were coded, short (the preamble only) or long, prefix- or
// ANS-coded, and the header ReadJXLHeader returns; nothing for a stream it
// refuses, or for no embedded profile.
func TestReadJXLHeaderICCStream(t *testing.T) {
	repeat := func(b byte, n int) []byte { return slices.Repeat([]byte{b}, n) }
	lo, hi := byte(1000&0x7F|0x80), byte(1000>>7)
	alternating := make([]byte, 200)
	for i := range alternating {
		alternating[i] = []byte{0, 97}[i%2]
	}
	ans := []uint32{3, 1, 0, 2, 2, 3, 0, 1, 1}
	for _, x := range []struct {
		name string
		data []byte
		want []byte // nil: no stream
	}{
		{"5 zeros", iccCodestream(iccZeros(5)), repeat(0, 5)},
		{"64 KiB copied", iccCodestream(iccCopies(65536)), append([]byte{1, 0}, repeat(0, 65534)...)},
		{"commands of 1000 bytes", iccCodestream(iccCommands(1000)), append([]byte{1, lo, hi}, repeat(0, 1997)...)},
		{"two clusters", iccCodestream(iccAlternating(200)), alternating},
		{"ANS", iccCodestream(iccANS(t, ans, false)), []byte{3, 1, 0, 2, 2, 3, 0, 1, 1}},
		{"ANS, corrupt", iccCodestream(iccANS(t, ans, true)), nil},
		{"64 KiB and 1 of zeros", iccCodestream(iccZeros(65537)), nil},
		{"64 KiB and 1 copied", iccCodestream(iccCopies(65537)), nil},
		{"no profile", colorVector(t, "xyb.jxl"), nil},
	} {
		var stream []byte
		h, err := ReadJXLHeaderICC(x.data, nil, &stream)
		wantH, wantErr := ReadJXLHeader(x.data)
		if !reflect.DeepEqual(h, wantH) || (err == nil) != (wantErr == nil) {
			t.Errorf("%s: %+v, %v; ReadJXLHeader %+v, %v", x.name, h, err, wantH, wantErr)
		}
		if (stream == nil) != (x.want == nil) || !slices.Equal(stream, x.want) {
			t.Errorf("%s: a stream of %d bytes, want %d", x.name, len(stream), len(x.want))
		}
	}
}

// permutedCodestream is a 300×264 XYB image of one frame of 2×2 groups,
// so 7 TOC entries, stored permuted: end entries move, with Lehmer codes
// lehmer, coded with a simple prefix code over symbols.
func permutedCodestream(end int, lehmer []int, symbols ...int) []byte {
	var w jxlBits
	w.put(0, 1) // SizeHeader not small
	w.put(0, 2) // height: 9 bits, plus 1
	w.put(263, 9)
	w.put(0, 3) // ratio 0: a width follows
	w.put(0, 2)
	w.put(299, 9)
	w.put(1, 1) // ImageMetadata all_default: XYB
	w.put(1, 1) // CustomTransformData all_default
	w.align()
	w.put(1, 1) // FrameHeader all_default
	w.put(1, 1) // TOC permuted
	w.put(0, 1) // no LZ77
	w.put(1, 1) // a simple context map of 8 contexts, 0 bits each
	w.put(0, 2)
	w.put(1, 1)  // prefix codes
	w.put(15, 4) // tokens are values
	alphabet := max(slices.Max(symbols)+1, 2)
	putVarLen16(&w, alphabet-1)
	code := putSimpleCode(&w, alphabet, symbols...)
	code.put(&w, end)
	for _, l := range lehmer {
		code.put(&w, l)
	}
	w.align()
	sizes := []int{1, 2, 3, 4, 5, 6, 7}
	for _, n := range sizes {
		w.put(0, 2) // Bits(10)
		w.put(uint64(n), 10)
	}
	w.align()
	for _, n := range sizes {
		for range n {
			w.put(0xA5, 8)
		}
	}
	return append([]byte{0xFF, 0x0A}, w.b...)
}

// permutedCodestreamANS is permutedCodestream with the permutation
// ANS-coded over symbols 0 to 3, its state flipped in one bit when
// corrupt. Whatever it decodes to passes the Lehmer checks, so only the
// final state can refuse it.
func permutedCodestreamANS(t testing.TB, symbols []uint32, corrupt bool) []byte {
	var w jxlBits
	w.put(0, 1) // SizeHeader not small: 300×264
	w.put(0, 2)
	w.put(263, 9)
	w.put(0, 3)
	w.put(0, 2)
	w.put(299, 9)
	w.put(1, 1) // ImageMetadata all_default: XYB
	w.put(1, 1) // CustomTransformData all_default
	w.align()
	w.put(1, 1) // FrameHeader all_default
	w.put(1, 1) // TOC permuted
	w.put(0, 1) // no LZ77
	w.put(1, 1) // a simple context map of 8 contexts, 0 bits each
	w.put(0, 2)
	table := putFlatANS(t, &w)
	state, chunks := ansEncode(table, 5, symbols)
	if corrupt {
		state ^= 1 << 19
	}
	putANSStream(&w, state, chunks)
	w.align()
	for n := 1; n <= 7; n++ {
		w.put(0, 2)
		w.put(uint64(n), 10)
	}
	w.align()
	for n := 1; n <= 7; n++ {
		for range n {
			w.put(0xA5, 8)
		}
	}
	return append([]byte{0xFF, 0x0A}, w.b...)
}

// TestReadJXLHeaderPermutedTOC: a permuted table of contents is read past
// its permutation, whose Lehmer codes are checked as libjxl checks them.
func TestReadJXLHeaderPermutedTOC(t *testing.T) {
	for _, x := range []struct {
		name    string
		data    []byte
		refusal string // a part of the error, or "" to read
	}{
		{"entries 0 to 2 moved", permutedCodestream(3, []int{2, 0, 1}, 0, 1, 2, 3), ""},
		{"none moved", permutedCodestream(0, nil, 0), ""},
		{"all moved, in order", permutedCodestream(7, []int{0, 0, 0, 0, 0, 0, 0}, 7, 0), ""},
		{"Lehmer code 1 for the last entry", permutedCodestream(7, []int{0, 0, 0, 0, 0, 0, 1}, 7, 0, 1), "Lehmer code 1"},
		{"the largest Lehmer codes", permutedCodestream(1, []int{6}, 1, 6), ""},
		// The entries moved are checked first: past the last entry, any
		// Lehmer code would be refused too.
		{"8 of 7 moved", permutedCodestream(8, []int{0, 0, 0, 0, 0, 0, 0, 0}, 8, 0), "permutation of 8 of 7"},
		{"Lehmer code 7 of 7", permutedCodestream(1, []int{7}, 1, 7), "Lehmer code 7"},
		{"Lehmer code 5 for entry 2", permutedCodestream(3, []int{0, 0, 5}, 3, 0, 5), "Lehmer code 5"},
		{"ANS-coded", permutedCodestreamANS(t, []uint32{3, 2, 0, 1}, false), ""},
		{"ANS-coded, ending in another state", permutedCodestreamANS(t, []uint32{3, 2, 0, 1}, true), "ANS state"},
	} {
		h, err := ReadJXLHeader(x.data)
		if x.refusal != "" {
			if err == nil || !strings.Contains(err.Error(), x.refusal) {
				t.Errorf("%s: %+v, %v; want an error with %q", x.name, h, err, x.refusal)
			}
			continue
		}
		if want := (JXLHeader{XYB: true, Frames: 1, SingleVarDCT: true, End: len(x.data)}); err != nil || !reflect.DeepEqual(withoutFrames(h), want) {
			t.Errorf("%s: %+v, %v; want %+v", x.name, h, err, want)
		}
	}
}

// fuzzICCEncSize is the longest embedded ICC stream FuzzReadJXLHeader reads:
// its check refuses a longer one. The walk reads up to 2^28 symbols, 256
// a byte of input, which takes about 7 s at the ~26 ns a symbol measured
// for #161; 2^22 symbols take about 0.1 s.
const fuzzICCEncSize = 1 << 22

// fuzzWalkAlloc is the most FuzzReadJXLHeader lets a walk allocate besides
// joining a container's jxlp boxes, which copies the codestream: the
// costliest entropy codes TestReadJXLHeaderAllocation reads (an ICC stream
// of 42 full prefix codes that fills the LZ77 window, then 10 frames whose
// permuted tables of contents have 8 full codes each) allocated 9,881,544
// bytes, and a walk reuses its tables, so that doesn't grow with the
// input. 12 MiB is 27% more.
const fuzzWalkAlloc = 12 << 20

// errFuzzICC is FuzzReadJXLHeader's check's refusal.
var errFuzzICC = errors.New("an ICC stream longer than the fuzz target reads")

// imageFields is h's image fields, what ReadJXLHeaderCheckICC's check sees.
func imageFields(h JXLHeader) JXLHeader {
	return JXLHeader{XYB: h.XYB, ColorSpace: h.ColorSpace, Black: h.Black,
		XSize: h.XSize, YSize: h.YSize, ExtraChannels: h.ExtraChannels}
}

// FuzzReadJXLHeader: on any bytes, the walk neither panics nor reads past
// its input, allocates at most fuzzWalkAlloc besides joining jxlp boxes,
// which allocates at most the input's size (plus joinSlack), and returns what ReadJXLHeader does when ReadJXLHeaderCheckICC's check
// passes, and the check's error as it is, with the image fields, when it
// doesn't. An embedded ICC stream longer than fuzzICCEncSize is refused
// by the check, and then not read by ReadJXLHeader. Seeds: the #181 files
// of decoder/jpegxl/testdata/color, the frame corpus's files with an
// embedded ICC profile, a permuted table of contents or jxlp boxes out of
// order, and the costliest and ANS-coded streams the tests build.
func FuzzReadJXLHeader(f *testing.F) {
	for _, name := range []string{"xyb.jxl", "rgb-vardct-progressive-dc.jxl", "layers-alpha.jxl", "extra-channels.jxl",
		"animation.jxl", "jpeg-420.jxl", "rgb-lossless.jxl", "cmyk.jxl",
		"xyb-icc.jxl", "rgb-lossless-icc.jxl", "rgb-vardct-group-order.jxl", "lab-lossless-icc.jxl"} {
		f.Add(colorVector(f, name))
	}
	for _, name := range []string{"icc-gray-lossless.jxl", "icc-large-vardct.jxl", "icc-noisy-lossless.jxl",
		"icc-progressive-center.jxl", "progressive-ac-center.jxl", "qprogressive-ac-corner.jxl",
		"responsive-lossless-center.jxl", "jxlp-out-of-order.jxl", "jxlp-out-of-order-icc.jxl"} {
		f.Add(frameVector(f, name))
	}
	f.Add(worstCodestream(1, true))
	f.Add(worstCodestream(3, false))
	f.Add(permutedCodestreamANS(f, []uint32{3, 2, 0, 1}, false))
	f.Add(iccCodestream(iccANS(f, []uint32{3, 1, 0, 2, 2, 3, 0, 1, 1}, false)))
	f.Fuzz(func(t *testing.T, data []byte) {
		var join uint64
		if bytes.HasPrefix(data, jxlContainer) {
			join = testutil.AllocatedBytes(func() { jxlCodestream(data, -1) })
		}
		if join > uint64(len(data))+joinSlack {
			t.Errorf("joining jxlp boxes allocated %d bytes for %d bytes in", join, len(data))
		}
		var image JXLHeader
		checked := false
		check := func(img JXLHeader, encSize uint64) error {
			image, checked = img, true
			if encSize > fuzzICCEncSize {
				return errFuzzICC
			}
			return nil
		}
		var h JXLHeader
		var err error
		alloc := testutil.AllocatedBytes(func() { h, err = ReadJXLHeaderCheckICC(data, check) })
		if alloc > join+fuzzWalkAlloc {
			t.Errorf("the walk allocated %d bytes, %d of them joining jxlp boxes: more than %d besides", alloc, join, fuzzWalkAlloc)
		}
		if errors.Is(err, errFuzzICC) {
			if err != errFuzzICC || !checked || !reflect.DeepEqual(h, image) {
				t.Errorf("the check refused: %+v, %v; want the image fields %+v and the check's error as it is", h, err, image)
			}
			return
		}
		if checked && !reflect.DeepEqual(imageFields(h), image) {
			t.Errorf("the check saw the image fields %+v; the walk returns %+v", image, imageFields(h))
		}
		h2, err2 := ReadJXLHeader(data)
		if !reflect.DeepEqual(h, h2) || fmt.Sprint(err) != fmt.Sprint(err2) {
			t.Errorf("with a check that passes: %+v, %v; ReadJXLHeader: %+v, %v", h, err, h2, err2)
		}
		if err != nil {
			return
		}
		if cs, _ := jxlCodestream(data, -1); h.End > len(cs) || h.Frames < 1 || h.YCbCrFrames > h.Frames || (h.XYB && h.YCbCrFrames > 0) {
			t.Errorf("read %+v from %d codestream bytes", h, len(cs))
		}
		if len(h.FrameInfo) != min(h.Frames, MaxJXLFrameInfo) || h.LargestFrameIndex >= h.Frames || h.SplinesFrameIndex >= h.Frames ||
			h.LargestFrameArea != h.LargestFrame.XSize*h.LargestFrame.YSize ||
			(h.FrameFlags&JXLFlagSplines != 0) != (h.SplinesFrame.Flags&JXLFlagSplines != 0) {
			t.Errorf("inconsistent frames: %+v", h)
		}
		for _, fr := range h.FrameInfo {
			if fr.XSize*fr.YSize > h.LargestFrameArea || fr.Flags&^h.FrameFlags != 0 {
				t.Errorf("frame %+v isn't counted in %+v", fr, h)
			}
		}
	})
}
