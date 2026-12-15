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

// decodeConfig is the resolved option set. Defaults: the plane's native
// pixel format (RGB8), scale=1, kernel=Lanczos.
type decodeConfig struct {
	format decoder.PixelFormat // never zero: newDecodeConfig resolves it
	scale  int
	kernel resample.Kernel
	srgb   bool // WithSRGB
}

func newDecodeConfig(opts []DecodeOption) decodeConfig {
	c := decodeConfig{
		scale:  1,
		kernel: resample.Lanczos,
	}
	for _, o := range opts {
		o(&c)
	}
	// The zero format is the plane's native format: RGB8 for every plane
	// today (#42 step 0; no reader reports a gray or 16-bit plane yet).
	c.format = decoder.Resolve(c.format, decoder.RGB8)
	return c
}

// checkRead fails a read before decoding when its options can't be
// honored: a pixel format the plane can't produce (an error wrapping
// decoder.ErrUnsupportedPixelFormat; every plane today is RGB8, readable as
// RGB8 or RGBA8), or WithSRGB that can't be applied (see Slide.CheckSRGB).
func (s *Slide) checkRead(opts []DecodeOption) error {
	cfg := newDecodeConfig(opts)
	if _, err := decoder.ResolveRGB8(cfg.format); err != nil {
		return fmt.Errorf("wsireader: %w", err)
	}
	if !cfg.srgb {
		return nil
	}
	return s.CheckSRGB()
}

// prepareInto readies a caller's Into destination before a read and returns
// the options to read with. The destination's Format and WithFormat must
// agree (#69): with neither set, the plane's native format (RGB8); with one
// set, that one; with both set and different, ErrFormatMismatch. The agreed
// format is written to dst.Format and appended to the options, so every
// codec writes the destination's layout (the JPEG codec used to follow
// WithFormat alone and pack RGB into an RGBA destination). ColorManaged is
// cleared. A format the plane can't produce fails with an error wrapping
// decoder.ErrUnsupportedPixelFormat. A nil dst is left to the read to
// reject.
func prepareInto(dst *decoder.Image, opts []DecodeOption) ([]DecodeOption, error) {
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
		if _, err := decoder.ResolveRGB8(f); err != nil {
			return nil, fmt.Errorf("wsireader: %w", err)
		}
	}
	f := dst.Format
	switch {
	case f.IsZero():
		f = req
	case !req.IsZero() && req != f:
		return nil, fmt.Errorf("%w: WithFormat(%v), destination %v", ErrFormatMismatch, req, f)
	}
	f, _ = decoder.ResolveRGB8(f) // zero → the native RGB8; both checked above
	dst.Format = f
	return append(opts[:len(opts):len(opts)], WithFormat(f)), nil
}

// requestedFormat is the WithFormat the options carry, zero when none.
func requestedFormat(opts []DecodeOption) decoder.PixelFormat {
	var c decodeConfig
	for _, o := range opts {
		o(&c)
	}
	return c.format
}

// WithFormat sets the requested output pixel format. The default, and the
// zero PixelFormat, is the plane's native format: decoder.RGB8 (3 bytes per
// pixel, alpha-free) for every plane today. decoder.RGBA8 is also
// universally supported; any other format fails the read with an error
// wrapping decoder.ErrUnsupportedPixelFormat.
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
//	resample.Box      — fast integer-ratio downsampling, sharp
//	resample.Bilinear — fast, decent quality
//	resample.Nearest  — fastest, ugly under downsampling
func WithResampleKernel(k resample.Kernel) DecodeOption {
	return func(c *decodeConfig) { c.kernel = k }
}
