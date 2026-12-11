package dicom_test

import (
	"crypto/sha256"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// TestDICOMBackingParity verifies that DICOM uses a uniform mmap-copy opener
// regardless of the requested Backing, so mmap and pread return identical bytes.
func TestDICOMBackingParity(t *testing.T) {
	dir := leica4(t) // from open_test.go (same package _test)
	probe := func(backing wsireader.Backing) string {
		s, err := wsireader.OpenFile(dir, wsireader.WithBacking(backing))
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		defer s.Close()
		b, err := mustLevel(t, s, 2).Tile(3, 3)
		if err != nil {
			t.Fatalf("rawtile: %v", err)
		}
		h := sha256.Sum256(b)
		return string(h[:])
	}
	if probe(wsireader.BackingMmap) != probe(wsireader.BackingPread) {
		t.Error("mmap vs pread raw tile differ")
	}
}
