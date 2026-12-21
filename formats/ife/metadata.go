package ife

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
)

// Block recovery magic values per upstream IrisCodecExtension.hpp.
// The full list is in upstream's `RecoverableValue` enum; we name
// only the ones the v0.8 reader actually validates.
const (
	recoverMetadata        uint16 = 0x5504
	recoverAttributes      uint16 = 0x5505
	recoverImageArray      uint16 = 0x550A
	recoverImageBytes      uint16 = 0x550B
	recoverICCProfile      uint16 = 0x550C
	recoverAttributesSizes uint16 = 0x5508
	recoverAttributesBytes uint16 = 0x5509
)

// MetadataBlock fields per upstream IrisCodecExtension.hpp's
// METADATA struct (56 bytes total):
//
//	off  0  u64 validation       == self offset
//	off  8  u16 recovery         (0x5504)
//	off 10  u16 codec_major
//	off 12  u16 codec_minor
//	off 14  u16 codec_build
//	off 16  u64 attributes_offset    (-> ATTRIBUTES, or NULL)
//	off 24  u64 images_offset        (-> IMAGE_ARRAY, or NULL)
//	off 32  u64 icc_color_offset     (-> ICC_PROFILE, or NULL)
//	off 40  u64 annotations_offset   (-> ANNOTATIONS, or NULL)
//	off 48  f32 microns_per_pixel    (0.0 == unknown)
//	off 52  f32 magnification        (0.0 == unknown)
const metadataBlockSize = 56

// AttributesFormat identifies the encoding scheme used for keys and
// values in the ATTRIBUTES block. Mirrors upstream's MetadataType
// enum: FREE_TEXT (1) is the I2S key/value convention; DICOM (2) is
// reserved for DICOM-style tag/value pairs (no fixture exercises it
// yet); UNDEFINED (0) is invalid.
type AttributesFormat uint8

const (
	AttributesFormatUndefined AttributesFormat = 0
	AttributesFormatFreeText  AttributesFormat = 1 // I2S, free-form UTF-8 key/value
	AttributesFormatDICOM     AttributesFormat = 2
)

// String returns a stable identifier for AttributesFormat suitable
// for log output and JSON encoding.
func (a AttributesFormat) String() string {
	switch a {
	case AttributesFormatFreeText:
		return "free-text"
	case AttributesFormatDICOM:
		return "dicom"
	case AttributesFormatUndefined:
		return "undefined"
	default:
		return fmt.Sprintf("unknown(%d)", uint8(a))
	}
}

// Metadata is the IFE-specific metadata struct. Embeds
// [wsireader.Metadata] so the cross-format common fields are
// type-asserted off the same value.
//
// v0.17 (Q4 Option B): the format-specific MicronsPerPixel (f32)
// outer field was removed because it shadowed the cross-format
// MicronsPerPixel (f64); consumers that previously read the f32 raw
// value now read the (lossless-widened) f64 via md.MPP.X/Y from the
// embedded struct.
type Metadata struct {
	wsireader.Metadata

	// MagnificationFromHeader is the RAW value of the METADATA block's f32
	// magnification field. 0 when unset. Per the Iris spec this is a
	// COEFFICIENT, not an absolute magnification: physical_mag(layer) =
	// layer.scale × magnification, so the full-resolution magnification is
	// magnification × max_scale (see wsireader.Metadata.Magnification, which
	// carries that derived value). Available separately so callers can reach
	// the verbatim header coefficient.
	MagnificationFromHeader float32

	// MPPFromHeader is the RAW microns-per-pixel from the METADATA block's f32
	// field (widened to f64). Zero when unset. Per the Iris spec this is the
	// MPP at the lowest-resolution layer, so the full-resolution MPP is
	// micronsPerPixel / max_scale (carried by wsireader.Metadata.MPP). Parallels
	// MagnificationFromHeader: this field is the verbatim header value before
	// the resolution-convention derivation (opentile-go#81).
	MPPFromHeader wsireader.MPP

	// CodecMajor / CodecMinor / CodecBuild identify the version of
	// the Iris encoder that wrote this file. Distinct from the
	// scanner software (which lives in Attributes when the encoder
	// preserves source-vendor metadata, e.g. cervix's "aperio.*"
	// keys).
	CodecMajor uint16
	CodecMinor uint16
	CodecBuild uint16

	// AttributesFormat identifies the encoding of the Attributes map
	// (FREE_TEXT or DICOM); UNDEFINED if the file has no ATTRIBUTES
	// block at all.
	AttributesFormat AttributesFormat
	// AttributesVersion is the format-version sub-field on the
	// ATTRIBUTES block header. Currently always 0 in v1.0 files.
	AttributesVersion uint16
	// Attributes is the free-form key/value map. Empty when the
	// file has no ATTRIBUTES block. Encoder-set; wsireader does
	// not normalize keys across vendors.
	Attributes map[string]string
}

