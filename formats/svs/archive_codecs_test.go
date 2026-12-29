package svs_test

import (
	"bytes"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/internal/testutil/archivetest"
)

// TestArchiveJPEGXL: wsitools writes JPEG XL levels (TIFF code 50002) into
// an SVS only with --allow-nonconformant, as an archive to restore later.
// SVS defines no JPEG XL, but the SVS reader reads the level as a generic
// TIFF does: it reports JPEG XL, returns the stored codestreams and
// decodes them.
func TestArchiveJPEGXL(t *testing.T) {
	jxl := archivetest.JXLTile(t)
	const desc = "Aperio Image Library v12.0.15\r\n512x256 [0,0 512x256] (256x256) JPEG/RGB Q=70|AppMag = 20|MPP = 0.4990"
	file := testutil.BuildTiledTIFF(archivetest.Tags(50002, desc), [][]byte{jxl, jxl})
	s, err := wsireader.Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Format() != wsireader.FormatSVS {
		t.Fatalf("Format = %v, want %v", s.Format(), wsireader.FormatSVS)
	}
	archivetest.CheckJXLLevel(t, s, jxl)
}
