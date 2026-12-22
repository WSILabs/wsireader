package tiff

import (
	"bytes"
	"errors"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

func TestInFile(t *testing.T) {
	const max64 = math.MaxUint64
	for _, tc := range []struct {
		size   int64
		off, n uint64
		want   bool
	}{
		{10, 0, 10, true},
		{10, 0, 11, false},
		{10, 5, 5, true},
		{10, 5, 6, false},
		{10, 10, 0, true}, // empty range at the end
		{10, 11, 0, false},
		{10, 9, 1, true},
		{0, 0, 0, true},
		{0, 0, 1, false},
		{-1, 0, 0, false}, // negative size: nothing is in the file
		{math.MaxInt64, math.MaxInt64, 0, true},
		{math.MaxInt64, math.MaxInt64, 1, false},
		{math.MaxInt64, 0, math.MaxInt64, true},
		// off + n wraps past 2^64 to something small.
		{10, max64, 1, false},
		{10, 1, max64, false},
		{10, 1 << 63, 1 << 63, false},
		{math.MaxInt64, max64 - 4, 5, false},
	} {
		if got := InFile(tc.size, tc.off, tc.n); got != tc.want {
			t.Errorf("InFile(%d, %d, %d) = %v, want %v", tc.size, tc.off, tc.n, got, tc.want)
		}
	}
}

func TestCheckRange(t *testing.T) {
	if err := CheckRange(10, 2, 8); err != nil {
		t.Errorf("CheckRange(10, 2, 8) = %v, want nil", err)
	}
	if err := CheckRange(10, 2, 9); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("CheckRange(10, 2, 9) = %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestReadRange(t *testing.T) {
	src := []byte("0123456789")
	r := bytes.NewReader(src)
	size := int64(len(src))

	got, err := ReadRange(r, size, 2, 5)
	if err != nil || string(got) != "23456" {
		t.Errorf("ReadRange(2, 5) = %q, %v; want \"23456\"", got, err)
	}
	// The last bytes: bytes.Reader returns io.EOF with a full buffer.
	got, err = ReadRange(r, size, 7, 3)
	if err != nil || string(got) != "789" {
		t.Errorf("ReadRange(7, 3) = %q, %v; want \"789\"", got, err)
	}
	got, err = ReadRange(r, size, 10, 0)
	if err != nil || len(got) != 0 {
		t.Errorf("ReadRange(10, 0) = %q, %v; want empty", got, err)
	}
	if _, err := ReadRange(r, size, 7, 4); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("ReadRange(7, 4) err = %v, want io.ErrUnexpectedEOF", err)
	}
	// A size larger than the reader holds: the range check passes and the
	// short read still fails.
	if _, err := ReadRange(r, 100, 8, 4); err == nil {
		t.Error("ReadRange past the reader's end with an overstated size: want an error")
	}
}

// A byte count far beyond the file fails before it is allocated.
func TestReadRangeHugeCountAllocatesNothing(t *testing.T) {
	r := bytes.NewReader(make([]byte, 4096))
	for _, n := range []uint64{256 << 20, 1 << 40, 1 << 62, math.MaxUint64} {
		var err error
		alloc := testutil.AllocatedBytes(func() { _, err = ReadRange(r, 4096, 16, n) })
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("ReadRange(n=%d) err = %v, want io.ErrUnexpectedEOF", n, err)
		}
		if alloc > 64<<10 {
			t.Errorf("ReadRange(n=%d) allocated %d bytes, want < 64 KiB", n, alloc)
		}
	}
}

// countingReaderAt counts ReadAt calls and fails once there have been more
// than limit, so a walk that doesn't stop at the end of the file ends
// quickly with an error.
type countingReaderAt struct {
	r     io.ReaderAt
	calls int
	limit int
}

var errTooManyReads = errors.New("too many reads")

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	c.calls++
	if c.calls > c.limit {
		return 0, errTooManyReads
	}
	return c.r.ReadAt(p, off)
}

