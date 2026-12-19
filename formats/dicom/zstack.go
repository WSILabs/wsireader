package dicom

import (
	"fmt"
	"math"

	"github.com/wsilabs/wsireader"
)

// focalPlanesOf is an instance's number of focal planes: Total Pixel Matrix
// Focal Planes (0048,0303), 1 when absent.
func focalPlanesOf(l levelInfo) int { return max(l.inst.FocalPlanes, 1) }

// hasFocalPlanes reports whether any level stores several focal planes.
func hasFocalPlanes(levels []levelInfo) bool {
	for _, l := range levels {
		if focalPlanesOf(l) > 1 {
			return true
		}
	}
	return false
}

// zStack checks a pyramid of focal planes (#85) and returns their number
// and the distance between them in µm. The one sample, 3DHISTECH's (WG-26
// 2025 Connectathon), stores all 5 planes of a level in one TILED_FULL
// instance (or concatenation). Every level must:
//
//   - store the same number of focal planes: a pyramid's planes share their
//     levels;
//   - be TILED_FULL. Its frames run along each row, down the rows, then
//     through the focal planes from the glass toward the coverslip (PS3.3
//     C.7.6.17.3), so plane z is frames [z·n, (z+1)·n) of the level's
//     n = across × down tiles, counted across the parts of a
//     concatenation. A TILED_SPARSE Z-stack places each frame by its Z
//     offset instead; no sample has one;
//   - hold exactly planes × n frames;
//   - have at most one optical path (no sample has Z with channels);
//   - give the same finite, positive Spacing Between Slices (0018,0088).
//     The frame order says which plane is nearer the glass; only the
//     spacing says how far apart they are, since no instance gives a
//     plane's Z offset.
//
// Two levels of the same size are refused, as in checkOnePlane.
func zStack(levels []levelInfo) (int, float64, error) {
	refuse := func(format string, a ...any) (int, float64, error) {
		return 0, 0, fmt.Errorf("dicom: "+format+": %w", append(a, wsireader.ErrUnsupportedFormat)...)
	}
	l0 := levels[0].inst
	focal := focalPlanesOf(levels[0])
	spacing := l0.SpacingBetweenSlices
	type size struct{ w, h int }
	seen := map[size]bool{}
	for _, l := range levels {
		in := l.inst
		if n := focalPlanesOf(l); n != focal {
			return refuse("%s holds %d focal planes, but %s holds %d: a pyramid's levels must hold the same focal planes",
				in.Path, n, l0.Path, focal)
		}
		if in.Sparse() {
			return refuse("%s holds %d focal planes with Dimension Organization Type %q: only TILED_FULL Z-stacks are read until a sample needs TILED_SPARSE (#42)",
				in.Path, focal, in.DimOrg)
		}
		if in.NumOpticalPaths > 1 || len(in.OpticalPathIDs) > 1 {
			return refuse("%s holds %d focal planes and %d optical paths: Z-stacks with channels aren't supported until a sample needs them (#42)",
				in.Path, focal, max(in.NumOpticalPaths, len(in.OpticalPathIDs)))
		}
		tiles := ceilDiv(in.TotalCols, in.TileCols) * ceilDiv(in.TotalRows, in.TileRows)
		if in.NumFrames != focal*tiles {
			return refuse("%s holds %d frames, not %d focal planes × %d tiles", in.Path, in.NumFrames, focal, tiles)
		}
		s := in.SpacingBetweenSlices
		if !(s > 0) || math.IsInf(s, 0) {
			return refuse("%s holds %d focal planes without a positive Spacing Between Slices (0018,0088): their distance is unknown", in.Path, focal)
		}
		if math.Abs(s-spacing) > 1e-6*spacing {
			return refuse("%s gives Spacing Between Slices %g mm, but %s gives %g mm", in.Path, s, l0.Path, spacing)
		}
		sz := size{in.TotalCols, in.TotalRows}
		if seen[sz] {
			return refuse("series has 2 different instances for the %d×%d level; which one is the level is ambiguous", sz.w, sz.h)
		}
		seen[sz] = true
	}
	return focal, spacing * 1000, nil
}

// focalPlaneOffsets returns each focal plane's offset from the nominal plane
// in µm, and the nominal plane: the middle one, (n − 1) / 2, as for OME-TIFF
// (#42 step 5). The file marks no plane in focus; on the 3DHISTECH sample
// the middle plane is the sharpest (#85). Offsets grow toward the coverslip.
func focalPlaneOffsets(n int, spacing float64) ([]wsireader.FocalPlane, int) {
	nominal := (n - 1) / 2
	out := make([]wsireader.FocalPlane, n)
	for z := range out {
		out[z].OffsetMicrons = float64(z-nominal) * spacing
	}
	return out, nominal
}

// edfProvenance says how an extended-depth-of-field pyramid was made (#96):
// Number of Focal Planes (0048,0013) and Distance Between Focal Planes
// (0048,0014, µm), read from every instance of its levels, concatenation
// parts included. Each is 0 unless every instance records the same usable
// value (a count of at least 1; a finite distance above 0): when they
// differ, which one describes the pyramid is ambiguous, so neither does.
// The 3DHISTECH sample records 5 planes 1 µm apart on every EDF instance.
func edfProvenance(planes [][]levelInfo) (n int, spacing float64) {
	first, sameN, sameD := true, true, true
	for _, plane := range planes {
		for _, l := range plane {
			for _, in := range l.parts {
				if first {
					n, spacing, first = in.EDFFocalPlanes, in.EDFFocalPlaneDistance, false
					continue
				}
				sameN = sameN && in.EDFFocalPlanes == n
				sameD = sameD && math.Abs(in.EDFFocalPlaneDistance-spacing) <= 1e-6*math.Abs(spacing)
			}
		}
	}
	if !sameN || n < 1 {
		n = 0
	}
	if !sameD || !(spacing > 0) || math.IsInf(spacing, 0) {
		spacing = 0
	}
	return n, spacing
}
