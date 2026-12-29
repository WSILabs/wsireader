package svs

import (
	"fmt"
	"io"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/tiff"
	"github.com/wsilabs/wsireader/internal/tiffstrip"
)

// newAssociatedImage dispatches construction by the IFD's actual compression,
// not by image role. Canonical Aperio stores thumbnail/overview as stripped
// JPEG (assembled via ConcatenateScans) and the label as LZW; but ImageScope
// can re-export any associated image as LZW or uncompressed to match the
// pyramid's tile codec (opentile-go#29 — an LZW thumbnail must not be routed to the
// JPEG-reassembly path). JPEG (tag 7) goes through the stripped-JPEG assembler;
// every other codec (LZW / uncompressed / Deflate) goes through the
// compression-aware strip path, which reverses the predictor and stacks strips.
//
// fileSize is the size of the source r: a strip past its end fails when
// read, without allocating its byte count first (#106).
func newAssociatedImage(imageType wsireader.AssociatedType, p *tiff.Page, r io.ReaderAt, fileSize int64) (wsireader.AssociatedImage, error) {
	comp, _ := p.Compression()
	if comp == 7 { // JPEG
		return newStrippedJPEGAssociated(imageType, p, r, fileSize)
	}
	return newStrippedAssociated(imageType, p, r, fileSize)
}

// strippedJPEGAssociated is the SVS AssociatedImage implementation for
// thumbnail and overview pages. Bytes() assembles a standalone JPEG from the
// TIFF strips via internal/jpeg.ConcatenateScans, injecting the page's
// JPEGTables and, unless the page is tagged YCbCr, an APP14 "Adobe" marker
// to signal RGB colorspace (Aperio stores non-standard RGB JPEG; see
// rgbMarker).
//
// mcuW/mcuH are the JPEG MCU pixel dimensions detected once at construction
// time via jpeg.MCUSizeOf on the first strip (with JPEGTables prepended when
// the strips themselves don't carry SOF tables). Used for DRI / restart-
// interval computation in Bytes().
type strippedJPEGAssociated struct {
	imageType    wsireader.AssociatedType
	size         wsireader.Size
	stripOffsets []uint64
	stripCounts  []uint64
	jpegTables   []byte
	mcuW, mcuH   int
	rowsPerStrip int
	samples      int
	photometric  int
	reader       io.ReaderAt
	fileSize     int64
	ifdOffset    int64
	tiffTags     wsireader.TIFFTags
	slideColor   bool // built from the pyramid; see markSlideColor
}

func (a *strippedJPEGAssociated) Type() wsireader.AssociatedType { return a.imageType }
func (a *strippedJPEGAssociated) Size() wsireader.Size           { return a.size }
func (a *strippedJPEGAssociated) Compression() wsireader.Compression {
	return wsireader.CompressionJPEG
}

// Decode returns the decoded pixels. It first tries the assembled standalone
// JPEG (Bytes() via ConcatenateScans); if libjpeg rejects it (some Aperio
// strip layouts produce "extraneous bytes before marker"), it falls back to
// decoding each strip's abbreviated JPEG independently and stacking them.
func (a *strippedJPEGAssociated) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	if data, err := a.Bytes(); err == nil {
		if img, derr := assocdecode.ViaCodec(wsireader.CompressionJPEG, data, a.Size(), opts); derr == nil {
			return img, nil
		}
	}
	return a.decodeStripStack(opts)
}

