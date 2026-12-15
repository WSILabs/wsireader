// Package wsireader provides utilities to read tiles from whole-slide imaging
// (WSI) TIFF files. See the repository README for a high-level overview.
package wsireader

import "fmt"

// Point is a 2D integer position measured in pixels or tile units.
type Point struct {
	X, Y int
}

func (p Point) String() string { return fmt.Sprintf("(%d,%d)", p.X, p.Y) }

// Size is a 2D integer extent measured in pixels or tile units.
type Size struct {
	W, H int
}

func (s Size) Area() int      { return s.W * s.H }
func (s Size) String() string { return fmt.Sprintf("%dx%d", s.W, s.H) }

// MPP is microns-per-pixel, per axis. The zero value means "unknown".
// Most slides report isotropic pixels (X == Y); asymmetric formats (e.g.
// some Philips TIFF fixtures) populate both axes independently.
//
// Added in v1.0.
type MPP struct{ X, Y float64 }

// IsZero reports whether the MPP is unknown (both axes zero).
func (m MPP) IsZero() bool { return m.X == 0 && m.Y == 0 }

// Symmetric returns the single µm/px value when both axes are equal and
// non-zero. Returns 0 when X != Y or when both are zero (unknown).
func (m MPP) Symmetric() float64 {
	if m.X != 0 && m.X == m.Y {
		return m.X
	}
	return 0
}

// Region is an axis-aligned rectangle in pixel or tile units.
type Region struct {
	Origin Point
	Size   Size
}

// Contains reports whether p lies inside r (inclusive of origin, exclusive of
// the far edge).
func (r Region) Contains(p Point) bool {
	return p.X >= r.Origin.X && p.X < r.Origin.X+r.Size.W &&
		p.Y >= r.Origin.Y && p.Y < r.Origin.Y+r.Size.H
}
