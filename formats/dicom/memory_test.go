package dicom

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Opening or listing a series must not read the pixel data into memory
// (wsireader#21): the Grundium series' level-0 instance is 327 MB, and
// opening it used to allocate all of it.
func TestOpenAndListAllocateHeadersOnly(t *testing.T) {
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	dir := filepath.Join(base, "dicom", "scan_621_grundium_dicom")
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	const limit = 32 << 20
	allocated := func(f func()) uint64 {
		var m0, m1 runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m0)
		f()
		runtime.ReadMemStats(&m1)
		return m1.TotalAlloc - m0.TotalAlloc
	}
	if n := allocated(func() {
		if _, err := ListWSMSeries(dir); err != nil {
			t.Fatalf("ListWSMSeries: %v", err)
		}
	}); n > limit {
		t.Errorf("ListWSMSeries allocated %d MB, want < %d MB", n>>20, limit>>20)
	}
	var tl *Tiler
	if n := allocated(func() {
		var err error
		if tl, err = OpenSeries(dir); err != nil {
			t.Fatalf("OpenSeries: %v", err)
		}
	}); n > limit {
		t.Errorf("OpenSeries allocated %d MB, want < %d MB", n>>20, limit>>20)
	}
	defer tl.Close()
	if _, err := tl.ImageRawTile(0, 0, 0, 0); err != nil {
		t.Errorf("tile (0,0): %v", err)
	}
}
