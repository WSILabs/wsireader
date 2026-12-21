package ometiff

import (
	"encoding/xml"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/wsilabs/wsireader"
)

// OMEImage is one entry in the OME-XML <Image> list. Carries the
// fields wsireader needs from each Image's <Pixels> child:
// classification anchor (Name), physical pixel size (microns/pixel),
// pixel-array dimensions, and pixel type.
//
// Fields absent in the XML stay at their zero values — the parser is
// tolerant so callers can branch on (X == 0) for "unknown".
type OMEImage struct {
	Name string

	// Description is the <Description> child element's text content.
	// Empty when absent. Surfaced verbatim into the cross-format
	// wsireader.Metadata.ImageDescription for the primary main-pyramid
	// image (v0.17).
	Description string

	// AcquisitionDate is the <AcquisitionDate> child element's text
	// content (ISO 8601 — e.g., "2011-05-31T09:43:06.873"). Empty
	// when absent. Parsed into a time.Time at the cross-format
	// Metadata layer (v0.17).
	AcquisitionDate string

	// ObjectiveSettingsID is the <ObjectiveSettings ID> attribute's
	// value, identifying which <Objective> from the file's
	// <Instrument> applies to this Image. Empty when absent.
	// Resolved against OMEMetadata.Objectives (by ID) at the
	// cross-format Metadata layer to populate Magnification (v0.17).
	ObjectiveSettingsID string

	// InstrumentRefID is the <InstrumentRef ID> attribute's value,
	// identifying which <Instrument> acquired this Image. Empty when
	// absent. Resolved against OMEMetadata.Instruments (by ID) at the
	// cross-format Metadata layer to populate ScannerManufacturer /
	// ScannerModel / ScannerSerial from the linked <Microscope> (opentile-go#106).
	InstrumentRefID string

	PhysicalSizeX     float64
	PhysicalSizeY     float64
	PhysicalSizeXUnit string
	PhysicalSizeYUnit string

	// PhysicalSizeZ is the distance between focal planes, in microns
	// (converted from PhysicalSizeZUnit); 0 when absent (#42 step 5).
	// PhysicalSizeZUnit is the unit as the file gives it.
	// PhysicalSizeZGiven reports whether the file gives PhysicalSizeZ at
	// all: the schema makes it optional, and Bio-Formats writes none when
	// it converts a DICOM Z-stack (#125).
	PhysicalSizeZ      float64
	PhysicalSizeZUnit  string
	PhysicalSizeZGiven bool

	SizeX int
	SizeY int

	// SizeZ / SizeC / SizeT from <Pixels>, verbatim. SizeC counts
	// samples, not stored planes: brightfield RGB is SizeC 3 in one
	// 3-sample directory (both Leica fixtures: SizeZ=1, SizeC=3,
	// SizeT=1), while a fluorescence Image stores each of its SizeC
	// channels as a 1-sample plane (LuCa-7color: SizeC 5). The reader
	// counts channel planes as SizeC over the base directory's samples
	// per pixel (#42).
	SizeZ int
	SizeC int
	SizeT int

	// Channels is the count of <Channel> elements within this <Image>:
	// usually 1 on brightfield slides (one RGB channel), one per channel
	// plane on fluorescence. Writers differ (CMU-1-Small-Region.ome.tiff
	// lists three 1-sample Channels for one RGB directory), so it isn't
	// used to count planes.
	Channels int

	// ChannelNames mirrors each <Channel Name> attribute, in C order.
	// Length == Channels; entries are "" when the attribute is absent
	// (every Leica fixture). Fluorescence files name them: "DAPI",
	// "FITC", … (wsireader.Channel.Name).
	ChannelNames []string

	// ChannelSamples mirrors each <Channel SamplesPerPixel> (0 when
	// absent): 3 for a brightfield RGB channel, 1 for a fluorescence
	// channel stored as its own grayscale plane.
	ChannelSamples []int

	// ChannelColors mirrors each <Channel Color> as an RGB display color;
	// nil where the attribute is absent or unreadable. OME stores the color
	// as one 32-bit RGBA integer, red in the top byte, written signed
	// (LuCa-7color's red CY5 is -16776961, 0xFF0000FF); alpha is dropped.
	ChannelColors []*wsireader.RGB

	// IFD is the first TIFF directory holding this Image, the lowest
	// <TiffData IFD> among its TiffData elements; -1 when none gives one.
	// OME-TIFF maps Images to directories through TiffData, not by
	// position: a multichannel Image takes one directory per plane, so
	// later Images start further on (LuCa-7color: 5 channel directories,
	// then the thumbnail at IFD 5).
	IFD int

	// TiffData lists the <TiffData> elements in document order: which
	// directories hold which of the Image's planes (#42).
	TiffData []OMETiffData

	// DimensionOrder is <Pixels DimensionOrder> ("XYCZT", "XYZCT", …):
	// planes are numbered in this order after X and Y, the first letter
	// varying fastest.
	DimensionOrder string

	// SignificantBits is <Pixels SignificantBits>; 0 when absent.
	SignificantBits int

	Type string
}

