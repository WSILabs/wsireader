package ife

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// imageArrayFile builds an IMAGE_ARRAY at offset 8 with n entries, all
// naming one IMAGE_BYTES block (title "label", image of size bytes).
func imageArrayFile(n, size int) ([]byte, uint64) {
	le := binary.LittleEndian
	const arrayAt = 8
	block := uint64(arrayAt + blockHeaderValidation + n*imageEntrySize)
	b := make([]byte, arrayAt)
	b = le.AppendUint64(b, arrayAt)
	b = le.AppendUint16(b, recoverImageArray)
	b = le.AppendUint16(b, imageEntrySize)
	b = le.AppendUint32(b, uint32(n))
	for i := 0; i < n; i++ {
		b = le.AppendUint64(b, block)
		b = le.AppendUint32(b, 1) // width
		b = le.AppendUint32(b, 1) // height
		b = append(b, 2, 0, 0, 0) // JPEG, format, orientation
	}
	b = le.AppendUint64(b, block)
	b = le.AppendUint16(b, recoverImageBytes)
	b = le.AppendUint16(b, 5)
	b = le.AppendUint32(b, uint32(size))
	b = append(b, "label"...)
	return append(b, make([]byte, size)...), arrayAt
}

// Image entries naming the same block are refused once the images total
// more than the file, before each copy is read and kept (#110).
func TestRepeatedImageBlocksRefused(t *testing.T) {
	file, at := imageArrayFile(100, 64<<10)
	var err error
	n := testutil.AllocatedBytes(func() { _, err = readImageArray(bytes.NewReader(file), at, int64(len(file))) })
	if err == nil || !strings.Contains(err.Error(), "images total more than") {
		t.Fatalf("100 entries naming one 64 KiB block: err = %v, want images totaling more than the file", err)
	}
	if n > 1<<20 {
		t.Errorf("allocated %d bytes before refusing, want ≤ %d", n, 1<<20)
	}

	file, at = imageArrayFile(1, 64<<10)
	imgs, err := readImageArray(bytes.NewReader(file), at, int64(len(file)))
	if err != nil || len(imgs) != 1 {
		t.Fatalf("one image: %d images, %v", len(imgs), err)
	}
	if b, _ := imgs[0].Bytes(); len(b) != 64<<10 {
		t.Errorf("image is %d bytes, want %d", len(b), 64<<10)
	}
}
