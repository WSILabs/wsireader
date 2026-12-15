package wsireader

import (
	"github.com/wsilabs/wsireader/decoder"
)

// This file holds the v1.0 cross-level receiver-method read API on
// *Pyramid. Each method delegates to the owning Slide using the pyramid's
// Index, which ensurePyramids guarantees is populated. A *Pyramid obtained
// via navigation (Slide.Pyramid, Slide.Pyramids) carries its
// back-reference; calling these on a zero-value Pyramid (slide == nil)
// panics, by design.

// Level returns the i-th level of this pyramid, or ErrLevelOutOfRange if
// i is out of range.
func (p *Pyramid) Level(i int) (*Level, error) {
	p.slide.ensurePyramids()
	if i < 0 || i >= len(p.Levels) {
		return nil, ErrLevelOutOfRange
	}
	return &p.Levels[i], nil
}

// BestLevelForDownsample returns the *Level whose Downsample factor is
// the largest value ≤ the requested downsample (openslide semantics).
// Returns level 0 when every level is finer than requested.
func (p *Pyramid) BestLevelForDownsample(downsample float64) *Level {
	idx := p.slide.imageBestLevelForDownsample(p.Index, downsample)
	if idx < 0 || idx >= len(p.Levels) {
		return nil
	}
	return &p.Levels[idx]
}

// ReadRegionScaled reads an L0-coord rectangle within this pyramid and
// resamples it to out, sourcing from the best pyramid level for the
// downsample. WithFormat and WithResampleKernel apply; WithScale is ignored,
// because the output size is fixed by out and the codec-domain scale is
// chosen automatically.
func (p *Pyramid) ReadRegionScaled(src Region, out Size, opts ...DecodeOption) (*decoder.Image, error) {
	if err := p.slide.checkRead(opts); err != nil {
		return nil, err
	}
	img, err := p.slide.imageReadRegionScaled(p.Index, src, out, opts...)
	if err == nil {
		err = p.slide.finishSRGB(img, opts)
	}
	return img, err
}

// ReadRegionScaledInto fills the caller-provided dst with the resampled
// L0-coord rectangle within this pyramid. As with ReadRegionScaled,
// WithScale is ignored.
func (p *Pyramid) ReadRegionScaledInto(src Region, dst *decoder.Image, opts ...DecodeOption) error {
	if err := prepareInto(dst); err != nil {
		return err
	}
	if err := p.slide.checkRead(opts); err != nil {
		return err
	}
	err := p.slide.imageReadRegionScaledInto(p.Index, src, dst, opts...)
	if err == nil {
		err = p.slide.finishSRGB(dst, opts)
	}
	return err
}

// ScaledStrips returns a scaled-strip iterator over this pyramid's L0
// rectangle. See (*Slide).ScaledStrips for the iteration API; the caller
// must Close the returned iterator.
func (p *Pyramid) ScaledStrips(src Region, out Size, stripHeight int, opts ...StripOption) *StripIterator {
	return p.slide.imageScaledStrips(p.Index, src, out, stripHeight, opts...)
}
