package wsireader

import (
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
)

// RGB is an 8-bit display color.
type RGB struct{ R, G, B uint8 }

// Channel describes one channel of a Pyramid: the three RGB samples of a
// brightfield slide, or one fluorescence channel.
type Channel struct {
	// Name is the channel's name from the file ("DAPI", "CD45"); "" when
	// the file has none (every brightfield slide).
	Name string

	// Color is the display color the file gives the channel; nil when the
	// file gives none.
	Color *RGB

	// Samples is the number of samples per pixel: 3 for brightfield RGB,
	// 1 for a fluorescence channel.
	Samples int

	// BitsStored is the number of significant bits per sample (8 for
	// brightfield; OME SignificantBits, DICOM BitsStored).
	BitsStored int

	// Component is -1, or the component of a shared stored image that
	// holds this channel (MIRAX stores several channels in one image).
	Component int

	// Properties carries vendor passthrough (excitation and emission
	// wavelengths, exposure, filter, …). Nil when the file has none.
	Properties map[string]string
}

// FocalPlane describes one focal plane (Z) of a Pyramid.
type FocalPlane struct {
	// OffsetMicrons is the plane's distance from the nominal focal plane
	// in microns. Each plane carries its own offset: Z spacing isn't
	// necessarily uniform, and Z 0 isn't necessarily the nominal plane.
	// When the pyramid's FocalPlaneSpacingUnknown is set, every plane's
	// offset is 0 and means nothing: tell planes apart by Z (#125).
	//
	// A positive offset is farther from the glass, toward the coverslip,
	// as DICOM defines it (PS3.3 C.8.12.2) (#104). For DICOM the file
	// states the direction. For OME-TIFF it is assumed: OME gives Z no
	// physical direction, and wsireader takes a higher Z index as farther
	// from the glass, as Bio-Formats does when it converts between DICOM
	// and OME. See docs/formats/ometiff.md, "Focal planes".
	OffsetMicrons float64
}

// Pyramid is one multi-resolution representation of an imaged area, in
// DICOM's sense (PS3.3 C.7.11.1): it holds every channel and focal plane
// of that area as Planes, which share one level geometry. Most slides
// carry one Pyramid; multi-image OME-TIFF carries several.
//
// A Pyramid is navigation and metadata: pixels are read from its Planes
// (Pyramid.Plane, Slide.Default) and their Levels. Obtain a *Pyramid via
// s.Pyramid(i) or s.Pyramids().
//
// Format readers build Pyramid values with Name, Index and Planes (each
// Plane's C, Z and Levels); they may leave Channels, FocalPlanes and
// Regions empty, and the Slide fills in one brightfield channel
// ({Samples: 3, BitsStored: 8, Component: -1}), one focal plane at offset
// 0 and one region covering level 0.
type Pyramid struct {
	// Name identifies this pyramid. For OME-TIFF, the <Image Name="...">
	// attribute. Empty for single-image formats.
	Name string

	// Index is the 0-based document-order index of this Pyramid within
	// the parent Slide.
	Index int

	// Channels lists the pyramid's channels, indexed by Plane.C. One
	// RGB channel for brightfield.
	Channels []Channel

	// FocalPlanes lists the pyramid's focal planes, indexed by Plane.Z.
	// One plane at offset 0 for a slide without Z.
	FocalPlanes []FocalPlane

	// NominalFocalPlane is the index into FocalPlanes of the nominal
	// (in-focus) plane: 0 for a slide without Z.
	NominalFocalPlane int

	// FocalPlaneSpacingUnknown reports focal planes whose order the file
	// gives but not their spacing: every FocalPlane's OffsetMicrons is then
	// 0 and means nothing, and planes are told apart by index only. A
	// consumer that needs distances (a DICOM writer's Spacing Between
	// Slices) must not take the offsets as measured. False when the
	// spacing is known, and for a pyramid with one focal plane.
	//
	// OME-TIFF: a Z-stack without PhysicalSizeZ, which the schema makes
	// optional and Bio-Formats omits when it converts a DICOM Z-stack
	// (#125). Other formats refuse a Z-stack without spacing.
	FocalPlaneSpacingUnknown bool

	// ExtendedDepthOfField reports an extended-depth-of-field (EDF) image:
	// one the scanner combined from several focal planes. A DICOM series
	// may store an EDF pyramid beside a Z-stack of the same slide; the
	// EDF pyramid is then pyramid 0 (#85).
	ExtendedDepthOfField bool

	// EDFFocalPlanes and EDFFocalPlaneSpacingMicrons say how an
	// extended-depth-of-field pyramid was made: the number of focal planes
	// the scanner combined, and the distance between them in µm (#96). 0
	// when the pyramid isn't EDF, or when the file doesn't record them (or
	// its levels disagree). They describe planes the scanner combined, not
	// stored ones: FocalPlanes lists the planes a pyramid stores.
	//
	// DICOM: Number of Focal Planes (0048,0013) and Distance Between Focal
	// Planes (0048,0014), which PS3.3 C.8.12.4 requires when Extended Depth
	// of Field is YES. Other formats: 0.
	EDFFocalPlanes              int
	EDFFocalPlaneSpacingMicrons float64

	// Regions lists the areas the scanner imaged, as rectangles in level-0
	// pixels, in the file's order (#145). A pyramid scanned as one area has
	// one region covering level 0, and so does every format that records
	// no regions. Only Leica SCN (its main scans) and BIF (its scanned
	// areas of interest) report several.
	//
	// With several regions, the rest of level 0 was never imaged, and
	// region reads return background there. Read pixels through the
	// region API: a raw tile grid doesn't tile such a level (Leica SCN
	// stitches every level of a multi-region slide, its Grid an index of
	// the regions' stored tiles, #152; BIF's raw tiles are camera frames).
	// Regions may overlap; where Leica SCN regions do, the first one is
	// drawn.
	//
	// Regions are given at level 0 only. At another level, scale each
	// axis by that level's Size over level 0's: a region's edges then land
	// within about a pixel, as each level rounds its own placement.
	// Downsample alone isn't enough: it is the width's ratio, and the
	// height's can differ (Leica-2's level 5: 1021.7 and 1039.4, 3 px off).
	Regions []Region

	// Planes lists every stored plane of the pyramid. Every plane has the
	// same level count, and its levels the same Size and TileSize, as
	// every other plane of the pyramid. Use Plane(c, z) to find one.
	Planes []Plane
}

