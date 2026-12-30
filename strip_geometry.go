package wsireader

import (
	"image"
	"math"
	"sort"

	"github.com/wsilabs/wsireader/resample"
)

// axisFactor is how many level-0 pixels one pixel of a level spans along
// one axis (#211): num/den, or ds when level 0's size is unknown (den 0).
type axisFactor struct {
	num, den int
	ds       float64
}

// levelFactor is a level's factor along an axis l0Len long at level 0 and
// levelLen at the level. A level made by reducing level 0 by a whole
// number n has a size of l0Len/n rounded either way, and maps by exactly
// n: its pixels line up with level 0's (measured on CMU-1.svs, whose 8228
// rows are 32914/4 rounded down; BIF and MRXS place their tiles at 2^i).
// Any other level maps by its size over level 0's, so the whole slide
// still lands on the whole level. A reader's Downsample is only a
// fallback: most readers derive it from the widths alone.
func levelFactor(l0Len, levelLen int, ds float64) axisFactor {
	if l0Len <= 0 || levelLen <= 0 {
		if !(ds > 0) {
			ds = 1
		}
		return axisFactor{ds: ds}
	}
	n := int(math.Round(float64(l0Len) / float64(levelLen)))
	if d := l0Len - levelLen*n; n >= 1 && d < n && -d < n {
		return axisFactor{num: n, den: 1}
	}
	return axisFactor{num: l0Len, den: levelLen}
}

// value is the factor as a number.
func (f axisFactor) value() float64 {
	if f.den == 0 {
		return f.ds
	}
	return float64(f.num) / float64(f.den)
}

// at is where L0 coordinate x lands on the level, decoded es to one.
// Multiplying first keeps it exact where the true value is an integer.
func (f axisFactor) at(x, es int) float64 {
	if f.den == 0 {
		return float64(x) / (f.ds * float64(es))
	}
	return float64(x) * float64(f.den) / (float64(f.num) * float64(es))
}

// levelFactors is a level's factors along x and y.
func levelFactors(l0, level Level) (fx, fy axisFactor) {
	return levelFactor(l0.Size.W, level.Size.W, level.Downsample), levelFactor(l0.Size.H, level.Size.H, level.Downsample)
}

// regionAxis maps one axis of an output onto the level it reads (#211):
// the region's L0 span [l0Min, l0Max), on a level-0 axis l0Len long, read
// from a level levelLen long at factor f, decoded es to one (the codec
// scale), onto out pixels. It returns the mapping and the effective-level
// pixel of the mapping's source index 0.
//
// The source is the effective-level pixels the region covers: from the
// one holding its first L0 pixel to the one holding its last, the first
// one's fraction left out being the Offset. A pixel covered by less than a
// millionth is left out, and a region inside the slide never reaches past
// the level's last pixel (a level rounded down covers a little less than
// the slide). A region past the slide's edge keeps its outside pixels,
// which read as background. At level 0 with no codec scale the mapping is
// resample.FullAxis of the region, so every kernel gives exactly
// resample.ImageInto of ReadRegion(region).
func regionAxis(l0Min, l0Max, l0Len, levelLen int, f axisFactor, es, out int) (resample.Axis, int) {
	const eps = 1e-6
	x0, x1 := f.at(l0Min, es), f.at(l0Max, es)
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

// reaching is the outputs [r0, r1) within [d0, d1) of a whose kernel
// windows reach the source range [lo, hi): the level's pixels. The other
// outputs read only background beyond the level, and every kernel gives
// background for a uniform background (its weights sum to one), so they
// needn't be read or resampled. Windows move forward with the output
// position, so each end is a binary search.
func reaching(a resample.Axis, k resample.Kernel, d0, d1, lo, hi int) (r0, r1 int, err error) {
	window := func(d int) (int, int) {
		l, h, e := a.Needs(k, d, d+1)
		if e != nil && err == nil {
			err = e
		}
		return l, h
	}
	r0 = d0 + sort.Search(d1-d0, func(i int) bool { _, h := window(d0 + i); return h > lo })
	r1 = d0 + sort.Search(d1-d0, func(i int) bool { l, _ := window(d0 + i); return l >= hi })
	if err != nil {
		return 0, 0, err
	}
	return r0, max(r0, r1), nil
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
// source level from the downsample left between the level and the output,
// the level taken at its factors (levelFactors). Returns 1, 2, 4, or 8 (1
// for codecs that can't scale).
func autoIDCTScale(l0, level Level, l0Rect image.Rectangle, outSize image.Point) int {
	if !scaleCapable(level.Compression) {
		return 1
	}
	fx, fy := levelFactors(l0, level)
	dx := float64(l0Rect.Dx()) / (fx.value() * float64(outSize.X))
	dy := float64(l0Rect.Dy()) / (fy.value() * float64(outSize.Y))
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

// scaledLevel picks the level a scaled read of an L0 rectangle onto out
// reads (#211): the coarsest whose factors (levelFactors) are at most the
// read's downsample on its larger axis. Picking by the reader's Downsample
// instead skipped a level for an exact reduction whenever its size was
// rounded down (4737 / 1184 = 4.0008 > 4). It returns level 0 too, for
// the factors.
func (s *Slide) scaledLevel(imageIdx int, l0Rect image.Rectangle, outSize image.Point) (l0, level Level, err error) {
	dx := float64(l0Rect.Dx()) / float64(outSize.X)
	dy := float64(l0Rect.Dy()) / float64(outSize.Y)
	d := max(dx, dy, 1)
	best := 0
	if p := s.planeByID(imageIdx); p != nil && len(p.Levels) > 0 {
		for i, lv := range p.Levels {
			fx, fy := levelFactors(p.Levels[0], lv)
			if max(fx.value(), fy.value()) <= d {
				best = i
			}
		}
	}
	l0, _ = s.r.Level(imageIdx, 0) // a zero Level if it fails: factors fall back to Downsample
	level, err = s.r.Level(imageIdx, best)
	return l0, level, err
}