// OMETiffData is one <TiffData> element: PlaneCount planes, numbered in
// DimensionOrder from (FirstC, FirstZ, FirstT), stored in consecutive TIFF
// directories from IFD. Absent attributes take the OME-TIFF defaults (read
// as tifffile reads them): First* and IFD 0; PlaneCount, else the
// deprecated NumPlanes, else 1 when IFD is given, else every plane from the
// first (PlaneCount 0 here).
type OMETiffData struct {
	IFD                    int
	FirstC, FirstZ, FirstT int
	PlaneCount             int // 0: every plane from the first on

	// UUID is the <UUID> child's text, naming the file that holds the
	// planes (multi-file OME-TIFF); "" when absent.
	UUID string
}

// OMEObjective mirrors a <Objective> element under <Instrument>.
// The cross-format Metadata layer resolves an Image's
// ObjectiveSettingsID against this list (by ID) to populate
// Magnification (v0.17).
type OMEObjective struct {
	ID                      string
	NominalMagnification    float64
	CalibratedMagnification float64
	LensNA                  float64
}

// OMEInstrument mirrors an <Instrument> element's identity: its ID and the
// scanner make/model/serial from the child <Microscope> element (opentile-go#106). The
// cross-format Metadata layer resolves an Image's InstrumentRefID against this
// list (by ID) to populate ScannerManufacturer / ScannerModel / ScannerSerial.
type OMEInstrument struct {
	ID           string
	Manufacturer string
	Model        string
	SerialNumber string
}

// OMEMetadata is the top-level parsed view of an OME-XML document.
// Holds the Image list in document order; further interpretation
// (classification of macro / label / thumbnail vs main pyramid) is
// done in formats/ometiff/series.go.
type OMEMetadata struct {
	// Creator mirrors the <OME Creator> root attribute. Identifies
	// the writer that produced the file (e.g., "OME Bio-Formats
	// 6.0.0-rc1"). Surfaced as ome.creator in cross-format
	// Properties (v0.17).
	Creator string

	// UUID mirrors the <OME UUID> root attribute. Surfaced as
	// ome.uuid in cross-format Properties (v0.17).
	UUID string

	// Objectives is every <Objective> under every <Instrument>,
	// flattened in document order. Used by the Magnification
	// resolver (Image.ObjectiveSettingsID → Objective.ID) at the
	// cross-format Metadata layer (v0.17).
	Objectives []OMEObjective

	// Instruments is every <Instrument> in document order, with its
	// <Microscope> make/model/serial (opentile-go#106). Used by the scanner-identity
	// resolver (Image.InstrumentRefID → Instrument.ID).
	Instruments []OMEInstrument

	Images []OMEImage
}

