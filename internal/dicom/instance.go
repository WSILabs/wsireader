// Package dicom parses the metadata of DICOM VL Whole Slide Microscopy
// (WSM) SOP instances for the formats/dicom reader. It is the only place
// in wsireader that imports github.com/WSILabs/dicom, and no
// WSILabs/dicom type is exported from here. It parses metadata only — it
// does not read pixel data and does not import the root wsireader package.
package dicom

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

// WSMStorageUID is the SOP Class UID for VL Whole Slide Microscopy Image Storage.
const WSMStorageUID = "1.2.840.10008.5.1.4.1.1.77.1.6"

// FramePos is the 1-based top-left pixel position of a frame in the total
// pixel matrix, from the per-frame Plane Position (Slide). Read for every
// instance that isn't TILED_FULL (see Instance.Sparse).
type FramePos struct{ Col, Row int }

// Instance is the parsed metadata of one WSM SOP instance.
type Instance struct {
	Path            string
	SOPInstanceUID  string // 0008,0018; identifies the image (duplicates share it)
	SOPClassUID     string
	SeriesUID       string
	ImageType       []string
	TransferSyntax  string
	TotalCols       int
	TotalRows       int
	TileCols        int
	TileRows        int
	NumFrames       int
	DimOrg          string // 0020,9311: TILED_FULL, TILED_SPARSE, or "" (absent)
	Photometric     string
	SamplesPerPixel int // 0028,0002 (1 monochrome, 3 RGB); authoritative for native decode
	BitsAllocated   int // 0028,0100; 0 when absent
	BitsStored      int // 0028,0101; 0 when absent
	PlanarConfig    int // 0028,0006: 0 = color-by-pixel, 1 = color-by-plane (native color only)

	// Channels and focal planes (PS3.3 C.8.12.4). OpticalPathIDs lists the
	// Optical Path Identifiers (0048,0105 > 0048,0106) in sequence order;
	// NumOpticalPaths (0048,0302) and FocalPlanes (0048,0303) are 0 when
	// absent. A fluorescence series typically stores one channel per
	// instance; multichannel and multi-plane series aren't read yet.
	OpticalPathIDs []string
	// OpticalPaths describes each item of the Optical Path Sequence, in
	// order (OpticalPathIDs holds the same identifiers).
	OpticalPaths []OpticalPath
	// PixelRepresentation (0028,0103): 0 unsigned samples, 1 signed.
	PixelRepresentation int

	// ImagedVolumeWidth/Height (0048,0001/0002, mm): the extent the image
	// covers. Every level of one pyramid covers the same extent; 0 when
	// absent.
	ImagedVolumeWidth  float64
	ImagedVolumeHeight float64
	NumOpticalPaths    int
	FocalPlanes        int
	// ExtendedDepthOfField (0048,0012) is YES: the image combines several
	// focal planes into one (PS3.3 C.8.12.4.1.1). A scanner may store an
	// EDF image beside a Z-stack of the same size in one series
	// (3DHISTECH, #85).
	ExtendedDepthOfField bool
	// EDFFocalPlanes (0048,0013, US) and EDFFocalPlaneDistance (0048,0014,
	// FL, µm): how an EDF image was made, the number of focal planes the
	// scanner combined and the distance between them. Type 1C, required
	// when ExtendedDepthOfField is YES; 0 when absent. Distinct from
	// FocalPlanes and SpacingBetweenSlices, which describe planes stored
	// separately (PS3.3 C.8.12.4, the notes under each).
	EDFFocalPlanes        int
	EDFFocalPlaneDistance float64
	// HasEDFFocalPlanes and HasEDFFocalPlaneDistance report that the
	// attribute is present with a value, as Type 1C requires when
	// ExtendedDepthOfField is YES; Validate reports one missing.
	HasEDFFocalPlanes        bool
	HasEDFFocalPlaneDistance bool
	// SpacingBetweenSlices (0018,0088, mm) from the shared Pixel Measures:
	// the distance between the image's focal planes. 0 when absent.
	SpacingBetweenSlices float64
	PixelSpacingX        float64
	PixelSpacingY        float64
	ObjectivePower       float64
	Manufacturer         string
	Model                string
	Software             string
	Writer               string
	ICCProfile           []byte
	FramePositions       []FramePos // one per frame when Sparse; nil for TILED_FULL

	// Concatenation (PS3.3 C.7.6.16.2.2): one image split across several
	// instances sharing ConcatenationUID (0020,9161), ordered by
	// InConcatenationNumber (0020,9162); ConcatenationFrameOffset
	// (0020,9228) counts the frames in the parts before this one, and
	// InConcatenationTotal (0020,9163) the parts, when present. Empty / 0
	// for an instance that is not part of one.
	ConcatenationUID         string
	InConcatenationNumber    int
	InConcatenationTotal     int
	ConcatenationFrameOffset int

	// PixelData is where the Pixel Data element and its offset tables are.
	// Not Located when the header walk couldn't run (see ParseInstance).
	PixelData PixelData

	// Series-level identification (ListWSMSeries, dicom.* properties).
	StudyUID            string   // 0020,000D Study Instance UID
	FrameOfReferenceUID string   // 0020,0052 Frame of Reference UID
	ContainerIdentifier string   // 0040,0512 (the slide's barcode / ID)
	SpecimenIdentifiers []string // 0040,0560 > 0040,0551, non-empty, deduplicated in order
	AccessionNumber     string   // 0008,0050
	SeriesDescription   string   // 0008,103E
	SeriesNumber        string   // 0020,0011, the raw IS value (trimmed; "" when absent)
}

