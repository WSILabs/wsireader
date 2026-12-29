package jpegxl

import (
	"errors"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// TestCodedColor: how codedColor combines libjxl's basic info with the
// frame headers, including where they disagree or can't be read (#181).
func TestCodedColor(t *testing.T) {
	s420 := [3][2]uint8{{1, 1}, {0, 0}, {1, 1}}
	rgb := codestream.JXLHeader{Frames: 1, SingleVarDCT: true}
	ycbcr := codestream.JXLHeader{Frames: 1, YCbCrFrames: 1, ChromaShift: s420, SingleVarDCT: true}
	// An error after the image header: ReadJXLHeader returns its image
	// fields.
	unread := errors.New("JPEG XL frame truncated")
	type want struct {
		c decoder.ColorEncoding
		s decoder.ChromaSubsampling
		l decoder.Lossless
	}
	unknown := want{decoder.ColorUnknown, decoder.SubsamplingUnknown, decoder.LosslessUnknown}
	for _, c := range []struct {
		name     string
		channels int
		xyb      bool
		h        codestream.JXLHeader
		err      error
		want     want
	}{
		{"XYB", 3, true, codestream.JXLHeader{XYB: true, Frames: 1}, nil, want{decoder.ColorXYB, decoder.Subsampling444, decoder.LosslessNo}},
		{"XYB, frames unread", 3, true, codestream.JXLHeader{XYB: true}, unread, want{decoder.ColorXYB, decoder.Subsampling444, decoder.LosslessNo}},
		{"XYB, header unreadable", 3, true, codestream.JXLHeader{}, errors.New("truncated"), want{decoder.ColorXYB, decoder.Subsampling444, decoder.LosslessNo}},
		{"gray XYB", 1, true, codestream.JXLHeader{XYB: true, ColorSpace: codestream.JXLColorSpaceGray}, nil, want{decoder.ColorXYB, decoder.Subsampling444, decoder.LosslessNo}},
		{"XYB color space, not XYB-encoded", 3, false, codestream.JXLHeader{ColorSpace: codestream.JXLColorSpaceXYB, Frames: 1, SingleVarDCT: true}, nil, want{decoder.ColorUnknown, decoder.SubsamplingUnknown, decoder.LosslessNo}},
		{"RGB VarDCT", 3, false, rgb, nil, want{decoder.ColorRGB, decoder.Subsampling444, decoder.LosslessNo}},
		{"RGB Modular", 3, false, codestream.JXLHeader{Frames: 1}, nil, want{decoder.ColorRGB, decoder.Subsampling444, decoder.LosslessUnknown}},
		{"YCbCr 4:2:0", 3, false, ycbcr, nil, want{decoder.ColorYCbCr, decoder.Subsampling420, decoder.LosslessNo}},
		{"YCbCr 4:2:2", 3, false, codestream.JXLHeader{Frames: 1, YCbCrFrames: 1, ChromaShift: [3][2]uint8{{1, 0}, {0, 0}, {1, 0}}}, nil, want{decoder.ColorYCbCr, decoder.Subsampling422, decoder.LosslessUnknown}},
		{"YCbCr 4:4:0", 3, false, codestream.JXLHeader{Frames: 1, YCbCrFrames: 1, ChromaShift: [3][2]uint8{{0, 1}, {0, 0}, {0, 1}}}, nil, want{decoder.ColorYCbCr, decoder.Subsampling440, decoder.LosslessUnknown}},
		{"YCbCr 4:4:4", 3, false, codestream.JXLHeader{Frames: 2, YCbCrFrames: 2}, nil, want{decoder.ColorYCbCr, decoder.Subsampling444, decoder.LosslessUnknown}},
		{"YCbCr frames differ in subsampling", 3, false, codestream.JXLHeader{Frames: 2, YCbCrFrames: 2, ChromaShift: s420, ChromaMixed: true}, nil, want{decoder.ColorYCbCr, decoder.SubsamplingUnknown, decoder.LosslessUnknown}},
		{"luma subsampled", 3, false, codestream.JXLHeader{Frames: 1, YCbCrFrames: 1, ChromaShift: [3][2]uint8{{0, 0}, {1, 1}, {0, 0}}}, nil, want{decoder.ColorYCbCr, decoder.SubsamplingUnknown, decoder.LosslessUnknown}},
		{"Cb and Cr differ", 3, false, codestream.JXLHeader{Frames: 1, YCbCrFrames: 1, ChromaShift: [3][2]uint8{{1, 1}, {0, 0}, {1, 0}}}, nil, want{decoder.ColorYCbCr, decoder.SubsamplingUnknown, decoder.LosslessUnknown}},
		{"YCbCr and RGB frames", 3, false, codestream.JXLHeader{Frames: 2, YCbCrFrames: 1, ChromaShift: s420}, nil, unknown},
		{"frames unread", 3, false, codestream.JXLHeader{}, unread, unknown},
		{"header unreadable", 3, false, codestream.JXLHeader{}, errors.New("truncated"), unknown},
		{"libjxl says XYB, the header doesn't", 3, true, rgb, nil, want{decoder.ColorXYB, decoder.Subsampling444, decoder.LosslessNo}},
		{"the header says XYB, libjxl doesn't", 3, false, codestream.JXLHeader{XYB: true, Frames: 1, SingleVarDCT: true}, nil, unknown},
		{"the header says gray, libjxl doesn't", 3, false, codestream.JXLHeader{ColorSpace: codestream.JXLColorSpaceGray, Frames: 1, SingleVarDCT: true}, nil, unknown},
		{"unknown color space, Modular", 3, false, codestream.JXLHeader{ColorSpace: codestream.JXLColorSpaceUnknown, Frames: 1}, nil, unknown},
		{"unknown color space, VarDCT", 3, false, codestream.JXLHeader{ColorSpace: codestream.JXLColorSpaceUnknown, Frames: 1, SingleVarDCT: true}, nil, want{decoder.ColorUnknown, decoder.SubsamplingUnknown, decoder.LosslessNo}},
		{"unknown color space, YCbCr frames", 3, false, codestream.JXLHeader{ColorSpace: codestream.JXLColorSpaceUnknown, Frames: 1, YCbCrFrames: 1, ChromaShift: s420}, nil, unknown},
		{"unknown color space, frames unread", 3, false, codestream.JXLHeader{ColorSpace: codestream.JXLColorSpaceUnknown}, unread, unknown},
		// The frames store XYB, whatever the color space it converts to.
		{"unknown color space, XYB", 3, true, codestream.JXLHeader{XYB: true, ColorSpace: codestream.JXLColorSpaceUnknown, Frames: 1, SingleVarDCT: true}, nil, want{decoder.ColorXYB, decoder.Subsampling444, decoder.LosslessNo}},
		{"CMYK", 3, false, codestream.JXLHeader{Black: true, Frames: 1, SingleVarDCT: true}, nil, want{decoder.ColorUnknown, decoder.SubsamplingUnknown, decoder.LosslessNo}},
		{"gray", 1, false, codestream.JXLHeader{ColorSpace: codestream.JXLColorSpaceGray, Frames: 1}, nil, want{decoder.ColorGrayscale, decoder.SubsamplingNone, decoder.LosslessUnknown}},
		{"gray, recompressed JPEG", 1, false, codestream.JXLHeader{ColorSpace: codestream.JXLColorSpaceGray, Frames: 1, YCbCrFrames: 1, SingleVarDCT: true}, nil, want{decoder.ColorGrayscale, decoder.SubsamplingNone, decoder.LosslessNo}},
		{"gray, frames unread", 1, false, codestream.JXLHeader{ColorSpace: codestream.JXLColorSpaceGray}, unread, want{decoder.ColorGrayscale, decoder.SubsamplingNone, decoder.LosslessUnknown}},
	} {
		var got want
		got.c, got.s, got.l = codedColor(c.channels, c.xyb, c.h, c.err)
		if got != c.want {
			t.Errorf("%s: %v %v %v, want %v %v %v", c.name, got.c, got.s, got.l, c.want.c, c.want.s, c.want.l)
		}
	}
}
