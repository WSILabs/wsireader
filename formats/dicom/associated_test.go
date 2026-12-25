package dicom

import (
	"bytes"
	"testing"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

func TestAssociatedImage(t *testing.T) {
	frame := []byte{0xFF, 0xD8, 0x42}
	blob := append([]byte("X"), buildEncapsulated([][]byte{frame})...)
	label := idicom.Instance{
		SOPClassUID: idicom.WSMStorageUID, SeriesUID: "S1",
		ImageType: []string{"ORIGINAL", "PRIMARY", "LABEL", "NONE"},
		TotalCols: 608, TotalRows: 547, TileCols: 608, TileRows: 547,
		NumFrames: 1, DimOrg: "TILED_FULL", TransferSyntax: "1.2.840.10008.1.2.4.50",
	}
	vol := idicom.Instance{
		SOPClassUID: idicom.WSMStorageUID, SeriesUID: "S1",
		ImageType: []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"},
		TotalCols: 512, TotalRows: 256, TileCols: 256, TileRows: 256, NumFrames: 1, DimOrg: "TILED_FULL",
	}
	openers := map[string][]byte{"label": blob, "vol": append([]byte("Y"), buildEncapsulated([][]byte{{0xFF, 0xD8}})...)}
	label.Path, vol.Path = "label", "vol"
	label.PixelData, vol.PixelData = locate(t, openers["label"]), locate(t, openers["vol"])
	tiler, err := openSeriesFromInstances([]idicom.Instance{vol, label},
		blobOpener(openers, nil))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer tiler.Close()
	as := tiler.AssociatedImages()
	if len(as) != 1 || as[0].Type() != "label" {
		t.Fatalf("associated = %+v", as)
	}
	if as[0].Compression() != wsireader.CompressionJPEG {
		t.Errorf("label compression = %v", as[0].Compression())
	}
	b, err := as[0].Bytes()
	if err != nil || !bytes.Equal(b, frame) {
		t.Errorf("label bytes = % x (err %v), want % x", b, err, frame)
	}
}

// associatedSize keeps a single-frame instance's Total Pixel Matrix when its
// frame holds it (a padded tile is legal), and takes the frame's size, with
// a mismatch for Validate, when it doesn't (#87: 3DHISTECH's thumbnail).
func TestAssociatedSize(t *testing.T) {
	for _, c := range []struct {
		name                           string
		totalW, totalH, cols, rows, nf int
		want                           wsireader.Size
		mismatch                       bool
	}{
		{"matching", 1577, 1250, 1577, 1250, 1, wsireader.Size{W: 1577, H: 1250}, false},
		{"swapped Total Pixel Matrix", 2024, 896, 896, 2024, 1, wsireader.Size{W: 896, H: 2024}, true},
		{"Number of Frames absent", 2024, 896, 896, 2024, 0, wsireader.Size{W: 896, H: 2024}, true},
		{"no Total Pixel Matrix", 0, 0, 640, 480, 1, wsireader.Size{W: 640, H: 480}, false},
		{"one tile padded past the image (legal)", 400, 300, 512, 512, 1, wsireader.Size{W: 400, H: 300}, false},
		{"larger than its one frame", 2048, 2048, 1024, 1024, 1, wsireader.Size{W: 1024, H: 1024}, true},
		{"taller than its one frame", 896, 2100, 896, 2024, 1, wsireader.Size{W: 896, H: 2024}, true},
		{"multi-frame keeps the Total Pixel Matrix", 2048, 1024, 1024, 1024, 2, wsireader.Size{W: 2048, H: 1024}, false},
		{"no Columns or Rows", 640, 480, 0, 0, 1, wsireader.Size{W: 640, H: 480}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, mismatch := associatedSize(idicom.Instance{TotalCols: c.totalW, TotalRows: c.totalH, TileCols: c.cols, TileRows: c.rows, NumFrames: c.nf})
			if got != c.want || (mismatch != "") != c.mismatch {
				t.Errorf("associatedSize = %v, %q; want %v, mismatch %v", got, mismatch, c.want, c.mismatch)
			}
		})
	}
}