var (
	tTransferSyntax = tag.Tag{Group: 0x0002, Element: 0x0010}
	tWriter         = tag.Tag{Group: 0x0002, Element: 0x0013} // ImplementationVersionName
	tSourceAE       = tag.Tag{Group: 0x0002, Element: 0x0016}
	tSOPClass       = tag.Tag{Group: 0x0008, Element: 0x0016}
	tSOPInstance    = tag.Tag{Group: 0x0008, Element: 0x0018}
	tImageType      = tag.Tag{Group: 0x0008, Element: 0x0008}
	tManufacturer   = tag.Tag{Group: 0x0008, Element: 0x0070}
	tModel          = tag.Tag{Group: 0x0008, Element: 0x1090}
	tSoftware       = tag.Tag{Group: 0x0018, Element: 0x1020}
	tSeries         = tag.Tag{Group: 0x0020, Element: 0x000E}
	tTotalCols      = tag.Tag{Group: 0x0048, Element: 0x0006}
	tTotalRows      = tag.Tag{Group: 0x0048, Element: 0x0007}
	tRows           = tag.Tag{Group: 0x0028, Element: 0x0010}
	tCols           = tag.Tag{Group: 0x0028, Element: 0x0011}
	tNumFrames      = tag.Tag{Group: 0x0028, Element: 0x0008}
	tPhotometric    = tag.Tag{Group: 0x0028, Element: 0x0004}
	tSamplesPerPix  = tag.Tag{Group: 0x0028, Element: 0x0002}
	tDimOrg         = tag.Tag{Group: 0x0020, Element: 0x9311}
	tConcatUID      = tag.Tag{Group: 0x0020, Element: 0x9161}
	tInConcatNumber = tag.Tag{Group: 0x0020, Element: 0x9162}
	tInConcatTotal  = tag.Tag{Group: 0x0020, Element: 0x9163}
	tConcatOffset   = tag.Tag{Group: 0x0020, Element: 0x9228}
	tObjective      = tag.Tag{Group: 0x0048, Element: 0x0112}
	tPixelSpacing   = tag.Tag{Group: 0x0028, Element: 0x0030}
	tPerFrameFG     = tag.Tag{Group: 0x5200, Element: 0x9230}
	tPlanePosSlide  = tag.Tag{Group: 0x0048, Element: 0x021A}
	tColPos         = tag.Tag{Group: 0x0048, Element: 0x021E}
	tRowPos         = tag.Tag{Group: 0x0048, Element: 0x021F}

	tStudy             = tag.Tag{Group: 0x0020, Element: 0x000D}
	tFrameOfReference  = tag.Tag{Group: 0x0020, Element: 0x0052}
	tContainerID       = tag.Tag{Group: 0x0040, Element: 0x0512}
	tSpecimenDescSeq   = tag.Tag{Group: 0x0040, Element: 0x0560}
	tSpecimenID        = tag.Tag{Group: 0x0040, Element: 0x0551}
	tAccessionNumber   = tag.Tag{Group: 0x0008, Element: 0x0050}
	tSeriesDescription = tag.Tag{Group: 0x0008, Element: 0x103E}
	tSeriesNumber      = tag.Tag{Group: 0x0020, Element: 0x0011}
)

