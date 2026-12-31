package resample

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/wsilabs/wsireader/decoder"
)

// Axis maps one axis of an output image onto its source. Output pixel d,
// for d in [0, DstLen), covers source coordinates [Offset + d·Scale,
// Offset + (d+1)·Scale), so its center lies at Offset + (d+0.5)·Scale − 0.5
// in source pixel indexes. The source has SrcLen pixels. At its edges
// each kernel does what ImageInto does at an image's: Nearest and Bilinear
// take the edge pixels, and Lanczos and Box keep the part of their window
// on the source, their weights renormalized. An output centered more than
// half a pixel past the source reads as one centered half a pixel past it.
//
// ImageInto maps the whole source onto the whole output (FullAxis). An
// output made piece by piece, such as in horizontal strips, uses one Axis
// per axis for the whole output and PartInto for each piece. The pieces
// then join into exactly the image a single call would make (#211).
type Axis struct {
	SrcLen, DstLen int
	Offset, Scale  float64
}

// FullAxis is the mapping ImageInto uses: the whole source onto the whole
// output, Offset 0 and Scale SrcLen / DstLen.
func FullAxis(srcLen, dstLen int) Axis {
	return Axis{SrcLen: srcLen, DstLen: dstLen, Scale: float64(srcLen) / float64(dstLen)}
}

// full reports whether a is FullAxis(a.SrcLen, a.DstLen). Nearest and Box
// then place their pixels with ImageInto's exact integer arithmetic, so a
// piece of a whole-image mapping matches ImageInto byte for byte.
func (a Axis) full() bool {
	return a.Offset == 0 && a.Scale == float64(a.SrcLen)/float64(a.DstLen)
}

// integral reports whether every output of a covers whole source pixels:
// a whole-number offset and scale (for a whole-image mapping, a source a
// whole number of times the output). Box then averages whole pixels with
// the integer arithmetic it always has (#200).
func (a Axis) integral() bool {
	if a.full() {
		return a.SrcLen%a.DstLen == 0
	}
	return a.Offset == math.Trunc(a.Offset) && a.Scale == math.Trunc(a.Scale)
}

// area is the source interval [lo, hi) output d covers, within the source,
// and the pixels [i0, i1) it overlaps (#200). An output wholly outside the
// source covers its nearest edge pixel, as Box's spans always have.
func (a Axis) area(d int) (lo, hi float64, i0, i1 int) {
	var x0, x1 float64
	if a.full() {
		// From the exact integer products: one rounding each.
		x0 = float64(int64(d)*int64(a.SrcLen)) / float64(a.DstLen)
		x1 = float64(int64(d+1)*int64(a.SrcLen)) / float64(a.DstLen)
	} else {
		// Rounded products: no platform fuses them (as FMA) with the add.
		x0 = a.Offset + float64(float64(d)*a.Scale)
		x1 = a.Offset + float64(float64(d+1)*a.Scale)
	}
	n := float64(a.SrcLen)
	lo, hi = max(x0, 0), min(x1, n)
	if !(lo < hi) {
		e := 0
		if x0 >= n {
			e = a.SrcLen - 1
		}
		return float64(e), float64(e + 1), e, e + 1
	}
	return lo, hi, int(math.Floor(lo)), min(int(math.Ceil(hi)), a.SrcLen)
}

// areaRows is, for outputs [d0, d1) of a, the pixels each covers and their
// weights: the part of each pixel inside the output's interval, over the
// interval's length, so a pixel on its border counts for the part of it
// that falls inside (#200).
func (a Axis) areaRows(d0, d1 int) []weightRow {
	rows := make([]weightRow, d1-d0)
	for i := range rows {
		lo, hi, i0, i1 := a.area(d0 + i)
		w := make([]float64, i1-i0)
		var sum float64
		for k := range w {
			p := float64(i0 + k)
			w[k] = min(hi, p+1) - max(lo, p)
			sum += w[k]
		}
		for k := range w {
			w[k] /= sum
		}
		rows[i] = weightRow{start: i0, w: w}
	}
	return rows
}

