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

// srgbTransform is one profile's transform. It is built for 3-byte RGB
// pixels and serves RGBA too (see convert), so a profile costs one lcms2
// build (~120-180 ms) however callers mix pixel formats (#53).
type srgbTransform struct {
	apply func(pix []byte, width, height, stride int) // RGB pixels
	free  func()
}

// rgbaChunk is how many RGBA pixels convert packs into one RGB scratch run.
const rgbaChunk = 16 << 10

var rgbScratch = sync.Pool{New: func() any { b := make([]byte, 3*rgbaChunk); return &b }}

// convert applies the transform to img (RGB or RGBA) in place. RGBA pixels
// are packed to RGB in chunks, converted and written back with alpha
// untouched, as lcms2's own RGBA transform with cmsFLAGS_COPY_ALPHA does.
func (t *srgbTransform) convert(img *decoder.Image) {
	if img.Format != decoder.RGBA8 {
		t.apply(img.Pix, img.Width, img.Height, img.Stride)
		return
	}
	bp := rgbScratch.Get().(*[]byte)
	defer rgbScratch.Put(bp)
	buf := *bp
	for y := 0; y < img.Height; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+4*img.Width]
		for x0 := 0; x0 < img.Width; x0 += rgbaChunk {
			n := min(rgbaChunk, img.Width-x0)
			seg, rgb := row[4*x0:4*(x0+n)], buf[:3*n]
			for i, j := 0, 0; i < len(seg); i, j = i+4, j+3 {
				rgb[j], rgb[j+1], rgb[j+2] = seg[i], seg[i+1], seg[i+2]
			}
			t.apply(rgb, n, 1, 3*n)
			for i, j := 0, 0; i < len(seg); i, j = i+4, j+3 {
				seg[i], seg[i+1], seg[i+2] = rgb[j], rgb[j+1], rgb[j+2]
			}
		}
	}
}

// profileColor holds one ICC profile's lazily resolved transform. A nil
// transform has err saying why.
type profileColor struct {
	profile []byte
	once    sync.Once
	t       *srgbTransform
	err     error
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

// checkFormat accepts the pixel formats a transform converts: RGB8 and
// RGBA8, and the zero format, taken as RGB8 (the native format of every
// plane the slide's profile describes, and of associated images).
func checkFormat(f decoder.PixelFormat) error {
	if f = decoder.Resolve(f, decoder.RGB8); f == decoder.RGB8 || f == decoder.RGBA8 {
		return nil
	}
	return fmt.Errorf("%w: pixel format %v is not RGB", ErrICCProfileUnusable, f)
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

// transform resolves pc's transform for pixel format f, building it on
// first use for any format.
func (pc *profileColor) transform(f decoder.PixelFormat) (*srgbTransform, error) {
	if err := checkFormat(f); err != nil {
		return nil, err
	}
	pc.once.Do(func() {
		if srgbHook == nil {
			pc.err = ErrColorManagementUnavailable
			return
		}
		if apply, free, ok := srgbHook(pc.profile, false); ok {
			pc.t = &srgbTransform{apply: apply, free: free}
		} else {
			pc.err = ErrICCProfileUnusable
		}
	})
	return pc.t, pc.err
}

// profileTransformFor resolves the transform for an ICC profile and pixel
// format f. A nil transform with a nil error means profile is empty, so
// the pixels are taken as sRGB already (or, for an associated image, left
// unmanaged).
func (s *Slide) profileTransformFor(profile []byte, f decoder.PixelFormat) (*srgbTransform, error) {
	if len(profile) == 0 {
		if err := checkFormat(f); err != nil {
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
		if err := checkFormat(f); err != nil {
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
		if pc.t != nil {
			pc.t.free()
			pc.t = nil
		}
	}
}

// CheckSRGB reports whether [WithSRGB] reads of this slide's pyramid
// pixels (Level, Plane and render reads) will succeed; for an associated
// image see [Slide.CheckAssociatedSRGB]. It returns nil when the slide has an ICC profile lcms2 can use, and also
// when it has no profile: untagged pixels are taken as sRGB and returned as
// decoded. Otherwise it returns the error those reads would:
// [ErrColorManagementUnavailable] when the slide has a profile but the
// build has no color management, or [ErrICCProfileUnusable] when lcms2
// can't use the profile. The answer is fixed for the life of the Slide, so
// a caller can check once at open instead of handling it on every read.
func (s *Slide) CheckSRGB() error {
	_, err := s.srgbTransformFor(decoder.RGB8)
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
// ToSRGB only for those: ScaledStrips strips, or Level/Plane reads made
// without [WithSRGB]. The [WithSRGB] decode option does this for the Level,
// Plane and render reads. Associated images (labels, overviews, stored
// thumbnails) are not described by the slide's profile: decode them with
// [Slide.DecodeAssociated], which applies the image's own profile if it
// has one. Safe for concurrent use; the transform is built once per
// profile and serves RGB and RGBA.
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
	t.convert(img)
	img.ColorManaged = true
	return true
}

// WithSRGB converts decoded pixels from the slide's ICC profile to sRGB.
// It is honored by the Level, Plane and RenderThumbnail/RenderMacro
// reads, whose pixels come from the pyramid, and by
// [Slide.DecodeAssociated], which applies an associated image's own
// profile instead (see [Slide.AssociatedColor]). The returned image's
// ColorManaged field reports whether a conversion was applied. It is a
// no-op on a single-sample plane (a fluorescence channel), whatever the
// output format: its samples are signal, not colors the profile
// describes. For the same reason it is a no-op on a composite thumbnail
// (Pyramid.RenderThumbnail of fluorescence channels); RenderComposite
// takes no options.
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

// srgbApplies reports whether WithSRGB converts reads of a plane whose
// native format is native: RGB planes, whose pixels the slide's ICC
// profile describes. A single-sample plane holds signal, not color.
func srgbApplies(native decoder.PixelFormat) bool { return native.Samples != 1 }

// finishSRGB applies WithSRGB to the result of a public read of plane
// image.
func (s *Slide) finishSRGB(image int, img *decoder.Image, opts []DecodeOption) error {
	if img == nil || img.ColorManaged || !applyDecodeOptions(opts).srgb || !srgbApplies(s.planeFormat(image)) {
		return nil
	}
	t, err := s.srgbTransformFor(img.Format)
	if t != nil {
		t.convert(img)
		img.ColorManaged = true
	}
	return err
}
