package decoder

import (
	"fmt"
	"strings"
)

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

// The pixel formats wsireader knows. The compressed codecs produce RGB8 and
// RGBA8; the raw codecs (lzw, none, deflate) copy the stored samples into a
// Dst of any of these formats. CanConvert says which format widens to which.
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
// produce requested; see ResolveFrom.
func Resolve(requested, native PixelFormat) PixelFormat {
	if requested.IsZero() {
		return native
	}
	return requested
}

// knownFormats lists the formats CanConvert accepts, in the order error
// messages name them.
var knownFormats = []PixelFormat{Gray8, Gray16, RGB8, RGB16, RGBA8}

func isKnown(f PixelFormat) bool {
	for _, k := range knownFormats {
		if f == k {
			return true
		}
	}
	return false
}

// CanConvert reports whether pixels in format from convert to format to
// without loss: the same format; Gray8 to RGB8 or RGBA8 (gray replicated);
// RGB8 to RGBA8 (alpha 0xFF); Gray16 to RGB16 (gray replicated). Anything
// that would drop information (RGB to gray, 16 to 8 bits) or invent it (8
// to 16 bits) is false, as is any pair with a zero or unknown format.
func CanConvert(from, to PixelFormat) bool {
	if !isKnown(from) || !isKnown(to) {
		return false
	}
	if from == to {
		return true
	}
	switch from {
	case Gray8:
		return to == RGB8 || to == RGBA8
	case RGB8:
		return to == RGBA8
	case Gray16:
		return to == RGB16
	}
	return false
}

// ResolveFrom resolves a format requested of a source whose native format is
// native: native when requested is the zero value, requested when native
// converts to it (CanConvert), and otherwise an error wrapping
// ErrUnsupportedPixelFormat that names both formats.
func ResolveFrom(requested, native PixelFormat) (PixelFormat, error) {
	if requested.IsZero() {
		return native, nil
	}
	if !CanConvert(native, requested) {
		return PixelFormat{}, fmt.Errorf("%w: %v from %s %v source%s",
			ErrUnsupportedPixelFormat, requested, article(native), native, convertibleTo(native))
	}
	return requested, nil
}

// article is the indefinite article for a format's name: "an RGB8", "a Gray8".
func article(f PixelFormat) string {
	if strings.HasPrefix(f.String(), "RGB") {
		return "an"
	}
	return "a"
}

// convertibleTo names the formats native converts to, as " (RGB8 or RGBA8
// only)", or "" when there are none.
func convertibleTo(native PixelFormat) string {
	var names []string
	for _, f := range knownFormats {
		if CanConvert(native, f) {
			names = append(names, f.String())
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return " (" + names[0] + " only)"
	}
	return " (" + strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1] + " only)"
}

// ResolveRGB8 resolves a format requested of an RGB8 source, which can
// produce RGB8 and RGBA8: every compressed codec and every reader today.
// It is ResolveFrom(requested, RGB8).
func ResolveRGB8(requested PixelFormat) (PixelFormat, error) {
	return ResolveFrom(requested, RGB8)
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

// ConvertInto copies src's pixels into dst, converting from src.Format to
// dst.Format as CanConvert allows (gray replicated, alpha 0xFF). Width and
// Height must match; each image's Stride is honored, so either may be a
// view into a larger buffer. Only dst.Pix is written. A size mismatch
// wraps ErrDestinationSize; a pair CanConvert refuses wraps
// ErrUnsupportedPixelFormat.
func ConvertInto(src, dst *Image) error {
	if src.Width != dst.Width || src.Height != dst.Height {
		return fmt.Errorf("decoder: ConvertInto: src %dx%d, dst %dx%d: %w",
			src.Width, src.Height, dst.Width, dst.Height, ErrDestinationSize)
	}
	if !CanConvert(src.Format, dst.Format) {
		return fmt.Errorf("decoder: ConvertInto: %w: %v to %v", ErrUnsupportedPixelFormat, src.Format, dst.Format)
	}
	w, h := src.Width, src.Height
	if w < 0 || h < 0 {
		return fmt.Errorf("decoder: ConvertInto: negative size %dx%d", w, h)
	}
	if w == 0 || h == 0 {
		return nil
	}
	sRow := w * src.Format.BytesPerPixel()
	dRow := w * dst.Format.BytesPerPixel()
	if !fits(src, sRow) {
		return fmt.Errorf("decoder: ConvertInto: src Pix (%d bytes, stride %d) too small for %dx%d %v",
			len(src.Pix), src.Stride, w, h, src.Format)
	}
	if !fits(dst, dRow) {
		return fmt.Errorf("decoder: ConvertInto: dst Pix (%d bytes, stride %d) too small for %dx%d %v: %w",
			len(dst.Pix), dst.Stride, w, h, dst.Format, ErrDestinationSize)
	}
	// Tightly packed images of the same format are one block copy.
	if src.Format == dst.Format && src.Stride == sRow && dst.Stride == dRow {
		copy(dst.Pix[:sRow*h], src.Pix[:sRow*h])
		return nil
	}
	conv := rowConverter(src.Format, dst.Format)
	for y := 0; y < h; y++ {
		s := src.Pix[y*src.Stride : y*src.Stride+sRow]
		d := dst.Pix[y*dst.Stride : y*dst.Stride+dRow]
		conv(d, s)
	}
	return nil
}

// fits reports whether img's Stride and Pix hold img.Height rows of rowBytes.
func fits(img *Image, rowBytes int) bool {
	return img.Stride >= rowBytes && len(img.Pix) >= img.Stride*(img.Height-1)+rowBytes
}

// rowConverter returns the function converting one row of pixels from one
// format to another; the pair must be one CanConvert accepts. The rows are
// exactly Width pixels long.
func rowConverter(from, to PixelFormat) func(d, s []byte) {
	if from == to {
		return func(d, s []byte) { copy(d, s) }
	}
	switch {
	case from == RGB8 && to == RGBA8:
		return func(d, s []byte) {
			for i, j := 0, 0; i+2 < len(s) && j+3 < len(d); i, j = i+3, j+4 {
				d[j], d[j+1], d[j+2], d[j+3] = s[i], s[i+1], s[i+2], 0xFF
			}
		}
	case from == Gray8 && to == RGB8:
		return func(d, s []byte) {
			for i, j := 0, 0; i < len(s) && j+2 < len(d); i, j = i+1, j+3 {
				v := s[i]
				d[j], d[j+1], d[j+2] = v, v, v
			}
		}
	case from == Gray8 && to == RGBA8:
		return func(d, s []byte) {
			for i, j := 0, 0; i < len(s) && j+3 < len(d); i, j = i+1, j+4 {
				v := s[i]
				d[j], d[j+1], d[j+2], d[j+3] = v, v, v, 0xFF
			}
		}
	case from == Gray16 && to == RGB16:
		// Little-endian byte pairs are copied as they are; the byte order
		// doesn't change.
		return func(d, s []byte) {
			for i, j := 0, 0; i+1 < len(s) && j+5 < len(d); i, j = i+2, j+6 {
				lo, hi := s[i], s[i+1]
				d[j], d[j+1], d[j+2], d[j+3], d[j+4], d[j+5] = lo, hi, lo, hi, lo, hi
			}
		}
	}
	panic("decoder: rowConverter: " + from.String() + " to " + to.String())
}
