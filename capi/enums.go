package main

import (
	"fmt"
	"unicode/utf8"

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

// pixelFormat is the format wr_decode_opts' samples and bits ask for: the
// zero value (the source's native format) when both are 0. ok is false when
// only one is set or either is outside 0..255; whether the source can
// produce the format is resolveFormat's question.
func pixelFormat(samples, bits int32) (f decoder.PixelFormat, ok bool) {
	if (samples == 0) != (bits == 0) || samples < 0 || bits < 0 || samples > 255 || bits > 255 {
		return decoder.PixelFormat{}, false
	}
	return decoder.PixelFormat{Samples: uint8(samples), Bits: uint8(bits)}, true
}

// resolveFormat is the format a read of a source whose native format is
// native returns when req is asked for: native for the zero value, or req
// itself when the source can produce it (its native format; an RGB8 source
// also RGBA8, as in wsireader's own check). Anything else fails with an
// error wrapping decoder.ErrUnsupportedPixelFormat (WR_ERR_UNSUPPORTED). A
// size query answers from it without decoding, and the read is then asked
// for exactly this format, so the two always agree.
func resolveFormat(req, native decoder.PixelFormat) (decoder.PixelFormat, error) {
	f := decoder.Resolve(req, native)
	if f == native {
		return f, nil
	}
	if native == decoder.RGB8 {
		f, err := decoder.ResolveRGB8(f)
		if err != nil {
			return f, fmt.Errorf("wsireader: %w", err)
		}
		return f, nil
	}
	return decoder.PixelFormat{}, fmt.Errorf("wsireader: %w: %v from a %v plane", decoder.ErrUnsupportedPixelFormat, f, native)
}

// truncateUTF8 cuts s to at most n bytes, at a UTF-8 character boundary.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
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
