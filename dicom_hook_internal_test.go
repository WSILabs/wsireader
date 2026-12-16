package wsireader

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDICOMHookRefusalReported: OpenFile falls through to the other formats
// only on the bare ErrUnsupportedFormat from the DICOM hook ("not DICOM").
// A refusal that wraps it (a DICOM series the reader recognizes and
// refuses, #42 step 4) is reported with its message, not replaced by
// "unknown format".
func TestDICOMHookRefusalReported(t *testing.T) {
	saved := dicomPathOpenHook
	defer func() { dicomPathOpenHook = saved }()
	path := filepath.Join(t.TempDir(), "x.bin")
	if err := os.WriteFile(path, []byte("not a slide at all"), 0o644); err != nil {
		t.Fatal(err)
	}

	refusal := fmt.Errorf("dicom: 12 of 16 bits stored: %w", ErrUnsupportedFormat)
	dicomPathOpenHook = func(string) (any, error) { return nil, refusal }
	if _, err := OpenFile(path); !errors.Is(err, ErrUnsupportedFormat) || !strings.Contains(err.Error(), "12 of 16 bits stored") {
		t.Errorf("wrapped refusal: err %v, want it reported", err)
	}

	dicomPathOpenHook = func(string) (any, error) { return nil, ErrUnsupportedFormat }
	if _, err := OpenFile(path); err == nil || strings.Contains(err.Error(), "bits stored") {
		t.Errorf("bare sentinel: err %v, want the other formats' failure", err)
	}
}