// TouchPages stops at the end of the file: a huge length read from a
// damaged file doesn't walk the pages past it (#106).
func TestTouchPagesStopsAtEOF(t *testing.T) {
	size := 3 * pageSize
	cr := &countingReaderAt{r: bytes.NewReader(make([]byte, size)), limit: 1000}
	if err := TouchPages(cr, 0, 1<<40); err != nil {
		t.Fatalf("TouchPages over a %d-byte file with length 2^40: %v", size, err)
	}
	// One read per page in the file, then one that hits the end.
	if cr.calls != 4 {
		t.Errorf("TouchPages made %d reads, want 4", cr.calls)
	}
}

func TestReadStrips(t *testing.T) {
	src := []byte("0123456789")
	r := bytes.NewReader(src)
	size := int64(len(src))

	got, err := ReadStrips(r, size, []uint64{0, 4, 8}, []uint64{4, 4, 2})
	if err != nil || len(got) != 3 || string(got[0]) != "0123" || string(got[1]) != "4567" || string(got[2]) != "89" {
		t.Errorf("ReadStrips of three strips = %q, %v", got, err)
	}
	if total, err := CheckStrips(size, []uint64{0, 4, 8}, []uint64{4, 4, 2}); err != nil || total != 10 {
		t.Errorf("CheckStrips = %d, %v; want 10, nil", total, err)
	}
	for _, tc := range []struct {
		name         string
		offs, counts []uint64
		want         string
	}{
		{"past the end", []uint64{0, 8}, []uint64{4, 4}, "past the end"},
		{"overlapping", []uint64{0, 2}, []uint64{6, 6}, "total more than"},
		{"each the whole file", []uint64{0, 0, 0}, []uint64{10, 10, 10}, "total more than"},
		// The counts sum to 2^64 + 2: a plain sum would wrap to 2.
		{"sum wraps", []uint64{0, 0}, []uint64{1 << 63, 1<<63 + 2}, "past the end"},
		{"mismatched tables", []uint64{0, 4}, []uint64{4}, "byte counts"},
	} {
		if _, err := ReadStrips(r, size, tc.offs, tc.counts); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one containing %q", tc.name, err, tc.want)
		}
	}
}

// Many strips that each cover the whole file are refused before any of
// them is allocated (#106).
func TestReadStripsOverlapAllocatesNothing(t *testing.T) {
	const size = 1 << 20
	r := bytes.NewReader(make([]byte, size))
	offs, counts := make([]uint64, 1000), make([]uint64, 1000)
	for i := range counts {
		counts[i] = size
	}
	var err error
	n := testutil.AllocatedBytes(func() { _, err = ReadStrips(r, size, offs, counts) })
	if err == nil || !strings.Contains(err.Error(), "total more than") {
		t.Errorf("err = %v, want strips totaling more than the file", err)
	}
	if n > 64<<10 {
		t.Errorf("allocated %d bytes, want < 64 KiB", n)
	}
}

// A zero-length range reads nothing, so its offset isn't checked, even past
// the end of the file (as before #106: a zero-byte strip may carry any
// offset).
func TestZeroLengthRange(t *testing.T) {
	if err := CheckRange(10, 1<<40, 0); err != nil {
		t.Errorf("CheckRange of 0 bytes past the end: %v", err)
	}
	if b, err := ReadRange(bytes.NewReader(make([]byte, 10)), 10, 20, 0); err != nil || len(b) != 0 {
		t.Errorf("ReadRange of 0 bytes past the end = %v, %v; want empty, nil", b, err)
	}
	if _, err := CheckStrips(10, []uint64{0, 99}, []uint64{10, 0}); err != nil {
		t.Errorf("CheckStrips with an empty strip past the end: %v", err)
	}
	// Past an int64 too: nothing is read, so the offset never turns
	// negative.
	if b, err := ReadRange(bytes.NewReader(make([]byte, 10)), 10, 1<<63, 0); err != nil || len(b) != 0 {
		t.Errorf("ReadRange of 0 bytes at 2^63 = %v, %v; want empty, nil", b, err)
	}
	// ReadAtFull of nothing reads nothing: bytes.Reader refuses the
	// negative offset 2⁶³ becomes, and TileInto failed on an empty tile
	// that Tile returns.
	if err := ReadAtFull(bytes.NewReader(make([]byte, 10)), nil, math.MinInt64); err != nil {
		t.Errorf("ReadAtFull of 0 bytes at a negative offset: %v", err)
	}
	sr, err := SectionReader(bytes.NewReader(make([]byte, 10)), 10, math.MaxUint64, 0)
	if err != nil {
		t.Fatalf("SectionReader of 0 bytes at 2^64-1: %v", err)
	}
	if b, err := io.ReadAll(sr); err != nil || len(b) != 0 {
		t.Errorf("SectionReader of 0 bytes at 2^64-1 read %v, %v; want empty, nil", b, err)
	}
}

