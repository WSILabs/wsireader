//go:build !cgo || nocgo || nojxl

package jpegxl

import (
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
)

func init() {
	decoder.Register(&stubFactory{})
}

type stubFactory struct{}

func (f *stubFactory) Name() string                  { return "jpegxl" }
func (f *stubFactory) TIFFCompressionTags() []uint16 { return []uint16{50002} }
func (f *stubFactory) New() decoder.Decoder          { return &stubDecoder{} }
func (f *stubFactory) Available() bool               { return false }

type stubDecoder struct{}

func (d *stubDecoder) Decode(_ []byte, _ decoder.DecodeOptions) (*decoder.Image, error) {
	return nil, fmt.Errorf("decoder/jpegxl: requires cgo + libjxl (rebuild without -tags nojxl or nocgo): %w",
		decoder.ErrCodecUnavailable)
}

func (d *stubDecoder) Close() error { return nil }

// ReconstructJPEG needs libjxl: this build has none.
func ReconstructJPEG(_ []byte, _, _ int) ([]byte, error) {
	return nil, fmt.Errorf("decoder/jpegxl: JPEG reconstruction requires cgo + libjxl (rebuild without -tags nojxl or nocgo): %w",
		decoder.ErrCodecUnavailable)
}
