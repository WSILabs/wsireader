// Package lzw implements the decoder for TIFF Compression=5 (LZW).
// Wraps the existing internal/tifflzw package which carries the
// TIFF "off-by-one" code-width transition incompatible with stdlib
// compress/lzw.
package lzw

import (
	"bytes"
	"fmt"
	"io"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/tifflzw"
)

func init() {
	decoder.Register(&factory{})
}

type factory struct{}

func (f *factory) Name() string                  { return "lzw" }
func (f *factory) TIFFCompressionTags() []uint16 { return []uint16{5} }
func (f *factory) New() decoder.Decoder          { return &lzwDecoder{} }

type lzwDecoder struct{}

func (d *lzwDecoder) Decode(compressed []byte, opts decoder.DecodeOptions) (*decoder.Image, error) {
	if opts.Dst == nil {
		return nil, fmt.Errorf("decoder/lzw: Dst is required (decompressed bytes carry no dimensions): %w", decoder.ErrDestinationSize)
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
		return nil, fmt.Errorf("decoder/lzw: %w: Dst %v", decoder.ErrUnsupportedPixelFormat, stored)
	}
	format, err := decoder.ResolveFrom(opts.Format, stored)
	if err != nil {
		return nil, fmt.Errorf("decoder/lzw: %w", err)
	}
	if opts.Dst.Format.IsZero() {
		opts.Dst.Format = format
	}
	// 16-bit samples are taken as stored, in the file's byte order.
	// Gray16 and RGB16 are little-endian, so a reader must refuse
	// big-endian 16-bit data before it gets here (OME-TIFF does).
	r := tifflzw.NewReader(bytes.NewReader(compressed), tifflzw.MSB, 8)
	defer r.Close()
	n, err := io.ReadFull(r, opts.Dst.Pix)
	if err != nil && err != io.ErrUnexpectedEOF {
		return nil, fmt.Errorf("decoder/lzw: read: %w (%w)", err, decoder.ErrCorruptInput)
	}
	if n != len(opts.Dst.Pix) {
		return nil, fmt.Errorf("decoder/lzw: decoded %d bytes, expected %d: %w", n, len(opts.Dst.Pix), decoder.ErrDestinationSize)
	}
	return opts.Dst, nil
}

func (d *lzwDecoder) Close() error { return nil }
