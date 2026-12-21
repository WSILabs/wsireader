package generictiff

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/tiff"
	"github.com/wsilabs/wsireader/internal/tifflzw"
	"github.com/wsilabs/wsireader/internal/tiffstrip"
)

// errUnsupportedAssociatedShape is returned by [newAssociatedImage]
// for IFD shapes we don't read in v0.10:
//
//   - Multi-strip Deflate (the re-encode side isn't implemented in
//     v0.10 — flate writers exist in stdlib but compose differently
//     from the LZW reuse pattern).
//   - Tiled associated images (rare; OME emits these but its own
//     format reader handles them).
//
// Tiler's Associated() builder filters these out silently: the IFD
// is recognized but not exposed.
var errUnsupportedAssociatedShape = errors.New("generic: associated image shape unsupported in v0.10")

// associatedImage is the generic-TIFF AssociatedImage. Bytes are
// read eagerly at construction time and cached — associated images
// are typically <2 MB so the memory cost is fine, and it lets the
// constructor enforce the supported-shape check up front.
type associatedImage struct {
	imageType   wsireader.AssociatedType
	size        wsireader.Size
	compression wsireader.Compression
	bytes       []byte
	// Retained for the faithful Decode() strip path (LZW/Deflate/None),
	// where bytes (re-encoded) is lossy. nil for image-codec associated
	// images, which decode bytes directly via the registry.
	info      associatedSourceInfo
	rawStrips [][]byte
	ifdOffset int64
	tiffTags  wsireader.TIFFTags
}

func (a *associatedImage) Type() wsireader.AssociatedType     { return a.imageType }
func (a *associatedImage) Size() wsireader.Size               { return a.size }
func (a *associatedImage) Compression() wsireader.Compression { return a.compression }

// Bytes returns the associated image's compressed bytes. A JPEG is returned
// as one self-contained stream (WSILabs/wsitools#59): stripped JPEGs keep
// their DQT/DHT in JPEGTables (347) and may be one JPEG per strip, so the raw
// strip concatenation isn't decodable on its own. Other codecs are unchanged.
func (a *associatedImage) Bytes() ([]byte, error) {
	if a.compression == wsireader.CompressionJPEG {
		return a.standaloneJPEG()
	}
	out := make([]byte, len(a.bytes))
	copy(out, a.bytes)
	return out, nil
}

// separateJPEGStrips reports the libtiff "one complete JPEG per strip" layout
// (strip 1 starts with SOI), as opposed to one JPEG split across strips at
// restart markers.
func (a *associatedImage) separateJPEGStrips() bool {
	return len(a.rawStrips) > 1 && len(a.rawStrips[1]) >= 2 &&
		a.rawStrips[1][0] == 0xFF && a.rawStrips[1][1] == 0xD8
}

// standaloneJPEG returns the associated JPEG as one decodable stream: the
// strips joined (either layout) with JPEGTables spliced in. See jpeg.JoinStrips.
func (a *associatedImage) standaloneJPEG() ([]byte, error) {
	out, err := jpeg.JoinStrips(a.rawStrips, a.size.W, a.size.H, a.info.jpegTables, a.info.photometric == 2)
	if err != nil {
		return nil, fmt.Errorf("generic: associated %s: %w", a.imageType, err)
	}
	return out, nil
}

