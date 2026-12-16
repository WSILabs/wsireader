package ometiff

import (
	"fmt"
	"io"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/tiff"
	"github.com/wsilabs/wsireader/internal/tiffstrip"
)

// associatedImage is the OME wsireader.AssociatedImage implementation
// for macro / label / thumbnail Image entries. Bytes() returns the
// page's single-strip JPEG payload (with optional JPEGTables splice
// for OME files that carry them — Leica fixtures don't).
//
// Mirrors Philips's associated.go shape. OME associated images are
// typically single-strip stripped JPEGs; their pyramid (lower
// resolutions via the page's own SubIFDs) is NOT exposed by upstream
// or by us.
type associatedImage struct {
	imageType    wsireader.AssociatedType
	size         wsireader.Size
	compression  wsireader.Compression
	stripOffsets []uint64
	stripCounts  []uint64
	jpegTables   []byte
	samples      int // SamplesPerPixel (planar JPEG reassembly)
	rowsPerStrip int
	predictor    int // TIFF tag 317 (1/0 none, 2 horizontal differencing) — for LZW/Deflate strip decode
	planar       int // PlanarConfiguration (2 = separate R/G/B planes)
	photometric  int
	reader       io.ReaderAt
	tiffTags     wsireader.TIFFTags
}

func (a *associatedImage) Type() wsireader.AssociatedType     { return a.imageType }
func (a *associatedImage) Size() wsireader.Size               { return a.size }
func (a *associatedImage) Compression() wsireader.Compression { return a.compression }