// readMetadata parses a complete METADATA block + sub-blocks
// (ATTRIBUTES, IMAGE_ARRAY for associated images, ICC_PROFILE) at
// the given offset. ANNOTATIONS is read for offset validation only;
// its contents are not parsed (v0.9+; tracked as L25).
//
// Returns the IFE Metadata + the associated images slice + the ICC
// profile bytes (or nil).
//
// maxScale is the finest layer's scale (the largest LAYER_EXTENTS scale =
// api[0].Scale), needed to resolve the header's scale-relative magnification /
// MPP into full-resolution values — see applyResolutionConvention.
func readMetadata(r io.ReaderAt, off uint64, fileSize int64, maxScale float64) (Metadata, []wsireader.AssociatedImage, []byte, error) {
	var md Metadata
	if int64(off)+metadataBlockSize > fileSize {
		return md, nil, nil, fmt.Errorf("ife: METADATA off 0x%x past EOF", off)
	}
	buf := make([]byte, metadataBlockSize)
	if _, err := r.ReadAt(buf, int64(off)); err != nil {
		return md, nil, nil, fmt.Errorf("ife: read METADATA: %w", err)
	}
	validation := binary.LittleEndian.Uint64(buf[0:8])
	if validation != off {
		return md, nil, nil, fmt.Errorf("ife: METADATA validation 0x%x != offset 0x%x",
			validation, off)
	}
	recovery := binary.LittleEndian.Uint16(buf[8:10])
	if recovery != recoverMetadata {
		return md, nil, nil, fmt.Errorf("ife: METADATA recovery 0x%04x != 0x%04x", recovery, recoverMetadata)
	}
	md.CodecMajor = binary.LittleEndian.Uint16(buf[10:12])
	md.CodecMinor = binary.LittleEndian.Uint16(buf[12:14])
	md.CodecBuild = binary.LittleEndian.Uint16(buf[14:16])
	// v0.20: Writer = "iris/<CodecMajor>.<CodecMinor>.<CodecBuild>".
	// The Iris codec is the IFE writer; ImageDescription (when present)
	// is preserved source-format metadata (e.g., Aperio GT450 on the
	// cervix fixture — the SOURCE SCANNER that produced the SVS that
	// was later re-encoded into IFE), NOT the IFE writer.
	md.Writer = fmt.Sprintf("iris/%d.%d.%d", md.CodecMajor, md.CodecMinor, md.CodecBuild)
	attrsOff := binary.LittleEndian.Uint64(buf[16:24])
	imagesOff := binary.LittleEndian.Uint64(buf[24:32])
	iccOff := binary.LittleEndian.Uint64(buf[32:40])
	// annotations_offset at 40:48 — read for forward-compat but not parsed in v0.8.
	mppF32 := math.Float32frombits(binary.LittleEndian.Uint32(buf[48:52]))
	md.MagnificationFromHeader = math.Float32frombits(binary.LittleEndian.Uint32(buf[52:56]))

	// v0.17 cross-format MPP: the IFE METADATA block carries a single
	// f32 microns_per_pixel value applied to both axes — the spec
	// doesn't allow anisotropic pixels. Widen f32→f64 (lossless). This is
	// the RAW header value (MPP at scale 1); the convention below derives
	// the full-resolution MPP from it.
	if mppF32 > 0 {
		md.MPPFromHeader = wsireader.MPP{X: float64(mppF32), Y: float64(mppF32)}
	}

	// Iris convention: the METADATA header stores scale-relative quantities,
	// not absolute L0 values — magnification is a coefficient and MPP is at
	// scale 1. Derive the full-resolution Magnification/MPP from max_scale.
	applyResolutionConvention(&md, maxScale)

	if attrsOff != NullOffset && attrsOff != 0 {
		fmtType, ver, kvs, err := readAttributes(r, attrsOff, fileSize)
		if err != nil {
			return md, nil, nil, fmt.Errorf("ife: ATTRIBUTES: %w", err)
		}
		md.AttributesFormat = fmtType
		md.AttributesVersion = ver
		md.Attributes = kvs

		// v0.17 cross-format wiring from ATTRIBUTES:
		//
		//   - "tiff.ImageDescription" (the IFE encoder preserves the
		//     source slide's ImageDescription tag verbatim under this
		//     key — observed on cervix_2x's GT450-derived fixture) →
		//     cross.ImageDescription. Other IFE fixtures may store
		//     their description under a different key; consumers
		//     wanting raw access read md.Attributes directly.
		//
		//   - Every attribute (typed or untyped) → "iris.<key>"
		//     Properties for cross-format vendor passthrough so
		//     consumers can reach format-specific fields without
		//     reaching back into md.Attributes.
		populateIFECrossFields(&md.Metadata, kvs)
	} else {
		md.AttributesFormat = AttributesFormatUndefined
	}

	var assoc []wsireader.AssociatedImage
	if imagesOff != NullOffset && imagesOff != 0 {
		var err error
		assoc, err = readImageArray(r, imagesOff, fileSize)
		if err != nil {
			return md, nil, nil, fmt.Errorf("ife: IMAGE_ARRAY: %w", err)
		}
	}

	var icc []byte
	if iccOff != NullOffset && iccOff != 0 {
		var err error
		icc, err = readICCProfile(r, iccOff, fileSize)
		if err != nil {
			return md, nil, nil, fmt.Errorf("ife: ICC_PROFILE: %w", err)
		}
	}

	return md, assoc, icc, nil
}

