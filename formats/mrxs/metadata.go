package mrxs

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
)

// scanDataSection returns the section of the "Scan data layer" (scanner
// identity, scan time), or "".
func (c *container) scanDataSection() string {
	h := "HIERARCHICAL"
	n := c.ini.intOr(h, "NONHIER_COUNT", 0)
	for i := 0; i < n; i++ {
		if c.ini.str(h, fmt.Sprintf("NONHIER_%d_NAME", i)) == "Scan data layer" {
			return c.ini.str(h, fmt.Sprintf("NONHIER_%d_SECTION", i))
		}
	}
	return ""
}

// metadata builds the cross-format metadata. Every key of [GENERAL] and the
// scan data section is also passed through as "mrxs.<SECTION>.<KEY>".
func (c *container) metadata() wsireader.Metadata {
	md := wsireader.Metadata{
		ScannerManufacturer: "3DHISTECH",
		Properties:          map[string]string{},
		SlideRotation:       c.slideRotation(),
	}
	if v, err := c.ini.float("GENERAL", "OBJECTIVE_MAGNIFICATION"); err == nil {
		md.Magnification = v
	}
	if l0 := c.levels[0]; l0.mppX > 0 && l0.mppY > 0 {
		md.MPP = wsireader.MPP{X: l0.mppX, Y: l0.mppY}
	}
	// SLIDE_CREATIONDATETIME is day/month/year (29/12/2009 12:43:52).
	if t, err := time.Parse("02/01/2006 15:04:05", c.ini.str("GENERAL", "SLIDE_CREATIONDATETIME")); err == nil {
		md.AcquisitionDateTime = t
	}
	sections := []string{"GENERAL"}
	if sd := c.scanDataSection(); sd != "" {
		sections = append(sections, sd)
		md.ScannerModel = c.ini.str(sd, "SCANNER_HARDWARE_VERSION")
		if v := c.ini.str(sd, "SCANNER_SOFTWARE_VERSION"); v != "" {
			md.ScannerSoftware = []string{strings.ReplaceAll(v, ",", ".")} // stored as 1,12,25,1
		}
		if v := c.ini.str(sd, "SCANNING_TIME_IN_SEC"); v != "" {
			md.Properties[wsireader.PropertyScanDurationSec] = v
		}
	}
	for _, sec := range sections {
		for k, v := range c.ini.sections[sec] {
			md.Properties["mrxs."+sec+"."+k] = v
		}
	}
	return md
}

// slideRotation is the advisory slide turn (#37). MIRAX stores the slide
// portrait (every sample's overview and pyramid). VIMSLIDE_SLIDE_ROTATION,
// when present and an integer, is what the file records, taken modulo 360
// and down to a multiple of 90: Mirax2.2-1 records 90; Mirax2.2-4 and both
// fluorescence samples record 360, which is 0, so Mirax2.2-4 stays
// portrait though it is stored like Mirax2.2-1. Without it (CMU-1, -2, -3,
// the quick saves, the SlideMaster export), 90 by convention: 3DHISTECH
// SlideViewer shows CMU-3 as stored, portrait, and the intended view is
// 90° clockwise from that. openscope-qt applies the same rules, reading
// the value with QString::toInt, so a non-integer ("180.0") falls back to
// the convention there and here.
func (c *container) slideRotation() wsireader.Rotation {
	if v, ok := c.ini.get("GENERAL", "VIMSLIDE_SLIDE_ROTATION"); ok {
		if deg, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return wsireader.Rotation{Degrees: (deg%360 + 360) % 360 / 90 * 90, Source: wsireader.RotationSourceFile}
		}
	}
	return wsireader.Rotation{Degrees: 90, Source: wsireader.RotationSourceConvention}
}

// labelRotation is the advisory turn that makes the label's text upright
// (#37): 180 by convention when the slide has a label. 4 of the 5 sample
// labels (CMU-1, -2, -3, Mirax2.2-1) are stored upside down; Mirax2.2-4's
// is upright, so the convention is a default, not a measurement.
func labelRotation(assoc []wsireader.AssociatedImage) wsireader.Rotation {
	for _, a := range assoc {
		if a.Type() == wsireader.AssociatedLabel {
			return wsireader.Rotation{Degrees: 180, Source: wsireader.RotationSourceConvention}
		}
	}
	return wsireader.Rotation{}
}

// associatedImage is a label, overview or thumbnail stored as a
// non-hierarchical record: a standalone JPEG, PNG or BMP.
type associatedImage struct {
	c    *container
	rec  assocRecord
	comp wsireader.Compression
}

func (t *Tiler) buildAssociated() []wsireader.AssociatedImage {
	var out []wsireader.AssociatedImage
	for _, r := range t.c.associated {
		comp := compressionOf(r.format)
		if comp == wsireader.CompressionUnknown {
			continue // undeclared or unknown: nothing to decode it with
		}
		out = append(out, &associatedImage{c: t.c, rec: r, comp: comp})
	}
	return out
}

func (a *associatedImage) Type() wsireader.AssociatedType     { return a.rec.typ }
func (a *associatedImage) Size() wsireader.Size               { return wsireader.Size{W: a.rec.w, H: a.rec.h} }
func (a *associatedImage) Compression() wsireader.Compression { return a.comp }
func (a *associatedImage) Bytes() ([]byte, error)             { return a.c.read(a.rec.item) }

// Decode decodes the stored JPEG or PNG.
func (a *associatedImage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	b, err := a.Bytes()
	if err != nil {
		return nil, err
	}
	return assocdecode.ViaCodec(a.comp, b, a.Size(), opts)
}

// Encoding: not a TIFF strip image.
func (a *associatedImage) Encoding() (wsireader.AssociatedEncoding, bool) {
	return wsireader.AssociatedEncoding{}, false
}

// TIFFTags: MIRAX is not TIFF.
func (a *associatedImage) TIFFTags() (wsireader.TIFFTags, bool) { return nil, false }

// IFDOffset: MIRAX is not TIFF.
func (a *associatedImage) IFDOffset() (int64, bool) { return 0, false }
