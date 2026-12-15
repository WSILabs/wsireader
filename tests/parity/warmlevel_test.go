package parity

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// TestWarmLevelBoundaries pins the v0.9 contract:
//
//   - WarmLevel(-1) and WarmLevel(N) where N == len(Levels())
//     return ErrLevelOutOfRange (or err.Is(...) match).
//   - WarmLevel on a valid level returns nil.
//   - WarmLevel on every fixture's level 0 succeeds without error.
//
// The actual page-cache effect can't be observed portably from Go;
// this test exists to gate the no-op fallback behavior + error
// contract. The cold-cache speedup is captured in the benchgate
// bench (see perf_baseline_test.go) when run with cache flushed.
func TestWarmLevelBoundaries(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}

	fixtures := []struct{ subdir, name string }{
		{"svs", "CMU-1-Small-Region.svs"},
		{"ndpi", "CMU-1.ndpi"},
		{"philips-tiff", "Philips-1.tiff"},
		{"ome-tiff", "Leica-1.ome.tiff"},
		{"bif", "Ventana-1.bif"},
		{"ife", "cervix_2x_jpeg.iris"},
	}

	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			path := filepath.Join(dir, fx.subdir, fx.name)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("%s not present", path)
			}
			tiler, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatalf("OpenFile: %v", err)
			}
			defer tiler.Close()

			levels := tiler.Default().Levels
			if err := mustLevel(t, tiler, 0).Warm(); err != nil {
				t.Errorf("WarmLevel(0): %v", err)
			}
			// Last level — typically tiny, fast.
			if err := mustLevel(t, tiler, len(levels)-1).Warm(); err != nil {
				t.Errorf("WarmLevel(last): %v", err)
			}

			// Out-of-range level indices surface via Plane.Level.
			if _, err := tiler.Default().Level(-1); !errors.Is(err, wsireader.ErrLevelOutOfRange) {
				t.Errorf("Level(-1): got %v, want ErrLevelOutOfRange", err)
			}
			if _, err := tiler.Default().Level(len(levels)); !errors.Is(err, wsireader.ErrLevelOutOfRange) {
				t.Errorf("Level(N): got %v, want ErrLevelOutOfRange", err)
			}
		})
	}
}
