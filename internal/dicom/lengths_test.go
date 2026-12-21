package dicom

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// nestedInstance is a small instance whose Optical Path Sequence
// (0048,0105) has a defined length and holds one defined-length item with
// an ICC Profile (0028,2000) declaring iccLength bytes, of which it stores
// stored. Explicit VR unless implicit; Pixel Data follows.
func nestedInstance(iccLength uint32, stored int, implicit bool) []byte {
	ts := explicitLE
	if implicit {
		ts = "1.2.840.10008.1.2"
	}
	var item dsWriter
	item.implicit = implicit
	item.tag(0x0028, 0x2000)
	item.header("OB", iccLength)
	item.Write(make([]byte, stored))
	var seq dsWriter
	seq.tag(0xFFFE, 0xE000)
	seq.u32raw(uint32(item.Len()))
	seq.Write(item.Bytes())

	w := dsWriter{implicit: implicit}
	w.Write(fileMeta(ts))
	w.str(0x0008, 0x0016, "UI", WSMStorageUID+"\x00")
	w.el(0x0048, 0x0105, "SQ", seq.Bytes())
	w.el(0x7FE0, 0x0010, "OB", []byte{1, 2, 3, 4})
	return w.Bytes()
}

// TestNestedLengthsChecked: the dataset parser allocates a value at its
// declared length before reading it, so the walk checks the lengths of
// elements inside defined-length sequences and items against their
// container. A 6 KB fuzzed file declaring 32 MB inside a sequence made
// ParseInstance allocate 32 MB; up to 4 GB is possible.
func TestNestedLengthsChecked(t *testing.T) {
	for _, c := range []struct {
		name     string
		b        []byte
		wantErr  bool
		implicit bool
	}{
		{"intact", nestedInstance(16, 16, false), false, false},
		{"intact, implicit VR", nestedInstance(16, 16, true), false, true},
		{"past its item, inside the file", nestedInstance(64, 16, false), true, false},
		{"32 MB declared", nestedInstance(32<<20, 16, false), true, false},
		{"32 MB declared, implicit VR (a sequence by the dictionary)", nestedInstance(32<<20, 16, true), true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := LocatePixelData(bytes.NewReader(c.b), int64(len(c.b)))
			if c.wantErr != (err != nil) {
				t.Fatalf("LocatePixelData: %v, want error %v", err, c.wantErr)
			}
			if c.wantErr && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("err = %v, want an overrun (io.ErrUnexpectedEOF)", err)
			}
			p := filepath.Join(t.TempDir(), "i.dcm")
			if err := os.WriteFile(p, c.b, 0o644); err != nil {
				t.Fatal(err)
			}
			var perr error
			got := testutil.AllocatedBytes(func() { _, perr = ParseInstance(p) })
			if c.wantErr != (perr != nil) {
				t.Errorf("ParseInstance: %v, want error %v", perr, c.wantErr)
			}
			if got > 1<<20 {
				t.Errorf("ParseInstance allocated %d bytes for a %d-byte file", got, len(c.b))
			}
		})
	}
}

// TestFallbackNeedsAWalkedFile: a file the walk can't follow to its end is
// refused, not handed whole to the dataset parser. Big Endian and Deflated
// files were parsed whole, unchecked; their pixels were never located.
func TestFallbackNeedsAWalkedFile(t *testing.T) {
	for _, ts := range []string{"1.2.840.10008.1.2.2", "1.2.840.10008.1.2.1.99"} {
		b := fileMeta(ts)
		b = binary.LittleEndian.AppendUint32(b, 0) // a few bytes of data set
		p := filepath.Join(t.TempDir(), "i.dcm")
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ParseInstance(p); !errors.Is(err, errUnsupportedEncoding) {
			t.Errorf("%s: err = %v, want errUnsupportedEncoding", ts, err)
		}
	}
	// A file without Pixel Data, walked to its end, still parses whole.
	noPD := fileMeta(explicitLE)
	noPD = append(noPD, 0x08, 0x00, 0x70, 0x00, 'L', 'O', 4, 0, 'A', 'c', 'm', 'e')
	p := filepath.Join(t.TempDir(), "nopd.dcm")
	if err := os.WriteFile(p, noPD, 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := ParseInstance(p)
	if err != nil || in.PixelData.Located() || !strings.Contains(in.Manufacturer, "Acme") {
		t.Errorf("no Pixel Data: %+v, %v; want the attributes, pixels not located", in.PixelData, err)
	}
}