// parseOMEMetadata parses an OME-XML document — the page-0
// ImageDescription of an OME TIFF file. Returns the per-Image
// inventory needed for series classification + per-level MPP.
//
// Direct port of upstream's `ome_types.from_xml(metadata)` for the
// subset of OME-XML attributes wsireader cares about (Image Name +
// Pixels PhysicalSize / Size / Type). We deliberately ignore the
// other ~30 OME-XML elements; surfacing them is out of scope for
// v0.6 (matches upstream's narrow `Metadata()` return).
//
// Namespace-agnostic: encoding/xml struct tags don't qualify by
// namespace, so OME schemas at any version
// (2015-01, 2016-06, etc.) parse uniformly.
func parseOMEMetadata(xmlStr string) (OMEMetadata, error) {
	var doc omeDoc
	if err := xml.NewDecoder(strings.NewReader(xmlStr)).Decode(&doc); err != nil {
		return OMEMetadata{}, fmt.Errorf("ome: parse OME-XML: %w", err)
	}
	if len(doc.Images) == 0 {
		return OMEMetadata{}, fmt.Errorf("ome: OME document carries zero <Image> elements")
	}
	out := OMEMetadata{
		Creator: doc.Creator,
		UUID:    doc.UUID,
		Images:  make([]OMEImage, 0, len(doc.Images)),
	}
	for _, inst := range doc.Instruments {
		out.Instruments = append(out.Instruments, OMEInstrument{
			ID:           inst.ID,
			Manufacturer: inst.Microscope.Manufacturer,
			Model:        inst.Microscope.Model,
			SerialNumber: inst.Microscope.SerialNumber,
		})
		for _, obj := range inst.Objectives {
			out.Objectives = append(out.Objectives, OMEObjective{
				ID:                      obj.ID,
				NominalMagnification:    obj.NominalMagnification,
				CalibratedMagnification: obj.CalibratedMagnification,
				LensNA:                  obj.LensNA,
			})
		}
	}
	for _, im := range doc.Images {
		channelNames := make([]string, len(im.Pixels.Channels))
		channelSamples := make([]int, len(im.Pixels.Channels))
		channelColors := make([]*wsireader.RGB, len(im.Pixels.Channels))
		for i, ch := range im.Pixels.Channels {
			channelNames[i] = ch.Name
			channelSamples[i] = ch.SamplesPerPixel
			channelColors[i] = parseOMEColor(ch.Color)
		}
		ifd := -1
		tiffData := make([]OMETiffData, 0, len(im.Pixels.TiffData))
		for _, td := range im.Pixels.TiffData {
			if td.IFD != nil && *td.IFD >= 0 && (ifd < 0 || *td.IFD < ifd) {
				ifd = *td.IFD
			}
			tiffData = append(tiffData, td.resolve())
		}
		out.Images = append(out.Images, OMEImage{
			Name:                im.Name,
			Description:         strings.TrimSpace(im.Description),
			AcquisitionDate:     strings.TrimSpace(im.AcquisitionDate),
			ObjectiveSettingsID: im.ObjectiveSettings.ID,
			InstrumentRefID:     im.InstrumentRef.ID,
			PhysicalSizeX:       im.Pixels.PhysicalSizeX,
			PhysicalSizeY:       im.Pixels.PhysicalSizeY,
			PhysicalSizeXUnit:   im.Pixels.PhysicalSizeXUnit,
			PhysicalSizeYUnit:   im.Pixels.PhysicalSizeYUnit,
			PhysicalSizeZ:       convertToMicrons(deref(im.Pixels.PhysicalSizeZ), im.Pixels.PhysicalSizeZUnit),
			PhysicalSizeZUnit:   im.Pixels.PhysicalSizeZUnit,
			PhysicalSizeZGiven:  im.Pixels.PhysicalSizeZ != nil,
			SizeX:               im.Pixels.SizeX,
			SizeY:               im.Pixels.SizeY,
			SizeZ:               im.Pixels.SizeZ,
			SizeC:               im.Pixels.SizeC,
			SizeT:               im.Pixels.SizeT,
			Channels:            len(im.Pixels.Channels),
			ChannelNames:        channelNames,
			ChannelSamples:      channelSamples,
			ChannelColors:       channelColors,
			IFD:                 ifd,
			TiffData:            tiffData,
			DimensionOrder:      strings.TrimSpace(im.Pixels.DimensionOrder),
			SignificantBits:     im.Pixels.SignificantBits,
			Type:                im.Pixels.Type,
		})
	}
	return out, nil
}

// parseOMEColor reads a <Channel Color>: a 32-bit RGBA integer, red in the
// top byte. The schema types it as a signed int, but unsigned values are
// read too (same bits). Nil when s is empty or not an integer.
func parseOMEColor(s string) *wsireader.RGB {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < math.MinInt32 || v > math.MaxUint32 {
		return nil
	}
	u := uint32(v)
	return &wsireader.RGB{R: uint8(u >> 24), G: uint8(u >> 16), B: uint8(u >> 8)}
}

// resolve applies the OME-TIFF attribute defaults (see OMETiffData). A
// negative attribute is kept, so plane mapping can refuse it.
func (td omeTiffData) resolve() OMETiffData {
	out := OMETiffData{FirstC: td.FirstC, FirstZ: td.FirstZ, FirstT: td.FirstT, UUID: strings.TrimSpace(td.UUID.Text)}
	if td.IFD != nil {
		out.IFD = *td.IFD
		out.PlaneCount = 1
	}
	switch {
	case td.PlaneCount != nil:
		out.PlaneCount = *td.PlaneCount
	case td.NumPlanes != nil:
		out.PlaneCount = *td.NumPlanes
	}
	return out
}