// ParseInstance parses one instance's metadata. It reads only the header:
// LocatePixelData finds the Pixel Data element without reading values, and
// the dataset parser then sees just the bytes before it, so the cost doesn't
// depend on the size of the pixel data (wsireader#21). Everything an Instance
// holds precedes Pixel Data in a WSM instance. A file without Pixel Data is
// parsed to its end, with the same cuts, and PixelData is left not Located.
//
// The dataset parser allocates each value at its declared length before
// reading it, so it only sees bytes the walk has checked: every value length,
// nested ones included, fits its container, and the parser reads every
// header as the walk did. The Extended Offset Table, which the walk reads
// itself, every Per-Frame Functional Groups Sequence, any top-level element
// whose VR the parser reads with another header layout (parserAgrees, #202)
// and a private top-level UN of undefined length are cut from what it sees.
// The walk refuses such elements where they can't be cut, and headers the
// two would read differently (#203): a delimiter with a nonzero length, a
// 2-byte length of 0xFFFF, an item or delimiter tag where a data element
// belongs, an undefined length the parser wouldn't read as items
// (parserReadsItems). A file the walk can't follow to the end (a Deflated
// or Big Endian transfer syntax, a length past its container, a malformed
// sequence) returns the walk's error; such a file was parsed whole before,
// but no reader could locate its pixels either.
//
// It never panics: a malformed instance (e.g. an input that trips a parser
// bug) returns an error via the recover guard. HTJ2K transfer syntaxes parse
// directly — github.com/WSILabs/dicom recognizes them.
func ParseInstance(path string) (inst Instance, err error) {
	defer func() {
		if r := recover(); r != nil {
			inst, err = Instance{}, fmt.Errorf("dicom: recovered from panic parsing %q: %v", path, r)
		}
	}()
	f, err := os.Open(path)
	if err != nil {
		return Instance{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Instance{}, err
	}
	var ds dicom.Dataset
	h, herr := walkHeader(f, fi.Size())
	if herr != nil {
		if !errors.Is(herr, errNoPixelData) {
			return Instance{}, herr
		}
		// The walk reached the end of the file: every length is checked.
		r, n := parserView(f, fi.Size(), h.cut)
		ds, err = dicom.Parse(r, n, nil, dicom.SkipPixelData(), dicom.AllowMismatchPixelDataLength())
		if err != nil {
			return Instance{}, err
		}
		in := instanceFromDataset(ds, path, PixelData{})
		if in.Sparse() {
			// The Per-Frame Functional Groups Sequence is cut here too.
			if in.FramePositions, err = readFramePositions(f, fi.Size(), h); err != nil {
				return Instance{}, err
			}
		}
		return in, nil
	}
	// The dataset parser sees the header minus the Per-Frame Functional
	// Groups Sequence: one generic element per nested attribute of every
	// frame is most of the parse on a large TILED_SPARSE instance, and
	// readFramePositions reads what is needed from it directly (#27).
	hdr, n := parserView(f, h.pixelData.Offset, h.cut)
	// SkipPixelData: Pixel Data nested in a sequence (an Icon Image) would
	// otherwise be decoded at its declared size (#203).
	ds, err = dicom.Parse(hdr, n, nil, dicom.SkipPixelData(), dicom.AllowMismatchPixelDataLength())
	if err != nil {
		return Instance{}, err
	}
	in := instanceFromDataset(ds, path, h.pixelData)
	if in.Sparse() {
		if in.FramePositions, err = readFramePositions(f, fi.Size(), h); err != nil {
			return Instance{}, err
		}
	}
	return in, nil
}

// parserView returns the bytes before end minus the top-level elements in
// skip, as one stream and its length. Cutting whole top-level elements
// leaves a valid data set.
func parserView(f io.ReaderAt, end int64, skip []elementSpan) (io.Reader, int64) {
	skip = slices.Clone(skip)
	slices.SortFunc(skip, func(a, b elementSpan) int { return cmp.Compare(a.start, b.start) })
	var parts []io.Reader
	var n, at int64
	for _, s := range skip {
		if s.start >= end {
			break
		}
		if s.start > at {
			parts = append(parts, io.NewSectionReader(f, at, s.start-at))
			n += s.start - at
		}
		at = max(at, s.end)
	}
	if end > at {
		parts = append(parts, io.NewSectionReader(f, at, end-at))
		n += end - at
	}
	return io.MultiReader(parts...), n
}

// instanceFromDataset builds an Instance from a parsed dataset.
func instanceFromDataset(ds dicom.Dataset, path string, pd PixelData) Instance {
	in := Instance{
		Path:            path,
		PixelData:       pd,
		SOPClassUID:     firstStr(ds, tSOPClass),
		SeriesUID:       firstStr(ds, tSeries),
		ImageType:       allStr(ds, tImageType),
		TransferSyntax:  firstStr(ds, tTransferSyntax),
		TotalCols:       firstInt(ds, tTotalCols),
		TotalRows:       firstInt(ds, tTotalRows),
		TileCols:        firstInt(ds, tCols),
		TileRows:        firstInt(ds, tRows),
		DimOrg:          firstStr(ds, tDimOrg),
		Photometric:     firstStr(ds, tPhotometric),
		SamplesPerPixel: firstInt(ds, tSamplesPerPix),
		ObjectivePower:  nestedFloat(ds, tObjective),
		Manufacturer:    firstStr(ds, tManufacturer),
		Model:           firstStr(ds, tModel),
		Software:        firstStr(ds, tSoftware),
	}
	in.NumFrames = atoiSafe(firstStr(ds, tNumFrames))
	in.SOPInstanceUID = cleanStr(firstStr(ds, tSOPInstance))
	in.ConcatenationUID = cleanStr(firstStr(ds, tConcatUID))
	in.InConcatenationNumber = firstInt(ds, tInConcatNumber)
	in.InConcatenationTotal = firstInt(ds, tInConcatTotal)
	in.ConcatenationFrameOffset = firstInt(ds, tConcatOffset)
	in.StudyUID = cleanStr(firstStr(ds, tStudy))
	in.FrameOfReferenceUID = cleanStr(firstStr(ds, tFrameOfReference))
	in.ContainerIdentifier = cleanStr(firstStr(ds, tContainerID))
	in.SpecimenIdentifiers = parseSpecimenIdentifiers(ds)
	in.AccessionNumber = cleanStr(firstStr(ds, tAccessionNumber))
	in.SeriesDescription = cleanStr(firstStr(ds, tSeriesDescription))
	in.SeriesNumber = cleanStr(firstStr(ds, tSeriesNumber))
	in.Writer = firstStr(ds, tWriter)
	if in.Writer == "" {
		in.Writer = firstStr(ds, tSourceAE)
	}
	if sx, sy, ok := nestedPixelSpacing(ds); ok {
		in.PixelSpacingX, in.PixelSpacingY = sx, sy
	}
	if in.Sparse() {
		// Empty when the caller cut the sequence out (ParseInstance reads it
		// with readFramePositions); filled by a parse that keeps it (the
		// tests' fullParse).
		in.FramePositions = parseFramePositions(ds)
	}
	in.BitsAllocated = firstInt(ds, tag.Tag{Group: 0x0028, Element: 0x0100})
	in.BitsStored = firstInt(ds, tag.Tag{Group: 0x0028, Element: 0x0101})
	in.PlanarConfig = firstInt(ds, tag.Tag{Group: 0x0028, Element: 0x0006})
	in.NumOpticalPaths = firstInt(ds, tag.Tag{Group: 0x0048, Element: 0x0302})
	in.FocalPlanes = firstInt(ds, tag.Tag{Group: 0x0048, Element: 0x0303})
	in.ExtendedDepthOfField = cleanStr(firstStr(ds, tag.Tag{Group: 0x0048, Element: 0x0012})) == "YES"
	in.EDFFocalPlanes = firstInt(ds, tag.Tag{Group: 0x0048, Element: 0x0013})
	in.EDFFocalPlaneDistance = firstFL(ds, tag.Tag{Group: 0x0048, Element: 0x0014})
	in.HasEDFFocalPlanes = hasNumber(ds, tag.Tag{Group: 0x0048, Element: 0x0013})
	in.HasEDFFocalPlaneDistance = hasNumber(ds, tag.Tag{Group: 0x0048, Element: 0x0014})
	in.SpacingBetweenSlices = nestedDS(ds, tag.Tag{Group: 0x0018, Element: 0x0088})
	in.OpticalPathIDs = parseOpticalPathIDs(ds)
	in.OpticalPaths = parseOpticalPaths(ds)
	in.PixelRepresentation = firstInt(ds, tag.Tag{Group: 0x0028, Element: 0x0103})
	in.ImagedVolumeWidth = firstFL(ds, tag.Tag{Group: 0x0048, Element: 0x0001})
	in.ImagedVolumeHeight = firstFL(ds, tag.Tag{Group: 0x0048, Element: 0x0002})
	if e, err := findNested(ds, tag.Tag{Group: 0x0028, Element: 0x2000}); err == nil {
		if v, ok := e.Value.GetValue().([]byte); ok {
			in.ICCProfile = v
		}
	}
	return in
}

// Sparse reports whether frame positions come from the per-frame Plane
// Position (Slide) rather than raster order: every Dimension Organization
// Type but TILED_FULL, including an absent one (3DHISTECH SlideMaster
// writes none; #28). wsidicom and libdicom read it the same way.
func (in Instance) Sparse() bool { return in.DimOrg != "TILED_FULL" }

// roleOf returns the WSM role token from ImageType, or "" if none present.
func roleOf(imageType []string) string {
	for _, v := range imageType {
		switch v {
		case "VOLUME", "LABEL", "OVERVIEW", "THUMBNAIL":
			return v
		}
	}
	return ""
}

// cleanStr trims the space / NUL padding DICOM uses to even-length values.
func cleanStr(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return r == 0 || unicode.IsSpace(r) })
}