// applyResolutionConvention sets the cross-format L0 Magnification/MPP from the
// raw IFE METADATA header values per the Iris convention, given maxScale (the
// finest layer's scale = the largest LAYER_EXTENTS scale = api[0].Scale).
//
// Iris numbers layers in REVERSE (layer 0 = lowest resolution) and the METADATA
// header stores SCALE-RELATIVE quantities, not absolute full-resolution values:
//
//   - magnification is a COEFFICIENT: physical_mag(layer) = layer.scale ×
//     magnification, so the full-resolution magnification is
//     magnification × max_scale.
//   - micronsPerPixel is anchored at the lowest-resolution layer, so the
//     full-resolution MPP is micronsPerPixel / max_scale.
//
// These are the exact inverse of the Iris-Codec encoder, which writes
//
//	micronsPerPixel = openslide_MPP_X         * front().downsample  // MPP_finest × max_scale
//	magnification   = openslide_objective_power / front().downsample // objective / max_scale
//
// (front().downsample == max_scale). See Iris-Codec/src/IrisCodecEncoder.cpp
// READ_OPENSLIDE_METADATA + Iris-Headers/include/IrisCodecTypes.hpp field docs.
// No-op when maxScale ≤ 0 or the header field is unset (the value stays zero).
func applyResolutionConvention(md *Metadata, maxScale float64) {
	if maxScale <= 0 {
		return
	}
	if md.MagnificationFromHeader > 0 {
		md.Magnification = float64(md.MagnificationFromHeader) * maxScale
	}
	if !md.MPPFromHeader.IsZero() {
		md.MPP = wsireader.MPP{
			X: md.MPPFromHeader.X / maxScale,
			Y: md.MPPFromHeader.Y / maxScale,
		}
	}
}

// populateIFECrossFields copies the parsed IFE ATTRIBUTES map onto
// the cross-format wsireader.Metadata: surface known keys onto typed
// fields (ImageDescription) and mirror every attribute under the
// "iris." Properties namespace so cross-format consumers can reach
// vendor-specific data without parsing md.Attributes themselves.
//
// Added in v0.17. v0.20: also populates Writer from the ImageDescription
// first line when present (IFE encoder passthrough of source vendor info).
func populateIFECrossFields(cross *wsireader.Metadata, kvs map[string]string) {
	for k, v := range kvs {
		// Surface every attribute, regardless of source vendor. The
		// IFE encoder may pass through arbitrary keys from the
		// originating scanner (cervix carries 24 attributes spanning
		// "tiff.*", "aperio.*"); preserving the original vendor
		// prefix under "iris." keeps the provenance visible.
		cross.SetProperty("iris."+k, v)
	}
	// "tiff.ImageDescription" carries the source slide's
	// ImageDescription tag verbatim when the IFE encoder preserves
	// it. Empty string and missing key both fall through unchanged.
	// Note: Writer is NOT set from this string — IFE's writer is the
	// Iris codec (set from CodecMajor/Minor/Build above). ImageDescription
	// here identifies the source scanner that produced the original
	// slide before IFE re-encoding.
	if v, ok := kvs["tiff.ImageDescription"]; ok && v != "" {
		cross.ImageDescription = v
	}
}