// decodeStripStack decodes each strip's abbreviated JPEG (tables in
// JPEGTables, RGB via APP14 unless tagged YCbCr) and stacks them vertically
// by decoded height.
func (a *strippedJPEGAssociated) decodeStripStack(opts decoder.DecodeOptions) (*decoder.Image, error) {
	if opts.Scale > 1 {
		return nil, decoder.ErrUnsupportedScale
	}
	format, err := decoder.ResolveRGB8(opts.Format)
	if err != nil {
		return nil, fmt.Errorf("svs: %w", err)
	}
	fac, ok := decoder.GetByCompressionTag(7) // JPEG
	if !ok {
		return nil, fmt.Errorf("svs: no JPEG decoder: %w", decoder.ErrCodecUnavailable)
	}
	dec := fac.New()
	defer dec.Close()
	// Strips are read one at a time, but all of them: check them together
	// first (#106).
	if _, err := tiff.CheckStrips(a.fileSize, a.stripOffsets, a.stripCounts); err != nil {
		return nil, fmt.Errorf("svs: read associated strips: %w", err)
	}
	full := decoder.NewImageFormat(a.size.W, a.size.H, format)
	bpp := format.BytesPerPixel()
	y0 := 0
	for i := range a.stripOffsets {
		buf, err := tiff.ReadRange(a.reader, a.fileSize, a.stripOffsets[i], a.stripCounts[i])
		if err != nil {
			return nil, fmt.Errorf("svs: read associated strip %d: %w", i, err)
		}
		data := buf
		if len(a.jpegTables) > 0 {
			insert := jpeg.InsertTables
			if rgbMarker(uint32(a.photometric)) {
				insert = jpeg.InsertTablesAndAPP14
			}
			d, err := insert(buf, a.jpegTables)
			if err != nil {
				return nil, fmt.Errorf("svs: splice tables strip %d: %w", i, err)
			}
			data = d
		}
		sub, err := dec.Decode(data, decoder.DecodeOptions{Format: format})
		if err != nil {
			return nil, fmt.Errorf("svs: decode associated strip %d: %w", i, err)
		}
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
		y0 += sub.Height
	}
	return full, nil
}

func (a *strippedJPEGAssociated) Bytes() ([]byte, error) {
	fragments, err := readStrips(a.reader, a.fileSize, a.stripOffsets, a.stripCounts)
	if err != nil {
		return nil, err
	}
	if a.size.W > 0xFFFF || a.size.H > 0xFFFF {
		return nil, fmt.Errorf("svs: associated %s %dx%d exceeds SOF uint16", a.imageType, a.size.W, a.size.H)
	}

	// RestartInterval matches Python opentile's Jpeg.concatenate_scans:
	// scan_size.area // mcu_area, where scan_size is the FIRST strip's own
	// SOF dimensions (width × RowsPerStrip, pre-padding) and mcu_area comes
	// from the strip's sampling factors. A value of 0 (single-strip thumb)
	// produces no DRI marker — matching what Python's _manipulate_header
	// emits when restart_interval is 0 (the find-existing path updates the
	// payload; the insert path creates `FF DD 00 04 00 00`, which on decode
	// means "no restart"). We intentionally propagate 0 through as-is to
	// avoid emitting a useless DRI.
	ri, err := computeRestartInterval(fragments, a.mcuW, a.mcuH)
	if err != nil {
		return nil, fmt.Errorf("svs: associated %s restart interval: %w", a.imageType, err)
	}

	return jpeg.ConcatenateScans(fragments, jpeg.ConcatOpts{
		Width:           uint16(a.size.W),
		Height:          uint16(a.size.H),
		JPEGTables:      a.jpegTables,
		ColorspaceFix:   rgbMarker(uint32(a.photometric)),
		RestartInterval: ri,
	})
}

// computeRestartInterval returns the restart interval for joining the strips:
// the MCU count of one strip, from the first strip's own SOF dimensions (W × H,
// NOT the TIFF ImageWidth/RowsPerStrip, which differ when the encoder pads) and
// the MCU size derived from its sampling factors (computed once at construction
// via jpeg.MCUSizeOf and threaded through here). See jpeg.StripRestartInterval.
//
// Python opentile's Jpeg.concatenate_scans uses scan_size.area // mcu_area,
// which undercounts when the strip width isn't a multiple of the MCU width
// (CMU-1-Small-Region's 574-px thumbnail: 143 instead of 144), making Bytes()
// undecodable (WSILabs/wsitools#59). This deliberately departs from Python's
// bytes for such images.
func computeRestartInterval(fragments [][]byte, mcuW, mcuH int) (int, error) {
	if len(fragments) == 0 {
		return 0, nil
	}
	sof, err := parseFirstSOF(fragments[0])
	if err != nil {
		return 0, fmt.Errorf("parse first strip SOF: %w", err)
	}
	// A single strip still gets a DRI (as Python opentile emits): harmless.
	return jpeg.StripRestartInterval(sof, mcuW, mcuH, len(fragments) > 1)
}

