package dicom

import (
	"fmt"
	"math"
	"sort"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
	"github.com/wsilabs/wsireader/internal/jpeg"
)

// seriesGroup is one SeriesUID and its instances, in first-seen order.
type seriesGroup struct {
	uid   string
	insts []idicom.Instance
}

// groupBySeriesUID groups instances by SeriesUID, preserving the first-seen
// order of the groups.
func groupBySeriesUID(parsed []idicom.Instance) []seriesGroup {
	order := []string{}
	byUID := map[string]*seriesGroup{}
	for _, in := range parsed {
		g, ok := byUID[in.SeriesUID]
		if !ok {
			order = append(order, in.SeriesUID)
			g = &seriesGroup{uid: in.SeriesUID}
			byUID[in.SeriesUID] = g
		}
		g.insts = append(g.insts, in)
	}
	out := make([]seriesGroup, 0, len(order))
	for _, uid := range order {
		out = append(out, *byUID[uid])
	}
	return out
}

// selectDominantSeries groups instances by SeriesUID and returns the group
// with the most levels. Ties are broken by the lexicographically first
// SeriesUID (no files are read). If all instances share the same SeriesUID
// (the common case), the input slice is returned unchanged.
func selectDominantSeries(parsed []idicom.Instance) []idicom.Instance {
	groups := groupBySeriesUID(parsed)
	if len(groups) == 1 {
		return parsed // fast path: single series
	}
	best := dominantSeriesUID(parsed, nil)
	for _, g := range groups {
		if g.uid == best {
			return g.insts
		}
	}
	return nil
}

// dominantSeriesUID returns the SeriesUID a folder opens by default: the
// series with the most levels (levelCount). Among series tied on levels,
// the first (by UID) whose JPEG label, overview and thumbnail are intact
// wins (associatedIntact; #89: 3DHISTECH's folder holds two complete
// copies of a scan, and the first UID's overview is damaged); failing
// that, the first UID. Those images are read only on a tie, through open;
// a nil open skips that step. "" when insts is empty. OpenSeries and
// ListWSMSeries (SeriesInfo.Dominant) both use it with the file opener,
// so they always agree.
func dominantSeriesUID(insts []idicom.Instance, open instanceOpener) string {
	vols := map[string]int{}
	var uids []string
	bySeries := map[string][]idicom.Instance{}
	for _, in := range insts {
		if _, ok := vols[in.SeriesUID]; !ok {
			vols[in.SeriesUID] = 0
			uids = append(uids, in.SeriesUID)
		}
		bySeries[in.SeriesUID] = append(bySeries[in.SeriesUID], in)
	}
	for uid, ins := range bySeries {
		vols[uid] = levelCount(ins)
	}
	if len(uids) == 0 {
		return ""
	}
	// Sort UIDs for a stable secondary key: most levels, then intact
	// associated images, then the first UID.
	sort.Strings(uids)
	most := 0
	for _, uid := range uids {
		most = max(most, vols[uid])
	}
	var tied []string
	for _, uid := range uids {
		if vols[uid] == most {
			tied = append(tied, uid)
		}
	}
	if len(tied) > 1 && open != nil {
		for _, uid := range tied {
			if associatedIntact(bySeries[uid], open) {
				return uid
			}
		}
	}
	return tied[0]
}

// associatedIntact reports whether every JPEG label, overview and thumbnail
// among insts (one series) reads and passes jpeg.CheckStructure, the check
// Validate makes (#88). A series without any is intact.
func associatedIntact(insts []idicom.Instance, open instanceOpener) bool {
	for _, in := range insts {
		switch roleOfInstance(in) {
		case "LABEL", "OVERVIEW", "THUMBNAIL":
		default:
			continue
		}
		if associatedCompression(in.TransferSyntax) != wsireader.CompressionJPEG {
			continue
		}
		src, closeFn, err := open(in.Path)
		if err != nil {
			return false
		}
		frame, _, err := readFirstFrame(src, src.Size(), in.PixelData, in.NumFrames)
		closeFn()
		if err != nil || jpeg.CheckStructure(frame) != nil {
			return false
		}
	}
	return true
}

