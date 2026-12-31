package wsireader

import (
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/resample"
)

// DecodeOption configures a Level.DecodedTile / DecodedTileInto /
// ReadRegion or Plane.ReadRegionScaled call. See WithFormat, WithScale,
// WithResampleKernel.
type DecodeOption func(*decodeConfig)

// decodeConfig is the resolved option set. Defaults: the source's native
// pixel format (Plane.Format; RGB8 for associated images), scale=1,
// kernel=Lanczos.
type decodeConfig struct {
	format decoder.PixelFormat // never zero after newDecodeConfig
	scale  int
	kernel resample.Kernel
	srgb   bool // WithSRGB
}

// applyDecodeOptions applies opts over the defaults. The format is left as
// given: zero when WithFormat is absent. For the options that don't depend
// on the source (scale, kernel, WithSRGB).
func applyDecodeOptions(opts []DecodeOption) decodeConfig {
	c := decodeConfig{
		scale:  1,
		kernel: resample.Lanczos,
	}
	for _, o := range opts {
		o(&c)
	}
	return c
}

// newDecodeConfig resolves opts for a read of a source whose native format
// is native: the zero format becomes native. It doesn't check that the
// source can produce the format; checkRead does.
func newDecodeConfig(opts []DecodeOption, native decoder.PixelFormat) decodeConfig {
	c := applyDecodeOptions(opts)
	c.format = decoder.Resolve(c.format, native)
	return c
}

// planeFormat is the native pixel format of the plane with internal image
// id image (Plane.Format), or RGB8 when the slide has no such plane (a
// test Slide whose reader reports no navigation).
func (s *Slide) planeFormat(image int) decoder.PixelFormat {
	if p := s.planeByID(image); p != nil {
		return p.Format()
	}
	return decoder.RGB8
}

// readConfig resolves opts for a read of plane image.
func (s *Slide) readConfig(image int, opts []DecodeOption) decodeConfig {
	return newDecodeConfig(opts, s.planeFormat(image))
}

// resolveFormat is the format a read of a source whose native format is
// native returns when f is asked for (decoder.ResolveFrom), wrapped like
// the other read errors.
func resolveFormat(f, native decoder.PixelFormat) (decoder.PixelFormat, error) {
	r, err := decoder.ResolveFrom(f, native)
	if err != nil {
		return decoder.PixelFormat{}, fmt.Errorf("wsireader: %w", err)
	}
	return r, nil
}

// ResolveFormat returns the pixel format a read of this plane returns when
// f is asked for (WithFormat, or an Into destination's Format): the
// plane's native format (Format) for the zero value, or f when the native
// format converts to it without loss (decoder.CanConvert: a Gray8 plane
// reads as Gray8, RGB8 or RGBA8; a Gray16 plane as Gray16 or RGB16; an
// RGB8 plane as RGB8 or RGBA8). Any other format, 16 bits to 8 included,
// fails with an error wrapping decoder.ErrUnsupportedPixelFormat, as the
// read would.
func (p *Plane) ResolveFormat(f decoder.PixelFormat) (decoder.PixelFormat, error) {
	return resolveFormat(f, p.Format())
}

// checkRead fails a read of plane image before decoding when its options
// can't be honored: a pixel format the plane can't produce (an error
// wrapping decoder.ErrUnsupportedPixelFormat; see Plane.ResolveFormat), or
// WithSRGB that can't be applied (see Slide.CheckSRGB). WithSRGB is a
// no-op on a single-sample plane, so it isn't checked there.
func (s *Slide) checkRead(image int, opts []DecodeOption) error {
	cfg := applyDecodeOptions(opts)
	native := s.planeFormat(image)
	if _, err := resolveFormat(cfg.format, native); err != nil {
		return err
	}
	if !cfg.srgb || !srgbApplies(native) {
		return nil
	}
	return s.CheckSRGB()
}

// prepareInto readies a caller's Into destination before a read of a plane
// whose native format is native and returns the options to read with. The
// destination's Format and WithFormat must agree (#69): with neither set,
// the plane's native format; with one set, that one; with both set and
// different, ErrFormatMismatch. The agreed format is written to dst.Format
// and appended to the options, so every codec writes the destination's
// layout (the JPEG codec used to follow WithFormat alone and pack RGB into
// an RGBA destination). ColorManaged is cleared. A format the plane can't
// produce fails with an error wrapping decoder.ErrUnsupportedPixelFormat.
// A nil dst is left to the read to reject.
func prepareInto(dst *decoder.Image, native decoder.PixelFormat, opts []DecodeOption) ([]DecodeOption, error) {
	if dst == nil {
		return opts, nil
	}
	dst.ColorManaged = false
	req := requestedFormat(opts)
	// A format the plane can't produce is the more useful error, so check
	// each given format before checking that they agree.
	for _, f := range []decoder.PixelFormat{req, dst.Format} {
		if f.IsZero() {
			continue
		}
		if _, err := resolveFormat(f, native); err != nil {
			return nil, err
		}
	}
	f := dst.Format
	switch {
	case f.IsZero():
		f = req
	case !req.IsZero() && req != f:
		return nil, fmt.Errorf("%w: WithFormat(%v), destination %v", ErrFormatMismatch, req, f)
	}
	f = decoder.Resolve(f, native) // zero → native; both checked above
	dst.Format = f
	return append(opts[:len(opts):len(opts)], WithFormat(f)), nil
}

// requestedFormat is the WithFormat the options carry, zero when none.
func requestedFormat(opts []DecodeOption) decoder.PixelFormat {
	return applyDecodeOptions(opts).format
}

// WithFormat sets the requested output pixel format. The default, and the
// zero PixelFormat, is the plane's native format (Plane.Format):
// decoder.RGB8 (3 bytes per pixel, alpha-free) for a brightfield plane,
// decoder.Gray8 for an 8-bit fluorescence channel, decoder.Gray16
// (little-endian) for a 16-bit one. A plane also reads in any format its
// native format widens to without loss (gray replicated, opaque alpha; see
// Plane.ResolveFormat): RGBA8 from RGB8, RGB8 or RGBA8 from Gray8, RGB16
// from Gray16. Any other format, 16 bits to 8 included, fails the read
// with an error wrapping decoder.ErrUnsupportedPixelFormat. Associated
// images are RGB8.
//
// For a read into a caller's image (the Into methods), the destination's
// Format decides when WithFormat isn't given, and a WithFormat that differs
// from it fails with ErrFormatMismatch.
func WithFormat(f decoder.PixelFormat) DecodeOption {
	return func(c *decodeConfig) { c.format = f }
}

// WithScale sets the in-codec downscale factor, decoding to
// ceil(dim/scale). Valid values: 1, 2, 4, 8. Honored by jpeg (IDCT
// fast-scale), jpeg2000 (cp_reduce) and htj2k (restrict_input_resolution);
// other codecs return ErrUnsupportedScale for scale != 1.
func WithScale(s int) DecodeOption {
	return func(c *decodeConfig) { c.scale = s }
}

// WithResampleKernel chooses the resample kernel for ReadRegionScaled.
// Has no effect on ReadRegion (no resampling step).
//
//	resample.Lanczos  — best perceptual quality (default)
//	resample.Box      — the exact area average; fastest at whole-number ratios
//	resample.Bilinear — fast, decent quality
//	resample.Nearest  — fastest, ugly under downsampling
func WithResampleKernel(k resample.Kernel) DecodeOption {
	return func(c *decodeConfig) { c.kernel = k }
}
