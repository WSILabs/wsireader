package wsireader

import (
	"image"
	"math"

	"github.com/wsilabs/wsireader/resample"
)

// regionAxis maps one axis of an output onto the level it reads (#211):
// the region's L0 span [l0Min, l0Max), on a level-0 axis l0Len long, read
// from a level levelLen long whose pixels are decoded es to one (the codec
// scale), onto out pixels. It returns the mapping and the effective-level
// pixel of the mapping's source index 0.
//
// An L0 coordinate x lands at x·levelLen / (l0Len·es) on the effective
// level: each axis by the level's size over level 0's, as Pyramid.Regions
// does (#145), so the whole slide maps onto the whole level. A reader's
// Downsample comes from the widths alone, and a level whose height was
// rounded otherwise from its width's would come out stretched; ds is used
// only when level 0's size is unknown.
//
// The source is the effective-level pixels the region covers: from the
// one holding its first L0 pixel to the one holding its last, the first
// one's fraction left out being the Offset. A pixel covered by less than a
// millionth is left out, and a region inside the slide never reaches past
// the level's last pixel. A region past the slide's edge keeps its outside
// pixels, which read as background. At level 0 with no codec scale the
// mapping is resample.FullAxis of the region, so every kernel gives
// exactly resample.ImageInto of ReadRegion(region).
func regionAxis(l0Min, l0Max, l0Len, levelLen, es, out int, ds float64) (resample.Axis, int) {
	const eps = 1e-6
	at := func(x int) float64 {
		if l0Len > 0 && levelLen > 0 {
			// Multiply first: exact, so x = l0Len lands exactly on the edge.
			return float64(x) * float64(levelLen) / (float64(l0Len) * float64(es))
		}
		return float64(x) / (ds * float64(es))
	}
	x0, x1 := at(l0Min), at(l0Max)
	base := int(math.Floor(x0 + eps))
	end := int(math.Ceil(x1 - eps))
	if l0Max <= l0Len {
		end = min(end, (levelLen+es-1)/es)
	}
	if end <= base {
		end = base + 1
	}
	return resample.Axis{
		SrcLen: end - base,
		DstLen: out,
		Offset: x0 - float64(base),
		Scale:  (x1 - x0) / float64(out),
	}, base
}

// stripCacheCapacity converts a byte budget into a tile-count cap for
// the per-iterator decoded-tile cache (C1). The result is floored at
// max(workers, 8) so each worker always has an in-flight slot and tiny
// budgets don't livelock, and capped at the original count-formula
// value so a generous budget never over-provisions a narrow level.
func stripCacheCapacity(budgetBytes, bytesPerTile int64, workers, countFormulaCap int) int {
	if bytesPerTile < 1 {
		bytesPerTile = 1
	}
	byteCap := int(budgetBytes / bytesPerTile)
	floor := workers
	if floor < 8 {
		floor = 8
	}
	capacity := byteCap
	if capacity < floor {
		capacity = floor
	}
	if capacity > countFormulaCap {
		capacity = countFormulaCap
	}
	return capacity
}

// scaleCapable reports whether a level's codec honors DecodeOptions.Scale
// (decode to ceil(dim/Scale)): jpeg (IDCT), jpeg2000 + htj2k (DWT resolution
// decode). Other codecs return ErrUnsupportedScale for Scale != 1, so the
// strip path must not request a scale on them.
func scaleCapable(c Compression) bool {
	switch c {
	case CompressionJPEG, CompressionJP2K, CompressionHTJ2K:
		return true
	default:
		return false
	}
}

// autoIDCTScale picks the codec-domain scale factor for a scale-capable
// source level based on the effective downsample from level dims to output
// dims. Returns 1, 2, 4, or 8 (1 for codecs that can't scale).
func autoIDCTScale(level Level, l0Rect image.Rectangle, outSize image.Point) int {
	if !scaleCapable(level.Compression) {
		return 1
	}
	// Effective downsample from level to output.
	dx := float64(l0Rect.Dx()) / (level.Downsample * float64(outSize.X))
	dy := float64(l0Rect.Dy()) / (level.Downsample * float64(outSize.Y))
	d := dx
	if dy > d {
		d = dy
	}
	switch {
	case d >= 8:
		return 8
	case d >= 4:
		return 4
	case d >= 2:
		return 2
	default:
		return 1
	}
}

// bestLevelForRegion is a thin wrapper around imageBestLevelForDownsample
// that computes the downsample from l0Rect + outSize.
func (s *Slide) bestLevelForRegion(imageIdx int, l0Rect image.Rectangle, outSize image.Point) Level {
	dx := float64(l0Rect.Dx()) / float64(outSize.X)
	dy := float64(l0Rect.Dy()) / float64(outSize.Y)
	d := dx
	if dy > d {
		d = dy
	}
	if d < 1.0 {
		d = 1.0
	}
	levelIdx := s.imageBestLevelForDownsample(imageIdx, d)
	level, err := s.r.Level(imageIdx, levelIdx)
	if err != nil {
		// Should never happen if imageBestLevelForDownsample is correct.
		return Level{}
	}
	return level
}