// levelCount is the number of pyramid levels among insts (one series),
// over all its pyramids: the distinct VOLUME sizes of its EDF and its
// other instances, counted separately, so an EDF pyramid and a Z-stack of
// 10 levels each count 20 (#85). The parts of a concatenation share their
// level's size, and so do the optical paths of a fluorescence series, so
// each counts once. A concatenation that doesn't join (a part missing)
// isn't a level: the folder's dominant series should be one that opens.
func levelCount(insts []idicom.Instance) int {
	type key struct {
		w, h int
		edf  bool
	}
	seen := map[key]bool{}
	concat := map[string][]idicom.Instance{}
	for _, in := range insts {
		if roleOfInstance(in) != "VOLUME" {
			continue
		}
		if k := concatenationKey(in); k != "" {
			concat[k] = append(concat[k], in)
			continue
		}
		seen[key{in.TotalCols, in.TotalRows, in.ExtendedDepthOfField}] = true
	}
	for _, parts := range concat {
		if _, err := mergeConcatenation(parts); err == nil {
			in := parts[0]
			seen[key{in.TotalCols, in.TotalRows, in.ExtendedDepthOfField}] = true
		}
	}
	return len(seen)
}

// levelInfo is one pyramid level. inst describes the whole level; for a
// concatenation (#28) it is the first part with NumFrames and
// FramePositions covering every part, and parts lists the parts in frame
// order. For a single instance, parts holds just inst.
type levelInfo struct {
	inst       idicom.Instance
	parts      []idicom.Instance
	downsample float64
}

type assocInfo struct {
	inst idicom.Instance
	role string
}

// pyramidInfo is one pyramid of a series, its levels largest first.
type pyramidInfo struct {
	// planes holds each plane's levels: one plane for brightfield and for
	// a Z-stack, one per optical path for a fluorescence series (paths,
	// channels; #42 step 4). A Z-stack's focal planes share their levels'
	// instances: focal is their number (1 without Z), spacing the distance
	// between them in µm.
	planes   [][]levelInfo
	paths    []idicom.OpticalPath
	channels bool
	focal    int
	spacing  float64
	// edf: every level is an extended-depth-of-field image (0048,0012 YES).
	edf bool
	// edfPlanes and edfSpacing (µm): how an EDF pyramid was made
	// (edfProvenance); 0 when unknown.
	edfPlanes  int
	edfSpacing float64
}

type series struct {
	// pyrs holds the series' pyramids: one, or an EDF pyramid first and a
	// Z-stack second when a scanner stores both (#85).
	pyrs       []pyramidInfo
	associated []assocInfo
	// notLevels describes VOLUME instances left out of a pyramid because
	// they cover a different extent than its level 0 (reported by
	// Validate).
	notLevels []notLevel
}

// notLevel is a VOLUME instance left out of pyramid pyr, and why.
type notLevel struct {
	pyr int
	msg string
}

// levels returns pyramid 0's first plane: the levels metadata and the ICC
// profile are read from.
func (s series) levels() []levelInfo { return s.pyrs[0].planes[0] }

// assembleSeries filters to WSM instances with a positive total matrix,
// sorts VOLUME instances into pyramids of levels (largest first), and
// classifies LABEL/OVERVIEW/THUMBNAIL as associated images.
//
// A series whose extended-depth-of-field (EDF) and other VOLUME instances
// share a level size stores two images of the slide: 3DHISTECH writes each
// level twice, as a Z-stack and as its EDF composite (#85). They open as
// two pyramids, the EDF one first (pyramid 0, what Default() shows).
// Otherwise the series is one pyramid, as before #85, marked EDF when
// every level is: no sample mixes EDF and other levels of different sizes,
// and splitting them would leave pyramids without their larger levels.
func assembleSeries(insts []idicom.Instance) (series, error) {
	var s series
	var edf, other []idicom.Instance
	for _, in := range insts {
		if in.SOPClassUID != idicom.WSMStorageUID || in.TotalCols <= 0 || in.TotalRows <= 0 {
			continue
		}
		switch roleOfInstance(in) {
		case "VOLUME":
			if in.ExtendedDepthOfField {
				edf = append(edf, in)
			} else {
				other = append(other, in)
			}
		case "LABEL", "OVERVIEW", "THUMBNAIL":
			s.associated = append(s.associated, assocInfo{inst: in, role: roleOfInstance(in)})
		}
	}
	if len(edf)+len(other) == 0 {
		return series{}, fmt.Errorf("dicom: no VOLUME level in series")
	}
	type group struct {
		vols []idicom.Instance
		edf  bool
	}
	groups := []group{{append(edf, other...), len(other) == 0}}
	split := sharesSize(edf, other)
	if split {
		groups = []group{{edf, true}, {other, false}}
	}
	for _, g := range groups {
		p, dropped, err := assemblePyramid(g.vols)
		if err != nil {
			if split {
				kind := "extended-depth-of-field"
				if !g.edf {
					kind = "Z-stack"
					if !hasFocalPlanes(levelsOf(g.vols)) {
						kind = "non-EDF"
					}
				}
				return series{}, fmt.Errorf("%s pyramid: %w", kind, err)
			}
			return series{}, err
		}
		p.edf = g.edf
		if p.edf {
			p.edfPlanes, p.edfSpacing = edfProvenance(p.planes)
		}
		for _, m := range dropped {
			s.notLevels = append(s.notLevels, notLevel{pyr: len(s.pyrs), msg: m})
		}
		s.pyrs = append(s.pyrs, p)
	}
	return s, nil
}