// parseFirstSOF returns the first SOF0 payload from frag, parsed.
func parseFirstSOF(frag []byte) (*jpeg.SOF, error) {
	return jpeg.FirstFragmentSOF(frag)
}

// Encoding returns the abbreviated-JPEG strips + JPEGTables for
// faithful standalone re-emission (opentile-go#22). A consumer writes the strips +
// tag 347 (JPEGTables) verbatim into a fresh IFD.
func (a *strippedJPEGAssociated) Encoding() (wsireader.AssociatedEncoding, bool) {
	strips, err := readStrips(a.reader, a.fileSize, a.stripOffsets, a.stripCounts)
	if err != nil {
		return wsireader.AssociatedEncoding{}, false
	}
	return wsireader.AssociatedEncoding{
		Strips:       strips,
		Compression:  wsireader.CompressionJPEG,
		JPEGTables:   a.jpegTables,
		RowsPerStrip: a.rowsPerStrip,
		Samples:      a.samples,
		Photometric:  a.photometric,
	}, true
}

// TIFFTags returns the parsed TIFF tags of this associated image's backing IFD.
func (a *strippedJPEGAssociated) TIFFTags() (wsireader.TIFFTags, bool) {
	if a.tiffTags == nil {
		return nil, false
	}
	return a.tiffTags, true
}

// IFDOffset returns the byte offset of this associated image's backing IFD.
func (a *strippedJPEGAssociated) IFDOffset() (int64, bool) {
	if a.ifdOffset <= 0 {
		return 0, false
	}
	return a.ifdOffset, true
}

func newStrippedJPEGAssociated(imageType wsireader.AssociatedType, p *tiff.Page, r io.ReaderAt, fileSize int64) (*strippedJPEGAssociated, error) {
	iw, ok := p.ImageWidth()
	if !ok {
		return nil, fmt.Errorf("svs: associated %s ImageWidth missing", imageType)
	}
	il, ok := p.ImageLength()
	if !ok {
		return nil, fmt.Errorf("svs: associated %s ImageLength missing", imageType)
	}
	offsets, err := p.ScalarArrayU64(tiff.TagStripOffsets)
	if err != nil {
		return nil, fmt.Errorf("svs: associated %s strip offsets: %w", imageType, err)
	}
	counts, err := p.ScalarArrayU64(tiff.TagStripByteCounts)
	if err != nil {
		return nil, fmt.Errorf("svs: associated %s strip counts: %w", imageType, err)
	}
	if len(offsets) != len(counts) {
		return nil, fmt.Errorf("svs: associated %s strip tag mismatch: offsets=%d counts=%d", imageType, len(offsets), len(counts))
	}
	if len(offsets) == 0 {
		return nil, fmt.Errorf("svs: associated %s has no strips", imageType)
	}
	tables, _ := p.JPEGTables()

	// Derive MCU size once at construction time from the first strip's SOF.
	// Aperio SVS strips embed their own SOF0 segment, so the strip bytes are
	// sufficient on their own (no need to splice JPEGTables first). If the
	// strip happens to lack a SOF (unusual but possible if a vendor strips
	// per-strip headers) we fall back to 16x16 — the Aperio 4:2:0 default —
	// which preserves v0.2 behavior on those inputs.
	firstStripe, err := tiff.ReadRange(r, fileSize, offsets[0], counts[0])
	if err != nil {
		return nil, fmt.Errorf("svs: read first stripe for MCU detection: %w", err)
	}
	mcuW, mcuH := 16, 16
	if w, h, err := jpeg.MCUSizeOf(firstStripe); err == nil {
		mcuW, mcuH = w, h
	} else if len(tables) > 4 {
		// Fallback: some encoders may not embed a SOF in each strip; in that
		// case build a minimal valid JPEG header by splicing JPEGTables'
		// inner segments around the strip.
		header := []byte{0xFF, 0xD8}
		header = append(header, tables[2:len(tables)-2]...)
		assembled := append(header, firstStripe...)
		assembled = append(assembled, 0xFF, 0xD9)
		if w, h, err2 := jpeg.MCUSizeOf(assembled); err2 == nil {
			mcuW, mcuH = w, h
		}
	}

	rps, _ := p.ScalarU32(tiff.TagRowsPerStrip)
	spp, _ := p.SamplesPerPixel()
	photo, _ := p.Photometric()
	return &strippedJPEGAssociated{
		imageType:    imageType,
		size:         wsireader.Size{W: int(iw), H: int(il)},
		stripOffsets: offsets,
		stripCounts:  counts,
		jpegTables:   tables,
		mcuW:         mcuW,
		mcuH:         mcuH,
		rowsPerStrip: int(rps),
		samples:      int(spp),
		photometric:  int(photo),
		reader:       r,
		fileSize:     fileSize,
		ifdOffset:    p.IFDOffset(),
		tiffTags:     wsireader.TIFFTagsFromPage(p),
	}, nil
}