// newAssociatedImage dispatches on the IFD's shape (single-strip
// vs multi-strip × compression) and reads the associated-image
// bytes. Returns errUnsupportedAssociatedShape for the v0.10
// out-of-scope variants (multi-strip JPEG / Deflate, tiled).
// fileSize is the size of the source r. p is the backing TIFF page; may
// be nil (unit-test callers that build without a real TIFF page will get
// ifdOffset=0 and tiffTags=nil).
func newAssociatedImage(imageType wsireader.AssociatedType, info associatedSourceInfo, r io.ReaderAt, fileSize int64, p *tiff.Page) (*associatedImage, error) {
	if info.tiled {
		// Tiled associated images out of scope for v0.10.
		return nil, fmt.Errorf("%w: tiled associated image", errUnsupportedAssociatedShape)
	}
	if len(info.stripOffsets) == 0 {
		return nil, fmt.Errorf("generic: associated %s has no strips", imageType)
	}
	if len(info.stripOffsets) != len(info.stripCounts) {
		return nil, fmt.Errorf("generic: associated %s strip-table mismatch (%d offsets, %d counts)",
			imageType, len(info.stripOffsets), len(info.stripCounts))
	}

	// Read every strip into memory. Limit total to a sanity ceiling
	// (32 MB) so a malicious / malformed page can't OOM us. Every strip
	// must lie inside the file, so each count is at most the file size
	// and the running total can't wrap past the ceiling (#106).
	const maxAssocBytes = 32 << 20
	var total uint64
	for i, c := range info.stripCounts {
		if err := tiff.CheckRange(fileSize, info.stripOffsets[i], c); err != nil {
			return nil, fmt.Errorf("generic: associated %s strip %d: %w", imageType, i, err)
		}
		if total += c; total > maxAssocBytes {
			return nil, fmt.Errorf("generic: associated %s strips total more than %d bytes max",
				imageType, maxAssocBytes)
		}
	}

	stripBytes := make([][]byte, len(info.stripOffsets))
	for i := range info.stripOffsets {
		buf, err := tiff.ReadRange(r, fileSize, info.stripOffsets[i], info.stripCounts[i])
		if err != nil {
			return nil, fmt.Errorf("generic: associated %s read strip %d: %w", imageType, i, err)
		}
		stripBytes[i] = buf
	}

	out, ocomp, err := assembleAssociated(imageType, info, stripBytes)
	if err != nil {
		return nil, err
	}
	ai := &associatedImage{
		imageType:   imageType,
		size:        wsireader.Size{W: int(info.width), H: int(info.height)},
		compression: ocomp,
		bytes:       out,
		info:        info,
	}
	ai.rawStrips = stripBytes // faithful Decode needs the original strips
	if p != nil {
		ai.ifdOffset = p.IFDOffset()
		ai.tiffTags = wsireader.TIFFTagsFromPage(p)
	}
	return ai, nil
}

