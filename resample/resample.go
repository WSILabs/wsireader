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
// matches src.Format, which must be Gray8, Gray16, RGB8, RGB16 or RGBA8.
// Image can't report an error, so for any other format it returns an
// image left unwritten (all zero); ImageInto returns the error instead.
func Image(src *decoder.Image, outW, outH int, k Kernel) *decoder.Image {
	dst := decoder.NewImageFormat(outW, outH, src.Format)
	_ = ImageInto(src, dst, k) // can't fail for a supported format
	return dst
}

// ImageInto writes the resampled output into dst (dimensions
// determined by dst). src and dst must have the same format, one of
// Gray8, Gray16, RGB8, RGB16 or RGBA8: resampling doesn't convert
// formats. 16-bit samples are computed wide and clamped to [0, 65535]
// (wide.go). Any other format, the zero value included (it names no
// layout), fails with an error wrapping decoder.ErrUnsupportedPixelFormat.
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
// or 4 per pixel, and 16-bit samples, 1 or 3 per pixel. The 8-bit kernels
// index samples as bytes, so their sample count is the format's
// BytesPerPixel; the 16-bit kernels use Samples.
func checkFormat(f decoder.PixelFormat) error {
	switch f {
	case decoder.Gray8, decoder.RGB8, decoder.RGBA8, decoder.Gray16, decoder.RGB16:
		return nil
	}
	return fmt.Errorf("%w: %v (Gray8, Gray16, RGB8, RGB16 or RGBA8 only)", decoder.ErrUnsupportedPixelFormat, f)
}

func imageInto(src, dst *decoder.Image, k Kernel, done func() error) error {
	return partInto(src, dst, k, fullPart(src, dst), done)
}

// fullPart maps the whole of src onto the whole of dst, as ImageInto does.
func fullPart(src, dst *decoder.Image) Part {
	return Part{X: FullAxis(src.Width, dst.Width), Y: FullAxis(src.Height, dst.Height)}
}

func partInto(src, dst *decoder.Image, k Kernel, p Part, done func() error) error {
	if err := checkFormat(src.Format); err != nil {
		return fmt.Errorf("resample: src: %w", err)
	}
	if err := checkFormat(dst.Format); err != nil {
		return fmt.Errorf("resample: dst: %w", err)
	}
	if src.Format != dst.Format {
		return fmt.Errorf("resample: format mismatch: src=%v dst=%v", src.Format, dst.Format)
	}
	if dst.Width <= 0 || dst.Height <= 0 {
		return nil // nothing to write
	}
	r, err := resolve(src, dst, k, p)
	if err != nil {
		return err
	}
	if r.bg != nil {
		// The piece reads past src: background.go's kernels, one per
		// kernel for every format.
		switch k {
		case Nearest:
			return nearestBG(src, dst, r, done)
		case Bilinear:
			return bilinearBG(src, dst, r, done)
		case Lanczos:
			return weightedBG(src, dst, r, done)
		default: // Box; resolve refused any other kernel
			if r.x.rows != nil { // by area (#200)
				return weightedBG(src, dst, r, done)
			}
			return boxBG(src, dst, r, done)
		}
	}
	// Gray8 takes the gray kernels where they exist (gray.go) and 16-bit
	// formats the wide ones (wide.go), so the RGB and RGBA loops stay as
	// they are. Nearest copies whole pixels, so it serves every format.
	gray := src.Format == decoder.Gray8
	wide := src.Format.Bits == 16
	switch k {
	case Nearest:
		return nearestPart(src, dst, r, done)
	case Bilinear:
		if wide {
			return bilinear16(src, dst, r, done)
		}
		return bilinearPart(src, dst, r, done)
	case Lanczos:
		return weighted(src, dst, r, done)
	default: // Box; resolve refused any other kernel
		if r.x.rows != nil {
			// By area (#200): a weighted resample, which the Lanczos
			// kernels do for any weights.
			return weighted(src, dst, r, done)
		}
		switch {
		case wide:
			return box16(src, dst, r, done)
		case gray:
			return boxGray(src, dst, r, done)
		}
		return boxPart(src, dst, r, done)
	}
}

// weighted resamples with the tables' weight rows (Lanczos, Box by area):
// the separable kernels for each format.
func weighted(src, dst *decoder.Image, r resolved, done func() error) error {
	switch {
	case src.Format.Bits == 16:
		return lanczos16(src, dst, r, done)
	case src.Format == decoder.Gray8:
		return lanczosGray(src, dst, r, done)
	}
	return lanczosPart(src, dst, r, done)
}

// weightedBG is weighted for a piece that reads past src (background.go).
func weightedBG(src, dst *decoder.Image, r resolved, done func() error) error {
	if src.Format.Bits == 8 && src.Format.Samples > 1 {
		return lanczosPartBG(src, dst, r, done) // lanczosPart's RGB8 and RGBA8
	}
	return lanczosBG(src, dst, r, done) // lanczosGray's and lanczos16's formats
}
