package ometiff

import (
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestTiffCompressionToWSIReader pins the TIFF compression codes the
// OME-TIFF reader maps, the same set as formats/generictiff; anything else
// is CompressionUnknown.
func TestTiffCompressionToWSIReader(t *testing.T) {
	for code, want := range map[uint32]wsireader.Compression{
		1:     wsireader.CompressionNone,
		5:     wsireader.CompressionLZW,
		7:     wsireader.CompressionJPEG,
		8:     wsireader.CompressionDeflate,
		32946: wsireader.CompressionDeflate,
		33003: wsireader.CompressionJP2K,
		33005: wsireader.CompressionJP2K,
		34712: wsireader.CompressionJP2K,
		50001: wsireader.CompressionWebP,
		50002: wsireader.CompressionJPEGXL,
		60001: wsireader.CompressionAVIF,
		60003: wsireader.CompressionHTJ2K,
		0:     wsireader.CompressionUnknown,
		2:     wsireader.CompressionUnknown,
		6:     wsireader.CompressionUnknown,
		32773: wsireader.CompressionUnknown,
		50000: wsireader.CompressionUnknown,
		60002: wsireader.CompressionUnknown,
	} {
		if got := tiffCompressionToWSIReader(code); got != want {
			t.Errorf("code %d: got %v, want %v", code, got, want)
		}
	}
}
