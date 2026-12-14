package ometiff

import (
	"errors"
	"fmt"
	"strings"

	"github.com/wsilabs/wsireader"
)

// omeClassification names which OME Image indices map to which series
// type. Multi-image OME files (Leica-2.ome.tiff) carry multiple main
// pyramids — LevelImages exposes them all, in document order.
//
// Upstream Python opentile silently drops all but the last main
// pyramid via an unintentional last-wins loop in its base
// Tiler.__init__; wsireader v0.6 deliberately exposes all of them
// via wsireader.Tiler.Pyramids(). See docs/deferred.md "Deviations from
// upstream Python opentile".
type omeClassification struct {
	LevelImages []int // OMEMetadata.Images indices, in document order
	Macro       int   // -1 if absent
	Label       int   // -1 if absent
	Thumbnail   int   // -1 if absent
}

// errNoLevelImages is returned when an OME document carries only
// associated images (macro / label / thumbnail) and no main pyramid.
// Such a file is not usable for tile extraction.
var errNoLevelImages = errors.New("ome: no main pyramid Images in OME document")

// classifyImages applies upstream's `_is_*_series` predicates
// (philips_tiff_tiler.py:77-91) — each strips surrounding whitespace
// from the OME Image's Name attribute and exact-matches against
// "label" / "macro" / "thumbnail". Anything else (including empty
// Name) classifies as a main pyramid.
//
// Behavior deviates from upstream for multi-image OME files: rather
// than overwriting `level_series_index` on each match (last wins),
// we collect every main-pyramid Image index in LevelImages. The
// associated types (Macro / Label / Thumbnail) preserve last-wins
// semantics since by convention an OME file carries at most one of
// each, and upstream's behavior is well-defined when more than one
// appears.
func classifyImages(metas []OMEImage) (omeClassification, error) {
	if len(metas) == 0 {
		return omeClassification{}, errors.New("ome: empty Image list")
	}
	c := omeClassification{Macro: -1, Label: -1, Thumbnail: -1}
	for i, m := range metas {
		switch strings.TrimSpace(m.Name) {
		case "label":
			c.Label = i
		case "macro":
			c.Macro = i
		case "thumbnail":
			c.Thumbnail = i
		default:
			c.LevelImages = append(c.LevelImages, i)
		}
	}
	if len(c.LevelImages) == 0 {
		return c, errNoLevelImages
	}
	return c, nil
}

// pageOf returns the top-level TIFF page index holding OME Image i: its
// first <TiffData IFD> when one is given, else i (one directory per Image,
// in order, which is what files without TiffData IFDs use).
func pageOf(metas []OMEImage, i int) int {
	if metas[i].IFD >= 0 {
		return metas[i].IFD
	}
	return i
}

// checkSinglePlane refuses a main-pyramid Image whose pixels are stored as
// more than one plane: channels in separate grayscale directories
// (fluorescence), several focal planes (SizeZ) or time points (SizeT). The
// reader reads one directory per pyramid, so such a file would otherwise
// fail with an unrelated error or show one channel as the slide.
//
// Channel planes are counted from the base directory, not the <Channel>
// list: SizeC over the directory's samples per pixel (spp). Brightfield RGB
// is 3 channels in one 3-sample directory, though writers describe it
// either way: CMU-1-Small-Region.ome.tiff lists three 1-sample Channels for
// one interleaved RGB directory. Measured on LuCa-7color (SizeC 5, spp 1)
// and retina_large (SizeC 2, spp 1, 64 Z); see #42. The error wraps
// wsireader.ErrUnsupportedFormat.
func checkSinglePlane(m OMEImage, i, spp int) error {
	sizeC := m.SizeC
	if sizeC <= 0 {
		sizeC = m.Channels
	}
	c := 1
	if spp > 0 && sizeC > spp {
		c = (sizeC + spp - 1) / spp
	}
	z, t := max(m.SizeZ, 1), max(m.SizeT, 1)
	if c*z*t == 1 {
		return nil
	}
	var parts []string
	if c > 1 {
		parts = append(parts, fmt.Sprintf("%d channels stored as separate planes", c))
	}
	if z > 1 {
		parts = append(parts, fmt.Sprintf("%d focal planes", z))
	}
	if t > 1 {
		parts = append(parts, fmt.Sprintf("%d time points", t))
	}
	return fmt.Errorf("ome: image %d (%q) has %s; multichannel, Z-stack and time-series OME-TIFF aren't supported yet (#42): %w",
		i, m.Name, strings.Join(parts, ", "), wsireader.ErrUnsupportedFormat)
}
