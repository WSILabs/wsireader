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
// matches src.Format.
func Image(src *decoder.Image, outW, outH int, k Kernel) *decoder.Image {
	dst := decoder.NewImageFormat(outW, outH, src.Format)
	_ = ImageInto(src, dst, k) // can't fail for matched formats
	return dst
}

// ImageInto writes the resampled output into dst (dimensions
// determined by dst). dst.Format must match src.Format.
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

func imageInto(src, dst *decoder.Image, k Kernel, done func() error) error {
	if src.Format != dst.Format {
		return fmt.Errorf("resample: format mismatch: src=%d dst=%d", src.Format, dst.Format)
	}
	switch k {
	case Nearest:
		return nearestInto(src, dst, done)
	case Bilinear:
		return bilinearInto(src, dst, done)
	case Lanczos:
		return lanczosInto(src, dst, done)
	case Box:
		return boxInto(src, dst, done)
	default:
		return fmt.Errorf("resample: unknown kernel %d", k)
	}
}