// decodeJPEGStripStack decodes each strip as an independent JPEG (the
// libtiff "one complete JPEG per strip" layout — abbreviated, tables in
// JPEGTables) and stacks them vertically into the full image. Used when the
// strips are separate JPEGs (strip[1] starts with SOI) rather than one
// restart-marker-split stream.
func (a *associatedImage) decodeJPEGStripStack(opts decoder.DecodeOptions) (*decoder.Image, error) {
	if opts.Scale > 1 {
		return nil, decoder.ErrUnsupportedScale
	}
	format, err := decoder.ResolveRGB8(opts.Format)
	if err != nil {
		return nil, fmt.Errorf("generic: %w", err)
	}
	fac, ok := decoder.GetByCompressionTag(7) // JPEG
	if !ok {
		return nil, fmt.Errorf("generic: no JPEG decoder: %w", decoder.ErrCodecUnavailable)
	}
	dec := fac.New()
	defer dec.Close()
	full := decoder.NewImageFormat(a.size.W, a.size.H, format)
	bpp := format.BytesPerPixel()
	rps := int(a.info.rowsPerStrip)
	if rps <= 0 {
		rps = a.size.H
	}
	for i, strip := range a.rawStrips {
		data := strip
		if len(a.info.jpegTables) > 0 {
			var err error
			if a.info.photometric == 2 {
				data, err = jpeg.InsertTablesAndAPP14(strip, a.info.jpegTables)
			} else {
				data, err = jpeg.InsertTables(strip, a.info.jpegTables)
			}
			if err != nil {
				return nil, fmt.Errorf("generic: splice tables strip %d: %w", i, err)
			}
		}
		sub, err := dec.Decode(data, decoder.DecodeOptions{Format: format})
		if err != nil {
			return nil, fmt.Errorf("generic: decode JPEG strip %d: %w", i, err)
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

// Decode returns the faithfully-decoded associated-image pixels (opentile-go#20).
// Image-codec associated images decode bytes through the registry; strip
// codecs (LZW/Deflate/None) decode the original strips with predictor +
// sample interpretation (bytes is a lossy re-encode for those).
func (a *associatedImage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	switch a.compression {
	case wsireader.CompressionNone, wsireader.CompressionLZW, wsireader.CompressionDeflate:
		return tiffstrip.Decode(tiffstrip.Params{
			Width:        a.size.W,
			Height:       a.size.H,
			Samples:      int(a.info.samples),
			Photometric:  int(a.info.photometric),
			Predictor:    int(a.info.predictor),
			Compression:  int(a.info.compression),
			RowsPerStrip: int(a.info.rowsPerStrip),
			Planar:       int(a.info.planar),
			Strips:       a.rawStrips,
		}, opts)
	case wsireader.CompressionJPEG:
		// Stripped JPEG associated images store DQT/DHT in JPEGTables (tag
		// 347), not inline. Two libtiff layouts: (1) one restart-marker-split
		// JPEG across strips → concat + splice tables + patch SOF height;
		// (2) one complete JPEG per strip (strip[1] starts with SOI) → decode
		// each and stack. Try (1) and fall back to (2).
		if a.separateJPEGStrips() {
			return a.decodeJPEGStripStack(opts)
		}
		data, err := a.standaloneJPEG()
		if err != nil {
			return nil, err
		}
		if img, err := assocdecode.ViaCodec(wsireader.CompressionJPEG, data, a.Size(), opts); err == nil {
			return img, nil
		}
		// Fall back to per-strip decode + stack (separate JPEGs we couldn't
		// detect from the SOI sniff).
		return a.decodeJPEGStripStack(opts)
	default:
		return assocdecode.ViaCodec(a.compression, a.bytes, a.Size(), opts)
	}
}

// Encoding returns the source strips + TIFF tags for faithful
// standalone re-emission (opentile-go#22): the original strips (not the re-encoded
// Bytes()) plus Compression/Predictor/JPEGTables/RowsPerStrip. ok=false for
// tiled associated images (no strip layout retained) and for planar ones:
// AssociatedEncoding has no PlanarConfiguration, so their strips would be
// re-emitted as chunky (the OME reader does the same).
func (a *associatedImage) Encoding() (wsireader.AssociatedEncoding, bool) {
	if len(a.rawStrips) == 0 || a.info.isPlanar() {
		return wsireader.AssociatedEncoding{}, false
	}
	return wsireader.AssociatedEncoding{
		Strips:       a.rawStrips,
		Compression:  a.compression,
		Predictor:    int(a.info.predictor),
		JPEGTables:   a.info.jpegTables,
		RowsPerStrip: int(a.info.rowsPerStrip),
		Samples:      int(a.info.samples),
		Photometric:  int(a.info.photometric),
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
func (a *associatedImage) IFDOffset() (int64, bool) {
	if a.ifdOffset <= 0 {
		return 0, false
	}
	return a.ifdOffset, true
}

// associatedSourceInfo carries the IFD-level metadata the
// associated reader needs. Built by the Tiler from the *tiff.Page
// at Open time and passed in as a value.
type associatedSourceInfo struct {
	tiled        bool   // true if TileWidth + TileLength tags are present
	width        uint32 // ImageWidth
	height       uint32 // ImageLength
	rowsPerStrip uint32 // RowsPerStrip; 0 means "all rows in one strip"
	samples      uint32 // SamplesPerPixel
	compression  uint32 // TIFF tag 259 raw value
	predictor    uint32 // TIFF tag 317 (1/0 none, 2 horizontal differencing)
	photometric  uint32 // TIFF tag 262
	planar       uint32 // TIFF tag 284 (1/0 chunky, 2 one plane per sample)
	jpegTables   []byte // tag 347 (DQT/DHT), spliced before decoding stripped JPEG
	stripOffsets []uint64
	stripCounts  []uint64
}

// isPlanar reports PlanarConfiguration 2 with more than one sample: strips
// hold one sample each, all of plane 0's rows, then plane 1's, and so on.
// With one sample the layout is the same as chunky.
func (i associatedSourceInfo) isPlanar() bool {
	return i.planar == tiffstrip.PlanarSeparate && i.samples > 1
}

// assembleAssociated builds the final byte buffer for the
// associated image based on its compression + strip layout.
//
// Per spec §6 reader-path table:
//
//	Single-strip uncompressed/JPEG/LZW/Deflate → trivial passthrough
//	Multi-strip uncompressed                   → concat strip bytes
//	Multi-strip JPEG (libtiff RST layout)      → concat strip bytes
//	Multi-strip LZW                            → decode each strip,
//	                                              concat raw, re-encode
//	                                              as single LZW
//	Multi-strip Deflate                        → unsupported in v0.10
func assembleAssociated(imageType wsireader.AssociatedType, info associatedSourceInfo, strips [][]byte) ([]byte, wsireader.Compression, error) {
	if len(strips) == 1 {
		// Single-strip path: the strip bytes ARE the associated
		// image bytes for any compression we support.
		out := make([]byte, len(strips[0]))
		copy(out, strips[0])
		return out, mapCompression(info.compression), nil
	}

	// Multi-strip path: dispatch by compression.
	switch info.compression {
	case 1: // None
		return concatStrips(strips), wsireader.CompressionNone, nil
	case 7: // JPEG
		// libtiff's default multi-strip JPEG layout splits a single
		// JPEG at byte boundaries between restart markers (RST0..7).
		// Concatenating the strip bytes reproduces the original JPEG —
		// SVS, Philips, OME, and generic libtiff outputs all do this.
		// The PlanarConfiguration=2 case where each strip is its own
		// JPEG is already excluded by the spec (OME-specific quirk).
		// Verified against CMU-1.svs's stripped thumbnail (IFD 1):
		// 46 strips concatenate to a valid JPEG (SOI...EOI, 143,874 bytes).
		return concatStrips(strips), wsireader.CompressionJPEG, nil
	case 5: // LZW
		out, err := reconstructMultiStripLZW(strips, info)
		if err != nil {
			return nil, wsireader.CompressionUnknown, fmt.Errorf("generic: associated %s LZW: %w", imageType, err)
		}
		return out, wsireader.CompressionLZW, nil
	case 8, 32946: // Deflate / Adobe Deflate (multi-strip)
		return nil, wsireader.CompressionUnknown,
			fmt.Errorf("%w: multi-strip Deflate (associated %s)", errUnsupportedAssociatedShape, imageType)
	default:
		return nil, wsireader.CompressionUnknown,
			fmt.Errorf("%w: multi-strip compression %d (associated %s)",
				errUnsupportedAssociatedShape, info.compression, imageType)
	}
}

// concatStrips returns a single buffer holding every strip's bytes
// concatenated in offset order. For multi-strip uncompressed and
// JPEG layouts (libtiff default), this reproduces the original
// image bytes verbatim.
func concatStrips(strips [][]byte) []byte {
	var size int
	for _, s := range strips {
		size += len(s)
	}
	out := make([]byte, 0, size)
	for _, s := range strips {
		out = append(out, s...)
	}
	return out
}

// reconstructMultiStripLZW decodes each TIFF strip's LZW-compressed
// payload, concatenates the decoded raster row-major, and re-encodes
// as a single LZW stream covering the full image. Same algorithm as
// formats/svs/lzwlabel.go's reconstructLZWLabel — duplicated here
// to avoid pulling SVS into the generic package's import graph;
// future refactor could promote to internal/tiffstrip.
//
// Returns an LZW bytestream that the consumer can decode via any
// TIFF-LZW reader using the page's standard tag values
// (BitsPerSample=8, SamplesPerPixel from info, ImageWidth/Length,
// MSB bit ordering).
//
// A planar image (PlanarConfiguration 2) decodes the same way, but each strip
// holds one sample and each plane restarts at row 0, so the raster is the
// planes one after another (what concatStrips gives uncompressed planar data).
func reconstructMultiStripLZW(strips [][]byte, info associatedSourceInfo) ([]byte, error) {
	imgW, imgH := int(info.width), int(info.height)
	samples := int(info.samples)
	if samples == 0 {
		samples = 1
	}
	// Before any arithmetic on the sizes (samples × strips per plane below).
	if !tiffstrip.FitsInt(imgW, imgH, samples) {
		return nil, fmt.Errorf("%dx%d image with %d samples: size out of range", imgW, imgH, samples)
	}
	rps := int(info.rowsPerStrip)
	stripSamples, perPlane := samples, len(strips)
	if info.isPlanar() {
		// Several strips are normal here even without RowsPerStrip: at least
		// one per plane.
		if rps == 0 || rps > imgH {
			rps = imgH
		}
		stripSamples = 1
		if rps > 0 {
			perPlane = (imgH + rps - 1) / rps
		}
		if len(strips) > samples*perPlane {
			strips = strips[:samples*perPlane] // extra strips — ignore
		}
	}
	if rps == 0 {
		// TIFF spec default: one strip = whole image. But we already
		// handled single-strip above; reaching here with rps=0 means
		// the IFD has multiple strips with no RowsPerStrip — invalid.
		return nil, fmt.Errorf("multi-strip LZW with no RowsPerStrip (got %d strips)", len(strips))
	}
	rps = min(rps, imgH)
	needed := (imgH + rps - 1) / rps // strips the height needs, per plane
	expectedTotal := imgH * imgW * samples
	// Each strip decodes only as far as its rows (tiffstrip.Inflate), and the
	// raster is reserved at what the strips can hold (tiffstrip.SizeHint), so
	// the tags alone can't make this allocate.
	raster := make([]byte, 0, tiffstrip.SizeHint(tiffstrip.CompLZW, strips, expectedTotal))

	for i, strip := range strips {
		k := i % perPlane
		if k >= needed {
			continue // extra strips beyond image height — ignore
		}
		// Last strip (of the image, or of a plane) may have fewer rows.
		rowsThisStrip := min(rps, imgH-k*rps)
		expectedThisStrip := rowsThisStrip * imgW * stripSamples
		decoded, err := tiffstrip.Inflate(tiffstrip.CompLZW, strip, expectedThisStrip)
		if err != nil {
			return nil, fmt.Errorf("strip %d decode: %w", i, err)
		}
		if len(decoded) < expectedThisStrip {
			return nil, fmt.Errorf("strip %d short: got %d bytes, want %d (rows=%d w=%d samples=%d)",
				i, len(decoded), expectedThisStrip, rowsThisStrip, imgW, stripSamples)
		}
		raster = append(raster, decoded...)
	}
	if len(raster) != expectedTotal {
		return nil, fmt.Errorf("raster size %d != expected %d (h=%d w=%d samples=%d)",
			len(raster), expectedTotal, imgH, imgW, samples)
	}

	var out bytes.Buffer
	w := tifflzw.NewWriter(&out, tifflzw.MSB, 8)
	if _, err := w.Write(raster); err != nil {
		return nil, fmt.Errorf("re-encode: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("re-encode close: %w", err)
	}
	return out.Bytes(), nil
}

// mapCompression mirrors tiledImage.tiffCompressionToWSIReader so the
// associated image reports the same enum for the same TIFF tag value.
func mapCompression(comp uint32) wsireader.Compression {
	return tiffCompressionToWSIReader(comp)
}
