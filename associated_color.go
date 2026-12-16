package wsireader

import (
	"errors"
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
)

// ColorSource says which ICC profile describes an associated image's
// pixels, and so what [Slide.DecodeAssociated] with [WithSRGB] converts.
// The values match the C API's WR_COLOR_SOURCE_* constants.
type ColorSource int

const (
	// ColorSourceUnknown is the zero value; AssociatedColor never returns
	// it for a non-nil image.
	ColorSourceUnknown ColorSource = 0
	// ColorSourceNone: no profile describes the image. Its pixels are
	// returned as decoded, never converted (ColorManaged false), even
	// under WithSRGB.
	ColorSourceNone ColorSource = 1
	// ColorSourceOwn: the image carries its own ICC profile (a DICOM
	// associated instance's ICC Profile (0028,2000), or a TIFF associated
	// IFD's InterColorProfile tag 34675). WithSRGB converts it with that
	// profile.
	ColorSourceOwn ColorSource = 2
	// ColorSourceSlide: the slide's profile describes the image, because
	// the writer built it from the pyramid's pixels. Reported only where
	// that is known (see [SlideColorer]): today the thumbnail of an SVS
	// written by Aperio software. WithSRGB converts it with the slide's
	// profile, and returns it unconverted when the slide has none, like
	// the pyramid.
	ColorSourceSlide ColorSource = 3
)

// String returns "unknown", "none", "own" or "slide".
func (c ColorSource) String() string {
	switch c {
	case ColorSourceNone:
		return "none"
	case ColorSourceOwn:
		return "own"
	case ColorSourceSlide:
		return "slide"
	}
	return "unknown"
}

// ICCProfiler is implemented by an [AssociatedImage] that knows its own
// ICC profile. ICCProfile returns the profile bytes, or nil when no
// profile describes the image; the caller must not modify them. It is an
// optional interface (not part of AssociatedImage) so existing
// implementations keep compiling; [Slide.AssociatedColor] uses it when
// present.
type ICCProfiler interface {
	ICCProfile() []byte
}

// SlideColorer is implemented by an [AssociatedImage] whose reader knows
// whether the image was built from the pyramid's pixels, so that the
// slide's ICC profile describes it. SlideColor reports that. Readers
// implement it only where the format documents it or it was measured on
// real files; an image that doesn't implement it is never taken to share
// the slide's color. Optional, like [ICCProfiler].
type SlideColorer interface {
	SlideColor() bool
}

// AssociatedColor reports which ICC profile describes a's pixels and
// returns it (nil for ColorSourceNone, and for ColorSourceSlide when the
// slide has no profile). The rule:
//
//   - an image implementing [ICCProfiler] is described by the profile it
//     returns, ColorSourceNone when that is empty (DICOM associated
//     instances: each carries its own optional profile);
//   - otherwise an image whose TIFF tags carry an InterColorProfile (tag
//     34675) is described by that profile;
//   - otherwise an image whose [SlideColorer] reports true is described
//     by the slide's profile ([Slide.ICCProfile]), ColorSourceSlide;
//   - otherwise ColorSourceNone.
//
// The slide's profile describes the pyramid. It is applied to an
// associated image only through SlideColorer: labels and overviews come
// from separate cameras, and a stored thumbnail is built from the pyramid
// only by some writers (an Aperio SVS thumbnail is; a Grundium one is
// recolored). A nil a returns ColorSourceUnknown.
func (s *Slide) AssociatedColor(a AssociatedImage) (ColorSource, []byte) {
	if a == nil {
		return ColorSourceUnknown, nil
	}
	if p, ok := a.(ICCProfiler); ok {
		if profile := p.ICCProfile(); len(profile) > 0 {
			return ColorSourceOwn, profile
		}
		return ColorSourceNone, nil
	}
	if tags, ok := a.TIFFTags(); ok {
		if t, ok := tags.Tag(tiffTagInterColorProfile); ok && len(t.Raw) > 0 {
			return ColorSourceOwn, t.Raw
		}
	}
	if c, ok := a.(SlideColorer); ok && c.SlideColor() {
		return ColorSourceSlide, s.ICCProfile()
	}
	return ColorSourceNone, nil
}

// tiffTagInterColorProfile is TIFF tag 34675 (ICC profile).
const tiffTagInterColorProfile = 34675

// CheckAssociatedSRGB reports whether [Slide.DecodeAssociated] of a with
// [WithSRGB] will succeed. It returns nil when no profile describes a
// (it is returned unconverted) or the one that does, its own or the
// slide's (see [Slide.AssociatedColor]), is one lcms2 can use. Otherwise it returns the error that
// decode would: [ErrColorManagementUnavailable] (no lcms2 in this build)
// or [ErrICCProfileUnusable].
func (s *Slide) CheckAssociatedSRGB(a AssociatedImage) error {
	_, profile := s.AssociatedColor(a)
	_, err := s.profileTransformFor(profile, decoder.RGB8)
	return err
}

// DecodeAssociated decodes associated image a (one of
// [Slide.AssociatedImages]), honoring [WithFormat], [WithScale] and
// [WithSRGB]; other options are ignored. Without WithSRGB it returns what
// a.Decode does.
//
// WithSRGB follows [Slide.AssociatedColor]: an image described by a
// profile, its own or (ColorSourceSlide) the slide's, is converted to sRGB
// with it (ColorManaged true); an image no profile describes is returned
// as decoded (ColorManaged false). A profile that can't be applied fails
// before decoding, like the slide's profile for pyramid reads: [ErrColorManagementUnavailable] or
// [ErrICCProfileUnusable] ([Slide.CheckAssociatedSRGB] reports this up
// front).
func (s *Slide) DecodeAssociated(a AssociatedImage, opts ...DecodeOption) (*decoder.Image, error) {
	if a == nil {
		return nil, errors.New("wsireader: DecodeAssociated: nil associated image")
	}
	// Associated images are RGB8, readable as RGB8 or RGBA8.
	cfg := newDecodeConfig(opts, decoder.RGB8)
	if _, err := decoder.ResolveRGB8(cfg.format); err != nil {
		return nil, fmt.Errorf("wsireader: DecodeAssociated: %w", err)
	}
	var profile []byte
	if cfg.srgb {
		_, profile = s.AssociatedColor(a)
		if _, err := s.profileTransformFor(profile, cfg.format); err != nil {
			return nil, err
		}
	}
	img, err := a.Decode(decoder.DecodeOptions{Format: cfg.format, Scale: cfg.scale})
	if err != nil {
		return nil, err
	}
	img.ColorManaged = false
	if len(profile) == 0 {
		return img, nil
	}
	t, err := s.profileTransformFor(profile, img.Format)
	if err != nil {
		return nil, err
	}
	t.convert(img)
	img.ColorManaged = true
	return img, nil
}