// A thumbnail whose Total Pixel Matrix is swapped against its frame reports
// the frame's size, and carries the mismatch for Validate (#87).
func TestAssociatedSwappedTotalPixelMatrix(t *testing.T) {
	frame := []byte{0xFF, 0xD8, 0x42}
	thumb := idicom.Instance{
		SOPClassUID: idicom.WSMStorageUID, SeriesUID: "S1", Path: "thumb",
		ImageType: []string{"DERIVED", "PRIMARY", "THUMBNAIL", "RESAMPLED"},
		TotalCols: 2024, TotalRows: 896, TileCols: 896, TileRows: 2024,
		NumFrames: 1, DimOrg: "TILED_FULL", TransferSyntax: "1.2.840.10008.1.2.4.50",
	}
	vol := idicom.Instance{
		SOPClassUID: idicom.WSMStorageUID, SeriesUID: "S1", Path: "vol",
		ImageType: []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"},
		TotalCols: 512, TotalRows: 256, TileCols: 256, TileRows: 256, NumFrames: 1, DimOrg: "TILED_FULL",
	}
	blobs := map[string][]byte{
		"thumb": append([]byte("X"), buildEncapsulated([][]byte{frame})...),
		"vol":   append([]byte("Y"), buildEncapsulated([][]byte{{0xFF, 0xD8}})...),
	}
	thumb.PixelData, vol.PixelData = locate(t, blobs["thumb"]), locate(t, blobs["vol"])
	tiler, err := openSeriesFromInstances([]idicom.Instance{vol, thumb}, blobOpener(blobs, nil))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer tiler.Close()
	as := tiler.AssociatedImages()
	if len(as) != 1 || as[0].Type() != wsireader.AssociatedThumbnail {
		t.Fatalf("associated = %+v", as)
	}
	if got := as[0].Size(); got != (wsireader.Size{W: 896, H: 2024}) {
		t.Errorf("Size() = %v, want the frame's 896×2024", got)
	}
	const want = "thumbnail (thumb): Total Pixel Matrix 2024 × 896, but its one frame is 896 × 2024 (Columns × Rows); the frame's size is used"
	if got := as[0].(*associatedImage).mismatch; got != want {
		t.Errorf("mismatch = %q, want %q", got, want)
	}
}

// A transfer syntax wsireader doesn't know is CompressionUnknown, on levels
// and associated images alike, so Validate's JPEG marker walk skips it
// (#88) and nothing decodes it as JPEG (#155). Levels used to guess JPEG.
func TestCompressionForSyntax(t *testing.T) {
	for ts, want := range map[string]wsireader.Compression{
		"1.2.840.10008.1.2.4.50":  wsireader.CompressionJPEG,    // Baseline
		"1.2.840.10008.1.2.4.51":  wsireader.CompressionJPEG,    // Extended
		"1.2.840.10008.1.2.4.57":  wsireader.CompressionJPEG,    // Lossless
		"1.2.840.10008.1.2.4.70":  wsireader.CompressionJPEG,    // Lossless, first-order prediction
		"1.2.840.10008.1.2.4.80":  wsireader.CompressionUnknown, // JPEG-LS, not JPEG (#155)
		"1.2.840.10008.1.2.4.81":  wsireader.CompressionUnknown, // JPEG-LS near-lossless
		"1.2.840.10008.1.2.4.90":  wsireader.CompressionJP2K,
		"1.2.840.10008.1.2.4.203": wsireader.CompressionHTJ2K,
		"1.2.840.10008.1.2.4.110": wsireader.CompressionJPEGXL, // JPEG XL Lossless
		"1.2.840.10008.1.2.4.111": wsireader.CompressionJPEGXL, // JPEG XL JPEG Recompression
		"1.2.840.10008.1.2.4.112": wsireader.CompressionJPEGXL, // JPEG XL
		"1.2.840.10008.1.2.1":     wsireader.CompressionNone,
		"1.2.840.10008.1.2.5":     wsireader.CompressionUnknown, // RLE Lossless
		"1.2.840.10008.1.2.8.1":   wsireader.CompressionUnknown, // Deflated Image Frame
		"1.2.840.10008.1.2.4.92":  wsireader.CompressionUnknown, // JPEG 2000 Part 2 Multi-component
		"1.2.840.10008.1.2.4.113": wsireader.CompressionUnknown,
		"1.2.840.10008.1.2.4.67":  wsireader.CompressionUnknown,
		"":                        wsireader.CompressionUnknown,
	} {
		if got := compressionForSyntax(ts); got != want {
			t.Errorf("compressionForSyntax(%q) = %v, want %v", ts, got, want)
		}
	}
}