// sharesSize reports whether an instance of a and one of b have the same
// total pixel matrix size.
func sharesSize(a, b []idicom.Instance) bool {
	type size struct{ w, h int }
	seen := map[size]bool{}
	for _, in := range a {
		seen[size{in.TotalCols, in.TotalRows}] = true
	}
	for _, in := range b {
		if seen[size{in.TotalCols, in.TotalRows}] {
			return true
		}
	}
	return false
}

// levelsOf wraps instances as levels, for checks that look at one
// instance at a time.
func levelsOf(insts []idicom.Instance) []levelInfo {
	out := make([]levelInfo, len(insts))
	for i, in := range insts {
		out[i] = levelInfo{inst: in}
	}
	return out
}

// assemblePyramid sorts one pyramid's VOLUME instances into levels,
// largest first, and describes the VOLUME instances left out (sameExtent).
func assemblePyramid(vols []idicom.Instance) (pyramidInfo, []string, error) {
	levels, err := volumeLevels(vols)
	if err != nil {
		return pyramidInfo{}, nil, err
	}
	sort.SliceStable(levels, func(i, j int) bool { return levels[i].inst.TotalCols > levels[j].inst.TotalCols })
	levels, dropped := sameExtent(levels)
	fluorescence, err := isFluorescence(levels)
	if err != nil {
		return pyramidInfo{}, nil, err
	}
	if fluorescence && hasFocalPlanes(levels) {
		// Even with one optical path: its planes would open as brightfield.
		for _, l := range levels {
			if n := focalPlanesOf(l); n > 1 {
				return pyramidInfo{}, nil, fmt.Errorf("dicom: %s holds %d focal planes of epifluorescence: fluorescence Z-stacks aren't supported until a sample needs them (#42): %w",
					l.inst.Path, n, wsireader.ErrUnsupportedFormat)
			}
		}
	}
	if fluorescence {
		planes, paths, err := channelPlanes(levels)
		switch {
		case err == nil:
			for _, p := range planes {
				setDownsamples(p)
			}
			return pyramidInfo{planes: planes, paths: paths, channels: true, focal: 1}, dropped, nil
		case !singlePath(levels):
			return pyramidInfo{}, nil, err
		}
		// One optical path the channel planes can't read (e.g. 12 of 16
		// bits stored, or RGB): it opened as one plane before #42 step 4,
		// and still does.
	}
	if hasFocalPlanes(levels) {
		focal, spacing, err := zStack(levels)
		if err != nil {
			return pyramidInfo{}, nil, err
		}
		setDownsamples(levels)
		return pyramidInfo{planes: [][]levelInfo{levels}, focal: focal, spacing: spacing}, dropped, nil
	}
	if err := checkOnePlane(levels); err != nil {
		return pyramidInfo{}, nil, err
	}
	setDownsamples(levels)
	return pyramidInfo{planes: [][]levelInfo{levels}, focal: 1}, dropped, nil
}

// setDownsamples sets each level's downsample from its width against the
// first (largest) level's.
func setDownsamples(levels []levelInfo) {
	l0 := float64(levels[0].inst.TotalCols)
	for i := range levels {
		levels[i].downsample = l0 / float64(levels[i].inst.TotalCols)
	}
}

