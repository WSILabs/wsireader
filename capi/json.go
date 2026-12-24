package main

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/formats/dicom"
)

// JSON documents returned by wr_metadata_json / wr_*tiff_tags_json. The
// metadata schema is a superset of the Python binding's original shim: existing
// keys keep their meaning; new keys are only ever added.

type jsonLevel struct {
	Size        [2]int  `json:"size"`
	TileSize    [2]int  `json:"tile_size"`
	Grid        [2]int  `json:"grid"`
	Downsample  float64 `json:"downsample"`
	Overlapping bool    `json:"overlapping"`
}

type jsonPyramidLevel struct {
	jsonLevel
	StitchedGrid [2]int      `json:"stitched_grid"`
	OverlapMode  string      `json:"overlap_mode"`
	TileOverlap  [2]int      `json:"tile_overlap"`
	Compression  string      `json:"compression"`
	MPP          *[2]float64 `json:"mpp"`
}

// jsonChannel is one of a pyramid's channels (API 2.0).
type jsonChannel struct {
	Name       string            `json:"name"`
	Samples    int               `json:"samples"`
	BitsStored int               `json:"bits_stored"`
	Color      *[3]int           `json:"color"` // [r, g, b], or null when the file gives none
	Component  int               `json:"component"`
	Properties map[string]string `json:"properties"`
}

// jsonFocalPlane is one of a pyramid's focal planes (API 2.0).
type jsonFocalPlane struct {
	OffsetMicrons float64 `json:"offset_microns"`
}

// jsonPyramid is one pyramid. Its levels are those of its plane of channel
// 0 at the nominal focal plane; every plane of a pyramid shares that
// geometry.
type jsonPyramid struct {
	Index             int              `json:"index"`
	Name              string           `json:"name"`
	Channels          []jsonChannel    `json:"channels"`
	FocalPlanes       []jsonFocalPlane `json:"focal_planes"`
	NominalFocalPlane int              `json:"nominal_focal_plane"`
	// ExtendedDepthOfField: an EDF image (API 2.2).
	ExtendedDepthOfField bool `json:"extended_depth_of_field"`
	// EDFFocalPlanes, EDFFocalPlaneSpacingMicrons: how an EDF image was
	// made, 0 when unknown (API 2.4).
	EDFFocalPlanes              int     `json:"edf_focal_planes"`
	EDFFocalPlaneSpacingMicrons float64 `json:"edf_focal_plane_spacing_microns"`
	// FocalPlaneSpacingUnknown: the focal planes' order is known but not
	// their spacing; every offset is then 0 (API 2.6).
	FocalPlaneSpacingUnknown bool `json:"focal_plane_spacing_unknown"`
	// Regions: the areas the scanner imaged, in level-0 pixels; at least
	// one (API 2.7).
	Regions []jsonRegion       `json:"regions"`
	Levels  []jsonPyramidLevel `json:"levels"`
}

// jsonRegion is one of a pyramid's regions, in level-0 pixels (API 2.7).
type jsonRegion struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type jsonScanner struct {
	Manufacturer string   `json:"manufacturer"`
	Model        string   `json:"model"`
	Software     []string `json:"software"`
	Serial       string   `json:"serial"`
}

type jsonAssociated struct {
	Index       int    `json:"index"`
	Type        string `json:"type"`
	Size        [2]int `json:"size"`
	Compression string `json:"compression"`
	ColorSource string `json:"color_source"` // "none", "own", "slide" (API 1.2)
	ICCSize     int    `json:"icc_size"`     // bytes of that profile (API 1.2)
}

// jsonRotation is an advisory display turn (API 2.3): degrees clockwise,
// and "none", "file" or "convention".
type jsonRotation struct {
	Degrees int    `json:"degrees"`
	Source  string `json:"source"`
}

func rotationJSON(r wsireader.Rotation) jsonRotation {
	return jsonRotation{Degrees: r.Degrees, Source: r.Source.String()}
}

type jsonMetadata struct {
	APIVersion          [2]int            `json:"api_version"`
	Format              string            `json:"format"`
	MPP                 *[2]float64       `json:"mpp"`
	Magnification       *float64          `json:"magnification"`
	Scanner             jsonScanner       `json:"scanner"`
	Writer              string            `json:"writer"`
	AcquisitionDateTime *string           `json:"acquisition_datetime"`
	ImageDescription    string            `json:"image_description"`
	SlideRotation       jsonRotation      `json:"slide_rotation"` // API 2.3
	LabelRotation       jsonRotation      `json:"label_rotation"` // API 2.3
	Properties          map[string]string `json:"properties"`
	Levels              []jsonLevel       `json:"levels"`
	Pyramids            []jsonPyramid     `json:"pyramids"`
	Associated          []string          `json:"associated"`
	AssociatedImages    []jsonAssociated  `json:"associated_images"`
}

func mppPtr(m wsireader.MPP) *[2]float64 {
	if m.X == 0 && m.Y == 0 {
		return nil
	}
	return &[2]float64{m.X, m.Y}
}

