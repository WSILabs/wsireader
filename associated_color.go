package wsireader

import (
	"errors"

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
	// ColorSourceSlide: the slide's profile describes the image (an image
	// derived from the pyramid). Reserved: no reader reports it today,
	// because no format is known to derive a stored image from the
	// pyramid.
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

// AssociatedColor reports which ICC profile describes a's pixels and
// returns it (nil unless the source is ColorSourceOwn). The rule:
//
//   - an image implementing [ICCProfiler] is described by the profile it
//     returns, ColorSourceNone when that is empty (DICOM associated
//     instances: each carries its own optional profile);
//   - otherwise an image whose TIFF tags carry an InterColorProfile (tag
//     34675) is described by that profile;
//   - otherwise ColorSourceNone.
//
// The slide's profile ([Slide.ICCProfile]) describes the pyramid; it is
// never applied to an associated image: labels and overviews come from
// separate cameras, and no format is known to derive a stored thumbnail
// from the pyramid. A nil a returns ColorSourceUnknown.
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
	return ColorSourceNone, nil
}

// tiffTagInterColorProfile is TIFF tag 34675 (ICC profile).
const tiffTagInterColorProfile = 34675

// CheckAssociatedSRGB reports whether [Slide.DecodeAssociated] of a with
// [WithSRGB] will succeed. It returns nil when a has no profile of its own
// (ColorSourceNone: it is returned unconverted, whatever the slide's
// profile) or has one lcms2 can use. Otherwise it returns the error that
// decode would: [ErrColorManagementUnavailable] (no lcms2 in this build)
// or [ErrICCProfileUnusable].
func (s *Slide) CheckAssociatedSRGB(a AssociatedImage) error {
	_, profile := s.AssociatedColor(a)
	_, err := s.profileTransformFor(profile, decoder.PixelFormatRGB)
	return err
}

// DecodeAssociated decodes associated image a (one of
// [Slide.AssociatedImages]), honoring [WithFormat], [WithScale] and
// [WithSRGB]; other options are ignored. Without WithSRGB it returns what
// a.Decode does.
//
// WithSRGB follows [Slide.AssociatedColor]: an image with its own ICC
// profile is converted to sRGB with that profile (ColorManaged true), and
// an image without one is returned as decoded (ColorManaged false), never
// with the slide's profile, which describes the pyramid. An own profile
// that can't be applied fails before decoding, like the slide's profile
// for pyramid reads: [ErrColorManagementUnavailable] or
// [ErrICCProfileUnusable] ([Slide.CheckAssociatedSRGB] reports this up
// front).
func (s *Slide) DecodeAssociated(a AssociatedImage, opts ...DecodeOption) (*decoder.Image, error) {
	if a == nil {
		return nil, errors.New("wsireader: DecodeAssociated: nil associated image")
	}
	cfg := newDecodeConfig(opts)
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
	t.apply(img.Pix, img.Width, img.Height, img.Stride)
	img.ColorManaged = true
	return img, nil
}
