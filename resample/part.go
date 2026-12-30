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
// each kernel does what ImageInto does at an image's: Nearest, Bilinear
// and Box take the edge pixels, and Lanczos keeps the part of its window
// on the source, its weights renormalized. An output centered more than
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

func (a Axis) check() error {
	if a.SrcLen < 1 || a.DstLen < 1 {
		return fmt.Errorf("resample: axis lengths must be positive (source %d, output %d)", a.SrcLen, a.DstLen)
	}
	if !(a.Scale > 0) || math.IsInf(a.Scale, 0) || math.IsNaN(a.Offset) || math.IsInf(a.Offset, 0) {
		return fmt.Errorf("resample: axis needs a finite positive scale and a finite offset (scale %v, offset %v)", a.Scale, a.Offset)
	}
	return nil
}

// Needs returns the source range [lo, hi) that output pixels [d0, d1) of
// a read with kernel k, within [0, SrcLen). A caller resampling those
// outputs with PartInto passes a source that holds at least that range.
func (a Axis) Needs(k Kernel, d0, d1 int) (lo, hi int, err error) {
	if err := a.check(); err != nil {
		return 0, 0, err
	}
	if d0 < 0 || d1 > a.DstLen || d0 >= d1 {
		return 0, 0, fmt.Errorf("resample: output range [%d, %d) not within [0, %d)", d0, d1, a.DstLen)
	}
	t, err := a.table(k, d0, d1)
	if err != nil {
		return 0, 0, err
	}
	return t.lo, t.hi, nil
}

// Part places a piece of an output and the source pixels it reads within
// the whole: dst holds output pixels from (DstX, DstY) on, and src holds
// source pixels from (SrcX, SrcY) on, in X's and Y's coordinates.
type Part struct {
	X, Y       Axis
	SrcX, SrcY int
	DstX, DstY int
}

// PartInto resamples the piece of the output that dst holds, as Part p
// places it, from src. src must hold every source pixel those outputs read
// (Axis.Needs); it may hold more. src and dst share a format, as for
// ImageInto.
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
func (a Axis) table(k Kernel, d0, d1 int) (axisTable, error) {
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
// from and n long, checking the piece holds everything the table reads.
func (t *axisTable) shift(from, n int) error {
	if t.lo < from || t.hi > from+n {
		return fmt.Errorf("%w: it reads [%d, %d), the source piece holds [%d, %d)", errNotHeld, t.lo, t.hi, from, from+n)
	}
	if from == 0 {
		return nil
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
	return nil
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

// resolved is a Part resolved for one kernel and one pair of images.
type resolved struct {
	x, y axisTable
}

// resolve checks p against src and dst and builds both axes' tables.
func resolve(src, dst *decoder.Image, k Kernel, p Part) (resolved, error) {
	if err := p.X.check(); err != nil {
		return resolved{}, err
	}
	if err := p.Y.check(); err != nil {
		return resolved{}, err
	}
	if p.DstX < 0 || p.DstY < 0 || p.DstX+dst.Width > p.X.DstLen || p.DstY+dst.Height > p.Y.DstLen {
		return resolved{}, fmt.Errorf("resample: output piece %d×%d at (%d, %d) not within %d×%d",
			dst.Width, dst.Height, p.DstX, p.DstY, p.X.DstLen, p.Y.DstLen)
	}
	x, err := p.X.table(k, p.DstX, p.DstX+dst.Width)
	if err != nil {
		return resolved{}, err
	}
	y, err := p.Y.table(k, p.DstY, p.DstY+dst.Height)
	if err != nil {
		return resolved{}, err
	}
	if err := x.shift(p.SrcX, src.Width); err != nil {
		return resolved{}, err
	}
	if err := y.shift(p.SrcY, src.Height); err != nil {
		return resolved{}, err
	}
	return resolved{x: x, y: y}, nil
}
