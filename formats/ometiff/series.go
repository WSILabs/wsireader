package ometiff

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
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
// from the OME Image's Name attribute and matches "label" / "macro" /
// "thumbnail". Anything else (including empty Name) classifies as a main
// pyramid.
//
// Two deviations. Names match case-insensitively, and "overview" is a
// macro: Bio-Formats names LuCa-7color's associated images "thumbnail",
// "Overview" and "Label" (#42), which an exact match would have read as
// main pyramids. And for multi-image OME files, rather than overwriting
// `level_series_index` on each match (last wins), we collect every
// main-pyramid Image index in LevelImages. The associated types (Macro /
// Label / Thumbnail) preserve last-wins semantics since by convention an
// OME file carries at most one of each, and upstream's behavior is
// well-defined when more than one appears.
func classifyImages(metas []OMEImage) (omeClassification, error) {
	if len(metas) == 0 {
		return omeClassification{}, errors.New("ome: empty Image list")
	}
	c := omeClassification{Macro: -1, Label: -1, Thumbnail: -1}
	for i, m := range metas {
		switch strings.ToLower(strings.TrimSpace(m.Name)) {
		case "label":
			c.Label = i
		case "macro", "overview":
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

// planeCounts returns how many planes a main Image stores along C, Z and T.
//
// Channel planes are counted from the base directory, not the <Channel>
// list: SizeC over the directory's samples per pixel (spp). Brightfield RGB
// is 3 channels in one 3-sample directory, though writers describe it
// either way: CMU-1-Small-Region.ome.tiff lists three 1-sample Channels for
// one interleaved RGB directory. Measured on LuCa-7color (SizeC 5, spp 1),
// XT375 (SizeC 22, spp 1) and retina_large (SizeC 2, spp 1, 64 Z); see #42.
func planeCounts(m OMEImage, spp int) (c, z, t int) {
	sizeC := m.SizeC
	if sizeC <= 0 {
		sizeC = m.Channels
	}
	c = 1
	if spp > 0 && sizeC > spp {
		c = (sizeC + spp - 1) / spp
	}
	return c, max(m.SizeZ, 1), max(m.SizeT, 1)
}

// planeDir is one stored plane of a main Image: channel c at focal plane z,
// held by top-level TIFF directory dir.
type planeDir struct{ c, z, dir int }

// imagePlanes maps the planes of a multi-plane main Image (c > 1 planes
// along C, or z > 1 along Z) to the top-level TIFF directory holding each,
// in channel order, then focal-plane order. Only planes in separate
// directories at one time point are read: 1-sample 8- or 16-bit channel and
// focal planes, or the focal planes of an RGB Image, one 3-sample directory
// each (#122). Anything else is refused with an error wrapping
// wsireader.ErrUnsupportedFormat that names what is missing.
//
// i is the Image's index, spp its base directory's samples per pixel,
// rootUUID the <OME UUID> and ndirs the number of top-level directories in
// the file: every plane needs one, so an Image claiming more planes than
// that is refused before anything is allocated for them.
func imagePlanes(m OMEImage, i, spp, c, z, t int, rootUUID string, ndirs int) ([]planeDir, error) {
	refuse := func(parts ...string) error {
		return fmt.Errorf("ome: image %d (%q): %s: %w", i, m.Name, strings.Join(parts, "; "), wsireader.ErrUnsupportedFormat)
	}
	var parts []string
	if !planesFit(ndirs, c, z, t) {
		parts = append(parts, fmt.Sprintf("%d channels × %d focal planes × %d time points, but the file has %d directories", c, z, t, ndirs))
	}
	if t > 1 {
		parts = append(parts, fmt.Sprintf("%d time points: wsireader has no time axis", t))
	}
	switch typ := strings.ToLower(strings.TrimSpace(m.Type)); typ {
	case "", "uint8", "uint16":
	default:
		parts = append(parts, fmt.Sprintf("%s channels: pixel type not supported", typ))
	}
	switch {
	case spp != 1 && c > 1:
		parts = append(parts, fmt.Sprintf("%d channels of %d samples each stored as separate planes: not supported", c, spp))
	case spp != 1 && spp != 3 && z > 1:
		parts = append(parts, fmt.Sprintf("%d focal planes of %d samples each: only 1-sample and RGB (3-sample) focal planes are read (#42)", z, spp))
	}
	// Focal plane offsets come from PhysicalSizeZ: retina_large, the one Z
	// sample, gives it (in µm) and no <Plane PositionZ>. A unit
	// convertToMicrons doesn't know (pixel, Å, …) would be taken as µm, so
	// it is refused here rather than give wrong offsets. Without the
	// attribute the planes open with their spacing unknown (#125); a value
	// the file gives must be usable.
	if z > 1 && m.PhysicalSizeZGiven {
		switch _, known := toMicrons(1, m.PhysicalSizeZUnit); {
		case !(m.PhysicalSizeZ > 0) || math.IsInf(m.PhysicalSizeZ, 0):
			parts = append(parts, fmt.Sprintf("%d focal planes without a finite, positive PhysicalSizeZ: not supported until a sample needs it (#42)", z))
		case !known:
			parts = append(parts, fmt.Sprintf("%d focal planes with PhysicalSizeZUnit %q: not supported until a sample needs it (#42)", z, m.PhysicalSizeZUnit))
		}
	}
	// Without a DimensionOrder, which directory holds which (C, Z) pair is
	// unknown (the schema requires the attribute).
	if c > 1 && z > 1 && m.DimensionOrder == "" {
		parts = append(parts, fmt.Sprintf("%d channels × %d focal planes without a DimensionOrder", c, z))
	}
	if len(parts) > 0 {
		return nil, refuse(parts...)
	}

	dirs, err := planeDirs(m, c, z, t)
	if err != nil {
		return nil, refuse(err.Error())
	}
	root := uuidKey(rootUUID)
	for _, td := range m.TiffData {
		if td.UUID != "" && root != "" && uuidKey(td.UUID) != root {
			return nil, refuse(fmt.Sprintf("planes stored in another file (UUID %s): multi-file OME-TIFF not supported", td.UUID))
		}
	}
	// planeDirs numbers the planes in DimensionOrder (first letter
	// fastest); list them by (c, z) instead. T is 1 here.
	size := map[byte]int{'C': c, 'Z': z, 'T': t}
	stride := map[byte]int{}
	n := 1
	for _, ax := range []byte(m.dimensionOrder()[2:]) {
		stride[ax] = n
		n *= size[ax]
	}
	planes := make([]planeDir, 0, c*z)
	for ci := 0; ci < c; ci++ {
		for zi := 0; zi < z; zi++ {
			d := dirs[ci*stride['C']+zi*stride['Z']]
			if d < 0 {
				return nil, refuse(planeMissing(c, z, ci, zi))
			}
			planes = append(planes, planeDir{c: ci, z: zi, dir: d})
		}
	}
	return planes, nil
}

// planesFit reports whether the product of dims is at most max, without
// overflowing.
func planesFit(max int, dims ...int) bool {
	n := 1
	for _, d := range dims {
		if d < 1 || d > max/n {
			return false
		}
		n *= d
	}
	return true
}

// planeMissing names the plane no <TiffData> maps.
func planeMissing(c, z, ci, zi int) string {
	switch {
	case z == 1:
		return fmt.Sprintf("no <TiffData> gives channel %d's directory", ci)
	case c == 1:
		return fmt.Sprintf("no <TiffData> gives focal plane %d's directory", zi)
	}
	return fmt.Sprintf("no <TiffData> gives channel %d focal plane %d's directory", ci, zi)
}

// nominalFocalPlane is the plane taken as nominal in a stack of z: the
// middle one, the lower of the two middles when z is even. OME marks no
// plane in focus. The middle follows BIF's convention, and on retina_large
// (2 channels × 64 planes) both channels are lit there, where plane 0's
// red channel is empty (#42 step 5, decided 2026-12-16).
func nominalFocalPlane(z int) int { return (z - 1) / 2 }

// focalPlanes lists an Image's z focal planes, each PhysicalSizeZ from the
// next, offset from the nominal plane. Without PhysicalSizeZ every offset
// is 0 and the pyramid's FocalPlaneSpacingUnknown says so (#125).
func focalPlanes(m OMEImage, z int) []wsireader.FocalPlane {
	nominal := nominalFocalPlane(z)
	out := make([]wsireader.FocalPlane, z)
	if !m.PhysicalSizeZGiven {
		return out
	}
	for zi := range out {
		out[zi].OffsetMicrons = float64(zi-nominal) * m.PhysicalSizeZ
	}
	return out
}

// spacingUnknown reports focal planes whose spacing the file doesn't give.
func spacingUnknown(m OMEImage, z int) bool { return z > 1 && !m.PhysicalSizeZGiven }

// uuidKey normalizes a UUID for comparison, as tifffile does.
func uuidKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// planeDirs maps every plane of an Image to the top-level TIFF directory
// that stores it, by the OME-TIFF TiffData rules as tifffile applies them:
// planes are numbered in DimensionOrder after X and Y (first letter
// fastest); a TiffData maps PlaneCount planes, from the one at (FirstC,
// FirstZ, FirstT), to consecutive directories from IFD, and with no count
// (PlaneCount 0) every plane from there on; a later TiffData overrides an
// earlier one. dirs[n] is plane n's directory, -1 when no TiffData maps it.
func planeDirs(m OMEImage, c, z, t int) ([]int, error) {
	order := m.dimensionOrder()
	if len(order) != 5 || order[:2] != "XY" || !isPermutation(order[2:], "CZT") {
		return nil, fmt.Errorf("DimensionOrder %q isn't XY followed by C, Z and T", m.DimensionOrder)
	}
	size := map[byte]int{'C': c, 'Z': z, 'T': t}
	n := c * z * t
	dirs := make([]int, n)
	for k := range dirs {
		dirs[k] = -1
	}
	for _, td := range m.TiffData {
		first := map[byte]int{'C': td.FirstC, 'Z': td.FirstZ, 'T': td.FirstT}
		start, stride := 0, 1
		for _, ax := range []byte(order[2:]) {
			if first[ax] < 0 || first[ax] >= size[ax] {
				return nil, fmt.Errorf("<TiffData First%c=%d> outside the image's %d", ax, first[ax], size[ax])
			}
			start += first[ax] * stride
			stride *= size[ax]
		}
		if td.IFD < 0 || td.PlaneCount < 0 {
			return nil, fmt.Errorf("<TiffData IFD=%d PlaneCount=%d> is negative", td.IFD, td.PlaneCount)
		}
		count := td.PlaneCount
		if count == 0 {
			count = n - start
		}
		// Planes past the image's last are dropped, as tifffile truncates.
		for k := 0; k < count && start+k < n; k++ {
			dirs[start+k] = td.IFD + k
		}
	}
	return dirs, nil
}

// dimensionOrder is the Image's DimensionOrder, or XYCZT when it has none:
// the schema requires the attribute, and any order numbers the planes alike
// when only one of C and Z is above 1 (imagePlanes refuses the rest).
func (m OMEImage) dimensionOrder() string {
	if m.DimensionOrder == "" {
		return "XYCZT"
	}
	return m.DimensionOrder
}

func isPermutation(s, of string) bool {
	if len(s) != len(of) {
		return false
	}
	for i := 0; i < len(of); i++ {
		if strings.Count(s, of[i:i+1]) != 1 {
			return false
		}
	}
	return true
}

// isRawCompression reports whether a TIFF Compression value is one whose
// decoded bytes are the stored samples verbatim (uncompressed, LZW,
// Deflate): the codecs that decode any stored layout, Gray8 included.
func isRawCompression(c uint32) bool {
	return c == 1 || c == 5 || c == 8 || c == 32946
}

// checkSingleGrayPage refuses a single-directory Image that stores one
// sample per pixel with a raw codec. Without channel information the plane
// would be taken as RGB, so its tiled levels fail every read and its
// stripped levels would serve gray tiles under an RGB plane. No sample of
// this kind is at hand to say how it should display (a gray brightfield
// image or one fluorescence channel), so it is refused clearly instead. A
// 1-sample JPEG still opens: the JPEG codec decodes it to RGB.
func checkSingleGrayPage(p *tiff.Page) error {
	spp, ok := p.SamplesPerPixel()
	if !ok || spp != 1 {
		return nil
	}
	if c, _ := p.Compression(); isRawCompression(c) {
		return fmt.Errorf("one gray sample per pixel (compression %d): single-channel gray images aren't supported yet (#42)", c)
	}
	return nil
}

// checkChannelPage refuses a channel plane's directory (any level) that
// isn't one 8- or 16-bit unsigned sample with black as zero: what a Gray8
// or Gray16 plane reads. It returns the bits per sample. The OME-XML says
// the same for the Image; the directories are what is decoded.
//
// 16-bit samples are read as stored, little-endian, from tiles without a
// predictor: no sample has them big-endian, differenced or in strips, so
// those are refused (#42). littleEndian is the file's byte order.
func checkChannelPage(p *tiff.Page, littleEndian bool) (int, error) {
	// OME channels are read from the raw codecs only. A 1-component JPEG
	// decodes to Gray8 since #42 step 3 (Leica SCN), but no OME sample has
	// JPEG channels, so they stay refused until one does; JPEG 2000 comes
	// with DICOM (step 4).
	if c, _ := p.Compression(); !isRawCompression(c) {
		return 0, fmt.Errorf("compression %d: channels are read from LZW, Deflate or uncompressed data only so far (#42)", c)
	}
	if spp, ok := p.SamplesPerPixel(); ok && spp != 1 {
		return 0, fmt.Errorf("%d samples per pixel, want 1", spp)
	}
	bps, ok := p.BitsPerSample()
	if !ok {
		bps = 1 // the TIFF default
	}
	if bps != 8 && bps != 16 {
		return 0, fmt.Errorf("%d bits per sample, want 8 or 16", bps)
	}
	if sf, ok := p.ScalarU32(339); ok && sf != 1 { // SampleFormat
		return 0, fmt.Errorf("SampleFormat %d, want 1 (unsigned)", sf)
	}
	ph, ok := p.Photometric()
	switch {
	case !ok:
		return 0, errors.New("no PhotometricInterpretation, want 1 (BlackIsZero)")
	case ph == 3:
		if err := checkIntensityPalette(p); err != nil {
			return 0, err
		}
	case ph != 1:
		return 0, fmt.Errorf("PhotometricInterpretation %d, want 1 (BlackIsZero)", ph)
	}
	if bps == 16 {
		if !littleEndian {
			return 0, errors.New("16-bit samples in a big-endian file: not supported until a sample needs it (#42)")
		}
		if pred, _ := p.Predictor(); pred > 1 {
			return 0, fmt.Errorf("Predictor %d on 16-bit samples: not supported until a sample needs it (#42)", pred)
		}
		if tw, _ := p.TileWidth(); tw == 0 {
			return 0, errors.New("16-bit stripped level: not supported until a sample needs it (#42)")
		}
	}
	return int(bps), nil
}

// checkRGBPlanePage refuses a level page (any level) of an RGB Image's
// focal plane (#122) that isn't 3 unsigned samples of 8 bits: every plane
// must read as RGB8, as a brightfield Image does. The codec, photometric
// interpretation and layout are left to the level engines, which read each
// plane's directories as they read a single-plane RGB Image's.
//
// Measured on the one sample, Bio-Formats 9.0.0's OME-TIFF of the DICOM
// Z-stack crop: 5 planes of JPEG (YCbCr) tiles with 9 SubIFD levels each.
func checkRGBPlanePage(p *tiff.Page) error {
	spp, ok := p.SamplesPerPixel()
	if !ok {
		spp = 1 // the TIFF default
	}
	if spp != 3 {
		return fmt.Errorf("%d samples per pixel where the Image's base directory has 3 (RGB)", spp)
	}
	bps, err := p.ScalarArrayU64(tiff.TagBitsPerSample)
	if err != nil {
		bps = []uint64{1} // the TIFF default
	}
	for _, b := range bps {
		if b != 8 {
			return fmt.Errorf("BitsPerSample %v, want 8 per sample", bps)
		}
	}
	if sf, ok := p.ScalarU32(339); ok && sf != 1 { // SampleFormat
		return fmt.Errorf("SampleFormat %d, want 1 (unsigned)", sf)
	}
	return nil
}

// tagColorMap is the TIFF ColorMap tag (320): 3 × 2^BitsPerSample 16-bit
// red, then green, then blue values.
const tagColorMap = 320

// checkIntensityPalette accepts a palette directory (PhotometricInterpretation
// 3) whose samples are intensities: 8-bit, with a ColorMap that maps every
// index to itself in each component it lights (index × 256 or × 257, which
// is the index again in 8 bits) and leaves the other components 0 at every
// index. Such a palette only tints a gray channel, so the stored indices
// are read as Gray8 and the tint is left to the channel's color.
//
// Measured on retina_large.ome.tiff (#42 step 5), written by Bio-Formats:
// every directory and SubIFD of channel 0 has red = index × 256 with green
// and blue 0, channel 1 the same ramp in green, matching the OME channel
// colors. Any other palette is refused: its indices aren't intensities.
func checkIntensityPalette(p *tiff.Page) error {
	bps, ok := p.BitsPerSample()
	if !ok {
		bps = 1 // the TIFF default
	}
	if bps != 8 {
		return fmt.Errorf("palette (PhotometricInterpretation 3) with %d bits per sample: only 8-bit intensity palettes are read (#42)", bps)
	}
	cm, err := p.ScalarArrayU64(tagColorMap)
	if err != nil {
		return fmt.Errorf("palette (PhotometricInterpretation 3) without a readable ColorMap: %v", err)
	}
	if len(cm) != 3*256 {
		return fmt.Errorf("palette ColorMap has %d values, want 768", len(cm))
	}
	lit := 0
	for comp := 0; comp < 3; comp++ {
		vals := cm[comp*256 : (comp+1)*256]
		zero, ramp := true, true
		for i, v := range vals {
			zero = zero && v == 0
			ramp = ramp && v>>8 == uint64(i)
		}
		switch {
		case ramp && !zero:
			lit++
		case !zero:
			return errors.New("palette (PhotometricInterpretation 3) whose ColorMap isn't an intensity ramp: indexed color isn't supported")
		}
	}
	if lit == 0 {
		return errors.New("palette (PhotometricInterpretation 3) whose ColorMap is all zero")
	}
	return nil
}