// omeDoc / omeImage / omePixels are private XML-decoding shapes. The
// public structs (OMEMetadata / OMEImage) carry the merged view
// callers consume.
type omeDoc struct {
	XMLName     xml.Name        `xml:"OME"`
	Creator     string          `xml:"Creator,attr"`
	UUID        string          `xml:"UUID,attr"`
	Instruments []omeInstrument `xml:"Instrument"`
	Images      []omeImage      `xml:"Image"`
}

type omeInstrument struct {
	ID         string         `xml:"ID,attr"`
	Microscope omeMicroscope  `xml:"Microscope"`
	Objectives []omeObjective `xml:"Objective"`
}

// omeMicroscope mirrors the <Microscope> element under <Instrument>, carrying
// the source scanner identity (opentile-go#106).
type omeMicroscope struct {
	Manufacturer string `xml:"Manufacturer,attr"`
	Model        string `xml:"Model,attr"`
	SerialNumber string `xml:"SerialNumber,attr"`
}

type omeObjective struct {
	ID                      string  `xml:"ID,attr"`
	NominalMagnification    float64 `xml:"NominalMagnification,attr"`
	CalibratedMagnification float64 `xml:"CalibratedMagnification,attr"`
	LensNA                  float64 `xml:"LensNA,attr"`
}

type omeImage struct {
	Name              string               `xml:"Name,attr"`
	AcquisitionDate   string               `xml:"AcquisitionDate"`
	Description       string               `xml:"Description"`
	InstrumentRef     omeInstrumentRef     `xml:"InstrumentRef"`
	ObjectiveSettings omeObjectiveSettings `xml:"ObjectiveSettings"`
	Pixels            omePixels            `xml:"Pixels"`
}

// omeInstrumentRef mirrors the <InstrumentRef ID> element linking an <Image>
// to the <Instrument> that acquired it (opentile-go#106).
type omeInstrumentRef struct {
	ID string `xml:"ID,attr"`
}

type omeObjectiveSettings struct {
	ID string `xml:"ID,attr"`
}

type omePixels struct {
	PhysicalSizeX     float64       `xml:"PhysicalSizeX,attr"`
	PhysicalSizeY     float64       `xml:"PhysicalSizeY,attr"`
	PhysicalSizeXUnit string        `xml:"PhysicalSizeXUnit,attr"`
	PhysicalSizeYUnit string        `xml:"PhysicalSizeYUnit,attr"`
	PhysicalSizeZ     *float64      `xml:"PhysicalSizeZ,attr"` // nil when absent
	PhysicalSizeZUnit string        `xml:"PhysicalSizeZUnit,attr"`
	SizeX             int           `xml:"SizeX,attr"`
	SizeY             int           `xml:"SizeY,attr"`
	SizeZ             int           `xml:"SizeZ,attr"`
	SizeC             int           `xml:"SizeC,attr"`
	SizeT             int           `xml:"SizeT,attr"`
	DimensionOrder    string        `xml:"DimensionOrder,attr"`
	SignificantBits   int           `xml:"SignificantBits,attr"`
	Channels          []omeChannel  `xml:"Channel"`
	TiffData          []omeTiffData `xml:"TiffData"`
	Type              string        `xml:"Type,attr"`
}

// omeTiffData is a <TiffData> element: which directories hold which of an
// Image's planes. Pointers tell an absent attribute from 0 where the
// default depends on it.
type omeTiffData struct {
	IFD        *int    `xml:"IFD,attr"`
	FirstC     int     `xml:"FirstC,attr"`
	FirstZ     int     `xml:"FirstZ,attr"`
	FirstT     int     `xml:"FirstT,attr"`
	PlaneCount *int    `xml:"PlaneCount,attr"`
	NumPlanes  *int    `xml:"NumPlanes,attr"` // PlaneCount's deprecated name
	UUID       omeUUID `xml:"UUID"`
}

// omeUUID is a <TiffData><UUID>: the holding file's UUID as text.
type omeUUID struct {
	Text string `xml:",chardata"`
}

