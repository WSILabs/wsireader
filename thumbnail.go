package wsireader

import (
	"fmt"
	"math"

	"github.com/wsilabs/wsireader/decoder"
)

// RenderThumbnail renders the whole plane downscaled to fit bounds,
// preserving aspect ratio, as a freshly-resampled image. A zero (or negative)
// value on either axis of bounds is unconstrained — the output size is
// derived from the other axis and the plane's aspect ratio:
//
//	bounds {W:256, H:256} → largest image fitting inside 256×256 (fit-box)
//	bounds {W:256, H:0}   → width 256, height from aspect (fit-width)
//	bounds {W:0,   H:256} → height 256, width from aspect (fit-height)
//
// It never upscales beyond level 0 (if bounds exceeds L0 the output is L0's
// extent). The thumbnail is RENDERED from the plane's levels (best-level-sourced
// and Lanczos-resampled via ReadRegionScaled, so memory stays bounded for large
// slides) — it is NOT the embedded AssociatedThumbnail / AssociatedOverview;
// use AssociatedImages() for those. For BIF the render is correctly stitched.
// It renders this plane alone, in its native format (Gray8 or Gray16 for a
// fluorescence channel); (*Pyramid).RenderThumbnail renders the channels'
// composite.
//
// Returns an error if bounds constrains neither axis, if level 0 is unavailable,
// or (like ReadRegionScaled) if no decoder is registered for level 0's
// compression. opts pass through to the underlying decode (e.g. WithFormat).
// WithScale is ignored: the output size is fixed by bounds and the codec-domain
// scale is chosen automatically (see ReadRegionScaled). ThumbnailSize reports
// the output size without rendering.
func (p *Plane) RenderThumbnail(bounds Size, opts ...DecodeOption) (*decoder.Image, error) {
	if err := p.slide.checkRead(p.id, opts); err != nil {
		return nil, err
	}
	out, err := p.ThumbnailSize(bounds)
	if err != nil {
		return nil, err
	}
	src := Region{Origin: Point{X: 0, Y: 0}, Size: p.Levels[0].Size}
	img, err := p.slide.imageReadRegionScaled(p.id, src, out, opts...)
	if err == nil {
		err = p.slide.finishSRGB(p.id, img, opts)
	}
	return img, err
}

// ThumbnailSize returns the size RenderThumbnail(bounds) would produce for this
// plane, without decoding anything. It fails exactly where RenderThumbnail's
// sizing fails (bounds constraining neither axis, level 0 unavailable or
// degenerate); decode-time errors (e.g. no registered decoder) are not
// detected.
func (p *Plane) ThumbnailSize(bounds Size) (Size, error) {
	l0, err := p.Level(0)
	if err != nil {
		return Size{}, err
	}
	return thumbnailTargetSize(l0.Size, bounds)
}

// RenderThumbnail renders the pyramid downscaled to fit bounds, at the
// size (*Plane).ThumbnailSize gives its nominal plane (channel 0 at the
// nominal focal plane); see (*Plane).RenderThumbnail for the sizing
// convention.
//
// A brightfield pyramid (one RGB channel) renders that plane: exactly
// (*Plane).RenderThumbnail, opts included. A pyramid of fluorescence
// channels (more than one channel, or a 1-sample nominal plane) renders
// the composite of its channels at the nominal focal plane: RenderComposite
// of the whole level-0 area with DisplayDefaults(NominalFocalPlane) and
// ThumbnailCombine(). That image is RGB8; WithFormat(RGBA8) widens it with opaque
// alpha, and any other format fails with an error wrapping
// decoder.ErrUnsupportedPixelFormat. WithResampleKernel applies to the
// channel reads; WithScale is ignored, and WithSRGB is a no-op (the
// channels' samples are signal, not colors the slide's ICC profile
// describes).
func (p *Pyramid) RenderThumbnail(bounds Size, opts ...DecodeOption) (*decoder.Image, error) {
	pl, err := p.nominalPlane()
	if err != nil {
		return nil, err
	}
	if !p.RendersComposite() {
		return pl.RenderThumbnail(bounds, opts...)
	}
	cfg := applyDecodeOptions(opts)
	f, err := resolveFormat(cfg.format, decoder.RGB8)
	if err != nil {
		return nil, err
	}
	out, err := pl.ThumbnailSize(bounds)
	if err != nil {
		return nil, err
	}
	d, err := p.DisplayDefaults(p.NominalFocalPlane)
	if err != nil {
		return nil, err
	}
	src := Region{Size: pl.Levels[0].Size}
	img, err := p.renderComposite(p.NominalFocalPlane, src, out, d, p.ThumbnailCombine(), cfg.kernel)
	if err != nil {
		return nil, err
	}
	return convertTo(img, f)
}

