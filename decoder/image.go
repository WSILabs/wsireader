package decoder

import "fmt"

// PixelFormat is the in-memory pixel layout of a decoded Image: Samples
// per pixel (1 gray, 3 RGB, 4 RGBA), each Bits wide (8, or 16 stored as a
// little-endian uint16). Samples are interleaved, rows run top to bottom.
//
// The zero value means "the plane's native format": a read that asks for
// it gets the format the plane stores. Every reader today stores RGB8, so
// the zero value reads as RGB8, exactly as before PixelFormat was a
// struct. A decoded Image never carries the zero value.
type PixelFormat struct {
	Samples uint8 // 1 gray, 3 RGB, 4 RGBA
	Bits    uint8 // 8 or 16; 16-bit samples are little-endian uint16
}

// The pixel formats wsireader knows. Every codec and reader produces RGB8
// and RGBA8; no reader produces Gray8, Gray16 or RGB16 yet, and asking for
// them fails with ErrUnsupportedPixelFormat.
var (
	// Gray8 is one 8-bit sample per pixel.
	Gray8 = PixelFormat{Samples: 1, Bits: 8}
	// Gray16 is one 16-bit (little-endian) sample per pixel.
	Gray16 = PixelFormat{Samples: 1, Bits: 16}
	// RGB8 is 3 bytes per pixel, no alpha: the native format of
	// brightfield slides (WSI imagery is opaque, so alpha is wasted memory).
	RGB8 = PixelFormat{Samples: 3, Bits: 8}
	// RGB16 is three 16-bit (little-endian) samples per pixel.
	RGB16 = PixelFormat{Samples: 3, Bits: 16}
	// RGBA8 is 4 bytes per pixel with alpha = 0xFF. Use when interop with
	// Go's image.NRGBA matters.
	RGBA8 = PixelFormat{Samples: 4, Bits: 8}
)

// IsZero reports whether f is the zero value, "the plane's native format".
func (f PixelFormat) IsZero() bool { return f == PixelFormat{} }

// BytesPerPixel is Samples × Bits / 8. The zero value counts as RGB8 (3),
// the native format of every reader today.
func (f PixelFormat) BytesPerPixel() int {
	if f.IsZero() {
		return 3
	}
	return int(f.Samples) * int(f.Bits) / 8
}

// String names a known format ("RGB8", "RGBA8", "Gray8", "Gray16",
// "RGB16"), "native" for the zero value, or "PixelFormat{samples,bits}"
// for any other value.
func (f PixelFormat) String() string {
	switch f {
	case PixelFormat{}:
		return "native"
	case Gray8:
		return "Gray8"
	case Gray16:
		return "Gray16"
	case RGB8:
		return "RGB8"
	case RGB16:
		return "RGB16"
	case RGBA8:
		return "RGBA8"
	}
	return fmt.Sprintf("PixelFormat{%d,%d}", f.Samples, f.Bits)
}

// Resolve returns the format a read of a plane whose native format is
// native produces when requested is asked for: requested itself, or native
// when requested is the zero value. It doesn't check that the plane can
// produce requested; see ResolveRGB8.
func Resolve(requested, native PixelFormat) PixelFormat {
	if requested.IsZero() {
		return native
	}
	return requested
}

// ResolveRGB8 resolves a format requested of an RGB8 source, which can
// produce RGB8 and RGBA8: every codec and reader today. The zero value
// resolves to RGB8; any format other than RGB8 or RGBA8 fails with an
// error wrapping ErrUnsupportedPixelFormat.
func ResolveRGB8(requested PixelFormat) (PixelFormat, error) {
	f := Resolve(requested, RGB8)
	if f != RGB8 && f != RGBA8 {
		return PixelFormat{}, fmt.Errorf("%w: %v from an RGB8 source (RGB8 or RGBA8 only)", ErrUnsupportedPixelFormat, f)
	}
	return f, nil
}

// Image is a decoded raster bitmap.
type Image struct {
	Width, Height int
	Stride        int // bytes per row; may over-allocate for SIMD alignment
	Format        PixelFormat
	Pix           []byte // len(Pix) == Stride * Height

	// ColorManaged reports that the pixels were converted from an ICC
	// profile to sRGB (wsireader.WithSRGB / Slide.ToSRGB /
	// Slide.DecodeAssociated): the slide's profile for pyramid pixels, an
	// associated image's own profile for that image. Decoders leave it
	// false.
	ColorManaged bool
}

// NewImage returns a freshly-allocated RGB8 Image with Stride = w * 3.
// The Pix slice is zero-filled.
func NewImage(w, h int) *Image {
	return NewImageFormat(w, h, RGB8)
}

// NewImageFormat returns a freshly-allocated Image with the requested
// format. Stride is set to the format's bytes-per-pixel times w. The zero
// format allocates RGB8 (as BytesPerPixel counts it), so the returned
// Image never carries the zero value.
func NewImageFormat(w, h int, f PixelFormat) *Image {
	f = Resolve(f, RGB8)
	stride := w * f.BytesPerPixel()
	return &Image{
		Width:  w,
		Height: h,
		Stride: stride,
		Format: f,
		Pix:    make([]byte, stride*h),
	}
}