// omeChannel captures the bits of <Channel> wsireader uses: Name,
// SamplesPerPixel and Color (#42).
type omeChannel struct {
	Name            string `xml:"Name,attr"`
	SamplesPerPixel int    `xml:"SamplesPerPixel,attr"`
	Color           string `xml:"Color,attr"`
}

// crossMetadata builds a cross-format wsireader.Metadata view of the
// parsed OME-XML using the primary main-pyramid image identified by
// classify (LevelImages[0]). When the OME document carries multiple
// main pyramids (Leica-2.ome.tiff has 4), only the first contributes
// to cross.MPP.X/Y / ImageDescription / AcquisitionDateTime
// / Magnification — consumers needing per-image metadata read the
// raw OMEMetadata.Images slice via ometiff.MetadataOf.
//
// Fields populated:
//
//   - MPP.X/Y from <Pixels PhysicalSizeX/Y> + Unit (with
//     unit conversion via convertToMicrons); MPP.Symmetric() returns
//     the value when X == Y.
//
//   - ImageDescription from <Image><Description> (verbatim).
//
//   - AcquisitionDateTime from <Image><AcquisitionDate> (ISO 8601 —
//     RFC3339 with optional sub-seconds).
//
//   - Magnification from the resolved <ObjectiveSettings>→<Objective>
//     NominalMagnification (preferred) or CalibratedMagnification
//     (fallback when NominalMagnification is zero / absent).
//
//   - Properties[ome.creator] from <OME Creator> root attribute.
//
//   - Properties[ome.uuid] from <OME UUID> root attribute.
//
//   - ScannerManufacturer / ScannerModel / ScannerSerial from the primary
//     image's linked <Instrument><Microscope> element, resolved via
//     <InstrumentRef> (or the sole Instrument) (opentile-go#106).
//
// Fields NOT populated:
//   - ScannerManufacturer / ScannerModel / ScannerSerial when carried ONLY in
//     Leica's StructuredAnnotations OriginalMetadata (keys like
//     "macro device.model for image") rather than the typed <Microscope>
//     element — parsing OriginalMetadata is a separate effort. The typed
//     <Microscope> path above IS populated.
//   - ScannerSoftware — StructuredAnnotations OriginalMetadata source.
//   - PropertyUserName — neither Leica fixture carries an
//     <Experimenter> element. Code path is in place but inactive
//     until a fixture surfaces one.
func crossMetadata(om OMEMetadata, cls omeClassification) wsireader.Metadata {
	var md wsireader.Metadata

	// OME root-level passthrough (always present in well-formed
	// OME-XML files written by Bio-Formats / OME tools).
	if om.Creator != "" {
		md.SetProperty("ome.creator", om.Creator)
		md.Writer = om.Creator // v0.20: promote OME Creator to typed Writer field
	}
	if om.UUID != "" {
		md.SetProperty("ome.uuid", om.UUID)
	}

	if len(cls.LevelImages) == 0 {
		// Unreachable in the live Open() path (classifyImages errors
		// out earlier with errNoLevelImages) but defensive against
		// direct callers building Metadata from a bare classification.
		return md
	}
	primary := om.Images[cls.LevelImages[0]]

	// Per-axis MPP from <Pixels PhysicalSizeX/Y>. OME-TIFF convention
	// is microns when the Unit attribute is absent or "µm" / "um";
	// convertToMicrons handles "nm" / "mm" too.
	var mppX, mppY float64
	if primary.PhysicalSizeX > 0 {
		mppX = convertToMicrons(primary.PhysicalSizeX, primary.PhysicalSizeXUnit)
	}
	if primary.PhysicalSizeY > 0 {
		mppY = convertToMicrons(primary.PhysicalSizeY, primary.PhysicalSizeYUnit)
	}
	if mppX > 0 || mppY > 0 {
		md.MPP = wsireader.MPP{X: mppX, Y: mppY}
	}

	// Structured description.
	if primary.Description != "" {
		md.ImageDescription = primary.Description
	}

	// AcquisitionDate: OME stores ISO 8601, e.g.
	// "2011-05-31T09:43:06.873" (no timezone) or
	// "2014-11-26T14:09:07.390Z" (with Z). time.Parse with RFC3339Nano
	// handles the Z suffix; for the no-timezone form we fall back to
	// a trailing-Z layout.
	if primary.AcquisitionDate != "" {
		if t, ok := parseOMETime(primary.AcquisitionDate); ok {
			md.AcquisitionDateTime = t
		}
	}

	// Magnification: resolve <ObjectiveSettings ID> against the
	// flattened Objectives list. Prefer NominalMagnification (the
	// rated objective magnification), fall back to
	// CalibratedMagnification (the actual measured value, useful for
	// e.g. macro objectives like 0.60833× that aren't a standard
	// nominal class).
	if primary.ObjectiveSettingsID != "" {
		for _, o := range om.Objectives {
			if o.ID != primary.ObjectiveSettingsID {
				continue
			}
			switch {
			case o.NominalMagnification > 0:
				md.Magnification = o.NominalMagnification
			case o.CalibratedMagnification > 0:
				md.Magnification = o.CalibratedMagnification
			}
			break
		}
	}

	// Scanner identity: resolve the primary image's <InstrumentRef> against the
	// Instruments list, then read the linked <Microscope> make/model/serial
	// (opentile-go#106) — the typed-element counterpart to the Leica StructuredAnnotations
	// OriginalMetadata path.
	if inst, ok := resolveInstrument(om, primary.InstrumentRefID); ok {
		if inst.Manufacturer != "" {
			md.ScannerManufacturer = inst.Manufacturer
		}
		if inst.Model != "" {
			md.ScannerModel = inst.Model
		}
		if inst.SerialNumber != "" {
			md.ScannerSerial = inst.SerialNumber
		}
	}

	return md
}