// strippedAssociated is the SVS AssociatedImage implementation for any
// non-JPEG associated image (label, and — for ImageScope re-exports —
// thumbnail/overview too). Compression varies (LZW=5 in all three CMU
// labels, but can be uncompressed or Deflate); upstream SvsLabelImage
// returns the raw first strip bytes and advertises whatever Compression the
// TIFF carries. imageType records the page's role so Type() reports it
// faithfully regardless of which codec the strips use.
type strippedAssociated struct {
	imageType    wsireader.AssociatedType
	size         wsireader.Size
	compression  wsireader.Compression
	stripOffsets []uint64
	stripCounts  []uint64
	rowsPerStrip int
	samples      int
	predictor    int
	photometric  int
	reader       io.ReaderAt
	fileSize     int64
	ifdOffset    int64
	tiffTags     wsireader.TIFFTags
	slideColor   bool // built from the pyramid; see markSlideColor
}

func (a *strippedAssociated) Type() wsireader.AssociatedType     { return a.imageType }
func (a *strippedAssociated) Size() wsireader.Size               { return a.size }
func (a *strippedAssociated) Compression() wsireader.Compression { return a.compression }

// Decode returns the faithfully-decoded label pixels. Unlike Bytes() — which
// re-encodes LZW and drops the predictor — this decompresses the strips,
// reverses Predictor=2 horizontal differencing, and interprets the samples
// as RGB(A) (opentile-go#20). Strip-based codecs only (LZW / Deflate / none); the
// CMU Aperio labels are LZW + Predictor=2.
func (a *strippedAssociated) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	strips, err := readStrips(a.reader, a.fileSize, a.stripOffsets, a.stripCounts)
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
		Strips:       strips,
	}, opts)
}

// Bytes returns the full label as a single compressed bytestream.
//
// Single-strip labels are returned as-is. Multi-strip LZW labels (typical
// for CMU fixtures) are decoded strip-by-strip, the decoded raster is
// concatenated row-major, and the result is re-encoded as a single LZW
// stream covering the full image height. This deviates from the upstream
// Python opentile 0.20.0 SvsLabelImage.get_tile((0,0)) which returns only
// strip 0 — a long-standing upstream bug; we'll file a PR there separately
// so parity can re-engage once Python lands the same fix.
func (a *strippedAssociated) Bytes() ([]byte, error) {
	if len(a.stripOffsets) == 0 || len(a.stripCounts) == 0 {
		return nil, fmt.Errorf("svs: %s has no strips", a.imageType)
	}
	if len(a.stripOffsets) == 1 {
		// Single-strip image: decode-restitch is a no-op; return as-is.
		buf, err := tiff.ReadRange(a.reader, a.fileSize, a.stripOffsets[0], a.stripCounts[0])
		if err != nil {
			return nil, fmt.Errorf("svs: read %s strip 0: %w", a.imageType, err)
		}
		return buf, nil
	}
	strips, err := readStrips(a.reader, a.fileSize, a.stripOffsets, a.stripCounts)
	if err != nil {
		return nil, err
	}
	switch a.compression {
	case wsireader.CompressionLZW:
		return reconstructLZWLabel(strips, a.rowsPerStrip, a.size.H, a.size.W, a.samples)
	case wsireader.CompressionNone:
		// Uncompressed strips are raw pixel rows; concatenating them row-major
		// yields the full-height raster (still a valid single uncompressed
		// bytestream).
		var total int
		for _, s := range strips {
			total += len(s)
		}
		out := make([]byte, 0, total)
		for _, s := range strips {
			out = append(out, s...)
		}
		return out, nil
	}
	// Other multi-strip codecs (Deflate/JPEG) would each need their own
	// restitch path; we haven't seen one in the wild yet.
	return nil, fmt.Errorf("svs: multi-strip %s compression %s unsupported", a.imageType, a.compression)
}

