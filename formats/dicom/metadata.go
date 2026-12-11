package dicom

import (
	"strconv"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// Metadata is the format-specific accessor payload (embeds the cross-format
// wsireader.Metadata).
type Metadata struct {
	wsireader.Metadata
	SeriesUID      string
	TransferSyntax string
	DimOrg         string
	// SeriesCount is the number of WSM series in the scanned folder,
	// including the opened one. More than 1 means OpenSeries chose one of
	// several (see ListWSMSeries); also in Properties as dicom.series_count.
	SeriesCount int
	// DuplicateCount is the number of files in the opened series dropped as
	// copies of another (same SOP Instance UID, same image; #15); also in
	// Properties as dicom.duplicate_count when non-zero.
	DuplicateCount int
}

// Properties keys set on an opened DICOM slide (each only when non-empty).
const (
	PropSeriesInstanceUID   = "dicom.SeriesInstanceUID"
	PropStudyInstanceUID    = "dicom.StudyInstanceUID"
	PropContainerIdentifier = "dicom.ContainerIdentifier"
	PropAccessionNumber     = "dicom.AccessionNumber"
	PropSeriesDescription   = "dicom.SeriesDescription"
	PropSeriesNumber        = "dicom.SeriesNumber"
	PropSeriesCount         = "dicom.series_count"
	PropDuplicateCount      = "dicom.duplicate_count"
)

func buildMetadata(l0 idicom.Instance, s series) (wsireader.Metadata, Metadata) {
	md := wsireader.Metadata{
		Magnification:       l0.ObjectivePower,
		ScannerManufacturer: l0.Manufacturer,
		ScannerModel:        l0.Model,
		Writer:              l0.Writer,
		Properties:          map[string]string{},
	}
	if l0.Software != "" {
		md.ScannerSoftware = []string{l0.Software}
	}
	// PixelSpacing is in mm; Metadata.MPP is in µm.
	md.MPP = wsireader.MPP{
		X: l0.PixelSpacingX * 1000,
		Y: l0.PixelSpacingY * 1000,
	}
	for k, v := range map[string]string{
		PropSeriesInstanceUID:   l0.SeriesUID,
		PropStudyInstanceUID:    l0.StudyUID,
		PropContainerIdentifier: l0.ContainerIdentifier,
		PropAccessionNumber:     l0.AccessionNumber,
		PropSeriesDescription:   l0.SeriesDescription,
		PropSeriesNumber:        l0.SeriesNumber,
	} {
		if v != "" {
			md.Properties[k] = v
		}
	}
	dm := Metadata{Metadata: md, SeriesUID: l0.SeriesUID, TransferSyntax: l0.TransferSyntax, DimOrg: l0.DimOrg}
	return md, dm
}

// setSeriesCount records the number of WSM series in the scanned folder.
func (t *Tiler) setSeriesCount(n int) {
	t.dmeta.SeriesCount = n
	if n > 0 {
		v := strconv.Itoa(n)
		t.meta.Properties[PropSeriesCount] = v
		t.dmeta.Properties[PropSeriesCount] = v
	}
}

// setDuplicateCount records how many files of the opened series were dropped
// as copies of another.
func (t *Tiler) setDuplicateCount(n int) {
	t.dmeta.DuplicateCount = n
	if n > 0 {
		v := strconv.Itoa(n)
		t.meta.Properties[PropDuplicateCount] = v
		t.dmeta.Properties[PropDuplicateCount] = v
	}
}

// MetadataOf returns the DICOM-specific Metadata for a Slide-or-reader that
// wraps a *Tiler, walking the UnwrapReader chain (mirrors szi.MetadataOf).
func MetadataOf(v any) (*Metadata, bool) {
	const maxUnwrapHops = 16
	for i := 0; v != nil && i <= maxUnwrapHops; i++ {
		if t, ok := v.(*Tiler); ok {
			return &t.dmeta, true
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			return nil, false
		}
		v = u.UnwrapReader()
	}
	return nil, false
}
