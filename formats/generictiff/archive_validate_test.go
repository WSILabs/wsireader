package generictiff_test

import (
	"bytes"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/internal/testutil/archivetest"
)

// TestValidateArchiveCodecs: a generic TIFF whose levels are stored in the
// codecs wsitools writes into archives (WebP, JPEG XL, AVIF, HTJ2K) gets no
// nonstandard-compression finding. That check is for SVS and OME-TIFF
// (#198); generic TIFF defines no codec list.
func TestValidateArchiveCodecs(t *testing.T) {
	tile := archivetest.JXLTile(t)
	for _, code := range []uint32{50001, 50002, 60001, 60003} {
		file := testutil.BuildTIFF([]testutil.TIFFDir{archivetest.Level(512, 256, code, "", tile)})
		rep, err := wsireader.Validate(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			t.Fatal(err)
		}
		if rep.Format != wsireader.FormatGenericTIFF {
			t.Fatalf("code %d: Format = %v, want generic TIFF; findings %+v", code, rep.Format, rep.Findings)
		}
		for _, f := range rep.Findings {
			if f.Code == wsireader.CheckNonstandardCompression {
				t.Errorf("code %d: %+v", code, f)
			}
		}
	}
}
