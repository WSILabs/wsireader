//go:build !cgo || nocgo

package jpegturbo

import "errors"

// ErrFrameRegion is returned by Frame.Crop for a region it does not handle.
// See frame_cgo.go.
var ErrFrameRegion = errors.New("jpegturbo: region not supported by Frame.Crop")

// Frame is a JPEG decoded once to its DCT coefficients. In nocgo builds it
// cannot be created; see frame_cgo.go for the real implementation.
type Frame struct{}

// OpenFrame returns ErrCGORequired in nocgo builds.
func OpenFrame(src []byte) (*Frame, error) { return nil, ErrCGORequired }

// Bytes returns 0 in nocgo builds.
func (f *Frame) Bytes() int64 { return 0 }

// Crop returns ErrCGORequired in nocgo builds.
func (f *Frame) Crop(r Region) ([]byte, error) { return nil, ErrCGORequired }

// Close does nothing in nocgo builds.
func (f *Frame) Close() {}
