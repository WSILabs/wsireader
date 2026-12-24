package tiff

import (
	"errors"
	"fmt"
	"io"
	"math"
)

// ReadAtFull is io.ReaderAt.ReadAt wrapped to tolerate the "full buffer + io.EOF"
// case that ReadAt is permitted to return per the stdlib contract. It returns
// nil iff the full buffer was filled, regardless of whether err was nil or EOF.
// Any short read or other error is surfaced to the caller.
//
// Per io.ReaderAt's documented contract: "If the n = len(p) bytes returned by
// ReadAt are at the end of the input source, ReadAt may return either
// err == EOF or err == nil." A naive err != nil check therefore spuriously
// fails on backends (e.g. bytes.Reader) that return the EOF flavor whenever a
// read lands exactly at end-of-input — which is a legitimate layout for the
// last strip or tile of a TIFF.
//
// An empty buf reads nothing and returns nil whatever off is, as CheckRange
// passes a zero-length range at any offset: a backend would refuse an offset
// past its end or one of 2⁶³ or more (negative here), and TileInto then failed
// on a zero-length tile that Tile and TileReader return empty.
func ReadAtFull(r io.ReaderAt, buf []byte, off int64) error {
	if len(buf) == 0 {
		return nil
	}
	n, err := r.ReadAt(buf, off)
	if err != nil && !(errors.Is(err, io.EOF) && n == len(buf)) {
		return err
	}
	if n != len(buf) {
		return fmt.Errorf("short read at %d: got %d, want %d", off, n, len(buf))
	}
	return nil
}

// InFile reports whether the byte range [off, off+n) lies inside a file
// of size bytes. It cannot overflow, so offsets and byte counts read from
// the file can be passed as they are (#106).
func InFile(size int64, off, n uint64) bool {
	return size >= 0 && off <= uint64(size) && n <= uint64(size)-off
}

// CheckRange returns nil if [off, off+n) lies inside a file of size bytes,
// and otherwise an error wrapping io.ErrUnexpectedEOF. Readers that read
// into a caller's buffer check with it before slicing by n. A zero-length
// range reads nothing, so its offset isn't checked (as before #106); a
// length past an int (32-bit builds) can't be allocated and fails.
func CheckRange(size int64, off, n uint64) error {
	if n == 0 {
		return nil
	}
	if !InFile(size, off, n) {
		return fmt.Errorf("tiff: byte range offset=%d length=%d runs past the end of the %d-byte file: %w",
			off, n, size, io.ErrUnexpectedEOF)
	}
	if n > math.MaxInt {
		return fmt.Errorf("tiff: byte range offset=%d length=%d exceeds the platform's int range", off, n)
	}
	return nil
}

// ReadRange reads the n bytes at off from r, a source of size bytes. A
// range that runs past the end of the source fails before anything is
// allocated, so a byte count read from the file can't allocate more than
// the file holds (#106).
func ReadRange(r io.ReaderAt, size int64, off, n uint64) ([]byte, error) {
	if err := CheckRange(size, off, n); err != nil {
		return nil, err
	}
	if n == 0 {
		// Nothing to read: an offset of 2⁶³ or more would be negative.
		return []byte{}, nil
	}
	buf := make([]byte, n)
	if err := ReadAtFull(r, buf, int64(off)); err != nil {
		return nil, err
	}
	return buf, nil
}

// SectionReader returns a reader over the n bytes at off of r, a source of
// size bytes, once CheckRange passes: the streaming counterpart of
// ReadRange, for TileReader. io.NewSectionReader takes the offset as an
// int64, so a stored offset of 2⁶³ or more would turn negative and make
// reading the section panic (a fuzzed BigTIFF BIF did), and a range past
// the end would stream short without an error. A zero-length range reads
// nothing, as in CheckRange.
func SectionReader(r io.ReaderAt, size int64, off, n uint64) (*io.SectionReader, error) {
	if err := CheckRange(size, off, n); err != nil {
		return nil, err
	}
	if n == 0 {
		return io.NewSectionReader(r, 0, 0), nil
	}
	return io.NewSectionReader(r, int64(off), int64(n)), nil
}

// Location returns the n bytes at off of a source of size bytes as
// TileLocation reports them, once CheckRange passes. Unchecked, a stored
// offset or count of 2⁶³ or more came back negative, and a range past the
// end was reported for a tile that Tile refuses. A zero-length range is
// reported at offset 0: CheckRange passes it at any offset.
func Location(size int64, off, n uint64) (int64, int64, error) {
	if err := CheckRange(size, off, n); err != nil {
		return 0, 0, err
	}
	if n == 0 {
		return 0, 0, nil
	}
	return int64(off), int64(n), nil
}

// Sparse reports whether a tile table entry marks an empty tile: offset and
// byte count both 0. That is how GDAL stores a block it leaves out
// (SPARSE_OK=TRUE), and tifffile, OpenSlide and Bio-Formats read such a tile
// as empty rather than failing (#138). A byte count of 0 at a nonzero
// offset is a damaged table, not this convention.
func Sparse(off, n uint64) bool { return off == 0 && n == 0 }

// CheckStrips checks the strips of one image, offs[i] and counts[i] in a
// file of size bytes, and returns their total byte count. Each strip must
// lie inside the file, and together they may hold no more than the file:
// one image's strips don't share bytes, so a larger total means
// overlapping ranges, which would let a small file make a reader allocate
// many times its size (#106).
func CheckStrips(size int64, offs, counts []uint64) (uint64, error) {
	if len(offs) != len(counts) {
		return 0, fmt.Errorf("tiff: %d strip offsets and %d byte counts", len(offs), len(counts))
	}
	var total uint64
	for i, n := range counts {
		if err := CheckRange(size, offs[i], n); err != nil {
			return 0, fmt.Errorf("strip %d: %w", i, err)
		}
		// total ≤ size before this strip and n ≤ size, so neither side
		// can wrap.
		if n > uint64(size)-total {
			return 0, fmt.Errorf("tiff: %d strips total more than the %d-byte file (overlapping ranges)", len(counts), size)
		}
		total += n
	}
	return total, nil
}

// ReadStrips reads every strip of one image from r, a source of size
// bytes. CheckStrips runs first, so nothing is allocated for strips that
// run past the end of the file or overlap.
func ReadStrips(r io.ReaderAt, size int64, offs, counts []uint64) ([][]byte, error) {
	if _, err := CheckStrips(size, offs, counts); err != nil {
		return nil, err
	}
	strips := make([][]byte, len(offs))
	for i := range offs {
		buf := make([]byte, counts[i])
		if err := ReadAtFull(r, buf, int64(offs[i])); err != nil {
			return nil, fmt.Errorf("strip %d: %w", i, err)
		}
		strips[i] = buf
	}
	return strips, nil
}
