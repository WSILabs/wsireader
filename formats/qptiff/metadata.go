package qptiff

import (
	"strconv"
	"strings"
	"time"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// manufacturer is the scanner maker the Software tag names
// ("PerkinElmer-QPI"); Akoya took over the Vectra line, but the files say
// PerkinElmer.
const manufacturer = "PerkinElmer"

// propPrefix namespaces QPTIFF properties.
const propPrefix = "qptiff."

// buildMetadata reads the cross-format metadata from the first directory:
// its TIFF tags and its ImageDescription (d). mpp is level 0's.
//
//   - Magnification: ScanProfile's ScanResolution Magnification (the
//     first ScanResolution that has one), the magnification that goes with
//     the pixel size (plan §7); failing that, the leading number of
//     Objective ("20x"); else 0.
//   - ImageDescription: the first directory's, as UTF-8 (descriptionText).
//   - ScannerSoftware and Writer: AcquisitionSoftware.
//   - Properties: qptiff.<Element> for every leaf element of the
//     description but ScanProfile and ValidationCode, qptiff.ScanResolution.
//     <Element> for ScanResolution's leaf elements (PixelSizeMicrons,
//     Magnification, ObjectiveName, Binning), and qptiff.Software for the
//     Software tag. In a fluorescence scan the first directory is band 0's,
//     so its Name, Color and ExposureTime are that band's.
func buildMetadata(p *tiff.Page, d *node, mpp wsireader.MPP) wsireader.Metadata {
	md := wsireader.Metadata{
		ScannerManufacturer: manufacturer,
		MPP:                 mpp,
		Properties:          map[string]string{},
	}
	if v, ok := p.ImageDescription(); ok {
		md.ImageDescription = strings.TrimSpace(descriptionText(v))
	}
	if v, ok := p.ASCII(tiff.TagDateTime); ok {
		if ts, err := time.Parse("2006:01:02 15:04:05", strings.TrimSpace(v)); err == nil {
			md.AcquisitionDateTime = ts
		}
	}
	if v, ok := p.Software(); ok {
		md.Properties[propPrefix+"Software"] = strings.TrimSpace(v)
	}
	if v, _ := d.value("AcquisitionSoftware"); v != "" {
		md.ScannerSoftware = []string{v}
		md.Writer = v
	}
	for _, c := range d.children {
		if !c.leaf() || c.name == "ScanProfile" || c.name == "ValidationCode" {
			continue
		}
		if _, dup := md.Properties[propPrefix+c.name]; !dup {
			md.Properties[propPrefix+c.name] = c.text
		}
	}
	// ScanProfile's serializer writes an object once and refers back to it
	// by an empty element with a ref attribute, so the first ScanResolution
	// may be such a reference: take the first with content.
	profile := d.child("ScanProfile")
	if res := profile.find(func(n *node) bool { return n.name == "ScanResolution" && !n.leaf() }); res != nil {
		for _, c := range res.children {
			// V is the serializer's version of the object, on every
			// object in ScanProfile: not scan metadata.
			k := propPrefix + "ScanResolution." + c.name
			if _, dup := md.Properties[k]; c.leaf() && !dup && c.name != "V" {
				md.Properties[k] = c.text
			}
		}
	}
	res := profile.find(func(n *node) bool {
		_, ok := n.value("Magnification")
		return n.name == "ScanResolution" && ok
	})
	if v, ok := res.value("Magnification"); ok {
		if m, err := strconv.ParseFloat(v, 64); err == nil && m > 0 {
			md.Magnification = m
		}
	}
	if md.Magnification == 0 {
		if v, ok := d.value("Objective"); ok {
			md.Magnification = leadingNumber(v)
		}
	}
	return md
}

// leadingNumber is the number s starts with ("20x" → 20, "10x [10x]" →
// 10), or 0 when it starts with none.
func leadingNumber(s string) float64 {
	s = strings.TrimSpace(s)
	end := 0
	for end < len(s) && (s[end] >= '0' && s[end] <= '9' || s[end] == '.') {
		end++
	}
	v, err := strconv.ParseFloat(s[:end], 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

// baseMPP is level 0's pixel size from XResolution / YResolution: µm =
// 10,000 / pixels per cm. The format note gives ResolutionUnit 3 (cm) when
// the resolution is known, and 2 (inch) at 96 pixels per inch when it
// isn't, so any unit but cm is unknown: the zero MPP.
func baseMPP(p *tiff.Page) wsireader.MPP {
	if unit, ok := p.ResolutionUnit(); !ok || unit != 3 {
		return wsireader.MPP{}
	}
	um := func(num, den uint32, ok bool) float64 {
		if !ok || num == 0 || den == 0 {
			return 0
		}
		return 10000 / (float64(num) / float64(den))
	}
	x := um(p.XResolution())
	y := um(p.YResolution())
	if x == 0 || y == 0 {
		return wsireader.MPP{}
	}
	return wsireader.MPP{X: x, Y: y}
}

// parseColor parses a band's Color, a decimal "r,g,b" byte triplet (the
// format note). Anything else gives no color.
func parseColor(s string) *wsireader.RGB {
	parts := strings.Split(s, ",")
	if len(parts) != 3 {
		return nil
	}
	var v [3]uint8
	for i, p := range parts {
		n, err := strconv.ParseUint(strings.TrimSpace(p), 10, 8)
		if err != nil {
			return nil
		}
		v[i] = uint8(n)
	}
	return &wsireader.RGB{R: v[0], G: v[1], B: v[2]}
}

// channelOf describes a fluorescence band from its directory's
// description: its Name, its Color, and its ExposureTime (µs) as the
// qptiff.exposure_time property, the key Leica SCN's channels use in its
// own namespace.
func channelOf(d *node) wsireader.Channel {
	ch := wsireader.Channel{Samples: 1, BitsStored: 8, Component: -1}
	ch.Name, _ = d.value("Name")
	if v, ok := d.value("Color"); ok {
		ch.Color = parseColor(v)
	}
	if v, _ := d.value("ExposureTime"); v != "" {
		ch.Properties = map[string]string{propPrefix + "exposure_time": v}
	}
	return ch
}