// maxCoord bounds an Axis's lengths, offset and extent (DstLen·Scale), so
// every source position a kernel computes is an exact float64 and fits an
// int. SrcLen·DstLen must fit an int too: a whole-image mapping places
// Nearest and Box pixels with it (Axis.nearest, boxSpan).
const maxCoord = 1 << 50

func (a Axis) check() error {
	if a.SrcLen < 1 || a.DstLen < 1 {
		return fmt.Errorf("resample: axis lengths must be positive (source %d, output %d)", a.SrcLen, a.DstLen)
	}
	if !(a.Scale > 0) || math.IsInf(a.Scale, 0) || math.IsNaN(a.Offset) || math.IsInf(a.Offset, 0) {
		return fmt.Errorf("resample: axis needs a finite positive scale and a finite offset (scale %v, offset %v)", a.Scale, a.Offset)
	}
	if a.SrcLen > maxCoord || a.DstLen > maxCoord || a.SrcLen > math.MaxInt/a.DstLen ||
		math.Abs(a.Offset) > maxCoord || a.Scale*float64(a.DstLen) > maxCoord {
		return fmt.Errorf("resample: axis too large (source %d, output %d, offset %v, scale %v; at most 2^50 pixels, and source × output within an int)", a.SrcLen, a.DstLen, a.Offset, a.Scale)
	}
	return nil
}

// Needs returns the source range [lo, hi) that output pixels [d0, d1) of
// a read with kernel k read, within [0, SrcLen). A caller resampling those
// outputs with PartInto passes a source that holds at least that range,
// or a Part.Background for the pixels it doesn't hold.
func (a Axis) Needs(k Kernel, d0, d1 int) (lo, hi int, err error) {
	if err := a.check(); err != nil {
		return 0, 0, err
	}
	if d0 < 0 || d1 > a.DstLen || d0 >= d1 {
		return 0, 0, fmt.Errorf("resample: output range [%d, %d) not within [0, %d)", d0, d1, a.DstLen)
	}
	return a.hull(k, d0, d1)
}

// hull is the source range outputs [d0, d1) read, without building their
// table: both ends of an output's window never decrease as the output
// moves on, so it runs from the first one's start to the last one's end.
func (a Axis) hull(k Kernel, d0, d1 int) (lo, hi int, err error) {
	if lo, _, err = a.window(k, d0); err != nil {
		return 0, 0, err
	}
	_, hi, err = a.window(k, d1-1)
	return lo, hi, err
}

// window is the source range [lo, hi) output d reads with kernel k: the
// span table records for it.
func (a Axis) window(k Kernel, d int) (lo, hi int, err error) {
	switch k {
	case Nearest:
		s := a.nearest(d)
		return s, s + 1, nil
	case Bilinear:
		s0, s1, _ := a.bilinear(d)
		return s0, s1 + 1, nil // s1 is s0 or the pixel after it
	case Box:
		if a.integral() {
			s0, s1 := a.box(d)
			return s0, s1, nil
		}
		_, _, i0, i1 := a.area(d)
		return i0, i1, nil
	case Lanczos:
		_, i0, i1 := a.lanczosWindow(d, a.lanczosSupport())
		return i0, i1 + 1, nil
	}
	return 0, 0, fmt.Errorf("resample: unknown kernel %d", k)
}

// weights counts the weights a weighted table (Lanczos, or Box by area)
// keeps for outputs [d0, d1), stopping once the count passes limit, and how
// many of them weigh source pixels outside [lo, hi).
func (a Axis) weights(k Kernel, d0, d1, lo, hi, limit int) (n, outside int) {
	for d := d0; d < d1 && n <= limit; d++ {
		i0, i1, _ := a.window(k, d)
		n += i1 - i0
		outside += i1 - i0 - max(0, min(i1, hi)-max(i0, lo))
	}
	return n, outside
}