// ATTRIBUTES block layout (29 B header):
//
//	off  0  u64 validation
//	off  8  u16 recovery     (0x5505)
//	off 10  u8  format       (AttributesFormat)
//	off 11  u16 version
//	off 13  u64 lengths_offset    (-> ATTRIBUTES_SIZES)
//	off 21  u64 byte_array_offset (-> ATTRIBUTES_BYTES)
const attributesBlockSize = 29

// ATTRIBUTES_SIZES (16 B header + N×6 B entries):
//
//	header: validation:u64, recovery:u16, entry_size:u16, entry_n:u32
//	entry:  key_size:u16, value_size:u32
const attributesSizesEntry = 6

// ATTRIBUTES_BYTES (14 B header + concatenated key/value bytes).
//
//	header: validation:u64, recovery:u16, entry_n:u32
const attributesBytesHeaderSize = 14

func readAttributes(r io.ReaderAt, off uint64, fileSize int64) (AttributesFormat, uint16, map[string]string, error) {
	if int64(off)+attributesBlockSize > fileSize {
		return 0, 0, nil, fmt.Errorf("ATTRIBUTES off 0x%x past EOF", off)
	}
	hdr := make([]byte, attributesBlockSize)
	if _, err := r.ReadAt(hdr, int64(off)); err != nil {
		return 0, 0, nil, fmt.Errorf("read header: %w", err)
	}
	validation := binary.LittleEndian.Uint64(hdr[0:8])
	if validation != off {
		return 0, 0, nil, fmt.Errorf("validation 0x%x != offset 0x%x", validation, off)
	}
	if got := binary.LittleEndian.Uint16(hdr[8:10]); got != recoverAttributes {
		return 0, 0, nil, fmt.Errorf("recovery 0x%04x != 0x%04x", got, recoverAttributes)
	}
	fmtType := AttributesFormat(hdr[10])
	version := binary.LittleEndian.Uint16(hdr[11:13])
	lenOff := binary.LittleEndian.Uint64(hdr[13:21])
	bytesOff := binary.LittleEndian.Uint64(hdr[21:29])

	if fmtType == AttributesFormatUndefined {
		return fmtType, version, map[string]string{}, nil
	}
	// v0.8 only handles FREE_TEXT; DICOM is rejected explicitly so a
	// future fixture surfaces the gap rather than silently mis-parsing.
	if fmtType == AttributesFormatDICOM {
		return fmtType, version, nil, errors.New("DICOM attributes format is not supported in v0.8")
	}
	if fmtType != AttributesFormatFreeText {
		return fmtType, version, nil, fmt.Errorf("unknown attributes format %d", uint8(fmtType))
	}

	entryN, sizes, err := readAttributesSizes(r, lenOff, fileSize)
	if err != nil {
		return fmtType, version, nil, fmt.Errorf("ATTRIBUTES_SIZES: %w", err)
	}
	if entryN == 0 {
		return fmtType, version, map[string]string{}, nil
	}
	kvs, err := readAttributesBytes(r, bytesOff, sizes, fileSize)
	if err != nil {
		return fmtType, version, nil, fmt.Errorf("ATTRIBUTES_BYTES: %w", err)
	}
	return fmtType, version, kvs, nil
}

// attrSize is one (key_size, value_size) pair from ATTRIBUTES_SIZES.
type attrSize struct {
	KeySize   uint16
	ValueSize uint32
}

