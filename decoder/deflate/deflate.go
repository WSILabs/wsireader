// Package deflate implements the decoder for TIFF Compression=8
// (Deflate/Zip). Uses stdlib compress/zlib.
package deflate

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"

	"github.com/wsilabs/wsireader/decoder"
)

func init() {
	decoder.Register(&factory{})
}

type factory struct{}

func (f *factory) Name() string                  { return "deflate" }
func (f *factory) TIFFCompressionTags() []uint16 { return []uint16{8} }
func (f *factory) New() decoder.Decoder          { return &deflateDecoder{} }

type deflateDecoder struct{}

func (d *deflateDecoder) Decode(compressed []byte, opts decoder.DecodeOptions) (*decoder.Image, error) {
	if opts.Dst == nil {
		return nil, fmt.Errorf("decoder/deflate: Dst is required (decompressed bytes carry no dimensions): %w", decoder.ErrDestinationSize)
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
		return nil, fmt.Errorf("decoder/deflate: %w: Dst %v", decoder.ErrUnsupportedPixelFormat, stored)
	}
	format, err := decoder.ResolveFrom(opts.Format, stored)
	if err != nil {
		return nil, fmt.Errorf("decoder/deflate: %w", err)
	}
	if opts.Dst.Format.IsZero() {
		opts.Dst.Format = format
	}
	// 16-bit samples are taken as stored, in the file's byte order.
	// Gray16 and RGB16 are little-endian, so a reader must refuse
	// big-endian 16-bit data before it gets here (OME-TIFF does).
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("decoder/deflate: zlib header: %w (%w)", err, decoder.ErrCorruptInput)
	}
	defer zr.Close()
	n, err := io.ReadFull(zr, opts.Dst.Pix)
	if err != nil && err != io.ErrUnexpectedEOF {
		return nil, fmt.Errorf("decoder/deflate: read: %w (%w)", err, decoder.ErrCorruptInput)
	}
	if n != len(opts.Dst.Pix) {
		return nil, fmt.Errorf("decoder/deflate: decoded %d bytes, expected %d: %w", n, len(opts.Dst.Pix), decoder.ErrDestinationSize)
	}
	return opts.Dst, nil
}

func (d *deflateDecoder) Close() error { return nil }
