package wsireader

import (
	"fmt"
	"image"
	"math"
	"sort"

	"github.com/wsilabs/wsireader/decoder"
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
// fallback: most readers derive it from the widths alone. A level
// smaller than its own factor fits several whole numbers; planeFactors
// settles those from the levels before it.
func levelFactor(l0Len, levelLen int, ds float64) axisFactor {
	if l0Len <= 0 || levelLen <= 0 {
		if !(ds > 0) {
			ds = 1
		}
		return axisFactor{ds: ds}
	}
	if n := int(math.Round(float64(l0Len) / float64(levelLen))); fits(l0Len, levelLen, n) {
		return axisFactor{num: n, den: 1}
	}
	return axisFactor{num: l0Len, den: levelLen}
}

// fits reports whether length is whole/n rounded down or up, for n ≥ 1.
func fits(whole, length, n int) bool {
	d := whole - length*n
	return n >= 1 && d < n && -d < n
}

// planeFactors are the factors of a plane's levels along x and y (#211).
// A level smaller than its own factor is whole/n rounded either way for
// more than one n: CMU-1.tiff's 179-pixel level 8 is 46000/256 rounded
// down and 46000/257 rounded up, and rounding the size ratio picks 257.
// Pyramids are made by reducing each level from the one before, so a
// level takes the next finer level's whole number times the whole-number
// step between the two, when that fits its size; else levelFactor.
func planeFactors(levels []Level) (fx, fy []axisFactor) {
	fx, fy = make([]axisFactor, len(levels)), make([]axisFactor, len(levels))
	var sx, sy int // the step each axis took to the level before
	for i, lv := range levels {
		if i == 0 {
			fx[0], fy[0] = levelFactors(lv, lv)
			continue
		}
		l0, prev := levels[0].Size, levels[i-1].Size
		fx[i], sx = chainedFactor(fx[i-1], sx, prev.W, l0.W, lv.Size.W, lv.Downsample)
		fy[i], sy = chainedFactor(fy[i-1], sy, prev.H, l0.H, lv.Size.H, lv.Downsample)
	}
	return fx, fy
}

// chainedFactor is a level's factor along an axis l0Len long at level 0
// and levelLen at the level, the next finer level being prevLen long at
// factor prev, reached by step prevStep (0 if none), and the step it
// takes (planeFactors). A level smaller than the step fits several steps
// (1 is 2/2 and 2/3 rounded); it keeps the step before it when that
// fits, as a pyramid reduces every level alike. When prev is a whole
// number p and the level is prevLen/m rounded, the level is l0Len/(p·m)
// rounded too: l0Len − levelLen·p·m = (l0Len − prevLen·p) + p·(prevLen −
// levelLen·m), at most (p − 1) + p·(m − 1) = p·m − 1 either way.
func chainedFactor(prev axisFactor, prevStep, prevLen, l0Len, levelLen int, ds float64) (axisFactor, int) {
	if prev.den == 1 && prevLen > 0 && levelLen > 0 {
		m := int(math.Round(float64(prevLen) / float64(levelLen)))
		if prevStep > 0 && fits(prevLen, levelLen, prevStep) {
			m = prevStep
		}
		if fits(prevLen, levelLen, m) {
			return axisFactor{num: prev.num * m, den: 1}, m
		}
	}
	return levelFactor(l0Len, levelLen, ds), 0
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
// millionth is left out. A level rounded down covers a little less than
// the slide: a region inside the slide never reaches past the level's last
// pixel, and one starting on the slide past the level starts at that
// pixel, which the outputs there read (the Axis clamps them to it). A
// region past the slide's edge keeps its outside pixels, which read as
// background; at a level rounded down, so do the level-0 lines past the
// level's last pixel in such a region (the level ends at n times its
// size), so only a region wholly on the slide reads them as that pixel.
// At level 0 with no codec scale the mapping is resample.FullAxis of the
// region, so every kernel gives exactly resample.ImageInto of
// ReadRegion(region). A region too far from the slide for an Axis (2^50
// pixels) is an error, as is an output more than maxEnlargement times the
// region.
func regionAxis(l0Min, l0Max, l0Len, levelLen int, f axisFactor, es, out int) (resample.Axis, int, error) {
	const eps = 1e-6
	if l0Min < -maxRegionCoord || l0Min > maxRegionCoord || l0Max < -maxRegionCoord || l0Max > maxRegionCoord {
		return resample.Axis{}, 0, fmt.Errorf("region [%d, %d) out of range (at most 2^50 pixels from the slide)", l0Min, l0Max)
	}
	if n := l0Max - l0Min; n > 0 && int64(out) > int64(n)*maxEnlargement {
		return resample.Axis{}, 0, enlargementError{out: out, region: n}
	}
	x0, x1 := f.at(l0Min, es), f.at(l0Max, es)
	base := int(math.Floor(x0 + eps))
	end := int(math.Ceil(x1 - eps))
	levelEnd := (levelLen + es - 1) / es
	if l0Min < l0Len {
		base = min(base, levelEnd-1)
	}
	if l0Max <= l0Len {
		end = min(end, levelEnd)
	}
	end = max(end, base+1)
	return resample.Axis{
		SrcLen: end - base,
		DstLen: out,
		Offset: x0 - float64(base),
		Scale:  (x1 - x0) / float64(out),
	}, base, nil
}

// maxRegionCoord bounds the L0 coordinates of a scaled read's region, so
// its mapping fits a resample.Axis.
const maxRegionCoord = 1 << 50

// maxEnlargement bounds the output pixels per level-0 pixel of a scaled
// read, on each axis. Real reads stay far below it: OpenScope's snapshots
// enlarge at most its 2× zoom times the display's pixel density (4× at
// 200%), and wsitools never enlarges. The kernels are right past it too;
// the bound only refuses what no real read asks for.
const maxEnlargement = 64

// enlargementError is a scaled read's output more than maxEnlargement
// times its region on an axis. It matches decoder.ErrUnsupportedScale.
type enlargementError struct{ out, region int }

func (e enlargementError) Error() string {
	return fmt.Sprintf("%d output pixels for %d level-0 pixels: scaled reads enlarge at most %d×", e.out, e.region, maxEnlargement)
}

func (e enlargementError) Is(target error) bool { return target == decoder.ErrUnsupportedScale }

// checkKernel is resample's refusal of an unknown kernel, for a read that
// copies its pixels at scale 1 rather than resampling them.
func checkKernel(k resample.Kernel) error {
	_, _, err := resample.FullAxis(1, 1).Needs(k, 0, 1)
	return err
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
// the level taken at its factors (planeFactors). Returns 1, 2, 4, or 8 (1
// for codecs that can't scale).
func autoIDCTScale(src scaledSource, l0Rect image.Rectangle, outSize image.Point) int {
	if !scaleCapable(src.level.Compression) {
		return 1
	}
	dx := float64(l0Rect.Dx()) / (src.fx.value() * float64(outSize.X))
	dy := float64(l0Rect.Dy()) / (src.fy.value() * float64(outSize.Y))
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

// scaledSource is the level a scaled read reads, level 0, and the level's
// factors (planeFactors).
type scaledSource struct {
	l0, level Level
	fx, fy    axisFactor
}

// scaledLevel picks the level a scaled read of an L0 rectangle onto out
// reads (#211): the coarsest whose factors (planeFactors) are at most the
// read's downsample on its larger axis. Picking by the reader's Downsample
// instead skipped a level for an exact reduction whenever its size was
// rounded down (4737 / 1184 = 4.0008 > 4).
func (s *Slide) scaledLevel(imageIdx int, l0Rect image.Rectangle, outSize image.Point) (scaledSource, error) {
	dx := float64(l0Rect.Dx()) / float64(outSize.X)
	dy := float64(l0Rect.Dy()) / float64(outSize.Y)
	d := max(dx, dy, 1)
	best := 0
	var fx, fy []axisFactor
	if p := s.planeByID(imageIdx); p != nil && len(p.Levels) > 0 {
		fx, fy = planeFactors(p.Levels)
		for i := range p.Levels {
			if max(fx[i].value(), fy[i].value()) <= d {
				best = i
			}
		}
	}
	var src scaledSource
	var err error
	src.l0, _ = s.r.Level(imageIdx, 0) // a zero Level if it fails: factors fall back to Downsample
	if src.level, err = s.r.Level(imageIdx, best); err != nil {
		return scaledSource{}, err
	}
	if best < len(fx) {
		src.fx, src.fy = fx[best], fy[best]
	} else {
		src.fx, src.fy = levelFactors(src.l0, src.level)
	}
	return src, nil
}
