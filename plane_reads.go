package wsireader

import (
	"github.com/wsilabs/wsireader/decoder"
)

// This file holds the cross-level receiver-method read API on *Plane. Each
// method delegates to the owning Slide with the plane's internal image id,
// which the Slide sets when it builds its navigation. A *Plane obtained via
// navigation (Slide.Default, Pyramid.Plane) carries its back-reference;
// calling these on a Plane constructed outside a Slide (slide == nil)
// panics, by design.

// BestLevelForDownsample returns the *Level whose Downsample factor is
// the largest value ≤ the requested downsample (openslide semantics).
// Returns level 0 when every level is finer than requested.
func (p *Plane) BestLevelForDownsample(downsample float64) *Level {
	idx := p.slide.imageBestLevelForDownsample(p.id, downsample)
	if idx < 0 || idx >= len(p.Levels) {
		return nil
	}
	return &p.Levels[idx]
}

// ReadRegionScaled reads an L0-coord rectangle within this plane and
// resamples it to out, sourcing from the best level for the downsample.
// It is the image ScaledStrips makes of the same rectangle. On a reduced
// level the rectangle's edges can fall inside level pixels, and it is
// sampled where they fall (#211): a level whose size is level 0's divided
// by a whole number n, rounded, maps by exactly n, and any other by its
// size over level 0's. A level small enough to fit several whole numbers
// takes the next finer level's times the step between them. The level
// read is chosen by the same factors, not by Downsample, so it can differ
// from BestLevelForDownsample's either way. Parts of src outside the slide
// read as background, and only the slide's pixels are read and held,
// however far past it src reaches; src more than 2^50 pixels from the
// slide is an error. An out more than 64 times src on an axis (64 output
// pixels per level-0 pixel) is refused with an error matching
// decoder.ErrUnsupportedScale.
// WithFormat and WithResampleKernel apply; WithScale is ignored, because
// the output size is fixed by out and the codec-domain scale is chosen
// automatically.
func (p *Plane) ReadRegionScaled(src Region, out Size, opts ...DecodeOption) (*decoder.Image, error) {
	if err := p.slide.checkRead(p.id, opts); err != nil {
		return nil, err
	}
	img, err := p.slide.imageReadRegionScaled(p.id, src, out, opts...)
	if err == nil {
		err = p.slide.finishSRGB(p.id, img, opts)
	}
	return img, err
}

// ReadRegionScaledInto fills the caller-provided dst with the resampled
// L0-coord rectangle within this plane. As with ReadRegionScaled,
// WithScale is ignored.
func (p *Plane) ReadRegionScaledInto(src Region, dst *decoder.Image, opts ...DecodeOption) error {
	opts, err := prepareInto(dst, p.Format(), opts)
	if err != nil {
		return err
	}
	if err := p.slide.checkRead(p.id, opts); err != nil {
		return err
	}
	err = p.slide.imageReadRegionScaledInto(p.id, src, dst, opts...)
	if err == nil {
		err = p.slide.finishSRGB(p.id, dst, opts)
	}
	return err
}

// ScaledStrips returns a scaled-strip iterator over this plane's L0
// rectangle: horizontal strips of stripHeight rows of src scaled to out,
// in the plane's native format (Format). See StripIterator for the
// iteration API; the caller must Close the returned iterator, which
// stops its decode workers. Slide.Close closes any iterator still open.
//
// The strips join into exactly the image one resample of src makes, so
// stripHeight changes only how it is cut, never its pixels (#211). That
// image is the one ReadRegionScaled returns for the same kernel, read from
// the same level, with the same handling of src past the slide. From
// level 0 without codec scaling (WithStripIDCTScale(1)), it is
// resample.ImageInto of the region's ReadRegion pixels. As there, an out
// more than 64 times src on an axis is refused: Next returns an error
// matching decoder.ErrUnsupportedScale.
func (p *Plane) ScaledStrips(src Region, out Size, stripHeight int, opts ...StripOption) *StripIterator {
	return p.slide.imageScaledStrips(p.id, src, out, stripHeight, opts...)
}