func levelJSON(l *wsireader.Level) jsonLevel {
	return jsonLevel{
		Size:        [2]int{l.Size.W, l.Size.H},
		TileSize:    [2]int{l.TileSize.W, l.TileSize.H},
		Grid:        [2]int{l.Grid.W, l.Grid.H},
		Downsample:  l.Downsample,
		Overlapping: l.Overlapping,
	}
}

func metadataJSON(s *wsireader.Slide) ([]byte, error) {
	md := s.Metadata()
	doc := jsonMetadata{
		APIVersion: [2]int{apiVersionMajor, apiVersionMinor},
		Format:     string(s.Format()),
		MPP:        mppPtr(md.MPP),
		Scanner: jsonScanner{
			Manufacturer: md.ScannerManufacturer,
			Model:        md.ScannerModel,
			Software:     md.ScannerSoftware,
			Serial:       md.ScannerSerial,
		},
		Writer:           md.Writer,
		ImageDescription: md.ImageDescription,
		SlideRotation:    rotationJSON(md.SlideRotation),
		LabelRotation:    rotationJSON(md.LabelRotation),
		Properties:       md.Properties,
		Levels:           []jsonLevel{},
		Pyramids:         []jsonPyramid{},
		Associated:       []string{},
		AssociatedImages: []jsonAssociated{},
	}
	if doc.Scanner.Software == nil {
		doc.Scanner.Software = []string{}
	}
	if doc.Properties == nil {
		doc.Properties = map[string]string{} // {} not null
	}
	if md.Magnification != 0 {
		m := md.Magnification
		doc.Magnification = &m
	}
	if !md.AcquisitionDateTime.IsZero() {
		t := md.AcquisitionDateTime.Format(time.RFC3339Nano)
		doc.AcquisitionDateTime = &t
	}
	// The top-level levels are the default plane's (pyramid 0, channel 0,
	// the nominal focal plane).
	def := s.Default()
	for i := range def.Levels {
		doc.Levels = append(doc.Levels, levelJSON(&def.Levels[i]))
	}
	for _, pyr := range s.Pyramids() {
		jp, err := pyramidJSON(pyr)
		if err != nil {
			return nil, err
		}
		doc.Pyramids = append(doc.Pyramids, jp)
	}
	for i, a := range s.AssociatedImages() {
		sz := a.Size()
		src, icc := s.AssociatedColor(a)
		doc.Associated = append(doc.Associated, string(a.Type()))
		doc.AssociatedImages = append(doc.AssociatedImages, jsonAssociated{
			Index:       i,
			Type:        string(a.Type()),
			Size:        [2]int{sz.W, sz.H},
			Compression: a.Compression().String(),
			ColorSource: src.String(),
			ICCSize:     len(icc),
		})
	}
	return json.Marshal(doc)
}

// pyramidJSON describes one pyramid: its channels, focal planes and the
// levels of its plane (0, nominal focal plane).
func pyramidJSON(pyr *wsireader.Pyramid) (jsonPyramid, error) {
	jp := jsonPyramid{
		Index:                pyr.Index,
		Name:                 pyr.Name,
		Channels:             []jsonChannel{},
		FocalPlanes:          []jsonFocalPlane{},
		NominalFocalPlane:    pyr.NominalFocalPlane,
		Levels:               []jsonPyramidLevel{},
		ExtendedDepthOfField: pyr.ExtendedDepthOfField,

		EDFFocalPlanes:              pyr.EDFFocalPlanes,
		EDFFocalPlaneSpacingMicrons: pyr.EDFFocalPlaneSpacingMicrons,
		FocalPlaneSpacingUnknown:    pyr.FocalPlaneSpacingUnknown,
		Regions:                     []jsonRegion{},
	}
	for _, r := range pyr.Regions {
		jp.Regions = append(jp.Regions, jsonRegion{X: r.Origin.X, Y: r.Origin.Y, Width: r.Size.W, Height: r.Size.H})
	}
	for _, ch := range pyr.Channels {
		jc := jsonChannel{
			Name:       ch.Name,
			Samples:    ch.Samples,
			BitsStored: ch.BitsStored,
			Component:  ch.Component,
			Properties: ch.Properties,
		}
		if ch.Color != nil {
			jc.Color = &[3]int{int(ch.Color.R), int(ch.Color.G), int(ch.Color.B)}
		}
		if jc.Properties == nil {
			jc.Properties = map[string]string{} // {} not null
		}
		jp.Channels = append(jp.Channels, jc)
	}
	for _, fp := range pyr.FocalPlanes {
		jp.FocalPlanes = append(jp.FocalPlanes, jsonFocalPlane{OffsetMicrons: fp.OffsetMicrons})
	}
	p, err := pyr.Plane(0, pyr.NominalFocalPlane)
	if err != nil {
		return jsonPyramid{}, err
	}
	for i := range p.Levels {
		l := &p.Levels[i]
		sg := l.StitchedGrid()
		jp.Levels = append(jp.Levels, jsonPyramidLevel{
			jsonLevel:    levelJSON(l),
			StitchedGrid: [2]int{sg.W, sg.H},
			OverlapMode:  l.OverlapMode.String(),
			TileOverlap:  [2]int{l.TileOverlap.X, l.TileOverlap.Y},
			Compression:  l.Compression.String(),
			MPP:          mppPtr(l.MPP),
		})
	}
	return jp, nil
}