// Part places a piece of an output and the source pixels it reads within
// the whole: dst holds output pixels from (DstX, DstY) on, and src holds
// source pixels from (SrcX, SrcY) on, in X's and Y's coordinates.
//
// Background, when set, is one pixel in src's format that every source
// pixel outside src reads as. src then holds only the pixels there are,
// such as the part of a slide a region covers, and the piece may read
// past it on any side. The output is exactly what a source padded with
// that pixel gives, without the padding being made. Without Background,
// src must hold every pixel the piece reads (Axis.Needs).
type Part struct {
	X, Y       Axis
	SrcX, SrcY int
	DstX, DstY int
	Background []byte
}

// With a Background, a piece's kernel windows are bounded by its mapping,
// not by src. These keep their tables in memory and their time in hand:
// Lanczos keeps a weight per window pixel, and to give exactly what a
// padded source gives it adds the background one weight at a time, in
// both passes; Box sums each span in 64 bits.
const (
	maxBackgroundWeights = 1 << 25 // Lanczos weights for a piece's two axes: 256 MiB
	maxBackgroundWork    = 1 << 26 // Lanczos multiply-adds of background per piece, per sample: under a second
	maxBoxArea           = 1 << 46 // source pixels in one box; × 65,535 fits 64 bits
)

// PartInto resamples the piece of the output that dst holds, as Part p
// places it, from src. src must hold every source pixel those outputs read
// (Axis.Needs), or p must give a Background; it may hold more. src and dst
// share a format, as for ImageInto.
func PartInto(src, dst *decoder.Image, k Kernel, p Part) error {
	return partInto(src, dst, k, p, nil)
}

// PartIntoContext is PartInto that stops early when ctx is done, as
// ImageIntoContext does.
func PartIntoContext(ctx context.Context, src, dst *decoder.Image, k Kernel, p Part) error {
	return partInto(src, dst, k, p, ctx.Err)
}

// errNotHeld is returned when src lacks source pixels the piece reads.
var errNotHeld = errors.New("resample: source piece doesn't hold the pixels the output piece reads")

// axisTable is one axis of a piece, resolved for kernel k: for each output
// position of the piece, where it reads in the source. table builds it in
// Axis coordinates; shift then makes every index relative to the source
// piece (the Part's SrcX or SrcY taken off).
type axisTable struct {
	lo, hi int // source range [lo, hi) the whole piece reads

	idx []int     // Nearest: the pixel; Bilinear: the first of two; Box: span start
	end []int     // Bilinear: the second pixel; Box: span end (exclusive)
	w   []float64 // Bilinear: the second pixel's weight

	rows []weightRow // Lanczos
}

// table resolves outputs [d0, d1) of a for kernel k, in Axis coordinates.
func (a Axis) table(k Kernel, d0, d1 int, byArea bool) (axisTable, error) {
	n := d1 - d0
	t := axisTable{lo: a.SrcLen, hi: 0}
	span := func(s0, s1 int) {
		t.lo = min(t.lo, s0)
		t.hi = max(t.hi, s1)
	}
	switch k {
	case Nearest:
		t.idx = make([]int, n)
		for i := range t.idx {
			s := a.nearest(d0 + i)
			t.idx[i] = s
			span(s, s+1)
		}
	case Bilinear:
		t.idx, t.end, t.w = make([]int, n), make([]int, n), make([]float64, n)
		for i := range t.idx {
			s0, s1, w := a.bilinear(d0 + i)
			t.idx[i], t.end[i], t.w[i] = s0, s1, w
			span(min(s0, s1), max(s0, s1)+1)
		}
	case Box:
		if byArea {
			t.rows = a.areaRows(d0, d1)
			for _, r := range t.rows {
				span(r.start, r.start+len(r.w))
			}
			break
		}
		t.idx, t.end = make([]int, n), make([]int, n)
		for i := range t.idx {
			s0, s1 := a.box(d0 + i)
			t.idx[i], t.end[i] = s0, s1
			span(s0, s1)
		}
	case Lanczos:
		t.rows = a.lanczosRows(d0, d1)
		for _, r := range t.rows {
			span(r.start, r.start+len(r.w))
		}
	default:
		return axisTable{}, fmt.Errorf("resample: unknown kernel %d", k)
	}
	return t, nil
}