// sameExtent keeps the levels that cover level 0's imaged extent
// (ImagedVolumeWidth/Height, within 1%) and describes the rest. Every level
// of a pyramid images the same area at a different resolution; IDC tcga_hnsc
// has a 144×54 VOLUME instance covering 1.02×0.38 mm beside a 2040×1536
// level 0 covering 1.02×0.77 mm (spacing ratio 14.17), which isn't a
// downsample of it. wsidicom leaves it out too. Instances without an extent
// are kept (nothing to compare).
func sameExtent(levels []levelInfo) (kept []levelInfo, dropped []string) {
	l0 := levels[0].inst
	near := func(a, b float64) bool { return math.Abs(a-b) <= 0.01*math.Max(a, b) }
	kept = levels[:1]
	for _, l := range levels[1:] {
		in := l.inst
		if l0.ImagedVolumeWidth > 0 && l0.ImagedVolumeHeight > 0 && in.ImagedVolumeWidth > 0 && in.ImagedVolumeHeight > 0 &&
			(!near(in.ImagedVolumeWidth, l0.ImagedVolumeWidth) || !near(in.ImagedVolumeHeight, l0.ImagedVolumeHeight)) {
			dropped = append(dropped, fmt.Sprintf("%s (%d×%d) images %.3g×%.3g mm, level 0 %.3g×%.3g mm: not a level of this pyramid, left out",
				in.Path, in.TotalCols, in.TotalRows, in.ImagedVolumeWidth, in.ImagedVolumeHeight, l0.ImagedVolumeWidth, l0.ImagedVolumeHeight))
			continue
		}
		kept = append(kept, l)
	}
	return kept, dropped
}

// checkOnePlane refuses a single-plane pyramid this reader would
// mis-assemble: an instance holding several optical paths (channels), or
// two levels of the same size. Fluorescence series that channelPlanes
// reads and Z-stacks (zStack) don't get here; without this check, the
// channels of a layout neither reads would each become a level of their
// own, in arbitrary order.
func checkOnePlane(levels []levelInfo) error {
	type size struct{ w, h int }
	seen := map[size]int{}
	paths := map[string]bool{}
	for _, l := range levels {
		in := l.inst
		if in.NumOpticalPaths > 1 || len(in.OpticalPathIDs) > 1 {
			return fmt.Errorf("dicom: %s holds %d optical paths (channels); multichannel DICOM isn't supported yet", in.Path, max(in.NumOpticalPaths, len(in.OpticalPathIDs)))
		}
		for _, id := range in.OpticalPathIDs {
			paths[id] = true
		}
		seen[size{in.TotalCols, in.TotalRows}]++
	}
	for _, l := range levels { // largest first: deterministic message
		sz := size{l.inst.TotalCols, l.inst.TotalRows}
		n := seen[sz]
		if n < 2 {
			continue
		}
		if len(paths) > 1 {
			return fmt.Errorf("dicom: series has %d optical paths (channels), one per instance (%d instances of %d×%d); multichannel DICOM isn't supported yet", len(paths), n, sz.w, sz.h)
		}
		return fmt.Errorf("dicom: series has %d different instances for the %d×%d level; which one is the level is ambiguous", n, sz.w, sz.h)
	}
	return nil
}

// concatenationKey is the key the parts of one concatenation share, or ""
// for an instance that isn't part of one (a level of its own).
func concatenationKey(in idicom.Instance) string {
	if in.ConcatenationUID == "" {
		return ""
	}
	return in.SeriesUID + "|" + in.ConcatenationUID
}

// volumeLevels groups VOLUME instances into levels (concatenationKey), merging each
// concatenation. Levels come out in first-seen order.
func volumeLevels(vols []idicom.Instance) ([]levelInfo, error) {
	var order []string
	groups := map[string][]idicom.Instance{}
	for i, in := range vols {
		k := concatenationKey(in)
		if k == "" {
			k = fmt.Sprintf("instance %d", i)
		}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], in)
	}
	out := make([]levelInfo, 0, len(order))
	for _, k := range order {
		parts := groups[k]
		if len(parts) == 1 && parts[0].ConcatenationUID == "" {
			if err := checkPositions(parts[0]); err != nil {
				return nil, err
			}
			out = append(out, levelInfo{inst: parts[0], parts: parts})
			continue
		}
		li, err := mergeConcatenation(parts)
		if err != nil {
			return nil, err
		}
		out = append(out, li)
	}
	return out, nil
}

