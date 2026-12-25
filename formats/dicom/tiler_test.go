package dicom

import (
	"bytes"
	"testing"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

func TestTilerRawTile(t *testing.T) {
	// One VOLUME level, 2x1 grid, TILED_FULL, two synthetic JPEG-ish frames.
	frameA := []byte{0xFF, 0xD8, 0xAA}
	frameB := []byte{0xFF, 0xD8, 0xBB}
	blob := append([]byte("HDR"), buildEncapsulated([][]byte{frameA, frameB})...)

	vol := idicom.Instance{
		SOPClassUID: idicom.WSMStorageUID, SeriesUID: "S1",
		ImageType: []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"},
		TotalCols: 512, TotalRows: 256, TileCols: 256, TileRows: 256,
		NumFrames: 2, DimOrg: "TILED_FULL", TransferSyntax: "1.2.840.10008.1.2.4.50",
	}
	vol.PixelData = locate(t, blob)
	tiler, err := openSeriesFromInstances([]idicom.Instance{vol},
		blobOpener(map[string][]byte{"": blob}, nil))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer tiler.Close()

	if tiler.Format() != wsireader.FormatDICOM {
		t.Errorf("Format = %v", tiler.Format())
	}
	lvl, _ := tiler.Level(0, 0)
	if lvl.Compression != wsireader.CompressionJPEG {
		t.Errorf("Compression = %v, want JPEG", lvl.Compression)
	}
	if lvl.Grid != (wsireader.Size{W: 2, H: 1}) {
		t.Errorf("Grid = %+v, want 2x1", lvl.Grid)
	}
	got, err := tiler.ImageRawTile(0, 0, 1, 0)
	if err != nil {
		t.Fatalf("RawTile: %v", err)
	}
	if !bytes.Equal(got, frameB) {
		t.Errorf("tile(1,0) = % x, want % x", got, frameB)
	}
}