type jsonRational [2]uint32

type jsonTag struct {
	Number    uint16         `json:"number"`
	Name      string         `json:"name"`
	Type      uint16         `json:"type"`
	Count     int            `json:"count"`
	ASCII     *string        `json:"ascii,omitempty"`
	Uints     []uint64       `json:"uints,omitempty"`
	Rationals []jsonRational `json:"rationals,omitempty"`
	Raw       []byte         `json:"raw_b64"` // base64 via encoding/json
}

func tiffTagsJSON(tags wsireader.TIFFTags) ([]byte, error) {
	out := make([]jsonTag, 0, len(tags))
	for _, t := range tags {
		jt := jsonTag{Number: t.Number, Name: t.Name, Type: uint16(t.Type), Count: t.Count, Raw: t.Raw}
		if jt.Raw == nil {
			jt.Raw = []byte{}
		}
		if a, ok := t.ASCII(); ok {
			jt.ASCII = &a
		} else if u, ok := t.Uints(); ok {
			jt.Uints = u
		} else if r, ok := t.Rationals(); ok {
			for _, x := range r {
				jt.Rationals = append(jt.Rationals, jsonRational{x.Num, x.Denom})
			}
		}
		out = append(out, jt)
	}
	return json.Marshal(out)
}

// jsonSeries is one entry of wr_dicom_list_series' "series" array.
type jsonSeries struct {
	SeriesUID           string         `json:"series_uid"`
	StudyUID            string         `json:"study_uid"`
	FrameOfReferenceUID string         `json:"frame_of_reference_uid"`
	ContainerIdentifier string         `json:"container_identifier"`
	SpecimenIdentifiers []string       `json:"specimen_identifiers"`
	AccessionNumber     string         `json:"accession_number"`
	SeriesDescription   string         `json:"series_description"`
	SeriesNumber        *int           `json:"series_number"`
	InstanceCount       int            `json:"instance_count"`
	VolumeLevelCount    int            `json:"volume_level_count"`
	Roles               []string       `json:"roles"`
	OpenPath            string         `json:"open_path"`
	Dominant            bool           `json:"dominant"`
	Manufacturer        string         `json:"manufacturer"`
	Model               string         `json:"model"`
	Magnification       *float64       `json:"magnification"`
	DuplicateCount      int            `json:"duplicate_count"`
	Conflicts           []jsonConflict `json:"conflicts"`
}

// jsonConflict is one SOP Instance UID carried by files that describe
// different images (#15).
type jsonConflict struct {
	SOPInstanceUID string   `json:"sop_instance_uid"`
	Paths          []string `json:"paths"`
}

type jsonSeriesList struct {
	APIVersion [2]int       `json:"api_version"`
	Series     []jsonSeries `json:"series"`
}

// seriesListJSON is the wr_dicom_list_series document: entries sorted by
// series_uid, missing strings "", missing numbers null, arrays never null.
func seriesListJSON(list []dicom.SeriesInfo) ([]byte, error) {
	doc := jsonSeriesList{
		APIVersion: [2]int{apiVersionMajor, apiVersionMinor},
		Series:     make([]jsonSeries, 0, len(list)),
	}
	for _, s := range list {
		js := jsonSeries{
			SeriesUID:           s.SeriesUID,
			StudyUID:            s.StudyUID,
			FrameOfReferenceUID: s.FrameOfReferenceUID,
			ContainerIdentifier: s.ContainerIdentifier,
			SpecimenIdentifiers: append([]string{}, s.SpecimenIdentifiers...),
			AccessionNumber:     s.AccessionNumber,
			SeriesDescription:   s.SeriesDescription,
			InstanceCount:       s.InstanceCount,
			VolumeLevelCount:    s.LevelCount,
			Roles:               append([]string{}, s.Roles...),
			OpenPath:            s.OpenPath,
			Dominant:            s.Dominant,
			Manufacturer:        s.Manufacturer,
			Model:               s.Model,
			DuplicateCount:      s.DuplicateCount,
			Conflicts:           []jsonConflict{},
		}
		for _, c := range s.Conflicts {
			js.Conflicts = append(js.Conflicts, jsonConflict{SOPInstanceUID: c.SOPInstanceUID, Paths: append([]string{}, c.Paths...)})
		}
		if s.HasSeriesNumber {
			n := s.SeriesNumber
			js.SeriesNumber = &n
		}
		if s.Magnification != 0 {
			m := s.Magnification
			js.Magnification = &m
		}
		doc.Series = append(doc.Series, js)
	}
	sort.SliceStable(doc.Series, func(i, j int) bool { return doc.Series[i].SeriesUID < doc.Series[j].SeriesUID })
	return json.Marshal(doc)
}
