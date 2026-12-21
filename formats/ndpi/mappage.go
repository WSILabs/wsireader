package ndpi

import (
	"fmt"
	"io"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	"github.com/wsilabs/wsireader/internal/tiff"
	"github.com/wsilabs/wsireader/internal/tiffstrip"
)

// mapPage is an NDPI "Map" page (Magnification tag 65421 == -2.0)
// exposed as an AssociatedImage with Type() == "map". Bytes() passes
// the raw strip payload through verbatim — same shape as overviewImage
// but for the Map page type.
//
// Map pages on every Hamamatsu fixture we've seen are 8-bit grayscale
// uncompressed raster (TIFF Compression tag = 1, Photometric = 1
// MinIsBlack, BitsPerSample = 8, SamplesPerPixel = 1). The strip's
// raw bytes are width*height pixel values in row-major order. This
// differs from Macro pages which are JPEG; we read the Compression
// tag at construction time to surface the right value to consumers.
// Downstream consumers decoding the Map page need to expect a single-
// channel image, not RGB.
//
// This is a deliberate Go-side extension. Python opentile 0.20.0 does
// not surface Map pages — its `NdpiTiler` returns False from every
// non-overview series predicate, so Map pages are silently dropped.
// tifffile (which opentile sits on top of) does classify them via
// `series.name == 'Map'` in `_series_ndpi`, so we're closing an
// opentile-level scope decision rather than inventing a new category.
// Parallels the existing v0.2 NDPI label synthesis (L14).
type mapPage struct {
	size        wsireader.Size
	compression wsireader.Compression
	offset      uint64
	length      uint64
	samples     int
	photometric int
	reader      io.ReaderAt
	fileSize    int64 // size of the source; a strip past its end fails when read (#106)
}

func newMapPage(p *tiff.Page, r io.ReaderAt, fileSize int64) (*mapPage, error) {
	iw, ok := p.ImageWidth()
	if !ok {
		return nil, fmt.Errorf("ndpi: map ImageWidth missing")
	}
	il, ok := p.ImageLength()
	if !ok {
		return nil, fmt.Errorf("ndpi: map ImageLength missing")
	}
	// NDPI Map pages, like Macro pages, use StripOffsets (273) /
	// StripByteCounts (279). Map data is single-strip in every fixture
	// we've seen.
	offsets, err := p.ScalarArrayU64(tiff.TagStripOffsets)
	if err != nil {
		return nil, fmt.Errorf("ndpi: map offsets: %w", err)
	}
	counts, err := p.ScalarArrayU64(tiff.TagStripByteCounts)
	if err != nil {
		return nil, fmt.Errorf("ndpi: map counts: %w", err)
	}
	if len(offsets) != 1 || len(counts) != 1 {
		return nil, fmt.Errorf("ndpi: map expected 1 strip, got offsets=%d counts=%d", len(offsets), len(counts))
	}
	// Compression varies — the Hamamatsu fixtures we have ship Map
	// pages uncompressed (tag 1) but the format doesn't strictly
	// require it. Read the tag and map; unknown codes fall through
	// to CompressionUnknown rather than asserting JPEG like overview /
	// stripped / oneframe do.
	compTag, _ := p.Compression()
	spp, _ := p.SamplesPerPixel()
	photo, _ := p.Photometric()
	samples := int(spp)
	if samples == 0 {
		samples = 1
	}
	return &mapPage{
		size:        wsireader.Size{W: int(iw), H: int(il)},
		compression: ndpiCompressionToWSIReader(compTag),
		offset:      offsets[0],
		length:      counts[0],
		samples:     samples,
		photometric: int(photo),
		reader:      r,
		fileSize:    fileSize,
	}, nil
}

// ndpiCompressionToWSIReader maps TIFF tag 259 numeric values to the
// wsireader.Compression enum, scoped for NDPI Map pages. NDPI's pyramid
// levels and Macro pages are unconditionally JPEG, so this only
// handles the codes Map pages have been seen with — uncompressed (1)
// and JPEG (7). Additions land here as new fixtures surface them.
func ndpiCompressionToWSIReader(tiffCode uint32) wsireader.Compression {
	switch tiffCode {
	case 1:
		return wsireader.CompressionNone
	case 7:
		return wsireader.CompressionJPEG
	}
	return wsireader.CompressionUnknown
}

func (m *mapPage) Type() wsireader.AssociatedType     { return wsireader.AssociatedMap }
func (m *mapPage) Size() wsireader.Size               { return m.size }
func (m *mapPage) Compression() wsireader.Compression { return m.compression }

// Encoding returns the single uncompressed strip + tags for faithful
// standalone re-emission (opentile-go#22).
func (m *mapPage) Encoding() (wsireader.AssociatedEncoding, bool) {
	buf, err := m.readStrip()
	if err != nil {
		return wsireader.AssociatedEncoding{}, false
	}
	return wsireader.AssociatedEncoding{
		Strips:       [][]byte{buf},
		Compression:  m.compression,
		RowsPerStrip: m.size.H,
		Samples:      m.samples,
		Photometric:  m.photometric,
	}, true
}

// TIFFTags returns the parsed TIFF tags for the map page's IFD.
// NDPI map pages don't retain a parsed tiff.Page in the struct; returns nil, false.
func (m *mapPage) TIFFTags() (wsireader.TIFFTags, bool) { return nil, false }

// IFDOffset returns the byte offset of the map page's IFD.
// NDPI map pages don't record the IFD offset; returns 0, false.
func (m *mapPage) IFDOffset() (int64, bool) { return 0, false }

// Decode returns the decoded map pixels (opentile-go#20). JPEG maps decode via the
// registry; uncompressed maps (the common Hamamatsu case) decode via the
// strip path with sample interpretation.
func (m *mapPage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	if m.compression == wsireader.CompressionJPEG {
		data, err := m.Bytes()
		if err != nil {
			return nil, err
		}
		return assocdecode.ViaCodec(wsireader.CompressionJPEG, data, m.size, opts)
	}
	buf, err := m.readStrip()
	if err != nil {
		return nil, fmt.Errorf("ndpi: read map strip: %w", err)
	}
	return tiffstrip.Decode(tiffstrip.Params{
		Width:       m.size.W,
		Height:      m.size.H,
		Samples:     m.samples,
		Photometric: m.photometric,
		Compression: int(wsireader.CompressionToTIFFTag(m.compression)),
		Strips:      [][]byte{buf},
	}, opts)
}

func (m *mapPage) Bytes() ([]byte, error) {
	buf, err := m.readStrip()
	if err != nil {
		return nil, fmt.Errorf("ndpi: read map: %w", err)
	}
	return buf, nil
}

// readStrip reads the map's strip; one past the end of the file fails
// before its byte count is allocated (#106).
func (m *mapPage) readStrip() ([]byte, error) {
	return tiff.ReadRange(m.reader, m.fileSize, m.offset, m.length)
}
