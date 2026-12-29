package cogwsi_test

import (
	"bytes"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestValidateArchiveCodecs: a COG-WSI whose levels are stored in the
// codecs wsitools writes into archives (WebP, JPEG XL, AVIF, HTJ2K) gets no
// nonstandard-compression finding. That check is for SVS and OME-TIFF
// (#198); COG-WSI defines no codec list.
func TestValidateArchiveCodecs(t *testing.T) {
	for code, want := range map[uint64]wsireader.Compression{
		50001: wsireader.CompressionWebP,
		50002: wsireader.CompressionJPEGXL,
		60001: wsireader.CompressionAVIF,
		60003: wsireader.CompressionHTJ2K,
	} {
		file := buildCOGWSI(t, false, code)
		s, err := wsireader.Open(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			t.Fatalf("code %d: %v", code, err)
		}
		if s.Format() != wsireader.FormatCOGWSI {
			t.Fatalf("code %d: Format = %v, want COG-WSI", code, s.Format())
		}
		for _, l := range s.Default().Levels {
			if l.Compression != want {
				t.Errorf("code %d: level %d is %v, want %v", code, l.Index, l.Compression, want)
			}
		}
		rep := s.Validate()
		for _, f := range rep.Findings {
			if f.Code == wsireader.CheckNonstandardCompression {
				t.Errorf("code %d: %+v", code, f)
			}
		}
		s.Close()
	}
}
