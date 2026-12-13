package dzi

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wsilabs/wsireader"
)

// ScanPropertiesFile is the name of the SZI scan-metadata file. An SZI holds
// it beside its .dzi manifest; a bare DZI may carry the same file beside its
// .dzi as a sidecar (#7).
const ScanPropertiesFile = "scan-properties.xml"

// ScanProperties is a parsed scan-properties.xml (Smart Zoom Image spec).
// Cross holds the fields with a cross-format home; the rest are the file's
// own fields, kept raw.
type ScanProperties struct {
	Cross wsireader.Metadata

	Version string    // <image version="...">
	Date    time.Time // <image date="..."> (YYYY-MM-DD)

	// ImageWidth and ImageHeight are the full-resolution size the file
	// describes; 0 when absent.
	ImageWidth, ImageHeight int

	SoftwareName, SoftwareVersion string
	TimeStart, TimeEnd            time.Time
	ElapsedTime                   string // raw "0h17m22s"
	ScanJobName                   string
	ScannerSerialNo               string
	CameraName                    string
	SensorPixelSize               float64 // µm
	ScanWidth, ScanHeight         float64 // mm

	// Vendor holds properties whose name contains a "." (the spec's
	// vendor-extension form, e.g. "vendor.MicronsX"), keyed as written.
	Vendor map[string]string
}

// rawScanProperties is the wire form of scan-properties.xml. The spec
// example uses lowercase root <image>; the namespace varies (the spec lists
// "http://www.pathozoom.com/SZI", the CMU-1 fixture uses
// "http://www.pathozoom.com/szi"). xml.Unmarshal matches on the local
// element name regardless of namespace, which is the lenient behavior we
// want.
type rawScanProperties struct {
	XMLName    xml.Name      `xml:"image"`
	Date       string        `xml:"date,attr"`
	Version    string        `xml:"version,attr"`
	Properties []rawProperty `xml:"properties>property"`
}

type rawProperty struct {
	Name  string `xml:"name"`
	Value string `xml:"value"`
}

// ParseScanProperties decodes scan-properties.xml. Missing fields stay zero,
// and so do malformed numbers: the parser is lenient and fails only on
// malformed XML.
func ParseScanProperties(data []byte) (ScanProperties, error) {
	var sp ScanProperties
	var raw rawScanProperties
	if err := xml.Unmarshal(data, &raw); err != nil {
		return sp, err
	}
	cross := &sp.Cross
	sp.Version = raw.Version
	if raw.Date != "" {
		if d, e := time.Parse("2006-01-02", raw.Date); e == nil {
			sp.Date = d.UTC()
		}
	}
	sp.Vendor = make(map[string]string)
	float := func(s string) (float64, bool) {
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	}
	for _, p := range raw.Properties {
		// Vendor-prefixed properties (name contains "."): the Vendor map
		// only, never a typed field.
		if strings.Contains(p.Name, ".") {
			sp.Vendor[p.Name] = p.Value
			continue
		}
		switch p.Name {
		case "VendorName":
			cross.ScannerManufacturer = p.Value
		case "ScannerName":
			cross.ScannerModel = p.Value
		case "ObjectiveMagnification":
			if f, ok := float(p.Value); ok {
				cross.Magnification = f
			}
		case "ScannerSerialNo":
			cross.ScannerSerial = p.Value
			sp.ScannerSerialNo = p.Value
		case "TimeStart":
			if t, e := time.Parse("2006-01-02T15:04:05", p.Value); e == nil {
				cross.AcquisitionDateTime = t
				sp.TimeStart = t
			}
		case "SoftwareName":
			sp.SoftwareName = p.Value
		case "SoftwareVersion":
			sp.SoftwareVersion = p.Value
		case "MicronsPerPixelX":
			if f, ok := float(p.Value); ok {
				cross.MPP.X = f
			}
		case "MicronsPerPixelY":
			if f, ok := float(p.Value); ok {
				cross.MPP.Y = f
			}
		case "MicronsPerPixel":
			// The single value fills both axes when X/Y aren't given
			// separately (CMU-1.szi emits only this one).
			if f, ok := float(p.Value); ok && cross.MPP.X == 0 {
				cross.MPP.X, cross.MPP.Y = f, f
			}
		case "ImageWidth":
			if n, e := strconv.Atoi(p.Value); e == nil {
				sp.ImageWidth = n
			}
		case "ImageHeight":
			if n, e := strconv.Atoi(p.Value); e == nil {
				sp.ImageHeight = n
			}
		case "Comments":
			cross.SetProperty(wsireader.PropertyComments, p.Value)
		case "UserName":
			cross.SetProperty(wsireader.PropertyUserName, p.Value)
		case "CaseNumber":
			cross.SetProperty(wsireader.PropertyCaseNumber, p.Value)
		case "ScannedArea":
			if f, ok := float(p.Value); ok {
				cross.SetProperty(wsireader.PropertyScannedAreaMM2, strconv.FormatFloat(f, 'f', -1, 64))
			}
		case "ElapsedTime":
			sp.ElapsedTime = p.Value
			if seconds, ok := ParseDuration(p.Value); ok {
				cross.SetProperty(wsireader.PropertyScanDurationSec, strconv.FormatFloat(seconds, 'f', -1, 64))
			}
		case "TimeEnd":
			if t, e := time.Parse("2006-01-02T15:04:05", p.Value); e == nil {
				sp.TimeEnd = t
			}
		case "ScanJobName":
			sp.ScanJobName = p.Value
		case "CameraName":
			sp.CameraName = p.Value
		case "SensorPixelSize":
			if f, ok := float(p.Value); ok {
				sp.SensorPixelSize = f
			}
		case "ScanWidth":
			if f, ok := float(p.Value); ok {
				sp.ScanWidth = f
			}
		case "ScanHeight":
			if f, ok := float(p.Value); ok {
				sp.ScanHeight = f
			}
		}
	}
	// The writer is "<SoftwareName> <SoftwareVersion>", or just the name.
	if sp.SoftwareName != "" {
		s := sp.SoftwareName
		if sp.SoftwareVersion != "" {
			s += " " + sp.SoftwareVersion
		}
		cross.ScannerSoftware = []string{s}
		cross.Writer = s
	}
	return sp, nil
}

// ParseDuration parses the SZI ElapsedTime form "XhYmZs" (e.g. "0h17m22s")
// into seconds; malformed input returns false.
func ParseDuration(s string) (float64, bool) {
	var hours, minutes, seconds float64
	n, err := fmt.Sscanf(s, "%fh%fm%fs", &hours, &minutes, &seconds)
	if err != nil || n != 3 {
		return 0, false
	}
	return hours*3600 + minutes*60 + seconds, true
}
