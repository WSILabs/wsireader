// Package tiff parses a minimal subset of the TIFF file format sufficient to
// locate compressed tile byte ranges for whole-slide imaging TIFFs. It is not
// a general-purpose TIFF library; it exposes raw tile bytes and vendor tags
// needed by the wsireader format packages.
package tiff

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
)

// byteReader reads fixed-width integers at arbitrary offsets in a ReaderAt
// using the byte order established by the TIFF header.
type byteReader struct {
	r     io.ReaderAt
	order binary.ByteOrder
	// size, when sized, is the source's size: a read past it fails before
	// allocating, since tag value counts come from the file (#106).
	size  int64
	sized bool
	// ifdBytes is the bytes of IFD entry tables parsed so far (walk and
	// PageAtOffset); see chargeIFD.
	ifdBytes atomic.Int64
}

// chargeIFD accounts for an IFD entry table of n bytes at offset before it
// is parsed. A valid file's IFDs don't overlap, so tables totaling more than
// the file mean IFDs parsed more than once over the same bytes (overlapping
// or repeated SubIFDs), which would let a small file cost many times its
// size (#110). The local samples' IFDs take at most 0.73% of their file.
func (b *byteReader) chargeIFD(offset, n int64) error {
	if !b.sized {
		return nil
	}
	if total := b.ifdBytes.Add(n); total > b.size {
		return fmt.Errorf("%w: IFD at %d: IFD tables total more than the %d-byte file (overlapping IFDs)", ErrInvalidTIFF, offset, b.size)
	}
	return nil
}

func newByteReader(r io.ReaderAt, littleEndian bool) *byteReader {
	order := binary.ByteOrder(binary.BigEndian)
	if littleEndian {
		order = binary.LittleEndian
	}
	return &byteReader{r: r, order: order}
}

// bounded makes b refuse reads past a source of size bytes.
func (b *byteReader) bounded(size int64) *byteReader {
	b.size, b.sized = size, true
	return b
}

func (b *byteReader) read(offset int64, n int) ([]byte, error) {
	if n < 0 || offset < 0 || (b.sized && !InFile(b.size, uint64(offset), uint64(n))) {
		return nil, fmt.Errorf("tiff: read %d bytes at %d: past the end of the %d-byte file: %w", n, offset, b.size, io.ErrUnexpectedEOF)
	}
	buf := make([]byte, n)
	got, err := b.r.ReadAt(buf, offset)
	if err != nil && !(errors.Is(err, io.EOF) && got == n) {
		return nil, fmt.Errorf("tiff: read %d bytes at %d: %w", n, offset, err)
	}
	if got != n {
		return nil, fmt.Errorf("tiff: short read at %d: got %d, want %d", offset, got, n)
	}
	return buf, nil
}

func (b *byteReader) uint16(offset int64) (uint16, error) {
	buf, err := b.read(offset, 2)
	if err != nil {
		return 0, err
	}
	return b.order.Uint16(buf), nil
}

func (b *byteReader) uint32(offset int64) (uint32, error) {
	buf, err := b.read(offset, 4)
	if err != nil {
		return 0, err
	}
	return b.order.Uint32(buf), nil
}

func (b *byteReader) uint64(offset int64) (uint64, error) {
	buf, err := b.read(offset, 8)
	if err != nil {
		return 0, err
	}
	return b.order.Uint64(buf), nil
}

func (b *byteReader) bytes(offset int64, n int) ([]byte, error) {
	return b.read(offset, n)
}
