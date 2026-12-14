package ndpi

import (
	"strconv"
	"time"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// Metadata is NDPI-specific slide metadata. Embeds wsireader.Metadata for the
// cross-format fields (Magnification, scanner info, AcquisitionDateTime).
type Metadata struct {
	wsireader.Metadata
	SourceLens  float64 // objective magnification from tag 65421 (equivalent to Magnification)
	FocalOffset float64 // mm, from ZOffsetFromSlideCenter tag 65424 (nanometers → mm)
	Reference   string  // scanner serial, tag 65442

	// XOffsetFromSlideCenterNM / YOffsetFromSlideCenterNM are the image
	// center's offset from the slide center, in nanometers (tags 65422 /
	// 65423, SLONG). Hamamatsu NDPA annotations are stored in nm from the
	// slide center; with Size and MPP these place them in level-0 pixels:
	//
	//	px = (x_nm - XOffsetFromSlideCenterNM) / (MPP.X*1000) + width/2
	//	py = (y_nm - YOffsetFromSlideCenterNM) / (MPP.Y*1000) + height/2
	//
	// 0 is a real position (image centered on the slide), so check
	// HasSlideCenterOffset to tell it apart from "tags absent".
	XOffsetFromSlideCenterNM int32
	YOffsetFromSlideCenterNM int32
	HasSlideCenterOffset     bool // both tags 65422 and 65423 present

	// FileFormat is the value of tag 65420 on the first page: 1 on every
	// file we've seen, and the only version Hamamatsu documents.
	FileFormat uint32

	// AuthCode is the first level's opaque 32-bit code (tag 65428, or
	// 65429 if a file carries that instead; AuthCodeTag says which, 0 when
	// absent). Every Hamamatsu file we've seen carries 65428 on each level
	// with a McuStarts table (65426), with a different value per level; it
	// is not the JPEG restart interval. Other levels' codes are in their
	// TIFF tags (Slide.TIFFDirectories). wsireader#9.
	AuthCode    uint32
	AuthCodeTag uint16
}

// NDPI vendor-private tag IDs (verified against cgohlke/tifffile NDPI_TAGS registry).
const (
	tagFileFormat             uint16 = 65420 // present iff NDPI; version marker
	tagMagnification          uint16 = 65421 // FLOAT; -1 = Macro, -2 = Map, >0 = source lens
	tagXOffsetFromSlideCenter uint16 = 65422 // SLONG
	tagYOffsetFromSlideCenter uint16 = 65423 // SLONG
	tagZOffsetFromSlideCenter uint16 = 65424 // SLONG (nanometers; focal plane)
	tagTissueIndex            uint16 = 65425
	tagSlideLabel             uint16 = 65427 // ASCII
	tagAuthCode               uint16 = 65428 // LONG, opaque (tifffile "AuthCode")
	tagAuthCodeAlt            uint16 = 65429 // reported fallback for 65428; never seen
	tagCaptureMode            uint16 = 65441
	tagReference              uint16 = 65442 // ScannerSerialNumber (ASCII)
)

// Standard TIFF tag IDs used by the NDPI metadata parser.
const (
	tagModel            uint16 = 272
	tagDateTime         uint16 = 306
	tagImageDescription uint16 = 270
)

// metadataFields is the un-marshaled shape consumed by parseFromFields.
// Production paths populate it from *tiff.Page via parseMetadata; tests
// construct it directly.
type metadataFields struct {
	Magnification          float32 // from tag 65421; may be negative for Macro/Map
	Model                  string
	DateTime               string
	ImageDescription       string
	XResolution            [2]uint32
	YResolution            [2]uint32
	ResolutionUnit         uint32
	ZOffsetFromSlideCenter int32 // SLONG, nanometers (note: signed)
	XOffsetFromSlideCenter int32 // SLONG, nanometers, tag 65422
	YOffsetFromSlideCenter int32 // SLONG, nanometers, tag 65423
	HasXOffset             bool  // tag 65422 present
	HasYOffset             bool  // tag 65423 present
	Reference              string
	FileFormat             uint32 // tag 65420
	AuthCode               uint32 // tag 65428 or 65429
	AuthCodeTag            uint16 // which of the two; 0 when absent
}

// parseMetadata reads NDPI metadata from the first TIFF page.
func parseMetadata(p *tiff.Page) (Metadata, error) {
	var f metadataFields
	if v, ok := p.Float32(tagMagnification); ok {
		f.Magnification = v
	}
	f.Model, _ = p.ASCII(tagModel)
	f.DateTime, _ = p.ASCII(tagDateTime)
	f.ImageDescription, _ = p.ASCII(tagImageDescription)
	if numer, denom, ok := p.XResolution(); ok {
		f.XResolution = [2]uint32{numer, denom}
	}
	if numer, denom, ok := p.YResolution(); ok {
		f.YResolution = [2]uint32{numer, denom}
	}
	if v, ok := p.ResolutionUnit(); ok {
		f.ResolutionUnit = v
	}
	// ZOffsetFromSlideCenter is SLONG (signed). Use the raw uint32 value
	// reinterpreted as int32.
	if v, ok := p.ScalarU32(tagZOffsetFromSlideCenter); ok {
		f.ZOffsetFromSlideCenter = int32(v)
	}
	// X/Y offsets are SLONG too; track presence separately because 0 is a
	// meaningful value (opentile-go#142).
	if v, ok := p.ScalarU32(tagXOffsetFromSlideCenter); ok {
		f.XOffsetFromSlideCenter, f.HasXOffset = int32(v), true
	}
	if v, ok := p.ScalarU32(tagYOffsetFromSlideCenter); ok {
		f.YOffsetFromSlideCenter, f.HasYOffset = int32(v), true
	}
	f.Reference, _ = p.ASCII(tagReference)
	f.FileFormat, _ = p.ScalarU32(tagFileFormat)
	f.AuthCode, f.AuthCodeTag = authCode(p)
	return parseFromFields(f), nil
}

// authCode returns a page's AuthCode and the tag that carried it (65428,
// else 65429), or 0, 0 when it has neither.
func authCode(p *tiff.Page) (uint32, uint16) {
	for _, tag := range []uint16{tagAuthCode, tagAuthCodeAlt} {
		if v, ok := p.ScalarU32(tag); ok {
			return v, tag
		}
	}
	return 0, 0
}

// parseFromFields builds a Metadata from its un-marshaled tag values. Kept
// separate from parseMetadata so unit tests can construct metadata without
// needing a *tiff.Page.
func parseFromFields(f metadataFields) Metadata {
	md := Metadata{
		FocalOffset: float64(f.ZOffsetFromSlideCenter) / 1_000_000.0, // nm → mm
		Reference:   f.Reference,

		XOffsetFromSlideCenterNM: f.XOffsetFromSlideCenter,
		YOffsetFromSlideCenterNM: f.YOffsetFromSlideCenter,
		HasSlideCenterOffset:     f.HasXOffset && f.HasYOffset,

		FileFormat:  f.FileFormat,
		AuthCode:    f.AuthCode,
		AuthCodeTag: f.AuthCodeTag,
	}
	// NDPI magnification may be negative for associated-image pages (-1 Macro,
	// -2 Map). For the pyramid-level metadata path we clamp to >=0, so a
	// negative value means "not a real magnification" and Magnification stays 0.
	if f.Magnification > 0 {
		md.Magnification = float64(f.Magnification)
		md.SourceLens = float64(f.Magnification)
	}
	md.ScannerManufacturer = "Hamamatsu"
	md.ScannerModel = f.Model
	if f.Model != "" {
		md.ScannerSoftware = []string{f.Model}
		md.Writer = f.Model // v0.20: NDPI's Model is the writer identifier
	}
	// Reference (tag 65442) carries the scanner serial number on real
	// Hamamatsu fixtures (e.g., OS-2.ndpi reports "477130"). Mirror it
	// into the cross-format ScannerSerial slot so consumers don't have
	// to type-assert into Metadata.
	if f.Reference != "" {
		md.ScannerSerial = f.Reference
	}
	if t, err := time.Parse("2006:01:02 15:04:05", f.DateTime); err == nil {
		md.AcquisitionDateTime = t
	}

	// Cross-format ImageDescription. NDPI fixtures usually leave this
	// empty (CMU-1, OS-2 both report ""), but the slot is always
	// populated from the TIFF tag if present.
	md.ImageDescription = f.ImageDescription

	// Cross-format MPP. NDPI carries pixel size in the standard TIFF
	// Resolution tags, with ResolutionUnit=3 (centimeters) in every real
	// fixture observed. MPP_um = 10000 / pixels_per_cm.
	if f.ResolutionUnit == 3 {
		var mppX, mppY float64
		if v, ok := mppFromRational(f.XResolution); ok {
			mppX = v
		}
		if v, ok := mppFromRational(f.YResolution); ok {
			mppY = v
		}
		if mppX > 0 || mppY > 0 {
			md.MPP = wsireader.MPP{X: mppX, Y: mppY}
		}
	}

	// Vendor passthrough. Surface already-parsed Hamamatsu vendor data
	// under "hamamatsu." so consumers can read format-specific fields
	// without type-asserting back to ndpi.Metadata. We deliberately
	// surface only fields we already parse; richer NDPI vendor tag
	// coverage is deferred (not in scope for v0.17).
	if f.Reference != "" {
		md.SetProperty("hamamatsu.Reference", f.Reference)
	}
	if f.Magnification > 0 {
		md.SetProperty("hamamatsu.SourceLens",
			strconv.FormatFloat(float64(f.Magnification), 'f', -1, 64))
	}
	if f.ZOffsetFromSlideCenter != 0 {
		md.SetProperty("hamamatsu.FocalOffsetMM",
			strconv.FormatFloat(md.FocalOffset, 'f', -1, 64))
	}
	// Unlike the focal offset, the X/Y offsets are written even when 0
	// (0 = image centered on the slide); omitted only when the tag is
	// absent. Units: nanometers, NDPA's own unit (opentile-go#142).
	if f.HasXOffset {
		md.SetProperty("hamamatsu.XOffsetFromSlideCenter",
			strconv.FormatInt(int64(f.XOffsetFromSlideCenter), 10))
	}
	if f.HasYOffset {
		md.SetProperty("hamamatsu.YOffsetFromSlideCenter",
			strconv.FormatInt(int64(f.YOffsetFromSlideCenter), 10))
	}
	if f.FileFormat != 0 {
		md.SetProperty("hamamatsu.FileFormat", strconv.FormatUint(uint64(f.FileFormat), 10))
	}
	if f.AuthCodeTag != 0 {
		md.SetProperty("hamamatsu.AuthCode", strconv.FormatUint(uint64(f.AuthCode), 10))
	}
	return md
}

// mppFromRational converts a TIFF RATIONAL resolution (numer/denom pixels
// per centimeter) into microns per pixel. Returns ok=false if the
// rational is malformed (zero denominator or zero numerator).
func mppFromRational(r [2]uint32) (float64, bool) {
	if r[0] == 0 || r[1] == 0 {
		return 0, false
	}
	pixelsPerCm := float64(r[0]) / float64(r[1])
	if pixelsPerCm == 0 {
		return 0, false
	}
	// 10000 µm/cm → MPP = 10000 / (pixels/cm)
	return 10000.0 / pixelsPerCm, true
}

// MetadataOf returns the NDPI-specific metadata if v is (or wraps) an NDPI
// reader, otherwise (nil, false). Accepts *wsireader.Slide, format.Reader
// implementations, and any type implementing UnwrapReader() any.
func MetadataOf(v any) (*Metadata, bool) {
	const maxHops = 16
	for i := 0; v != nil && i <= maxHops; i++ {
		if nt, ok := v.(*tiler); ok {
			return &nt.md, true
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			return nil, false
		}
		v = u.UnwrapReader()
	}
	return nil, false
}
