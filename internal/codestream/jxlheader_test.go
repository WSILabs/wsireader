package codestream

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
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
		name   string
		want   JXLHeader
		unread bool // ErrJXLFramesUnread
	}{
		{"xyb.jxl", JXLHeader{XYB: true, Frames: 1, SingleVarDCT: true}, false},
		{"xyb-icc.jxl", JXLHeader{XYB: true}, true},
		{"rgb-vardct.jxl", oneVarDCT, false},
		{"rgb-vardct-2100x24.jxl", oneVarDCT, false}, // two DC groups
		{"rgb-vardct-progressive-ac.jxl", oneVarDCT, false},
		// A DC frame (Modular) before the VarDCT frame.
		{"rgb-vardct-progressive-dc.jxl", JXLHeader{Frames: 2}, false},
		// DC frames of levels 2 and 1.
		{"rgb-vardct-progressive-dc2.jxl", JXLHeader{Frames: 3}, false},
		{"rgb-vardct-filters.jxl", oneVarDCT, false}, // no Gaborish, 3 EPF iterations
		{"rgb-vardct-group-order.jxl", JXLHeader{}, true},
		{"rgb-vardct-resampling2.jxl", oneVarDCT, false},
		{"rgb-modular-lossy.jxl", one, false},
		{"rgb-modular-epf.jxl", one, false},
		{"rgb-lossless.jxl", one, false}, // intrinsic size, tone mapping
		// A custom white point and primaries, a gamma, the perceptual intent.
		{"rgb-lossless-custom-color.jxl", one, false},
		{"rgb-lossless-group128.jxl", one, false},
		{"rgb-lossless-group1024.jxl", one, false},
		{"rgb16-lossless.jxl", one, false},
		{"rgb-lossless-icc.jxl", JXLHeader{}, true},
		{"gray-lossless.jxl", JXLHeader{Gray: true, Frames: 1}, false},
		{"gray-vardct.jxl", JXLHeader{Gray: true, Frames: 1, SingleVarDCT: true}, false},
		{"gray-xyb.jxl", JXLHeader{XYB: true, Gray: true, Frames: 1, SingleVarDCT: true}, false},
		{"animation.jxl", JXLHeader{Frames: 3}, false},
		{"animation-timecodes.jxl", JXLHeader{Frames: 3}, false},
		{"layers-alpha.jxl", JXLHeader{Frames: 2}, false},   // cropped, blended, named
		{"layers-replace.jxl", JXLHeader{Frames: 2}, false}, // cropped, replacing
		{"extra-channels.jxl", one, false},                  // alpha, a named spot color and depth
		{"cmyk.jxl", JXLHeader{Black: true, Frames: 1}, false},
		{"jpeg-420.jxl", recompressed(shift420), false},
		{"jpeg-422.jxl", recompressed(shift422), false},
		{"jpeg-440.jxl", recompressed(shift440), false},
		{"jpeg-444.jxl", recompressed([3][2]uint8{}), false},
		{"jpeg-420-nojbrd.jxl", recompressed(shift420), false},
		// libjxl recompresses a grayscale JPEG with do_YCbCr set.
		{"jpeg-gray.jxl", JXLHeader{Gray: true, Frames: 1, YCbCrFrames: 1, SingleVarDCT: true}, false},
		{"jpeg-rgb.jxl", oneVarDCT, false}, // an Adobe marker with transform 0
	} {
		data := colorVector(t, c.name)
		got, err := ReadJXLHeader(data)
		if c.unread {
			if !errors.Is(err, ErrJXLFramesUnread) {
				t.Errorf("%s: err = %v, want ErrJXLFramesUnread", c.name, err)
			}
		} else if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		} else {
			c.want.End = codestreamLen(t, data)
		}
		if got != c.want {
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
			if errors.Is(err, ErrJXLFramesUnread) {
				break
			}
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
	if err != nil || got != want {
		t.Errorf("in jxlp boxes: %+v, %v; bare %+v", got, err, want)
	}
}

// TestReadJXLHeaderTruncated: no proper prefix of a codestream reads.
func TestReadJXLHeaderTruncated(t *testing.T) {
	for _, name := range []string{"cmyk.jxl", "layers-alpha.jxl", "animation.jxl", "jpeg-420-nojbrd.jxl", "rgb-vardct-progressive-dc.jxl"} {
		data := colorVector(t, name)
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
	if err != nil || h != want {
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
	want := JXLHeader{XYBColorSpace: true, Frames: 1, SingleVarDCT: true, End: len(data)}
	if err != nil || h != want {
		t.Errorf("got %+v, %v; want %+v", h, err, want)
	}
}

// FuzzReadJXLHeader: ReadJXLHeader neither panics nor reads past its
// input, on any bytes.
func FuzzReadJXLHeader(f *testing.F) {
	for _, name := range []string{"xyb.jxl", "rgb-vardct-progressive-dc.jxl", "layers-alpha.jxl", "extra-channels.jxl",
		"animation.jxl", "jpeg-420.jxl", "rgb-lossless.jxl", "cmyk.jxl"} {
		f.Add(colorVector(f, name))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		h, err := ReadJXLHeader(data)
		if err != nil {
			return
		}
		if cs, _ := jxlCodestream(data, -1); h.End > len(cs) || h.Frames < 1 || h.YCbCrFrames > h.Frames || (h.XYB && h.YCbCrFrames > 0) {
			t.Errorf("read %+v from %d codestream bytes", h, len(cs))
		}
	})
}