func readAttributesSizes(r io.ReaderAt, off uint64, fileSize int64) (uint32, []attrSize, error) {
	if int64(off)+blockHeaderValidation > fileSize {
		return 0, nil, fmt.Errorf("hdr off 0x%x past EOF", off)
	}
	hdr := make([]byte, blockHeaderValidation)
	if _, err := r.ReadAt(hdr, int64(off)); err != nil {
		return 0, nil, fmt.Errorf("read hdr: %w", err)
	}
	validation := binary.LittleEndian.Uint64(hdr[0:8])
	if validation != off {
		return 0, nil, fmt.Errorf("validation 0x%x != offset 0x%x", validation, off)
	}
	if got := binary.LittleEndian.Uint16(hdr[8:10]); got != recoverAttributesSizes {
		return 0, nil, fmt.Errorf("recovery 0x%04x != 0x%04x", got, recoverAttributesSizes)
	}
	entrySize := binary.LittleEndian.Uint16(hdr[10:12])
	if entrySize != attributesSizesEntry {
		return 0, nil, fmt.Errorf("entry_size %d != %d", entrySize, attributesSizesEntry)
	}
	entryN := binary.LittleEndian.Uint32(hdr[12:16])
	bodySize := int64(entryN) * int64(entrySize)
	if int64(off)+blockHeaderValidation+bodySize > fileSize {
		return 0, nil, fmt.Errorf("body would extend past EOF")
	}
	body := make([]byte, bodySize)
	if _, err := r.ReadAt(body, int64(off)+blockHeaderValidation); err != nil {
		return 0, nil, fmt.Errorf("read body: %w", err)
	}
	out := make([]attrSize, entryN)
	for i := uint32(0); i < entryN; i++ {
		base := i * uint32(entrySize)
		out[i].KeySize = binary.LittleEndian.Uint16(body[base : base+2])
		out[i].ValueSize = binary.LittleEndian.Uint32(body[base+2 : base+6])
	}
	return entryN, out, nil
}

func readAttributesBytes(r io.ReaderAt, off uint64, sizes []attrSize, fileSize int64) (map[string]string, error) {
	if int64(off)+attributesBytesHeaderSize > fileSize {
		return nil, fmt.Errorf("hdr off 0x%x past EOF", off)
	}
	hdr := make([]byte, attributesBytesHeaderSize)
	if _, err := r.ReadAt(hdr, int64(off)); err != nil {
		return nil, fmt.Errorf("read hdr: %w", err)
	}
	validation := binary.LittleEndian.Uint64(hdr[0:8])
	if validation != off {
		return nil, fmt.Errorf("validation 0x%x != offset 0x%x", validation, off)
	}
	if got := binary.LittleEndian.Uint16(hdr[8:10]); got != recoverAttributesBytes {
		return nil, fmt.Errorf("recovery 0x%04x != 0x%04x", got, recoverAttributesBytes)
	}
	// entry_n at hdr[10:14] is informational; the sizes array drives
	// the decode.

	// Compute the total body size + read once.
	var total int64
	for _, s := range sizes {
		total += int64(s.KeySize) + int64(s.ValueSize)
	}
	if int64(off)+attributesBytesHeaderSize+total > fileSize {
		return nil, fmt.Errorf("body would extend past EOF")
	}
	body := make([]byte, total)
	if _, err := r.ReadAt(body, int64(off)+attributesBytesHeaderSize); err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	out := make(map[string]string, len(sizes))
	cursor := int64(0)
	for _, s := range sizes {
		key := string(body[cursor : cursor+int64(s.KeySize)])
		cursor += int64(s.KeySize)
		val := string(body[cursor : cursor+int64(s.ValueSize)])
		cursor += int64(s.ValueSize)
		// Last-wins on duplicate keys (per Go map semantics) — IFE
		// doesn't formally forbid duplicates but no fixture has any.
		out[key] = val
	}
	return out, nil
}

// IMAGE_ARRAY block layout: 16 B standard header + N×20 B entries.
//
//	IMAGE_ENTRY (20 B):
//	  off  0  u64 bytes_offset    (-> IMAGE_BYTES)
//	  off  8  u32 width
//	  off 12  u32 height
//	  off 16  u8  encoding   (1=PNG, 2=JPEG, 3=AVIF)
//	  off 17  u8  format     (pixel format; informational)
//	  off 18  u16 orientation (half-float; 0/90/180/270)
const imageEntrySize = 20

// IMAGE_BYTES block layout (16 B header + UTF-8 title + raw bytes):
//
//	off  0  u64 validation
//	off  8  u16 recovery     (0x550B)
//	off 10  u16 title_size
//	off 12  u32 image_size
//	off 16  ... title bytes (UTF-8) ...
//	[+title_size]  ... image bytes (encoded per IMAGE_ENTRY.encoding) ...
const imageBytesHeaderSize = 16