// ThumbnailCombine is the mode a composite thumbnail combines the channels
// with: CombineAdd for up to 7 channels (each default color then differs,
// and colors blend), CombineMax for more (adding many channels saturates:
// a 22-channel panel added is almost all white).
func (p *Pyramid) ThumbnailCombine() Combine {
	if len(p.Channels) <= len(defaultPalette) {
		return CombineAdd
	}
	return CombineMax
}

// RendersComposite reports whether RenderThumbnail renders the pyramid's
// channels as a composite (DisplayDefaults at the nominal focal plane,
// ThumbnailCombine, RGB8) rather than its nominal plane: when the pyramid has
// several channels, or its one channel is a 1-sample (fluorescence)
// channel. A brightfield pyramid renders its RGB plane.
func (p *Pyramid) RendersComposite() bool {
	pl, err := p.nominalPlane()
	if err != nil {
		return false
	}
	return len(p.Channels) > 1 || pl.Channel.Samples == 1
}

// ThumbnailSize returns the size RenderThumbnail(bounds) would produce for
// this pyramid, without decoding anything: its nominal plane's
// (*Plane).ThumbnailSize, which is also the size of a composite
// thumbnail.
func (p *Pyramid) ThumbnailSize(bounds Size) (Size, error) {
	pl, err := p.nominalPlane()
	if err != nil {
		return Size{}, err
	}
	return pl.ThumbnailSize(bounds)
}

// RenderThumbnail renders the whole slide downscaled to fit bounds: pyramid
// 0's (*Pyramid).RenderThumbnail, which renders s.Default() (channel 0 at
// the nominal focal plane) for brightfield and the channels' composite for
// fluorescence. See (*Plane).RenderThumbnail for the sizing convention.
// For multi-pyramid files (e.g. some OME-TIFF), use s.Pyramid(i) and its
// RenderThumbnail to choose a specific pyramid.
func (s *Slide) RenderThumbnail(bounds Size, opts ...DecodeOption) (*decoder.Image, error) {
	p := s.Default()
	if p == nil {
		return nil, ErrPyramidOutOfRange
	}
	return p.Pyramid().RenderThumbnail(bounds, opts...)
}

// ThumbnailSize returns the size RenderThumbnail(bounds) would produce
// (pyramid 0's (*Pyramid).ThumbnailSize: s.Default()'s size, for a
// composite too), without decoding anything. See (*Plane).ThumbnailSize.
func (s *Slide) ThumbnailSize(bounds Size) (Size, error) {
	p := s.Default()
	if p == nil {
		return Size{}, ErrPyramidOutOfRange
	}
	return p.ThumbnailSize(bounds)
}

// thumbnailTargetSize computes the aspect-preserving output size for fitting an
// l0 (W×H) image into bounds. A zero or negative axis in bounds is
// unconstrained (its scale is ignored). The scale is the most constraining of
// the constrained axes, capped at 1.0 so a thumbnail never upscales past L0.
// Each output axis floors at 1px. Errors if bounds constrains neither axis or
// if l0 is degenerate.
func thumbnailTargetSize(l0, bounds Size) (Size, error) {
	if l0.W <= 0 || l0.H <= 0 {
		return Size{}, fmt.Errorf("wsireader: RenderThumbnail: level 0 has degenerate size %dx%d", l0.W, l0.H)
	}
	if bounds.W <= 0 && bounds.H <= 0 {
		return Size{}, fmt.Errorf("wsireader: RenderThumbnail: bounds must constrain at least one axis (got %dx%d)", bounds.W, bounds.H)
	}
	scale := math.Inf(1)
	if bounds.W > 0 {
		scale = math.Min(scale, float64(bounds.W)/float64(l0.W))
	}
	if bounds.H > 0 {
		scale = math.Min(scale, float64(bounds.H)/float64(l0.H))
	}
	if scale > 1.0 {
		scale = 1.0 // never upscale beyond L0
	}
	w := int(math.Round(float64(l0.W) * scale))
	h := int(math.Round(float64(l0.H) * scale))
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return Size{W: w, H: h}, nil
}
