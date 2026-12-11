package wsireader

import (
	"fmt"
	"sync"

	"github.com/wsilabs/wsireader/decoder"
)

// srgbHook builds an ICC profile -> sRGB transform for 3-byte (rgba false)
// or 4-byte pixels; ok is false when the profile can't be used. It is set
// by internal/color, which links lcms2 and is imported by decoder/all; nil
// means this build has no color management.
var srgbHook func(profile []byte, rgba bool) (apply func(pix []byte, width, height, stride int), free func(), ok bool)

// SetSRGBTransformHook is called by internal/color to register the lcms2
// transform; it is not for general use.
func SetSRGBTransformHook(fn func(profile []byte, rgba bool) (apply func(pix []byte, width, height, stride int), free func(), ok bool)) {
	srgbHook = fn
}

// ColorManagementAvailable reports whether this build can convert pixels
// from a slide's ICC profile to sRGB ([WithSRGB], [Slide.ToSRGB]). It needs
// cgo and lcms2, linked by blank-importing decoder/all; -tags nolcms2 or
// nocgo leaves it out.
func ColorManagementAvailable() bool { return srgbHook != nil }

// srgbTransform is one profile's transform for one pixel format.
type srgbTransform struct {
	apply func(pix []byte, width, height, stride int)
	free  func()
}

// profileColor holds one ICC profile's lazily resolved transforms, [0] RGB
// and [1] RGBA. A nil transform has err saying why.
type profileColor struct {
	profile []byte
	once    [2]sync.Once
	t       [2]*srgbTransform
	err     [2]error
}

// slideColor is a slide's transform cache, keyed by profile content so
// every image whose profile has the same bytes (the slide and, say, a DICOM
// label carrying the same profile) shares one transform. All are freed by
// Close.
type slideColor struct {
	slideOnce sync.Once
	slide     *profileColor // nil: the slide has no ICC profile

	mu        sync.Mutex
	byProfile map[string]*profileColor
}

// formatIndex maps an RGB/RGBA pixel format to its transform slot.
func formatIndex(f decoder.PixelFormat) (int, error) {
	switch f {
	case decoder.PixelFormatRGB:
		return 0, nil
	case decoder.PixelFormatRGBA:
		return 1, nil
	}
	return 0, fmt.Errorf("%w: pixel format %d is not RGB", ErrICCProfileUnusable, f)
}

// profileColorFor returns the cache entry for profile (non-empty),
// creating it on first use.
func (s *Slide) profileColorFor(profile []byte) *profileColor {
	s.color.mu.Lock()
	defer s.color.mu.Unlock()
	if pc, ok := s.color.byProfile[string(profile)]; ok {
		return pc
	}
	if s.color.byProfile == nil {
		s.color.byProfile = map[string]*profileColor{}
	}
	pc := &profileColor{profile: profile}
	s.color.byProfile[string(profile)] = pc
	return pc
}

// transform resolves pc's transform for pixel format f.
func (pc *profileColor) transform(f decoder.PixelFormat) (*srgbTransform, error) {
	i, err := formatIndex(f)
	if err != nil {
		return nil, err
	}
	pc.once[i].Do(func() {
		if srgbHook == nil {
			pc.err[i] = ErrColorManagementUnavailable
			return
		}
		if apply, free, ok := srgbHook(pc.profile, i == 1); ok {
			pc.t[i] = &srgbTransform{apply: apply, free: free}
		} else {
			pc.err[i] = ErrICCProfileUnusable
		}
	})
	return pc.t[i], pc.err[i]
}

// profileTransformFor resolves the transform for an ICC profile and pixel
// format f. A nil transform with a nil error means profile is empty, so
// the pixels are taken as sRGB already (or, for an associated image, left
// unmanaged).
func (s *Slide) profileTransformFor(profile []byte, f decoder.PixelFormat) (*srgbTransform, error) {
	if len(profile) == 0 {
		if _, err := formatIndex(f); err != nil {
			return nil, err
		}
		return nil, nil
	}
	return s.profileColorFor(profile).transform(f)
}

// srgbTransformFor resolves the slide's transform for pixel format f. A nil
// transform with a nil error means the slide has no ICC profile, so its
// pixels are taken as sRGB already.
func (s *Slide) srgbTransformFor(f decoder.PixelFormat) (*srgbTransform, error) {
	s.color.slideOnce.Do(func() {
		if profile := s.ICCProfile(); len(profile) > 0 {
			s.color.slide = s.profileColorFor(profile)
		}
	})
	if s.color.slide == nil {
		if _, err := formatIndex(f); err != nil {
			return nil, err
		}
		return nil, nil
	}
	return s.color.slide.transform(f)
}

