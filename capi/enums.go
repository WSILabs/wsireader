package main

import (
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/resample"
)

// Enum tables. The numeric values are the frozen WR_* constants in
// wsireader.h (header_test.go checks every name/value pair listed here
// against the header).

var formatCodes = map[wsireader.Format]int32{
	wsireader.FormatUnknown:     0,
	wsireader.FormatSVS:         1,
	wsireader.FormatNDPI:        2,
	wsireader.FormatPhilipsTIFF: 3,
	wsireader.FormatOMETIFF:     4,
	wsireader.FormatBIF:         5,
	wsireader.FormatIFE:         6,
	wsireader.FormatGenericTIFF: 7,
	wsireader.FormatLeicaSCN:    8,
	wsireader.FormatSZI:         9,
	wsireader.FormatCOGWSI:      10,
	wsireader.FormatDICOM:       11,
	wsireader.FormatDZI:         12,
	wsireader.FormatMRXS:        13,
}

var compressionCodes = map[wsireader.Compression]int32{
	wsireader.CompressionUnknown: 0,
	wsireader.CompressionNone:    1,
	wsireader.CompressionJPEG:    2,
	wsireader.CompressionJP2K:    3,
	wsireader.CompressionLZW:     4,
	wsireader.CompressionAVIF:    5,
	wsireader.CompressionIRIS:    6,
	wsireader.CompressionDeflate: 7,
	wsireader.CompressionWebP:    8,
	wsireader.CompressionJPEGXL:  9,
	wsireader.CompressionHTJ2K:   10,
	wsireader.CompressionPNG:     11,
	wsireader.CompressionBMP:     12,
}

var overlapCodes = map[wsireader.OverlapMode]int32{
	wsireader.OverlapNone:     0,
	wsireader.OverlapBordered: 1,
	wsireader.OverlapStitched: 2,
}

var colorSourceCodes = map[wsireader.ColorSource]int32{
	wsireader.ColorSourceUnknown: 0,
	wsireader.ColorSourceNone:    1,
	wsireader.ColorSourceOwn:     2,
	wsireader.ColorSourceSlide:   3,
}

var kernelCodes = map[int32]resample.Kernel{
	1: resample.Nearest,
	2: resample.Bilinear,
	3: resample.Lanczos,
	4: resample.Box,
}

const (
	pixelRGB8  = 0
	pixelRGBA8 = 1

	backingDefault = 0
	backingMmap    = 1
	backingPread   = 2

	corruptTileError = 0
	corruptTileBlank = 1

	decodeSRGB = 1 << 0
	knownFlags = decodeSRGB
)

func formatCode(f wsireader.Format) int32 { return formatCodes[f] } // unknown -> 0

func compressionCode(c wsireader.Compression) int32 { return compressionCodes[c] }

func overlapCode(m wsireader.OverlapMode) int32 { return overlapCodes[m] }

func colorSourceCode(c wsireader.ColorSource) int32 { return colorSourceCodes[c] }

// pixelCode maps a decoded image's format to its WR_PIXEL_* code. The core
// only ever hands capi RGB8 or RGBA8 (it asks for one of them).
func pixelCode(f decoder.PixelFormat) int32 {
	if f == decoder.RGBA8 {
		return pixelRGBA8
	}
	return pixelRGB8
}

// compressionFromCode is the inverse of compressionCode.
func compressionFromCode(code int32) (wsireader.Compression, bool) {
	for c, v := range compressionCodes {
		if v == code {
			return c, true
		}
	}
	return 0, false
}
