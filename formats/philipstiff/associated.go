package philipstiff

import (
	"fmt"
	"io"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// associatedImage is the Philips wsireader.AssociatedImage implementation
// for label / macro / thumbnail pages.
//
// Philips stores associated images as single-strip JPEG-compressed pages
// (Compression=7, no TileWidth/Length tags). Bytes() reads the strip data,
// splices the page's JPEGTables before SOS — no APP14, since Philips
// encodes standard YCbCr — and returns the result. Direct port of
// PhilipsAssociatedTiffImage / PhilipsThumbnailTiffImage's NativeTiledTiffImage
// inheritance: tiled_size = (1, 1), get_tile(0,0) reads the lone strip
// + splices tables (philips_tiff_image.py:32-75 + tiff_image.py:490-498).
type associatedImage struct {
	imageType    wsireader.AssociatedType
	size         wsireader.Size
	compression  wsireader.Compression
	stripOffsets []uint64
	stripCounts  []uint64
	jpegTables   []byte
	samples      int
	photometric  int
	predictor    int
	rowsPerStrip int
	reader       io.ReaderAt
	tiffTags     wsireader.TIFFTags
}

func (a *associatedImage) Type() wsireader.AssociatedType     { return a.imageType }
func (a *associatedImage) Size() wsireader.Size               { return a.size }
func (a *associatedImage) Compression() wsireader.Compression { return a.compression }

// Encoding returns the strip source + tags for faithful standalone
// re-emission (opentile-go#22).
func (a *associatedImage) Encoding() (wsireader.AssociatedEncoding, bool) {
	if len(a.stripOffsets) == 0 {
		return wsireader.AssociatedEncoding{}, false
	}
	strips := make([][]byte, len(a.stripOffsets))
	for i := range a.stripOffsets {
		buf := make([]byte, a.stripCounts[i])
		if err := tiff.ReadAtFull(a.reader, buf, int64(a.stripOffsets[i])); err != nil {
			return wsireader.AssociatedEncoding{}, false
		}
		strips[i] = buf
	}
	return wsireader.AssociatedEncoding{
		Strips:       strips,
		Compression:  a.compression,
		Predictor:    a.predictor,
		JPEGTables:   a.jpegTables,
		RowsPerStrip: a.rowsPerStrip,
		Samples:      a.samples,
		Photometric:  a.photometric,
	}, true
}

// TIFFTags returns the parsed TIFF tags of this associated image's backing IFD.
func (a *associatedImage) TIFFTags() (wsireader.TIFFTags, bool) {
	if a.tiffTags == nil {
		return nil, false
	}
	return a.tiffTags, true
}

// IFDOffset returns the byte offset of this associated image's backing IFD.
// Philips TIFF format doesn't record per-associated IFD offsets; always returns ok=false.
func (a *associatedImage) IFDOffset() (int64, bool) { return 0, false }

// Decode returns the decoded associated-image pixels via the registered
// codec decoder (opentile-go#20). Bytes() already returns a faithful standalone
// codec stream for these JPEG associated images.
func (a *associatedImage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	data, err := a.Bytes()
	if err != nil {
		return nil, err
	}
	return assocdecode.ViaCodec(a.Compression(), data, opts)
}

func (a *associatedImage) Bytes() ([]byte, error) {
	if len(a.stripOffsets) == 0 {
		return nil, fmt.Errorf("philips: associated %s has no strips", a.imageType)
	}
	if len(a.stripOffsets) > 1 {
		// Our 4 fixtures all have single-strip associated images. Multi-
		// strip would require ConcatenateScans-style assembly (see
		// formats/svs/associated.go); leave it as a clear error rather
		// than silently returning the first strip.
		return nil, fmt.Errorf("philips: associated %s has %d strips; multi-strip not yet supported",
			a.imageType, len(a.stripOffsets))
	}
	buf := make([]byte, a.stripCounts[0])
	if err := tiff.ReadAtFull(a.reader, buf, int64(a.stripOffsets[0])); err != nil {
		return nil, fmt.Errorf("philips: read associated %s strip: %w", a.imageType, err)
	}
	if a.compression != wsireader.CompressionJPEG || len(a.jpegTables) == 0 {
		return buf, nil
	}
	out, err := jpeg.InsertTables(buf, a.jpegTables)
	if err != nil {
		return nil, fmt.Errorf("philips: splice tables for associated %s: %w", a.imageType, err)
	}
	return out, nil
}

// newAssociatedImage builds an AssociatedImage from a Philips
// label/macro/thumbnail page. Reads StripOffsets/StripByteCounts and
// JPEGTables; the type label is supplied by the caller (mapped from
// the description-substring classifier).
func newAssociatedImage(imageType wsireader.AssociatedType, p *tiff.Page, r io.ReaderAt) (*associatedImage, error) {
	iw, ok := p.ImageWidth()
	if !ok {
		return nil, fmt.Errorf("philips: associated %s missing ImageWidth", imageType)
	}
	il, ok := p.ImageLength()
	if !ok {
		return nil, fmt.Errorf("philips: associated %s missing ImageLength", imageType)
	}
	soffs, err := p.ScalarArrayU64(tiff.TagStripOffsets)
	if err != nil {
		return nil, fmt.Errorf("philips: associated %s StripOffsets: %w", imageType, err)
	}
	scnts, err := p.ScalarArrayU64(tiff.TagStripByteCounts)
	if err != nil {
		return nil, fmt.Errorf("philips: associated %s StripByteCounts: %w", imageType, err)
	}
	if len(soffs) != len(scnts) {
		return nil, fmt.Errorf("philips: associated %s strip table mismatch: offsets=%d counts=%d",
			imageType, len(soffs), len(scnts))
	}
	comp, _ := p.Compression()
	ocomp := tiffCompressionToWSIReader(comp)
	spp, _ := p.SamplesPerPixel()
	photo, _ := p.Photometric()
	pred, _ := p.Predictor()
	rps, _ := p.ScalarU32(tiff.TagRowsPerStrip)

	var jpegTables []byte
	if ocomp == wsireader.CompressionJPEG {
		if tb, ok := p.JPEGTables(); ok {
			jpegTables = tb
		}
	}

	return &associatedImage{
		imageType:    imageType,
		size:         wsireader.Size{W: int(iw), H: int(il)},
		compression:  ocomp,
		stripOffsets: soffs,
		stripCounts:  scnts,
		jpegTables:   jpegTables,
		samples:      int(spp),
		photometric:  int(photo),
		predictor:    int(pred),
		rowsPerStrip: int(rps),
		reader:       r,
		tiffTags:     wsireader.TIFFTagsFromPage(p),
	}, nil
}
