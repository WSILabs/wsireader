package codestream

import (
	"errors"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// codedColorWant is what JXLCodedColor returns.
type codedColorWant struct {
	c decoder.ColorEncoding
	s decoder.ChromaSubsampling
	l decoder.Lossless
}

// TestReadJXLCodedColor: from the headers alone, each #181 file's color
// is coded as Inspect reports it with libjxl (decoder/jpegxl's
// TestInspectCodedColor; testdata/color/README.md).
func TestReadJXLCodedColor(t *testing.T) {
	const (
		rgb   = decoder.ColorRGB
		ycbcr = decoder.ColorYCbCr
		xyb   = decoder.ColorXYB
		gray  = decoder.ColorGrayscale
		unk   = decoder.ColorUnknown
		s444  = decoder.Subsampling444
		none  = decoder.SubsamplingNone
		sunk  = decoder.SubsamplingUnknown
		lossy = decoder.LosslessNo
		lunk  = decoder.LosslessUnknown
	)
	for _, c := range []struct {
		name string
		want codedColorWant
	}{
		{"xyb.jxl", codedColorWant{xyb, s444, lossy}},
		{"xyb-icc.jxl", codedColorWant{xyb, s444, lossy}},
		{"rgb-vardct.jxl", codedColorWant{rgb, s444, lossy}},
		{"rgb-vardct-2100x24.jxl", codedColorWant{rgb, s444, lossy}},
		{"rgb-vardct-progressive-ac.jxl", codedColorWant{rgb, s444, lossy}},
		{"rgb-vardct-progressive-dc.jxl", codedColorWant{rgb, s444, lunk}},
		{"rgb-vardct-progressive-dc2.jxl", codedColorWant{rgb, s444, lunk}},
		{"rgb-vardct-filters.jxl", codedColorWant{rgb, s444, lossy}},
		{"rgb-vardct-group-order.jxl", codedColorWant{rgb, s444, lossy}},
		{"rgb-vardct-resampling2.jxl", codedColorWant{rgb, s444, lossy}},
		{"rgb-modular-lossy.jxl", codedColorWant{rgb, s444, lunk}},
		{"rgb-modular-epf.jxl", codedColorWant{rgb, s444, lunk}},
		{"rgb-lossless.jxl", codedColorWant{rgb, s444, lunk}},
		{"rgb-lossless-custom-color.jxl", codedColorWant{rgb, s444, lunk}},
		{"rgb-lossless-group128.jxl", codedColorWant{rgb, s444, lunk}},
		{"rgb-lossless-group1024.jxl", codedColorWant{rgb, s444, lunk}},
		{"rgb16-lossless.jxl", codedColorWant{rgb, s444, lunk}},
		{"rgb-lossless-icc.jxl", codedColorWant{rgb, s444, lunk}},
		{"gray-lossless.jxl", codedColorWant{gray, none, lunk}},
		{"gray-vardct.jxl", codedColorWant{gray, none, lossy}},
		{"gray-xyb.jxl", codedColorWant{xyb, s444, lossy}},
		{"animation.jxl", codedColorWant{rgb, s444, lunk}},
		{"animation-timecodes.jxl", codedColorWant{rgb, s444, lunk}},
		{"layers-alpha.jxl", codedColorWant{rgb, s444, lunk}},
		{"layers-replace.jxl", codedColorWant{rgb, s444, lunk}},
		{"extra-channels.jxl", codedColorWant{rgb, s444, lunk}},
		{"cmyk.jxl", codedColorWant{unk, sunk, lunk}},
		{"lab-lossless-icc.jxl", codedColorWant{unk, sunk, lunk}},
		{"xyz-lossless-icc.jxl", codedColorWant{unk, sunk, lunk}},
		{"lab-vardct-icc.jxl", codedColorWant{unk, sunk, lossy}},
		{"jpeg-420.jxl", codedColorWant{ycbcr, decoder.Subsampling420, lossy}},
		{"jpeg-422.jxl", codedColorWant{ycbcr, decoder.Subsampling422, lossy}},
		{"jpeg-440.jxl", codedColorWant{ycbcr, decoder.Subsampling440, lossy}},
		{"jpeg-444.jxl", codedColorWant{ycbcr, s444, lossy}},
		{"jpeg-420-nojbrd.jxl", codedColorWant{ycbcr, decoder.Subsampling420, lossy}},
		{"jpeg-gray.jxl", codedColorWant{gray, none, lossy}},
		{"jpeg-rgb.jxl", codedColorWant{rgb, s444, lossy}},
	} {
		data := colorVector(t, c.name)
		var got codedColorWant
		got.c, got.s, got.l = ReadJXLCodedColor(data)
		if got != c.want {
			t.Errorf("%s: %v %v %v, want %v %v %v", c.name, got.c, got.s, got.l, c.want.c, c.want.s, c.want.l)
		}
		// DICOM pads an odd-length frame with a zero byte.
		got.c, got.s, got.l = ReadJXLCodedColor(append(data[:len(data):len(data)], 0))
		if got != c.want {
			t.Errorf("%s + a pad byte: %v %v %v, want %v %v %v", c.name, got.c, got.s, got.l, c.want.c, c.want.s, c.want.l)
		}
	}
}

// TestReadJXLCodedColorTruncated: XYB is the image header's to say, so a
// codestream cut in its frames is still XYB; one cut before its image
// header is read is unknown, as is any other color whose frames can't be
// read.
func TestReadJXLCodedColorTruncated(t *testing.T) {
	unknown := codedColorWant{decoder.ColorUnknown, decoder.SubsamplingUnknown, decoder.LosslessUnknown}
	for _, c := range []struct {
		name string
		keep int // bytes kept; negative counts from the end
		want codedColorWant
	}{
		{"xyb.jxl", -10, codedColorWant{decoder.ColorXYB, decoder.Subsampling444, decoder.LosslessNo}},
		{"xyb.jxl", 2, unknown}, // the signature only
		{"rgb-vardct.jxl", -10, unknown},
		{"jpeg-420.jxl", -10, unknown},
		{"gray-lossless.jxl", -10, codedColorWant{decoder.ColorGrayscale, decoder.SubsamplingNone, decoder.LosslessUnknown}},
	} {
		data := colorVector(t, c.name)
		n := c.keep
		if n < 0 {
			n += len(data)
		}
		h, err := ReadJXLHeader(data[:n])
		if err == nil {
			t.Fatalf("%s cut to %d bytes: the walk reads it (%+v)", c.name, n, h)
		}
		var got codedColorWant
		got.c, got.s, got.l = ReadJXLCodedColor(data[:n])
		if got != c.want {
			t.Errorf("%s cut to %d bytes: %v %v %v, want %v %v %v", c.name, n, got.c, got.s, got.l, c.want.c, c.want.s, c.want.l)
		}
	}
}

// TestJXLCodedColor: the cases no file in testdata/color makes, and where
// the channels and xyb given disagree with the header (decoder/jpegxl's
// TestCodedColor has the rest).
func TestJXLCodedColor(t *testing.T) {
	unknown := codedColorWant{decoder.ColorUnknown, decoder.SubsamplingUnknown, decoder.LosslessUnknown}
	ycbcr := func(s decoder.ChromaSubsampling) codedColorWant {
		return codedColorWant{decoder.ColorYCbCr, s, decoder.LosslessUnknown}
	}
	for _, c := range []struct {
		name     string
		channels int
		xyb      bool
		h        JXLHeader
		err      error
		want     codedColorWant
	}{
		{"YCbCr and RGB frames", 3, false, JXLHeader{Frames: 2, YCbCrFrames: 1, ChromaShift: shift420}, nil, unknown},
		{"YCbCr frames differ in subsampling", 3, false, JXLHeader{Frames: 2, YCbCrFrames: 2, ChromaShift: shift420, ChromaMixed: true}, nil, ycbcr(decoder.SubsamplingUnknown)},
		{"luma subsampled", 3, false, JXLHeader{Frames: 1, YCbCrFrames: 1, ChromaShift: [3][2]uint8{{0, 0}, {1, 1}, {0, 0}}}, nil, ycbcr(decoder.SubsamplingUnknown)},
		{"Cb and Cr differ", 3, false, JXLHeader{Frames: 1, YCbCrFrames: 1, ChromaShift: [3][2]uint8{{1, 1}, {0, 0}, {1, 0}}}, nil, ycbcr(decoder.SubsamplingUnknown)},
		{"a shift JPEG has no name for", 3, false, JXLHeader{Frames: 1, YCbCrFrames: 1, ChromaShift: [3][2]uint8{{2, 0}, {0, 0}, {2, 0}}}, nil, ycbcr(decoder.SubsamplingUnknown)},
		{"the header says XYB, the caller doesn't", 3, false, JXLHeader{XYB: true, Frames: 1, SingleVarDCT: true}, nil, unknown},
		{"the header says gray, the caller doesn't", 3, false, JXLHeader{ColorSpace: JXLColorSpaceGray, Frames: 1, SingleVarDCT: true}, nil, unknown},
		{"frames unread", 3, false, JXLHeader{Frames: 1}, errors.New("truncated"), unknown},
	} {
		var got codedColorWant
		got.c, got.s, got.l = JXLCodedColor(c.channels, c.xyb, c.h, c.err)
		if got != c.want {
			t.Errorf("%s: %v %v %v, want %v %v %v", c.name, got.c, got.s, got.l, c.want.c, c.want.s, c.want.l)
		}
	}
	if (JXLHeader{ColorSpace: JXLColorSpaceGray}).ColorChannels() != 1 || (JXLHeader{ColorSpace: JXLColorSpaceUnknown}).ColorChannels() != 3 {
		t.Error("ColorChannels: gray is one channel, every other color space three")
	}
}