// SectionReader streams the bytes ReadRange reads, and refuses the ranges
// it refuses. An offset of 2⁶³ or more would be negative as an int64:
// io.NewSectionReader's Read then panicked on a fuzzed BigTIFF BIF.
func TestSectionReader(t *testing.T) {
	src := []byte("0123456789")
	r := bytes.NewReader(src)
	size := int64(len(src))
	for _, tc := range []struct{ off, n uint64 }{{2, 5}, {7, 3}, {0, 10}} {
		sr, err := SectionReader(r, size, tc.off, tc.n)
		if err != nil {
			t.Errorf("SectionReader(%d, %d): %v", tc.off, tc.n, err)
			continue
		}
		want, _ := ReadRange(r, size, tc.off, tc.n)
		if got, err := io.ReadAll(sr); err != nil || !bytes.Equal(got, want) {
			t.Errorf("SectionReader(%d, %d) read %q, %v; want %q", tc.off, tc.n, got, err, want)
		}
	}
	for _, tc := range []struct{ off, n uint64 }{
		{7, 4},                  // past the end
		{1 << 63, 4},            // negative as an int64
		{math.MaxUint64 - 4, 4}, // -5 as an int64
		{math.MaxInt64, 1},      // positive, past the end
		{1, math.MaxUint64},     // off + n wraps
		{1 << 63, 1 << 63},      // off + n wraps to 0
	} {
		sr, err := SectionReader(r, size, tc.off, tc.n)
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("SectionReader(%d, %d) err = %v, want io.ErrUnexpectedEOF", tc.off, tc.n, err)
		}
		if sr != nil {
			t.Errorf("SectionReader(%d, %d) returned a reader with the error", tc.off, tc.n)
		}
	}
}

// Location reports the ranges CheckRange passes as they are, and refuses
// the rest: unchecked, an offset or count of 2⁶³ or more came back
// negative. A zero-length range is reported at offset 0.
func TestLocation(t *testing.T) {
	const size = 10
	for _, tc := range []struct{ off, n uint64 }{{2, 5}, {7, 3}, {0, 10}} {
		off, n, err := Location(size, tc.off, tc.n)
		if err != nil || uint64(off) != tc.off || uint64(n) != tc.n {
			t.Errorf("Location(%d, %d) = %d, %d, %v; want them back", tc.off, tc.n, off, n, err)
		}
	}
	for _, off := range []uint64{10, 1 << 40, 1 << 63, math.MaxUint64} {
		if o, n, err := Location(size, off, 0); err != nil || o != 0 || n != 0 {
			t.Errorf("Location(%d, 0) = %d, %d, %v; want 0, 0, nil", off, o, n, err)
		}
	}
	for _, tc := range []struct{ off, n uint64 }{
		{7, 4}, {1 << 63, 4}, {math.MaxUint64 - 4, 4}, {math.MaxInt64, 1}, {1, math.MaxUint64}, {1 << 63, 1 << 63},
	} {
		if off, n, err := Location(size, tc.off, tc.n); !errors.Is(err, io.ErrUnexpectedEOF) || off != 0 || n != 0 {
			t.Errorf("Location(%d, %d) = %d, %d, %v; want io.ErrUnexpectedEOF", tc.off, tc.n, off, n, err)
		}
	}
}