// Encoding returns the strip source + tags for faithful standalone
// re-emission (opentile-go#22). ok=false for PlanarConfiguration=2 pages (Leica
// macro) — not representable as a simple single-IFD strip copy.
func (a *associatedImage) Encoding() (wsireader.AssociatedEncoding, bool) {
	if a.planar == 2 || len(a.stripOffsets) == 0 {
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
		JPEGTables:   a.jpegTables,
		RowsPerStrip: a.rowsPerStrip,
		Samples:      a.samples,
		Photometric:  a.photometric,
		Predictor:    a.predictor,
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
// OME-TIFF format doesn't record per-associated IFD offsets; always returns ok=false.
func (a *associatedImage) IFDOffset() (int64, bool) { return 0, false }

// Decode returns the faithfully-decoded associated-image pixels (opentile-go#20).
// Planar (PlanarConfiguration=2) multi-strip JPEG pages — Leica's macro is
// stored as one grayscale JPEG per (plane,row) — are reassembled per channel;
// Bytes() deliberately returns only strip 0 for Python byte-parity, so it
// can't be used for decode. Other (single-strip) JPEGs decode via Bytes().
func (a *associatedImage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	// Leica's macro is PlanarConfiguration=2 multi-strip JPEG (one grayscale
	// JPEG per plane/row) — reassembled per channel.
	if a.compression == wsireader.CompressionJPEG && a.planar == 2 && len(a.stripOffsets) > 1 {
		return a.decodePlanarJPEG(opts)
	}
	switch a.compression {
	case wsireader.CompressionNone, wsireader.CompressionLZW, wsireader.CompressionDeflate:
		// Non-self-describing strip codecs: decode every strip with predictor +
		// sample interpretation (opentile-go#23). Previously these routed through the
		// strip-0-only Bytes(), truncating multi-strip images — and an LZW
		// associated reported CompressionUnknown so it had no decoder at all.
		// Planar pages (LuCa-7color's RGB images, #42) list every strip of
		// each sample plane in turn; readAllStrips reads all of them.
		strips, err := a.readAllStrips()
		if err != nil {
			return nil, err
		}
		return tiffstrip.Decode(tiffstrip.Params{
			Width:        a.size.W,
			Height:       a.size.H,
			Samples:      a.samples,
			Photometric:  a.photometric,
			Predictor:    a.predictor,
			Compression:  int(wsireader.CompressionToTIFFTag(a.compression)),
			RowsPerStrip: a.rowsPerStrip,
			Planar:       a.planar,
			Strips:       strips,
		}, opts)
	case wsireader.CompressionJPEG:
		return a.decodeJPEG(opts)
	default:
		data, err := a.Bytes()
		if err != nil {
			return nil, err
		}
		return assocdecode.ViaCodec(a.compression, data, opts)
	}
}

// decodeJPEG decodes a non-planar JPEG associated image. Single-strip JPEGs
// keep the pre-opentile-go#23 path (Bytes() + registry) so existing OME behavior is
// byte-for-byte unchanged. Multi-strip JPEGs (opentile-go#23) mirror
// formats/generictiff: a restart-marker-split stream (libtiff default)
// concatenates — splice JPEGTables, patch the SOF to the full height; the
// "one complete JPEG per strip" layout (strip[1] starts with SOI) decodes each
// strip and stacks vertically.
func (a *associatedImage) decodeJPEG(opts decoder.DecodeOptions) (*decoder.Image, error) {
	if len(a.stripOffsets) <= 1 {
		data, err := a.Bytes()
		if err != nil {
			return nil, err
		}
		return assocdecode.ViaCodec(wsireader.CompressionJPEG, data, opts)
	}
	strips, err := a.readAllStrips()
	if err != nil {
		return nil, err
	}
	separateJPEGs := len(strips[1]) >= 2 && strips[1][0] == 0xFF && strips[1][1] == 0xD8
	if separateJPEGs {
		return a.decodeJPEGStripStack(opts, strips)
	}
	data := concatStrips(strips)
	if len(a.jpegTables) > 0 {
		if a.photometric == 2 { // RGB stored
			data, err = jpeg.InsertTablesAndAPP14(data, a.jpegTables)
		} else {
			data, err = jpeg.InsertTables(data, a.jpegTables)
		}
		if err != nil {
			return nil, fmt.Errorf("ome: splice JPEGTables for associated %s: %w", a.imageType, err)
		}
	}
	// A restart-marker-split multi-strip JPEG's SOF carries the first strip's
	// height (RowsPerStrip); patch it to the full image size.
	if a.size.W <= 0xFFFF && a.size.H <= 0xFFFF {
		if patched, perr := jpeg.ReplaceSOFDimensions(data, uint16(a.size.W), uint16(a.size.H)); perr == nil {
			data = patched
		}
	}
	if img, derr := assocdecode.ViaCodec(wsireader.CompressionJPEG, data, opts); derr == nil {
		return img, nil
	}
	// Fall back to per-strip decode + stack (separate JPEGs the SOI sniff missed).
	return a.decodeJPEGStripStack(opts, strips)
}

// decodeJPEGStripStack decodes each strip as an independent abbreviated JPEG
// (tables in JPEGTables) and stacks them vertically into the full image.
func (a *associatedImage) decodeJPEGStripStack(opts decoder.DecodeOptions, strips [][]byte) (*decoder.Image, error) {
	if opts.Scale > 1 {
		return nil, decoder.ErrUnsupportedScale
	}
	format, err := decoder.ResolveRGB8(opts.Format)
	if err != nil {
		return nil, fmt.Errorf("ome: %w", err)
	}
	fac, ok := decoder.GetByCompressionTag(7) // JPEG
	if !ok {
		return nil, fmt.Errorf("ome: no JPEG decoder: %w", decoder.ErrCodecUnavailable)
	}
	dec := fac.New()
	defer dec.Close()
	full := decoder.NewImageFormat(a.size.W, a.size.H, format)
	bpp := format.BytesPerPixel()
	rps := a.rowsPerStrip
	if rps <= 0 {
		rps = a.size.H
	}
	for i, strip := range strips {
		data := strip
		if len(a.jpegTables) > 0 {
			var err error
			if a.photometric == 2 {
				data, err = jpeg.InsertTablesAndAPP14(strip, a.jpegTables)
			} else {
				data, err = jpeg.InsertTables(strip, a.jpegTables)
			}
			if err != nil {
				return nil, fmt.Errorf("ome: splice tables strip %d: %w", i, err)
			}
		}
		sub, err := dec.Decode(data, decoder.DecodeOptions{Format: format})
		if err != nil {
			return nil, fmt.Errorf("ome: decode JPEG strip %d: %w", i, err)
		}
		y0 := i * rps
		rows := sub.Height
		if y0+rows > full.Height {
			rows = full.Height - y0
		}
		w := sub.Width
		if w > full.Width {
			w = full.Width
		}
		for y := 0; y < rows; y++ {
			copy(full.Pix[(y0+y)*full.Stride:(y0+y)*full.Stride+w*bpp], sub.Pix[y*sub.Stride:y*sub.Stride+w*bpp])
		}
	}
	return full, nil
}

// readAllStrips reads every strip of the associated image into memory.
func (a *associatedImage) readAllStrips() ([][]byte, error) {
	strips := make([][]byte, len(a.stripOffsets))
	for i := range a.stripOffsets {
		buf := make([]byte, a.stripCounts[i])
		if err := tiff.ReadAtFull(a.reader, buf, int64(a.stripOffsets[i])); err != nil {
			return nil, fmt.Errorf("ome: read associated %s strip %d: %w", a.imageType, i, err)
		}
		strips[i] = buf
	}
	return strips, nil
}

// concatStrips joins every strip's bytes in offset order. For a restart-marker-
// split multi-strip JPEG (libtiff default) this reproduces the original stream.
func concatStrips(strips [][]byte) []byte {
	var n int
	for _, s := range strips {
		n += len(s)
	}
	out := make([]byte, 0, n)
	for _, s := range strips {
		out = append(out, s...)
	}
	return out
}

// decodePlanarJPEG reassembles a PlanarConfiguration=2 multi-strip JPEG page.
// Strips are ordered plane-major (all of plane 0's rows, then plane 1, then
// plane 2), each a grayscale JPEG of RowsPerStrip rows. Each plane fills one
// output channel.
func (a *associatedImage) decodePlanarJPEG(opts decoder.DecodeOptions) (*decoder.Image, error) {
	if opts.Scale > 1 {
		return nil, decoder.ErrUnsupportedScale
	}
	format, err := decoder.ResolveRGB8(opts.Format)
	if err != nil {
		return nil, fmt.Errorf("ome: %w", err)
	}
	fac, ok := decoder.GetByCompressionTag(7) // JPEG
	if !ok {
		return nil, fmt.Errorf("ome: no JPEG decoder: %w", decoder.ErrCodecUnavailable)
	}
	dec := fac.New()
	defer dec.Close()
	w, h := a.size.W, a.size.H
	spp := a.samples
	if spp <= 0 {
		spp = 3
	}
	rps := a.rowsPerStrip
	if rps <= 0 {
		rps = 1
	}
	stripsPerPlane := (h + rps - 1) / rps
	if stripsPerPlane*spp != len(a.stripOffsets) {
		return nil, fmt.Errorf("ome: planar strip count %d != %d planes x %d strips/plane",
			len(a.stripOffsets), spp, stripsPerPlane)
	}
	full := decoder.NewImageFormat(w, h, format)
	bpp := format.BytesPerPixel()
	planes := spp
	if planes > 3 {
		planes = 3
	}
	for pl := 0; pl < planes; pl++ {
		for s := 0; s < stripsPerPlane; s++ {
			idx := pl*stripsPerPlane + s
			buf := make([]byte, a.stripCounts[idx])
			if err := tiff.ReadAtFull(a.reader, buf, int64(a.stripOffsets[idx])); err != nil {
				return nil, fmt.Errorf("ome: read planar strip %d: %w", idx, err)
			}
			data := buf
			if len(a.jpegTables) > 0 {
				if d, err := jpeg.InsertTables(buf, a.jpegTables); err == nil {
					data = d
				}
			}
			sub, err := dec.Decode(data, decoder.DecodeOptions{Format: decoder.RGB8})
			if err != nil {
				return nil, fmt.Errorf("ome: decode planar strip %d: %w", idx, err)
			}
			y0 := s * rps
			for y := 0; y < sub.Height && y0+y < h; y++ {
				srow := y * sub.Stride
				drow := (y0 + y) * full.Stride
				for x := 0; x < sub.Width && x < w; x++ {
					full.Pix[drow+x*bpp+pl] = sub.Pix[srow+x*3] // grayscale → channel pl
				}
			}
		}
	}
	if format == decoder.RGBA8 {
		for i := 3; i < len(full.Pix); i += 4 {
			full.Pix[i] = 0xFF
		}
	}
	return full, nil
}

func (a *associatedImage) Bytes() ([]byte, error) {
	if len(a.stripOffsets) == 0 {
		return nil, fmt.Errorf("ome: associated %s has no strips", a.imageType)
	}
	// A chunky multi-strip JPEG (e.g. an Aperio-style thumbnail/overview,
	// 16-row strips) is joined into one stream at its full size
	// (WSILabs/wsitools#61: returning strip 0 alone gave a 574×16 JPEG for a
	// 574×768 thumbnail).
	if a.compression == wsireader.CompressionJPEG && a.planar != 2 && len(a.stripOffsets) > 1 {
		strips := make([][]byte, len(a.stripOffsets))
		for i := range a.stripOffsets {
			strips[i] = make([]byte, a.stripCounts[i])
			if err := tiff.ReadAtFull(a.reader, strips[i], int64(a.stripOffsets[i])); err != nil {
				return nil, fmt.Errorf("ome: read associated %s strip %d: %w", a.imageType, i, err)
			}
		}
		out, err := jpeg.JoinStrips(strips, a.size.W, a.size.H, a.jpegTables, a.photometric == 2)
		if err != nil {
			return nil, fmt.Errorf("ome: associated %s: %w", a.imageType, err)
		}
		return out, nil
	}
	// OME associated images on planar=2 pages carry rowsperstrip *
	// samplesperpixel strips (e.g. Leica-1 macro: 14004 strips for a
	// 4668-row planar=2 RGB page). Python opentile silently consumes
	// only strip 0 (which is plane 0 row 0) via NdpiOneFrameImage's
	// _read_frame(0); we mirror that for byte parity. The other strips
	// are dropped — listed as a deviation alongside multi-image OME
	// exposure.
	buf := make([]byte, a.stripCounts[0])
	if err := tiff.ReadAtFull(a.reader, buf, int64(a.stripOffsets[0])); err != nil {
		return nil, fmt.Errorf("ome: read associated %s strip: %w", a.imageType, err)
	}
	if a.compression != wsireader.CompressionJPEG || len(a.jpegTables) == 0 {
		return buf, nil
	}
	out, err := jpeg.InsertTables(buf, a.jpegTables)
	if err != nil {
		return nil, fmt.Errorf("ome: splice tables for associated %s: %w", a.imageType, err)
	}
	return out, nil
}

// newAssociatedImage builds an AssociatedImage from a macro / label /
// thumbnail page. Reads StripOffsets / StripByteCounts and JPEGTables.
// The type label ("macro" / "label" / "thumbnail") is supplied by the
// caller from the OME-XML classifier output.
//
// One Open quirk: Python opentile names its overview accessor
// `get_overview()` while OME XML uses Name="macro". We map "macro"
// → Type() == "overview" to keep our public AssociatedImage.Type()
// semantics consistent across all formats (SVS / NDPI / Philips
// already use "overview").
func newAssociatedImage(imageType wsireader.AssociatedType, p *tiff.Page, r io.ReaderAt) (*associatedImage, error) {
	iw, ok := p.ImageWidth()
	if !ok {
		return nil, fmt.Errorf("ome: associated %s missing ImageWidth", imageType)
	}
	il, ok := p.ImageLength()
	if !ok {
		return nil, fmt.Errorf("ome: associated %s missing ImageLength", imageType)
	}
	soffs, err := p.ScalarArrayU64(tiff.TagStripOffsets)
	if err != nil {
		return nil, fmt.Errorf("ome: associated %s StripOffsets: %w", imageType, err)
	}
	scnts, err := p.ScalarArrayU64(tiff.TagStripByteCounts)
	if err != nil {
		return nil, fmt.Errorf("ome: associated %s StripByteCounts: %w", imageType, err)
	}
	if len(soffs) != len(scnts) {
		return nil, fmt.Errorf("ome: associated %s strip table mismatch: offsets=%d counts=%d",
			imageType, len(soffs), len(scnts))
	}
	comp, _ := p.Compression()
	ocomp := tiffCompressionToWSIReader(comp)

	var jpegTables []byte
	if ocomp == wsireader.CompressionJPEG {
		if tb, ok := p.JPEGTables(); ok {
			jpegTables = tb
		}
	}

	spp, _ := p.SamplesPerPixel()
	rps, _ := p.ScalarU32(tiff.TagRowsPerStrip)
	planar, _ := p.ScalarU32(284) // PlanarConfiguration
	photo, _ := p.Photometric()
	pred, _ := p.Predictor()

	return &associatedImage{
		imageType:    imageType,
		size:         wsireader.Size{W: int(iw), H: int(il)},
		compression:  ocomp,
		stripOffsets: soffs,
		stripCounts:  scnts,
		jpegTables:   jpegTables,
		samples:      int(spp),
		rowsPerStrip: int(rps),
		predictor:    int(pred),
		planar:       int(planar),
		photometric:  int(photo),
		reader:       r,
		tiffTags:     wsireader.TIFFTagsFromPage(p),
	}, nil
}
