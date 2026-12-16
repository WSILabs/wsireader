// Package none implements the trivial "no-compression" decoder for
// TIFF Compression=1 tiles, where the on-disk bytes ARE the decoded
// pixels.
//
// Because uncompressed tile bytes carry no dimensions or format, the
// caller MUST supply DecodeOptions.Dst pre-sized to the expected
// tile dimensions; the decoder memcpys src into Dst.Pix.
package none

import (
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
)

func init() {
	decoder.Register(&factory{})
}

type factory struct{}

func (f *factory) Name() string                  { return "none" }
func (f *factory) TIFFCompressionTags() []uint16 { return []uint16{1} }
func (f *factory) New() decoder.Decoder          { return &noneDecoder{} }

type noneDecoder struct{}

func (d *noneDecoder) Decode(compressed []byte, opts decoder.DecodeOptions) (*decoder.Image, error) {
	if opts.Dst == nil {
		return nil, fmt.Errorf("decoder/none: Dst is required (uncompressed bytes carry no dimensions): %w", decoder.ErrDestinationSize)
	}
	// The stored samples are copied verbatim, so Dst's Format is the stored
	// layout, any known format (a zero one is taken as RGB8 and then set to
	// the resolved request). The requested format only has to be one that
	// layout converts to; the caller converts afterwards.
	stored := opts.Dst.Format
	if stored.IsZero() {
		stored = decoder.RGB8
	}
	if !decoder.CanConvert(stored, stored) { // identity holds for known formats only
		return nil, fmt.Errorf("decoder/none: %w: Dst %v", decoder.ErrUnsupportedPixelFormat, stored)
	}
	format, err := decoder.ResolveFrom(opts.Format, stored)
	if err != nil {
		return nil, fmt.Errorf("decoder/none: %w", err)
	}
	if opts.Dst.Format.IsZero() {
		opts.Dst.Format = format
	}
	// 16-bit samples are taken as stored, in the file's byte order.
	// Gray16 and RGB16 are little-endian, so a reader must refuse
	// big-endian 16-bit data before it gets here (OME-TIFF does).
	expect := opts.Dst.Stride * opts.Dst.Height
	if len(compressed) != expect {
		return nil, fmt.Errorf("decoder/none: src length %d != Dst.Stride*Height %d: %w", len(compressed), expect, decoder.ErrDestinationSize)
	}
	copy(opts.Dst.Pix, compressed)
	return opts.Dst, nil
}

func (d *noneDecoder) Close() error { return nil }