// Plane returns the plane of channel c at focal plane z, or an error
// wrapping ErrPlaneOutOfRange when the pyramid stores no such plane. The
// brightfield plane is Plane(0, p.NominalFocalPlane); s.Default() is that
// plane of pyramid 0.
func (p *Pyramid) Plane(c, z int) (*Plane, error) {
	for i := range p.Planes {
		if p.Planes[i].C == c && p.Planes[i].Z == z {
			return &p.Planes[i], nil
		}
	}
	return nil, fmt.Errorf("%w: pyramid %d has no plane (c=%d, z=%d)", ErrPlaneOutOfRange, p.Index, c, z)
}

// LevelCount returns the number of levels, which every plane of the
// pyramid shares.
func (p *Pyramid) LevelCount() int {
	if len(p.Planes) == 0 {
		return 0
	}
	return len(p.Planes[0].Levels)
}

// Size returns the level-0 size, which every plane of the pyramid shares.
// The zero Size when the pyramid has no planes or levels.
func (p *Pyramid) Size() Size {
	if len(p.Planes) == 0 || len(p.Planes[0].Levels) == 0 {
		return Size{}
	}
	return p.Planes[0].Levels[0].Size
}

// nominalPlane is channel 0 at the nominal focal plane: the plane
// Pyramid.RenderThumbnail renders for brightfield, and whose size
// Pyramid.ThumbnailSize (and a composite thumbnail) takes.
func (p *Pyramid) nominalPlane() (*Plane, error) {
	return p.Plane(0, p.NominalFocalPlane)
}

// Plane is one stored image of a Pyramid: one channel (C) at one focal
// plane (Z), as a multi-resolution stack of Levels. Planes read pixels;
// a brightfield slide's only plane is s.Default().
//
// Obtain a *Plane via s.Default() or pyr.Plane(c, z). Format readers build
// Plane values with C, Z and Levels; the Slide fills in Channel and
// FocalPlane from the pyramid's lists.
type Plane struct {
	// C is the plane's channel: an index into the pyramid's Channels.
	C int

	// Z is the plane's focal plane: an index into the pyramid's
	// FocalPlanes.
	Z int

	// Channel is the pyramid's Channels[C].
	Channel Channel

	// FocalPlane is the pyramid's FocalPlanes[Z].
	FocalPlane FocalPlane

	// Levels is the plane's pyramid of resolutions, finest-to-coarsest.
	// Level 0 is the full-resolution base; subsequent indices are
	// progressively downsampled.
	Levels []Level

	// slide and pyramid are the unexported back-references, set when the
	// Slide builds its navigation; id is the plane's internal image id,
	// its position in the slide's flattened plane list (pyramid order,
	// then plane order), which the format reader's (image, level) read
	// methods take. Nil / 0 on a Plane constructed outside a Slide.
	slide   *Slide
	pyramid *Pyramid
	id      int
}

// Pyramid returns the pyramid this plane belongs to, or nil for a Plane
// that didn't come from a Slide's navigation.
func (p *Plane) Pyramid() *Pyramid { return p.pyramid }

// Level returns the i-th level of this plane, or ErrLevelOutOfRange if i
// is out of range.
func (p *Plane) Level(i int) (*Level, error) {
	if i < 0 || i >= len(p.Levels) {
		return nil, ErrLevelOutOfRange
	}
	return &p.Levels[i], nil
}

// Format returns the plane's native pixel format, what a read without
// WithFormat returns: from the channel's samples per pixel and stored
// bits. decoder.RGB8 for every brightfield plane.
func (p *Plane) Format() decoder.PixelFormat {
	return nativeFormat(p.Channel)
}

// nativeFormat derives a channel's pixel format: Samples samples of 8 bits
// (BitsStored ≤ 8) or 16 bits (more).
func nativeFormat(ch Channel) decoder.PixelFormat {
	bits := uint8(8)
	if ch.BitsStored > 8 {
		bits = 16
	}
	return decoder.PixelFormat{Samples: uint8(ch.Samples), Bits: bits}
}