// parseSpecimenIdentifiers walks Specimen Description Sequence (0040,0560)
// and returns each item's Specimen Identifier (0040,0551), skipping empty
// values and duplicates, in item order.
func parseSpecimenIdentifiers(ds dicom.Dataset) []string {
	sq, err := ds.FindElementByTag(tSpecimenDescSeq)
	if err != nil {
		return nil
	}
	items, ok := sq.Value.GetValue().([]*dicom.SequenceItemValue)
	if !ok {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, it := range items {
		els, _ := it.GetValue().([]*dicom.Element)
		e := findIn(els, tSpecimenID)
		if e == nil {
			continue
		}
		v, _ := e.Value.GetValue().([]string)
		for _, id := range v {
			id = cleanStr(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// OpticalPath is one item of the Optical Path Sequence (0048,0105): the
// facts a fluorescence channel is described by (PS3.3 C.8.12.5).
type OpticalPath struct {
	ID          string // Optical Path Identifier (0048,0106)
	Description string // Optical Path Description (0048,0107); "" when absent
	// IlluminationTypes are the Illumination Type Code Sequence's
	// (0022,0016) codes as "scheme:value", e.g. "DCM:111743"
	// (Epifluorescence illumination) or "DCM:111744" (Brightfield
	// illumination).
	IlluminationTypes []string
	// WavelengthNM is the Illumination Wave Length (0022,0055) in nm; 0 when
	// absent.
	WavelengthNM float64
}

// Illumination type codes (PS3.16 CID 8123).
const (
	IlluminationEpifluorescence = "DCM:111743"
	IlluminationBrightfield     = "DCM:111744"
)

// Fluorescence reports whether the path's illumination is epifluorescence.
func (p OpticalPath) Fluorescence() bool {
	for _, c := range p.IlluminationTypes {
		if c == IlluminationEpifluorescence {
			return true
		}
	}
	return false
}

// parseOpticalPaths describes each item of the Optical Path Sequence
// (0048,0105), in order.
func parseOpticalPaths(ds dicom.Dataset) []OpticalPath {
	sq, err := ds.FindElementByTag(tag.Tag{Group: 0x0048, Element: 0x0105})
	if err != nil {
		return nil
	}
	items, ok := sq.Value.GetValue().([]*dicom.SequenceItemValue)
	if !ok {
		return nil
	}
	str := func(els []*dicom.Element, t tag.Tag) string {
		if e := findIn(els, t); e != nil {
			if v, ok := e.Value.GetValue().([]string); ok && len(v) > 0 {
				return cleanStr(v[0])
			}
		}
		return ""
	}
	var out []OpticalPath
	for _, it := range items {
		els, _ := it.GetValue().([]*dicom.Element)
		p := OpticalPath{
			ID:          str(els, tag.Tag{Group: 0x0048, Element: 0x0106}),
			Description: str(els, tag.Tag{Group: 0x0048, Element: 0x0107}),
		}
		if e := findIn(els, tag.Tag{Group: 0x0022, Element: 0x0055}); e != nil {
			switch v := e.Value.GetValue().(type) {
			case []float64:
				if len(v) > 0 {
					p.WavelengthNM = v[0]
				}
			case []float32:
				if len(v) > 0 {
					p.WavelengthNM = float64(v[0])
				}
			}
		}
		if e := findIn(els, tag.Tag{Group: 0x0022, Element: 0x0016}); e != nil {
			if codes, ok := e.Value.GetValue().([]*dicom.SequenceItemValue); ok {
				for _, c := range codes {
					cels, _ := c.GetValue().([]*dicom.Element)
					value := str(cels, tag.Tag{Group: 0x0008, Element: 0x0100})
					scheme := str(cels, tag.Tag{Group: 0x0008, Element: 0x0102})
					if value != "" {
						p.IlluminationTypes = append(p.IlluminationTypes, scheme+":"+value)
					}
				}
			}
		}
		out = append(out, p)
	}
	return out
}

// parseOpticalPathIDs returns the Optical Path Identifier of each item of
// the Optical Path Sequence (0048,0105), in order.
func parseOpticalPathIDs(ds dicom.Dataset) []string {
	sq, err := ds.FindElementByTag(tag.Tag{Group: 0x0048, Element: 0x0105})
	if err != nil {
		return nil
	}
	items, ok := sq.Value.GetValue().([]*dicom.SequenceItemValue)
	if !ok {
		return nil
	}
	var out []string
	for _, it := range items {
		els, _ := it.GetValue().([]*dicom.Element)
		id := ""
		if e := findIn(els, tag.Tag{Group: 0x0048, Element: 0x0106}); e != nil {
			if v, ok := e.Value.GetValue().([]string); ok && len(v) > 0 {
				id = cleanStr(v[0])
			}
		}
		out = append(out, id)
	}
	return out
}

func atoiSafe(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func firstStr(ds dicom.Dataset, t tag.Tag) string {
	if v := allStr(ds, t); len(v) > 0 {
		return v[0]
	}
	return ""
}

func allStr(ds dicom.Dataset, t tag.Tag) []string {
	e, err := ds.FindElementByTag(t)
	if err != nil {
		return nil
	}
	if v, ok := e.Value.GetValue().([]string); ok {
		return v
	}
	return nil
}

func firstInt(ds dicom.Dataset, t tag.Tag) int {
	e, err := ds.FindElementByTag(t)
	if err != nil {
		return 0
	}
	if v, ok := e.Value.GetValue().([]int); ok && len(v) > 0 {
		return v[0]
	}
	return 0
}

// hasNumber reports whether ds holds the top-level numeric element t with
// at least one value: present and not empty, as a Type 1 attribute must be
// (PS3.5 §7.4.1).
func hasNumber(ds dicom.Dataset, t tag.Tag) bool {
	e, err := ds.FindElementByTag(t)
	if err != nil {
		return false
	}
	switch v := e.Value.GetValue().(type) {
	case []int:
		return len(v) > 0
	case []float64:
		return len(v) > 0
	case []float32:
		return len(v) > 0
	}
	return false
}

// firstFL returns the first value of a top-level FL/FD element, or 0.
func firstFL(ds dicom.Dataset, t tag.Tag) float64 {
	e, err := ds.FindElementByTag(t)
	if err != nil {
		return 0
	}
	switch v := e.Value.GetValue().(type) {
	case []float64:
		if len(v) > 0 {
			return v[0]
		}
	case []float32:
		if len(v) > 0 {
			return float64(v[0])
		}
	}
	return 0
}

// findNested returns the first element with tag t anywhere in ds, in the
// order the parser's Dataset.FindElementByTagNested searches: each element,
// then the items of a sequence, depth first. That method ranges over
// FlatIterator and returns on a match, which leaves the goroutine feeding
// the channel blocked for good, holding the whole dataset: every instance
// listed or opened stayed in memory (#205).
func findNested(ds dicom.Dataset, t tag.Tag) (*dicom.Element, error) {
	if e := findDeep(ds.Elements, t); e != nil {
		return e, nil
	}
	return nil, fmt.Errorf("unable to find %v element: %w", t, dicom.ErrorElementNotFound)
}

// findDeep is findNested over elems. It doesn't look inside private
// (odd-group) sequences: a standard attribute a vendor copied into one, which
// comes first in file order, would otherwise win over the real one. No local
// instance takes any of findNested's attributes from one (measured on 1,711,
// 2026-12-30).
func findDeep(elems []*dicom.Element, t tag.Tag) *dicom.Element {
	for _, e := range elems {
		if e.Tag == t {
			return e
		}
		if e.Tag.Group%2 == 1 || e.Value == nil || e.Value.ValueType() != dicom.Sequences {
			continue
		}
		items, _ := e.Value.GetValue().([]*dicom.SequenceItemValue)
		for _, item := range items {
			nested, _ := item.GetValue().([]*dicom.Element)
			if f := findDeep(nested, t); f != nil {
				return f
			}
		}
	}
	return nil
}

// nestedFloat finds the first DS-valued element with tag t anywhere
// (including inside sequences) and parses it as a float.
func nestedFloat(ds dicom.Dataset, t tag.Tag) float64 {
	e, err := findNested(ds, t)
	if err != nil {
		return 0
	}
	if v, ok := e.Value.GetValue().([]string); ok && len(v) > 0 {
		f, _ := strconv.ParseFloat(strings.TrimSpace(v[0]), 64)
		return f
	}
	return 0
}

// nestedPixelSpacing reads PixelSpacing (row\col spacing in mm) from the
// Shared Functional Groups → Pixel Measures sequence.
func nestedPixelSpacing(ds dicom.Dataset) (x, y float64, ok bool) {
	e, err := findNested(ds, tPixelSpacing)
	if err != nil {
		return 0, 0, false
	}
	v, vok := e.Value.GetValue().([]string)
	if !vok || len(v) < 2 {
		return 0, 0, false
	}
	// PixelSpacing is [rowSpacing, colSpacing]; Y = row, X = col.
	y, _ = strconv.ParseFloat(strings.TrimSpace(v[0]), 64)
	x, _ = strconv.ParseFloat(strings.TrimSpace(v[1]), 64)
	return x, y, true
}

// nestedDS returns the first value of a decimal string (DS) element found
// anywhere in ds, or 0 when it is absent or doesn't parse.
func nestedDS(ds dicom.Dataset, tg tag.Tag) float64 {
	e, err := findNested(ds, tg)
	if err != nil {
		return 0
	}
	v, ok := e.Value.GetValue().([]string)
	if !ok || len(v) == 0 {
		return 0
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v[0]), 64)
	if err != nil {
		return 0
	}
	return f
}

// parseFramePositions walks PerFrameFunctionalGroupsSequence →
// PlanePositionSlideSequence and returns one FramePos per frame.
func parseFramePositions(ds dicom.Dataset) []FramePos {
	pf, err := ds.FindElementByTag(tPerFrameFG)
	if err != nil {
		return nil
	}
	items, ok := pf.Value.GetValue().([]*dicom.SequenceItemValue)
	if !ok {
		return nil
	}
	out := make([]FramePos, 0, len(items))
	for _, it := range items {
		els, _ := it.GetValue().([]*dicom.Element)
		pps := findIn(els, tPlanePosSlide)
		if pps == nil {
			out = append(out, FramePos{})
			continue
		}
		ppsItems, _ := pps.Value.GetValue().([]*dicom.SequenceItemValue)
		if len(ppsItems) == 0 {
			out = append(out, FramePos{})
			continue
		}
		inner, _ := ppsItems[0].GetValue().([]*dicom.Element)
		out = append(out, FramePos{Col: intOf(inner, tColPos), Row: intOf(inner, tRowPos)})
	}
	return out
}

func findIn(els []*dicom.Element, t tag.Tag) *dicom.Element {
	for _, e := range els {
		if e.Tag == t {
			return e
		}
	}
	return nil
}

func intOf(els []*dicom.Element, t tag.Tag) int {
	if e := findIn(els, t); e != nil {
		if v, ok := e.Value.GetValue().([]int); ok && len(v) > 0 {
			return v[0]
		}
	}
	return 0
}