// Encoding returns the LZW label's source strips + tags for faithful
// standalone re-emission (opentile-go#22). The label keeps Predictor (typically 2);
// a consumer MUST emit tag 317 or the differencing isn't reversed.
func (a *strippedAssociated) Encoding() (wsireader.AssociatedEncoding, bool) {
	strips, err := readStrips(a.reader, a.fileSize, a.stripOffsets, a.stripCounts)
	if err != nil {
		return wsireader.AssociatedEncoding{}, false
	}
	return wsireader.AssociatedEncoding{
		Strips:       strips,
		Compression:  a.compression,
		Predictor:    a.predictor,
		RowsPerStrip: a.rowsPerStrip,
		Samples:      a.samples,
		Photometric:  a.photometric,
	}, true
}

// TIFFTags returns the parsed TIFF tags of this associated image's backing IFD.
func (a *strippedAssociated) TIFFTags() (wsireader.TIFFTags, bool) {
	if a.tiffTags == nil {
		return nil, false
	}
	return a.tiffTags, true
}

// IFDOffset returns the byte offset of this associated image's backing IFD.
func (a *strippedAssociated) IFDOffset() (int64, bool) {
	if a.ifdOffset <= 0 {
		return 0, false
	}
	return a.ifdOffset, true
}

func newStrippedAssociated(imageType wsireader.AssociatedType, p *tiff.Page, r io.ReaderAt, fileSize int64) (*strippedAssociated, error) {
	iw, ok := p.ImageWidth()
	if !ok {
		return nil, fmt.Errorf("svs: %s ImageWidth missing", imageType)
	}
	il, ok := p.ImageLength()
	if !ok {
		return nil, fmt.Errorf("svs: %s ImageLength missing", imageType)
	}
	offsets, err := p.ScalarArrayU64(tiff.TagStripOffsets)
	if err != nil {
		return nil, fmt.Errorf("svs: %s strip offsets: %w", imageType, err)
	}
	counts, err := p.ScalarArrayU64(tiff.TagStripByteCounts)
	if err != nil {
		return nil, fmt.Errorf("svs: %s strip counts: %w", imageType, err)
	}
	comp, _ := p.Compression()
	rps, _ := p.ScalarU32(tiff.TagRowsPerStrip)
	spp, _ := p.SamplesPerPixel()
	pred, _ := p.Predictor()
	photo, _ := p.Photometric()
	return &strippedAssociated{
		imageType:    imageType,
		size:         wsireader.Size{W: int(iw), H: int(il)},
		compression:  tiffCompressionToWSIReader(comp),
		stripOffsets: offsets,
		stripCounts:  counts,
		rowsPerStrip: int(rps),
		predictor:    int(pred),
		photometric:  int(photo),
		samples:      int(spp),
		reader:       r,
		fileSize:     fileSize,
		ifdOffset:    p.IFDOffset(),
		tiffTags:     wsireader.TIFFTagsFromPage(p),
	}, nil
}