// resolveInstrument returns the OMEInstrument that an image's InstrumentRefID
// points to. When refID is empty or unmatched it falls back to the sole
// Instrument if the file has exactly one (an unambiguous single-instrument
// link). ok=false when no instrument can be resolved (opentile-go#106).
func resolveInstrument(om OMEMetadata, refID string) (OMEInstrument, bool) {
	if refID != "" {
		for _, inst := range om.Instruments {
			if inst.ID == refID {
				return inst, true
			}
		}
	}
	if len(om.Instruments) == 1 {
		return om.Instruments[0], true
	}
	return OMEInstrument{}, false
}

// deref is *p, or 0 when p is nil.
func deref(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

// convertToMicrons normalizes a PhysicalSize value + Unit attribute to
// microns/pixel. OME-TIFF convention treats a missing Unit attribute
// as "µm", so absent / blank / unrecognized units pass through
// unchanged (which is the right default for the vast majority of
// OME-TIFF files).
//
// The "µ" character below is U+00B5 (MICRO SIGN); some writers use
// U+03BC (GREEK SMALL LETTER MU) instead. We handle both, plus the
// ASCII "u" alias and the long-form spellings, since OME-XML files in
// the wild are inconsistent here.
func convertToMicrons(v float64, unit string) float64 {
	if v == 0 {
		return 0
	}
	// Unknown unit — fall back to OME default (µm) rather than returning
	// zero; the alternative drops valid metadata when an exotic unit slips
	// through. Focal planes refuse it instead (imagePlanes).
	um, _ := toMicrons(v, unit)
	return um
}

// toMicrons converts v in unit to microns, and reports whether it knows
// the unit; an unknown one returns v unchanged.
func toMicrons(v float64, unit string) (float64, bool) {
	switch strings.TrimSpace(unit) {
	case "", "µm", "μm", "um", "micrometer", "micrometre", "microns":
		return v, true
	case "nm", "nanometer", "nanometre":
		return v / 1000.0, true
	case "mm", "millimeter", "millimetre":
		return v * 1000.0, true
	case "cm", "centimeter", "centimetre":
		return v * 10000.0, true
	case "m", "meter", "metre":
		return v * 1_000_000.0, true
	}
	return v, false
}

// omeTimeLayouts lists the timestamp formats we accept for
// <AcquisitionDate>. OME-XML schema specifies xsd:dateTime, but
// real-world writers omit the timezone (Bio-Formats does this for
// the Leica fixtures in our suite — "2011-05-31T09:43:06.873" with
// no Z and no offset). RFC3339 covers the spec-compliant form;
// the bare-local layout covers the common Bio-Formats output.
var omeTimeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05.999",
	"2006-01-02T15:04:05",
}

// parseOMETime tries each known OME timestamp layout and returns the
// first successful parse. Mirrors the lenient parsing strategy used
// elsewhere in wsireader (Philips's philipsTimeLayout is single-
// shot because Philips writes a single canonical form; OME's writer
// fleet is more diverse).
func parseOMETime(s string) (time.Time, bool) {
	for _, layout := range omeTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
