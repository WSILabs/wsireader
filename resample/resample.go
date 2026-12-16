package resample

import (
	"context"
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
)

type Kernel int

const (
	Nearest Kernel = iota
	Bilinear
	Lanczos
	Box
)

// Image returns a freshly-allocated Image at the requested output
// dimensions, resampled from src using kernel k. The output format
// matches src.Format, which must be Gray8, RGB8 or RGBA8. Image can't
// report an error, so for any other format it returns an image left
// unwritten (all zero); ImageInto returns the error instead.
func Image(src *decoder.Image, outW, outH int, k Kernel) *decoder.Image {
	dst := decoder.NewImageFormat(outW, outH, src.Format)
	_ = ImageInto(src, dst, k) // can't fail for a supported format
	return dst
}

// ImageInto writes the resampled output into dst (dimensions
// determined by dst). src and dst must have the same format, one of
// Gray8, RGB8 or RGBA8: resampling doesn't convert formats. Any other
// format, the zero value included (it names no layout), fails with an
// error wrapping decoder.ErrUnsupportedPixelFormat.
func ImageInto(src, dst *decoder.Image, k Kernel) error {
	return imageInto(src, dst, k, nil)
}

// ImageIntoContext is ImageInto that stops early when ctx is done: it
// checks every few output rows (and source rows, for Lanczos's horizontal
// pass) and returns ctx.Err(), leaving dst partly written. A large resample
// can take seconds, so a caller that must cancel promptly uses this (#14).
func ImageIntoContext(ctx context.Context, src, dst *decoder.Image, k Kernel) error {
	return imageInto(src, dst, k, ctx.Err)
}

// checkEvery is how many rows a kernel resamples between done checks.
const checkEvery = 16

// checkDone calls done every checkEvery rows; done may be nil (never).
func checkDone(done func() error, row int) error {
	if done == nil || row%checkEvery != 0 {
		return nil
	}
	return done()
}

// checkFormat accepts the formats the kernels handle: 8-bit samples, 1, 3
// or 4 per pixel. The kernels index samples as bytes, so the sample count
// is the format's BytesPerPixel.
func checkFormat(f decoder.PixelFormat) error {
	switch f {
	case decoder.Gray8, decoder.RGB8, decoder.RGBA8:
		return nil
	}
	return fmt.Errorf("%w: %v (Gray8, RGB8 or RGBA8 only)", decoder.ErrUnsupportedPixelFormat, f)
}

func imageInto(src, dst *decoder.Image, k Kernel, done func() error) error {
	if err := checkFormat(src.Format); err != nil {
		return fmt.Errorf("resample: src: %w", err)
	}
	if err := checkFormat(dst.Format); err != nil {
		return fmt.Errorf("resample: dst: %w", err)
	}
	if src.Format != dst.Format {
		return fmt.Errorf("resample: format mismatch: src=%v dst=%v", src.Format, dst.Format)
	}
	// Gray8 takes the gray kernels where they exist (gray.go), so the RGB
	// and RGBA loops stay as they are.
	gray := src.Format == decoder.Gray8
	switch k {
	case Nearest:
		return nearestInto(src, dst, done)
	case Bilinear:
		return bilinearInto(src, dst, done)
	case Lanczos:
		if gray {
			return lanczosGray(src, dst, done)
		}
		return lanczosInto(src, dst, done)
	case Box:
		if gray {
			return boxGray(src, dst, done)
		}
		return boxInto(src, dst, done)
	default:
		return fmt.Errorf("resample: unknown kernel %d", k)
	}
}
