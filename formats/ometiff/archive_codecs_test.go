package ometiff_test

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
// an OME-TIFF only with --allow-nonconformant, as an archive to restore
// later. The OME-TIFF reader reads the level as a generic TIFF does: it
// reports JPEG XL, returns the stored codestreams and decodes them.
func TestArchiveJPEGXL(t *testing.T) {
	jxl := archivetest.JXLTile(t)
	const desc = `<?xml version="1.0" encoding="UTF-8"?>` +
		`<OME xmlns="http://www.openmicroscopy.org/Schemas/OME/2016-06">` +
		`<Image ID="Image:0" Name="VOLUME"><Pixels ID="Pixels:0" DimensionOrder="XYCZT" Type="uint8"` +
		` Interleaved="true" SizeX="512" SizeY="256" SizeC="3" SizeZ="1" SizeT="1">` +
		`<Channel ID="Channel:0:0" SamplesPerPixel="3"/>` +
		`<TiffData FirstC="0" FirstT="0" FirstZ="0" IFD="0" PlaneCount="1"/></Pixels></Image></OME>`
	file := testutil.BuildTiledTIFF(archivetest.Tags(50002, desc), [][]byte{jxl, jxl})
	s, err := wsireader.Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Format() != wsireader.FormatOMETIFF {
		t.Fatalf("Format = %v, want %v", s.Format(), wsireader.FormatOMETIFF)
	}
	archivetest.CheckJXLLevel(t, s, jxl)
}
