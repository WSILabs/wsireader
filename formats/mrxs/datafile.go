package mrxs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// dataHeaderSize is the size of every data file's header: a 5-char version,
// a 32-byte SLIDE_ID field, a 3-byte file number and 256 bytes of padding.
// Image data starts after it (296 in every record of every sample).
const dataHeaderSize = 5 + 32 + 3 + 256

// dataFile is one open DataNNNN.dat: memory-mapped, or an *os.File read with
// ReadAt. Mapping matters on Windows, where (*os.File).ReadAt holds a
// per-file lock (it seeks), so parallel raw-tile reads serialized and got
// slower with more goroutines (#39).
type dataFile struct {
	path string
	r    readerAtCloser
	size int64
}

type readerAtCloser interface {
	io.ReaderAt
	io.Closer
}

// openMmap maps a file read-only; a variable so tests can make mapping fail.
var openMmap = func(path string) (readerAtCloser, int64, error) {
	m, err := tiff.OpenMmap(path)
	if err != nil {
		return nil, 0, err
	}
	return m, m.Size(), nil
}

// openBacked opens path for reading with backing b (see OpenBacking).
func openBacked(path string, b wsireader.Backing) (readerAtCloser, int64, error) {
	if b == wsireader.BackingAuto || b == wsireader.BackingMmap {
		r, size, err := openMmap(path)
		if err == nil {
			return r, size, nil
		}
		var pe *fs.PathError
		if errors.As(err, &pe) && pe.Op == "open" {
			return nil, 0, err // missing or unreadable: not a mapping problem
		}
		if b == wsireader.BackingMmap {
			return nil, 0, fmt.Errorf("%w: %v", wsireader.ErrMmapUnavailable, err)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, fi.Size(), nil
}

// openDataFile opens a data file with backing b and checks its header against
// the slide: the SLIDE_ID field holds either the 32-char ID in ASCII, or
// (newer writers) its first 16 characters in UTF-16LE. The 3-byte file number
// is checked where it survives: all three ASCII digits, or the leading digit
// of the UTF-16LE form, whose other bytes are cut off.
func openDataFile(path, slideID string, number int, b wsireader.Backing) (*dataFile, error) {
	r, size, err := openBacked(path, b)
	if err != nil {
		return nil, fmt.Errorf("mrxs: data file %d: %w", number, err)
	}
	var h [5 + 32 + 3]byte
	if n, err := r.ReadAt(h[:], 0); n < len(h) {
		r.Close()
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return nil, fmt.Errorf("mrxs: data file %s: header: %w", path, err)
	}
	if err := checkDataHeader(h[:], slideID, number); err != nil {
		r.Close()
		return nil, fmt.Errorf("mrxs: data file %s: %w", path, err)
	}
	return &dataFile{path: path, r: r, size: size}, nil
}

// checkDataHeader validates the SLIDE_ID and file number fields of a data
// file header h (version, ID, number).
func checkDataHeader(h []byte, slideID string, number int) error {
	id, num := h[5:37], h[37:40]
	want := fmt.Sprintf("%03d", number)
	if string(id) == slideID {
		if string(num) != want {
			return fmt.Errorf("file number field %q, want %q", num, want)
		}
		return nil
	}
	if len(slideID) >= 16 && string(id) == utf16LE(slideID[:16]) {
		if num[0] != want[0] || num[1] != 0 {
			return fmt.Errorf("file number field % x doesn't start with %q", num, want[:1])
		}
		return nil
	}
	return fmt.Errorf("belongs to another slide: SLIDE_ID field % x, want %q", id, slideID)
}

// utf16LE encodes an ASCII string as UTF-16LE.
func utf16LE(s string) string {
	b := make([]byte, 0, 2*len(s))
	for i := 0; i < len(s); i++ {
		b = append(b, s[i], 0)
	}
	return string(b)
}

// check reports whether length bytes at offset lie in the file's data.
func (d *dataFile) check(offset, length uint32) error {
	if int64(offset)+int64(length) > d.size {
		return fmt.Errorf("mrxs: %s: %d bytes at %d run past the end (%d bytes)", d.path, length, offset, d.size)
	}
	if int64(offset) < dataHeaderSize {
		return fmt.Errorf("mrxs: %s: data offset %d is inside the header", d.path, offset)
	}
	return nil
}

// read returns the length bytes at offset, checked against the file size.
func (d *dataFile) read(offset, length uint32) ([]byte, error) {
	if err := d.check(offset, length); err != nil {
		return nil, err
	}
	b := make([]byte, length)
	if n, err := d.r.ReadAt(b, int64(offset)); n < len(b) {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return nil, fmt.Errorf("mrxs: %s: read %d bytes at %d: %w", d.path, length, offset, err)
	}
	return b, nil
}

func (d *dataFile) close() error { return d.r.Close() }