// closeColor frees the transforms. Called by Close, after which the Slide
// must not be used.
func (s *Slide) closeColor() {
	s.color.mu.Lock()
	defer s.color.mu.Unlock()
	for _, pc := range s.color.byProfile {
		for i, t := range pc.t {
			if t != nil {
				t.free()
				pc.t[i] = nil
			}
		}
	}
}

// CheckSRGB reports whether [WithSRGB] reads of this slide's pyramid
// pixels (Level, Pyramid and render reads) will succeed; for an associated
// image see [Slide.CheckAssociatedSRGB]. It returns nil when the slide has an ICC profile lcms2 can use, and also
// when it has no profile: untagged pixels are taken as sRGB and returned as
// decoded. Otherwise it returns the error those reads would:
// [ErrColorManagementUnavailable] when the slide has a profile but the
// build has no color management, or [ErrICCProfileUnusable] when lcms2
// can't use the profile. The answer is fixed for the life of the Slide, so
// a caller can check once at open instead of handling it on every read.
func (s *Slide) CheckSRGB() error {
	_, err := s.srgbTransformFor(decoder.PixelFormatRGB)
	return err
}

// ToSRGB converts img in place from the slide's ICC profile to sRGB and
// sets img.ColorManaged. It reports whether the conversion was applied:
// false, leaving img unchanged, when the slide has no ICC profile, the
// profile can't be applied ([Slide.CheckSRGB] says why) or img is not
// RGB/RGBA. An image already marked ColorManaged is left as is and reports
// true.
//
// The slide's profile describes pixels that come from the pyramid, so use
// ToSRGB only for those: ScaledStrips strips, or Level/Pyramid reads made
// without [WithSRGB]. The [WithSRGB] decode option does this for the Level,
// Pyramid and render reads. Associated images (labels, overviews, stored
// thumbnails) are not described by the slide's profile: decode them with
// [Slide.DecodeAssociated], which applies the image's own profile if it
// has one. Safe for concurrent use; the transform is built once per
// profile and pixel format.
func (s *Slide) ToSRGB(img *decoder.Image) bool {
	if img == nil {
		return false
	}
	if img.ColorManaged {
		return true
	}
	t, _ := s.srgbTransformFor(img.Format)
	if t == nil {
		return false
	}
	t.apply(img.Pix, img.Width, img.Height, img.Stride)
	img.ColorManaged = true
	return true
}

// WithSRGB converts decoded pixels from the slide's ICC profile to sRGB.
// It is honored by the Level, Pyramid and RenderThumbnail/RenderMacro
// reads, whose pixels come from the pyramid, and by
// [Slide.DecodeAssociated], which applies an associated image's own
// profile instead (see [Slide.AssociatedColor]). The returned image's
// ColorManaged field reports whether a conversion was applied.
//
// A slide without an ICC profile is not an error: its pixels are taken as
// sRGB and returned as decoded, with ColorManaged false. A slide whose
// profile can't be applied fails the read, before decoding, with
// [ErrColorManagementUnavailable] (no lcms2 in this build) or
// [ErrICCProfileUnusable], rather than returning pixels that aren't sRGB.
// [Slide.CheckSRGB] reports this up front; a caller that wants best effort
// reads without WithSRGB instead.
func WithSRGB() DecodeOption {
	return func(c *decodeConfig) { c.srgb = true }
}

// checkSRGB fails a read before decoding when WithSRGB can't be honored.
func (s *Slide) checkSRGB(opts []DecodeOption) error {
	if !newDecodeConfig(opts).srgb {
		return nil
	}
	return s.CheckSRGB()
}

// finishSRGB applies WithSRGB to a public read's result.
func (s *Slide) finishSRGB(img *decoder.Image, opts []DecodeOption) error {
	if img == nil || img.ColorManaged || !newDecodeConfig(opts).srgb {
		return nil
	}
	t, err := s.srgbTransformFor(img.Format)
	if t != nil {
		t.apply(img.Pix, img.Width, img.Height, img.Stride)
		img.ColorManaged = true
	}
	return err
}

// resetColorManaged clears a reused Into destination's flag before a read.
func resetColorManaged(dst *decoder.Image) {
	if dst != nil {
		dst.ColorManaged = false
	}
}