// shift makes the table's indexes relative to a source piece starting at
// from.
func (t *axisTable) shift(from int) {
	if from == 0 {
		return
	}
	t.lo -= from
	t.hi -= from
	for i := range t.idx {
		t.idx[i] -= from
	}
	for i := range t.end {
		t.end[i] -= from
	}
	for i := range t.rows {
		t.rows[i].start -= from
	}
}

// nearest is the source pixel output d copies: ⌊d·SrcLen/DstLen⌋ for a
// whole-image mapping, exactly as ImageInto has always picked it, else
// ⌊Offset + d·Scale⌋.
func (a Axis) nearest(d int) int {
	var s int
	if a.full() {
		s = d * a.SrcLen / a.DstLen
	} else {
		s = int(math.Floor(a.Offset + float64(float64(d)*a.Scale))) // rounded product: no platform fuses it (as FMA) with the add
	}
	return min(max(s, 0), a.SrcLen-1)
}

// bilinear is output d's two source pixels and the second one's weight.
// The coordinate is clamped to the first pixel (#77); at the last pixel
// both are the last, weighted as ImageInto always has. Only an offset
// mapping can place a coordinate past the last pixel; it takes the last.
func (a Axis) bilinear(d int) (s0, s1 int, w float64) {
	f := (float64(d)+0.5)*a.Scale - 0.5
	if a.Offset != 0 {
		f += a.Offset
	}
	f = max(f, 0)
	s0 = int(f)
	if s0 > a.SrcLen-1 {
		return a.SrcLen - 1, a.SrcLen - 1, 0
	}
	return s0, min(s0+1, a.SrcLen-1), f - float64(s0)
}

// box is the source range [s0, s1) output d averages: boxSpan's exact
// integer span for a whole-image mapping, else [⌊Offset + d·Scale⌋,
// ⌊Offset + (d+1)·Scale⌋), at least one pixel, within the source.
func (a Axis) box(d int) (s0, s1 int) {
	if a.full() {
		return boxSpan(d, a.SrcLen, a.DstLen)
	}
	// Rounding each product keeps every platform's spans the same: arm64
	// would otherwise fuse it with the add (FMA).
	s0 = int(math.Floor(a.Offset + float64(float64(d)*a.Scale)))
	s1 = int(math.Floor(a.Offset + float64(float64(d+1)*a.Scale)))
	s0 = min(max(s0, 0), a.SrcLen-1)
	s1 = min(max(s1, s0+1), a.SrcLen)
	return s0, s1
}

// resolved is a Part resolved for one kernel and one pair of images: both
// axes' tables, relative to src, and the background pixel the piece reads
// outside src (nil when src holds everything it reads).
type resolved struct {
	x, y axisTable
	bg   []byte
}