// tiffCompressionToWSIReader maps TIFF tag 259 numeric values to the
// wsireader.Compression enum, the same set as formats/generictiff. Unknown
// codes (including vendor-specific ones) become CompressionUnknown so
// consumers can still get the raw bytes but know the codec is not
// advertised.
//
// Aperio's SVS uses JPEG, JPEG 2000 (33003, 33005), LZW and uncompressed
// data. The other codes are wsitools' archives written with
// --allow-nonconformant (WebP 50001, JPEG XL 50002, AVIF 60001, HTJ2K
// 60003), which decode as they do in a generic TIFF.
//
// Shared by both the tiled level path (tiled.go) and the associated-image
// path (this file) — kept in one place so adding a new code (e.g. LZW) is a
// single-line change covering every SVS consumer.
func tiffCompressionToWSIReader(tiffCode uint32) wsireader.Compression {
	switch tiffCode {
	case 1:
		return wsireader.CompressionNone
	case 5:
		return wsireader.CompressionLZW
	case 7:
		return wsireader.CompressionJPEG
	case 8, 32946:
		return wsireader.CompressionDeflate
	case 33003, 33005, 34712: // APERIO_JP2000_YCBC / APERIO_JP2000_RGB / JPEG 2000
		return wsireader.CompressionJP2K
	case 50001:
		return wsireader.CompressionWebP
	case 50002:
		return wsireader.CompressionJPEGXL
	case 60001:
		return wsireader.CompressionAVIF
	case 60003:
		return wsireader.CompressionHTJ2K
	}
	return wsireader.CompressionUnknown
}

// readStrips reads the strips at the given offsets/counts from r, a source
// of fileSize bytes, into memory (see tiff.ReadStrips).
func readStrips(r io.ReaderAt, fileSize int64, offsets, counts []uint64) ([][]byte, error) {
	strips, err := tiff.ReadStrips(r, fileSize, offsets, counts)
	if err != nil {
		return nil, fmt.Errorf("svs: read associated strips: %w", err)
	}
	return strips, nil
}

// thumbnailFromPyramid reports whether an SVS file's thumbnail was built
// from its pyramid, so that the slide's ICC profile describes it (#53).
// No specification says so; it was measured. On 25 files whose
// ImageDescription starts "Aperio Image Library" (Aperio Image Library
// v8.0.19 to v12.4.7, FS90, ImageScope exports, JPEG and JPEG 2000
// pyramids, slides with and without a profile), the thumbnail registers
// with a render of the pyramid at zero offset and differs only by
// resampling: mean absolute difference 1.5-10, a brightening of at most
// +5 that is about equal in R, G and B. It also covers exactly the
// scanned area, which a separate camera would not. Grundium files
// ("Aperio Image, Grundium Ocus") are built from the pyramid too but
// recolored (green +30-39 on tissue, background pushed to white, offset
// 1-2 px), so the slide's profile does not describe them; other writers
// are unmeasured.
//
// wsitools crops (crop, convert --rect) rebuild the thumbnail from the
// cropped pyramid. Through wsitools 0.48 they began "Aperio Image Library
// v<wsitools version>"; WSILabs/wsitools#220 makes that "Aperio Image,
// wsitools/<version>", with the crop geometry and the source's description
// chained after it, as an ImageScope export does (#177). On four wsitools
// crops (0.26, 0.39, 0.48) the thumbnail registers with the pyramid at zero
// offset, mean absolute difference 1.7-7.4, mean channel shift under 1, as
// ImageScope's do. wsitools#220 chains a downsample of an SVS the same way;
// it keeps the source crop's thumbnail, rebuilt from the same pixels (a 2x
// downsample: 1 px off at 1024 over a 1000 px level 0, MAD 7.5, channel
// shift under 1). wsitools conversions ("Aperio Image, wsitools/<version>",
// usually followed by "(from <source>)") have no crop chain and may carry
// the source's thumbnail, so they are left out; so are wsitools crops of
// non-SVS slides, which it writes in that form.
func thumbnailFromPyramid(md Metadata) bool {
	if DetectWriter(md.SoftwareLine).Manufacturer == "Aperio" {
		return true
	}
	rest, ok := strings.CutPrefix(md.SoftwareLine, "Aperio Image, wsitools/")
	return ok && !strings.Contains(rest, "(from") && len(md.Exports) > 0
}

// SlideColor implements wsireader.SlideColorer.
func (a *strippedJPEGAssociated) SlideColor() bool { return a.slideColor }

// SlideColor implements wsireader.SlideColorer.
func (a *strippedAssociated) SlideColor() bool { return a.slideColor }

// markSlideColor records that a, an associated image this package built,
// is described by the slide's ICC profile.
func markSlideColor(a wsireader.AssociatedImage) {
	switch a := a.(type) {
	case *strippedJPEGAssociated:
		a.slideColor = true
	case *strippedAssociated:
		a.slideColor = true
	}
}