// checkPositions refuses a sparse instance (any Dimension Organization Type
// but TILED_FULL) without one Plane Position (Slide) per frame. The standard
// requires them (PS3.3 A.32.8.4: the macro is "Required if Dimension
// Organization Type (0020,9311) is not TILED_FULL"), and without them the
// frames' places are unknown: laying them out in raster order would be a
// guess, and a wrong one scrambles the level (#28).
func checkPositions(in idicom.Instance) error {
	if !in.Sparse() || len(in.FramePositions) == in.NumFrames {
		return nil
	}
	return fmt.Errorf("dicom: %s: Dimension Organization Type %q needs a Plane Position (Slide) per frame, but it has %d for %d frames: %w",
		in.Path, in.DimOrg, len(in.FramePositions), in.NumFrames, wsireader.ErrUnsupportedFormat)
}

// mergeConcatenation joins the parts of one concatenation (PS3.3
// C.7.6.16.2.2) into a level. The parts are ordered by In-concatenation
// Number; each must describe the same image (series, total and tile size,
// transfer syntax, dimension organization), and each Concatenation Frame
// Offset Number must equal the frames of the parts before it, so the frames
// join without gaps or overlaps. A concatenation that fails any check, or
// with fewer parts than its In-concatenation Total Number, doesn't open:
// the tiles of a missing part would silently be blank.
func mergeConcatenation(parts []idicom.Instance) (levelInfo, error) {
	parts = append([]idicom.Instance(nil), parts...)
	sort.SliceStable(parts, func(i, j int) bool { return parts[i].InConcatenationNumber < parts[j].InConcatenationNumber })
	first := parts[0]
	fail := func(format string, a ...any) (levelInfo, error) {
		return levelInfo{}, fmt.Errorf("dicom: concatenation %s: "+format+": %w",
			append(append([]any{first.ConcatenationUID}, a...), wsireader.ErrUnsupportedFormat)...)
	}
	if t := first.InConcatenationTotal; t > 0 && t != len(parts) {
		return fail("%d of %d parts present", len(parts), t)
	}
	merged := first
	merged.NumFrames = 0
	merged.FramePositions = nil
	for i, p := range parts {
		if p.SeriesUID != first.SeriesUID || p.TotalCols != first.TotalCols || p.TotalRows != first.TotalRows ||
			p.TileCols != first.TileCols || p.TileRows != first.TileRows ||
			p.TransferSyntax != first.TransferSyntax || p.DimOrg != first.DimOrg {
			return fail("part %s doesn't match part %s (size, tiling, transfer syntax or series)", p.Path, first.Path)
		}
		if i > 0 && p.InConcatenationNumber == parts[i-1].InConcatenationNumber {
			return fail("parts %s and %s have the same In-concatenation Number %d", parts[i-1].Path, p.Path, p.InConcatenationNumber)
		}
		if p.ConcatenationFrameOffset != merged.NumFrames {
			return fail("part %s starts at frame %d, but the parts before it hold %d frames (a part is missing?)", p.Path, p.ConcatenationFrameOffset, merged.NumFrames)
		}
		if err := checkPositions(p); err != nil {
			return levelInfo{}, err
		}
		merged.NumFrames += p.NumFrames
		merged.FramePositions = append(merged.FramePositions, p.FramePositions...)
	}
	// A TILED_FULL image is every tile of every focal plane (PS3.3
	// C.7.6.17.3), so its frames are counted: without In-concatenation
	// Total Number (3DHISTECH writes none), a missing last part shows only
	// here, and its tiles would otherwise read blank.
	if !first.Sparse() {
		tiles := ceilDiv(first.TotalCols, first.TileCols) * ceilDiv(first.TotalRows, first.TileRows)
		if want := max(first.FocalPlanes, 1) * tiles; merged.NumFrames != want {
			return fail("its %d parts hold %d frames, not %d focal plane(s) × %d tiles (a part is missing?)",
				len(parts), merged.NumFrames, max(first.FocalPlanes, 1), tiles)
		}
	}
	return levelInfo{inst: merged, parts: parts}, nil
}

// roleOfInstance mirrors internal/dicom role classification at the format layer.
func roleOfInstance(in idicom.Instance) string {
	for _, v := range in.ImageType {
		switch v {
		case "VOLUME", "LABEL", "OVERVIEW", "THUMBNAIL":
			return v
		}
	}
	return ""
}