// resolve checks p against src and dst and builds both axes' tables. What
// the piece reads is checked first (Axis.hull), so a source that doesn't
// hold it is refused before any table is made.
func resolve(src, dst *decoder.Image, k Kernel, p Part) (resolved, error) {
	if err := p.X.check(); err != nil {
		return resolved{}, err
	}
	if err := p.Y.check(); err != nil {
		return resolved{}, err
	}
	x0, x1, y0, y1 := p.DstX, p.DstX+dst.Width, p.DstY, p.DstY+dst.Height
	if x0 < 0 || y0 < 0 || x1 > p.X.DstLen || y1 > p.Y.DstLen {
		return resolved{}, fmt.Errorf("resample: output piece %d×%d at (%d, %d) not within %d×%d",
			dst.Width, dst.Height, p.DstX, p.DstY, p.X.DstLen, p.Y.DstLen)
	}
	if p.Background != nil && len(p.Background) != src.Format.BytesPerPixel() {
		return resolved{}, fmt.Errorf("resample: background is %d bytes, a %v pixel %d", len(p.Background), src.Format, src.Format.BytesPerPixel())
	}
	xlo, xhi, err := p.X.hull(k, x0, x1)
	if err != nil {
		return resolved{}, err
	}
	ylo, yhi, err := p.Y.hull(k, y0, y1)
	if err != nil {
		return resolved{}, err
	}
	// Box averages whole pixels in integers where both axes allow it, and
	// weights each pixel by its part of the output's area otherwise, on both
	// axes (#200).
	byArea := k == Box && !(p.X.integral() && p.Y.integral())
	xHeld := xlo >= p.SrcX && xhi <= p.SrcX+src.Width
	yHeld := ylo >= p.SrcY && yhi <= p.SrcY+src.Height
	var bg []byte
	switch {
	case xHeld && yHeld:
	case p.Background == nil && !xHeld:
		return resolved{}, fmt.Errorf("%w: it reads [%d, %d), the source piece holds [%d, %d)", errNotHeld, xlo, xhi, p.SrcX, p.SrcX+src.Width)
	case p.Background == nil:
		return resolved{}, fmt.Errorf("%w: it reads [%d, %d), the source piece holds [%d, %d)", errNotHeld, ylo, yhi, p.SrcY, p.SrcY+src.Height)
	default:
		if err := backgroundFits(k, byArea, p, src, dst, x0, x1, y0, y1, ylo, yhi); err != nil {
			return resolved{}, err
		}
		bg = p.Background
	}
	x, err := p.X.table(k, x0, x1, byArea)
	if err != nil {
		return resolved{}, err
	}
	y, err := p.Y.table(k, y0, y1, byArea)
	if err != nil {
		return resolved{}, err
	}
	x.shift(p.SrcX)
	y.shift(p.SrcY)
	return resolved{x: x, y: y, bg: bg}, nil
}

// backgroundFits refuses a piece read partly past its source whose tables
// wouldn't fit in memory (maxBackgroundWeights, maxBoxArea), or whose
// weighted passes (Lanczos, Box by area) would spend too long on the
// background (maxBackgroundWork): its windows are bounded only by its
// mapping. The piece reads source rows [ylo, yhi).
func backgroundFits(k Kernel, byArea bool, p Part, src, dst *decoder.Image, x0, x1, y0, y1, ylo, yhi int) error {
	switch {
	case k == Lanczos || byArea:
		nx, bx := p.X.weights(k, x0, x1, p.SrcX, p.SrcX+src.Width, maxBackgroundWeights)
		ny, by := 0, 0
		if nx <= maxBackgroundWeights {
			ny, by = p.Y.weights(k, y0, y1, p.SrcY, p.SrcY+src.Height, maxBackgroundWeights-nx)
		}
		if nx+ny > maxBackgroundWeights {
			return fmt.Errorf("resample: kernel windows too large: more than %d weights", maxBackgroundWeights)
		}
		// Each source row src holds takes the horizontal pass, over its
		// columns past src too, and each output column the vertical one,
		// over its rows past src.
		rows := max(0, min(yhi, p.SrcY+src.Height)-max(ylo, p.SrcY))
		if work := bx*rows + by*dst.Width; work > maxBackgroundWork {
			return fmt.Errorf("resample: kernel windows reach too far past the source: %d multiply-adds of background, at most %d", work, maxBackgroundWork)
		}
	case k == Box:
		wx, wy := p.X.widestBox(x0, x1), p.Y.widestBox(y0, y1)
		if wx > maxBoxArea/wy {
			return fmt.Errorf("resample: a box of %d×%d source pixels is too large", wx, wy)
		}
	}
	return nil
}

// widestBox is the most source pixels a Box output of [d0, d1) averages
// along the axis.
func (a Axis) widestBox(d0, d1 int) int {
	w := 1
	for d := d0; d < d1; d++ {
		s0, s1 := a.box(d)
		w = max(w, s1-s0)
	}
	return w
}
