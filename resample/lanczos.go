package resample

import "math"

const lanczosA = 3.0 // lobe count

// lanczos2D returns the 2-D Lanczos kernel weight for position (dx, dy)
// from the sample center.
func lanczosWeight(x float64) float64 {
	if x == 0 {
		return 1
	}
	if x < -lanczosA || x > lanczosA {
		return 0
	}
	px := math.Pi * x
	return (lanczosA * math.Sin(px) * math.Sin(px/lanczosA)) / (px * px)
}
