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
// The decision is codestream.JXLCodedColor, which DICOM's Validate also
// makes, from the image header's own color channels and XYB flag
// (codestream.ReadJXLCodedColor). Inspect passes libjxl's: they are read
// from the same image header fields, but libjxl may read a codestream the
// walk refuses before the image header.
func codedColor(colorChannels int, xyb bool, h codestream.JXLHeader, err error) (decoder.ColorEncoding, decoder.ChromaSubsampling, decoder.Lossless) {
	return codestream.JXLCodedColor(colorChannels, xyb, h, err)
}