func readImageArray(r io.ReaderAt, off uint64, fileSize int64) ([]wsireader.AssociatedImage, error) {
	if int64(off)+blockHeaderValidation > fileSize {
		return nil, fmt.Errorf("hdr off 0x%x past EOF", off)
	}
	hdr := make([]byte, blockHeaderValidation)
	if _, err := r.ReadAt(hdr, int64(off)); err != nil {
		return nil, fmt.Errorf("read hdr: %w", err)
	}
	validation := binary.LittleEndian.Uint64(hdr[0:8])
	if validation != off {
		return nil, fmt.Errorf("validation 0x%x != offset 0x%x", validation, off)
	}
	if got := binary.LittleEndian.Uint16(hdr[8:10]); got != recoverImageArray {
		return nil, fmt.Errorf("recovery 0x%04x != 0x%04x", got, recoverImageArray)
	}
	entrySize := binary.LittleEndian.Uint16(hdr[10:12])
	if entrySize != imageEntrySize {
		return nil, fmt.Errorf("entry_size %d != %d", entrySize, imageEntrySize)
	}
	entryN := binary.LittleEndian.Uint32(hdr[12:16])
	if entryN == 0 {
		return nil, nil
	}
	bodySize := int64(entryN) * int64(entrySize)
	if int64(off)+blockHeaderValidation+bodySize > fileSize {
		return nil, fmt.Errorf("body would extend past EOF")
	}
	body := make([]byte, bodySize)
	if _, err := r.ReadAt(body, int64(off)+blockHeaderValidation); err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	out := make([]wsireader.AssociatedImage, 0, entryN)
	// The images are read now and kept. One file's images don't share
	// bytes, so together they may hold no more than the file: entries
	// naming the same block would otherwise hold it once each (#110).
	left := fileSize
	for i := uint32(0); i < entryN; i++ {
		base := i * uint32(entrySize)
		bytesOff := binary.LittleEndian.Uint64(body[base : base+8])
		w := binary.LittleEndian.Uint32(body[base+8 : base+12])
		h := binary.LittleEndian.Uint32(body[base+12 : base+16])
		encoding := body[base+16]
		// body[base+17] = format (B8G8R8A8 etc.); informational only.
		// body[base+18:base+20] = orientation (half-float); ignored.

		title, imgBytes, err := readImageBytes(r, bytesOff, fileSize, left)
		if err != nil {
			return nil, fmt.Errorf("image[%d]: %w", i, err)
		}
		left -= int64(len(title) + len(imgBytes))
		comp, err := compressionFromImageEncoding(encoding)
		if err != nil {
			return nil, fmt.Errorf("image[%d]: %w", i, err)
		}
		out = append(out, &associatedImage{
			imageType:   normalizeAssociatedType(title),
			rawTitle:    title,
			size:        wsireader.Size{W: int(w), H: int(h)},
			compression: comp,
			bytes:       imgBytes,
		})
	}
	return out, nil
}

// readImageBytes parses one IMAGE_BYTES block at off and returns
// the title + the encoded image bytes (raw passthrough; not decoded).
// Title and image together may hold at most limit bytes.
func readImageBytes(r io.ReaderAt, off uint64, fileSize, limit int64) (string, []byte, error) {
	if int64(off)+imageBytesHeaderSize > fileSize {
		return "", nil, fmt.Errorf("IMAGE_BYTES hdr off 0x%x past EOF", off)
	}
	hdr := make([]byte, imageBytesHeaderSize)
	if _, err := r.ReadAt(hdr, int64(off)); err != nil {
		return "", nil, fmt.Errorf("read hdr: %w", err)
	}
	validation := binary.LittleEndian.Uint64(hdr[0:8])
	if validation != off {
		return "", nil, fmt.Errorf("IMAGE_BYTES validation 0x%x != offset 0x%x", validation, off)
	}
	if got := binary.LittleEndian.Uint16(hdr[8:10]); got != recoverImageBytes {
		return "", nil, fmt.Errorf("IMAGE_BYTES recovery 0x%04x != 0x%04x", got, recoverImageBytes)
	}
	titleSize := binary.LittleEndian.Uint16(hdr[10:12])
	imageSize := binary.LittleEndian.Uint32(hdr[12:16])
	bodySize := int64(titleSize) + int64(imageSize)
	// Checked before allocating: the sizes come from the file (up to 4 GiB).
	if int64(off)+imageBytesHeaderSize+bodySize > fileSize {
		return "", nil, fmt.Errorf("IMAGE_BYTES body past EOF")
	}
	if bodySize > limit {
		return "", nil, fmt.Errorf("IMAGE_BYTES of %d bytes: the file's images total more than its %d bytes (repeated or overlapping blocks)", bodySize, fileSize)
	}
	body := make([]byte, bodySize)
	if _, err := r.ReadAt(body, int64(off)+imageBytesHeaderSize); err != nil {
		return "", nil, fmt.Errorf("read body: %w", err)
	}
	title := string(body[:titleSize])
	imgBytes := body[titleSize:]
	return title, imgBytes, nil
}

