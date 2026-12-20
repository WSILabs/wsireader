package ife

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// An IMAGE_BYTES block whose sizes claim more than the file holds fails
// before allocating them (they come from the file: up to 4 GiB).
func TestReadImageBytesPastEOF(t *testing.T) {
	const off = 8
	file := make([]byte, off+imageBytesHeaderSize+4)
	hdr := file[off:]
	binary.LittleEndian.PutUint64(hdr[0:8], off)
	binary.LittleEndian.PutUint16(hdr[8:10], recoverImageBytes)
	binary.LittleEndian.PutUint16(hdr[10:12], 2)
	binary.LittleEndian.PutUint32(hdr[12:16], 64<<20)

	var err error
	n := testutil.AllocatedBytes(func() {
		_, _, err = readImageBytes(bytes.NewReader(file), off, int64(len(file)), int64(len(file)))
	})
	if err == nil {
		t.Fatal("IMAGE_BYTES claiming 64 MiB in a 28-byte file: no error")
	}
	if n > 1<<20 {
		t.Errorf("allocated %d bytes before refusing, want ≤ %d", n, 1<<20)
	}

	// The same block with sizes that fit reads its title and image.
	binary.LittleEndian.PutUint32(hdr[12:16], 2)
	copy(file[off+imageBytesHeaderSize:], "abXY")
	title, img, err := readImageBytes(bytes.NewReader(file), off, int64(len(file)), int64(len(file)))
	if err != nil || title != "ab" || string(img) != "XY" {
		t.Errorf("readImageBytes = %q, %q, %v; want \"ab\", \"XY\"", title, img, err)
	}
}
