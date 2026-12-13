package szi

import (
	"time"

	"github.com/wsilabs/wsireader"
	idzi "github.com/wsilabs/wsireader/internal/dzi"
)

// Metadata is the SZI-specific scan metadata parsed from the file's
// scan-properties.xml. Cross-format fields (Magnification, scanner
// identity, AcquisitionDateTime, per-axis MPP, comments, user name,
// case number, scanned area, scan duration) populate the embedded
// wsireader.Metadata; SZI-specific raw representations (sensor pixel
// size, scan-area dimensions, scan-job identifiers, the raw
// "0h17m22s" ElapsedTime string, and the vendor.<key> open-ended
// properties map) live on the outer struct.
//
// Consumers read the common fields via wsireader.Slide.Metadata() as
// usual; to read the SZI-specific raw fields, pass the Tiler to
// szi.MetadataOf. Field reads via Go's embedded-struct promotion
// continue to compile: szi.MetadataOf(t).MPP routes
// through the embedded wsireader.Metadata.MPP field.
//
// v0.17 cleanup (Q4 Option B): MicronsPerPixel, MicronsPerPixelX,
// MicronsPerPixelY, Comments, UserName, CaseNumber, and ScannedArea
// were removed from this struct because they are exact duplicates
// of the embedded wsireader.Metadata fields / Properties keys
// populated by parseScanProperties. Field reads via promotion
// continue to compile unchanged (e.g., .MPP.X/Y via wsireader.Metadata);
// only struct-literal construction with the old fields breaks — that
// surface is internal/test-only.
type Metadata struct {
	wsireader.Metadata

	// Version is the <image version="..."> attribute.
	Version string
	// Date is the <image date="..."> attribute (YYYY-MM-DD).
	Date time.Time

	// SoftwareName, SoftwareVersion mirror the canonical
	// scan-properties.xml fields. ScannerSoftware on the embedded
	// wsireader.Metadata carries "<SoftwareName> <SoftwareVersion>"
	// as a single-element slice when both are present.
	SoftwareName    string
	SoftwareVersion string

	// TimeStart / TimeEnd are scan-start / scan-end timestamps in
	// the local clock of the scanner (no timezone). The embedded
	// wsireader.Metadata.AcquisitionDateTime mirrors TimeStart.
	TimeStart time.Time
	TimeEnd   time.Time
	// ElapsedTime is the raw "XhYmZs" string (e.g., "0h17m22s")
	// from the scan-properties.xml <ElapsedTime> property. The
	// parsed-seconds form is exposed as
	// Properties[wsireader.PropertyScanDurationSec].
	ElapsedTime string

	ScanJobName string

	ScannerSerialNo string

	CameraName      string
	SensorPixelSize float64 // µm

	ScanWidth  float64 // mm
	ScanHeight float64 // mm

	// VendorProperties holds open-ended custom properties whose
	// name contains a "." separator (per spec page 9: "Just add
	// your scanner name before the field name, separated by a
	// dot, e.g., 'vendor.MicronsX' or 'ScanCompany.FilterName'").
	// Keys are surfaced as-is including the dotted prefix. This
	// map is preserved as the canonical SZI-spec surface for
	// vendor extensions even though the cross-format Properties
	// map carries similar data — VendorProperties serves SZI-
	// spec-aware consumers; Properties serves cross-format
	// consumers.
	VendorProperties map[string]string
}

// MetadataOf returns the SZI-specific Metadata if v is (or wraps) an SZI
// reader, otherwise (nil, false). Accepts *wsireader.Slide, format.Reader
// implementations, and any type implementing UnwrapReader() any.
//
//	if md, ok := szi.MetadataOf(slide); ok {
//	    fmt.Println(md.MPP.Symmetric(), md.VendorProperties["vendor.SerialNumber"])
//	}
func MetadataOf(v any) (*Metadata, bool) {
	const maxUnwrapHops = 16
	for i := 0; v != nil && i <= maxUnwrapHops; i++ {
		if tt, ok := v.(*Tiler); ok {
			return &tt.szim, true
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			return nil, false
		}
		v = u.UnwrapReader()
	}
	return nil, false
}

// parseScanProperties decodes the scan-properties.xml bytes into the
// cross-format Metadata and the SZI-specific Metadata. The parser itself is
// shared with the bare-DZI sidecar (internal/dzi.ParseScanProperties).
func parseScanProperties(data []byte) (cross wsireader.Metadata, szim Metadata, err error) {
	sp, err := idzi.ParseScanProperties(data)
	if err != nil {
		return cross, szim, err
	}
	szim = Metadata{
		Metadata:         sp.Cross,
		Version:          sp.Version,
		Date:             sp.Date,
		SoftwareName:     sp.SoftwareName,
		SoftwareVersion:  sp.SoftwareVersion,
		TimeStart:        sp.TimeStart,
		TimeEnd:          sp.TimeEnd,
		ElapsedTime:      sp.ElapsedTime,
		ScanJobName:      sp.ScanJobName,
		ScannerSerialNo:  sp.ScannerSerialNo,
		CameraName:       sp.CameraName,
		SensorPixelSize:  sp.SensorPixelSize,
		ScanWidth:        sp.ScanWidth,
		ScanHeight:       sp.ScanHeight,
		VendorProperties: sp.Vendor,
	}
	return sp.Cross, szim, nil
}

// parseSZIDuration parses the SZI ElapsedTime form ("0h17m22s") into seconds.
func parseSZIDuration(s string) (float64, bool) { return idzi.ParseDuration(s) }