// compressionFromImageEncoding maps the IMAGE_ENTRY.encoding byte to
// wsireader.Compression. Distinct from compressionFromEncoding (which
// maps TILE_TABLE.encoding for pyramid tiles): IMAGE_ARRAY uses 1=PNG
// (not 1=IRIS as TILE_TABLE does).
func compressionFromImageEncoding(e uint8) (wsireader.Compression, error) {
	switch e {
	case 1:
		// PNG. Associated images use the spec's IMAGE_ENCODING enum
		// (Iris-Headers/include/IrisCodecTypes.hpp): IMAGE_ENCODING_PNG=1,
		// IMAGE_ENCODING_JPEG=2, IMAGE_ENCODING_AVIF=3 — distinct from the
		// tile ENCODING enum where 1=IRIS (see compressionFromEncoding).
		// Decoded via the standard library (internal/assocdecode); PNG is
		// pure-Go, so PNG associated images decode even under nocgo.
		return wsireader.CompressionPNG, nil
	case 2:
		return wsireader.CompressionJPEG, nil
	case 3:
		return wsireader.CompressionAVIF, nil
	case 0:
		return wsireader.CompressionUnknown, errors.New("ENCODING_UNDEFINED is not valid for an associated image")
	default:
		return wsireader.CompressionUnknown, fmt.Errorf("unknown IMAGE_ARRAY encoding %d", e)
	}
}

