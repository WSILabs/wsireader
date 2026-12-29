package jpegxl

import (
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// codedColor is how a JPEG XL codestream's color channels are coded (#181):
// its stored color encoding, chroma subsampling and whether it is lossy.
// colorChannels and xyb come from libjxl's basic info (num_color_channels,
// and uses_original_profile negated); h and err from
// codestream.ReadJXLHeader, which reads what libjxl's API doesn't report:
// each frame's color transform and chroma subsampling.
//
// XYB is libjxl's to report, so it holds even where the frames can't be
// read. Otherwise every frame must be read, must agree with libjxl's basic
// info, and must share one transform; anything less is unknown, which a
// copier treats like XYB (re-encodes or refuses) rather than mislabels.
func codedColor(colorChannels int, xyb bool, h codestream.JXLHeader, err error) (decoder.ColorEncoding, decoder.ChromaSubsampling, decoder.Lossless) {
	gray := colorChannels == 1
	if xyb {
		// XYB is never lossless, and only YCbCr frames are subsampled. A
		// grayscale image in XYB stores three channels too (it decodes
		// to one). The frames store XYB whatever the color space, one an
		// ICC profile describes included: the color space is what libjxl
		// converts XYB to.
		return decoder.ColorXYB, decoder.Subsampling444, decoder.LosslessNo
	}
	lossless := decoder.LosslessUnknown
	read := err == nil && !h.XYB && (h.ColorSpace == codestream.JXLColorSpaceGray) == gray
	if read && h.SingleVarDCT {
		lossless = decoder.LosslessNo
	}
	if gray {
		// A grayscale JPEG recompresses with do_YCbCr set; one channel is
		// grayscale whatever the transform.
		return decoder.ColorGrayscale, decoder.SubsamplingNone, lossless
	}
	// Without xyb_encoded the channels are stored in the color space. One
	// of XYB stores XYB values as they are, which no known writer does; an
	// unknown one is what an embedded ICC profile describes, Lab or XYZ
	// say, which JPEG XL has no name for. Neither is RGB.
	if !read || colorChannels != 3 || h.Black || h.ColorSpace == codestream.JXLColorSpaceXYB || h.ColorSpace == codestream.JXLColorSpaceUnknown {
		return decoder.ColorUnknown, decoder.SubsamplingUnknown, lossless
	}
	switch h.YCbCrFrames {
	case 0:
		return decoder.ColorRGB, decoder.Subsampling444, lossless
	case h.Frames:
		return decoder.ColorYCbCr, chromaSubsampling(h), lossless
	}
	return decoder.ColorUnknown, decoder.SubsamplingUnknown, lossless
}

// chromaSubsampling names the subsampling the YCbCr frames share: the same
// for Cb and Cr, none for Y.
func chromaSubsampling(h codestream.JXLHeader) decoder.ChromaSubsampling {
	cb, y, cr := h.ChromaShift[0], h.ChromaShift[1], h.ChromaShift[2]
	if h.ChromaMixed || y != [2]uint8{} || cb != cr {
		return decoder.SubsamplingUnknown
	}
	switch cb {
	case [2]uint8{0, 0}:
		return decoder.Subsampling444
	case [2]uint8{1, 0}:
		return decoder.Subsampling422
	case [2]uint8{1, 1}:
		return decoder.Subsampling420
	case [2]uint8{0, 1}:
		return decoder.Subsampling440
	}
	return decoder.SubsamplingUnknown
}