// normalizeAssociatedType maps an IFE associated-image free-form
// title (case-insensitive) onto wsireader's existing taxonomy
// ("label" / "overview" / "thumbnail" / "macro" / "map" /
// "probability"). Unrecognized titles surface as the raw lowercased
// string so consumers see what the encoder actually wrote.
func normalizeAssociatedType(title string) wsireader.AssociatedType {
	lower := make([]byte, len(title))
	for i := 0; i < len(title); i++ {
		c := title[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		lower[i] = c
	}
	switch string(lower) {
	case "label":
		return wsireader.AssociatedLabel
	case "overview":
		return wsireader.AssociatedOverview
	case "thumbnail":
		return wsireader.AssociatedThumbnail
	case "macro":
		return wsireader.AssociatedMacro
	case "map":
		return wsireader.AssociatedMap
	case "probability":
		return wsireader.AssociatedProbability
	}
	return wsireader.AssociatedType(lower)
}

// ICC_PROFILE block layout: 14 B header + raw ICC bytes.
//
//	off  0  u64 validation
//	off  8  u16 recovery     (0x550C)
//	off 10  u32 entry_n      (== profile byte length)
const iccHeaderSize = 14

func readICCProfile(r io.ReaderAt, off uint64, fileSize int64) ([]byte, error) {
	if int64(off)+iccHeaderSize > fileSize {
		return nil, fmt.Errorf("ICC_PROFILE hdr off 0x%x past EOF", off)
	}
	hdr := make([]byte, iccHeaderSize)
	if _, err := r.ReadAt(hdr, int64(off)); err != nil {
		return nil, fmt.Errorf("read hdr: %w", err)
	}
	validation := binary.LittleEndian.Uint64(hdr[0:8])
	if validation != off {
		return nil, fmt.Errorf("ICC_PROFILE validation 0x%x != offset 0x%x", validation, off)
	}
	if got := binary.LittleEndian.Uint16(hdr[8:10]); got != recoverICCProfile {
		return nil, fmt.Errorf("ICC_PROFILE recovery 0x%04x != 0x%04x", got, recoverICCProfile)
	}
	bodyOff := int64(off) + iccHeaderSize
	entryN := int64(binary.LittleEndian.Uint32(hdr[10:14]))
	// opentile-go#121: Iris encoders before upstream c7e3070 (2026-08-08) wrote this
	// length with a 16-bit store. The full profile is still on disk, so trust
	// the profile's own size when it proves truncation. Upstream's reader does
	// not recover these files; keep this while they circulate.
	if n, ok := untruncatedICCSize(r, bodyOff, entryN, fileSize); ok {
		entryN = n
	}
	if entryN == 0 {
		return nil, nil
	}
	if bodyOff+entryN > fileSize {
		return nil, fmt.Errorf("ICC_PROFILE body past EOF")
	}
	body := make([]byte, entryN)
	if _, err := r.ReadAt(body, bodyOff); err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	return body, nil
}

// iccProfileHeaderSize is the fixed ICC.1 profile header: profile size (u32
// big-endian) at byte 0 and the 'acsp' signature at byte 36.
const iccProfileHeaderSize = 128

// untruncatedICCSize recovers the length of an ICC profile whose IFE
// ENTRY_NUMBER was written truncated to 16 bits (issue opentile-go#121). The spec field
// is u32, but an older upstream encoder stored it with a 16-bit write, so a
// profile of 64 KiB or more records only size mod 65536 while the whole
// profile is still on disk (the public cervix_2x_jpeg.iris sample stores
// 6,064 for a 13,113,264-byte profile).
//
// Deviation from the upstream reader, which reads exactly ENTRY_NUMBER bytes.
// It applies only when the bytes at bodyOff are a real ICC header ('acsp'), the
// declared size exceeds stored by a non-zero multiple of 65536 (the truncation
// signature), and the declared size fits in the file. Otherwise ok=false and
// the caller keeps the stored length, so spec-correct files are unaffected.
func untruncatedICCSize(r io.ReaderAt, bodyOff, stored, fileSize int64) (int64, bool) {
	if bodyOff+iccProfileHeaderSize > fileSize {
		return 0, false
	}
	var h [iccProfileHeaderSize]byte
	if _, err := r.ReadAt(h[:], bodyOff); err != nil {
		return 0, false
	}
	if string(h[36:40]) != "acsp" {
		return 0, false
	}
	declared := int64(binary.BigEndian.Uint32(h[0:4]))
	if declared <= stored || (declared-stored)%(1<<16) != 0 || bodyOff+declared > fileSize {
		return 0, false
	}
	return declared, true
}

// associatedImage is the IFE implementation of
// wsireader.AssociatedImage. Bytes are populated at parse time —
// associated images are typically <1 MB, so this trades memory for
// implementation simplicity. (If a future fixture carries a 100 MB
// macro image we can revisit and read on demand.)
type associatedImage struct {
	imageType   wsireader.AssociatedType
	rawTitle    string
	size        wsireader.Size
	compression wsireader.Compression
	bytes       []byte
}

func (a *associatedImage) Type() wsireader.AssociatedType     { return a.imageType }
func (a *associatedImage) Size() wsireader.Size               { return a.size }
func (a *associatedImage) Compression() wsireader.Compression { return a.compression }

// Encoding is not supported for IFE (eagerly decoded bytes; no TIFF strip form).
func (a *associatedImage) Encoding() (wsireader.AssociatedEncoding, bool) {
	return wsireader.AssociatedEncoding{}, false
}

// TIFFTags returns nil, false — IFE is not a TIFF format.
func (a *associatedImage) TIFFTags() (wsireader.TIFFTags, bool) { return nil, false }

// IFDOffset returns 0, false — IFE is not a TIFF format.
func (a *associatedImage) IFDOffset() (int64, bool) { return 0, false }

// Decode returns the decoded associated-image pixels via the registered
// codec decoder (opentile-go#20).
func (a *associatedImage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	data, err := a.Bytes()
	if err != nil {
		return nil, err
	}
	return assocdecode.ViaCodec(a.Compression(), data, a.Size(), opts)
}
func (a *associatedImage) Bytes() ([]byte, error) {
	out := make([]byte, len(a.bytes))
	copy(out, a.bytes)
	return out, nil
}

// MetadataOf returns the IFE-specific metadata if v is (or wraps) an IFE
// reader, otherwise (nil, false). Accepts *wsireader.Slide, format.Reader
// implementations, and any type implementing UnwrapReader() any.
//
//	if md, ok := ife.MetadataOf(slide); ok {
//	    fmt.Println(md.MPP.Symmetric(), md.Attributes["aperio.AppMag"])
//	}
func MetadataOf(v any) (*Metadata, bool) {
	const maxUnwrapHops = 16
	for i := 0; v != nil && i <= maxUnwrapHops; i++ {
		if ifeT, ok := v.(*tiler); ok {
			return &ifeT.md, true
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			return nil, false
		}
		v = u.UnwrapReader()
	}
	return nil, false
}
