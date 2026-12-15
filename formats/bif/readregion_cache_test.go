package bif_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestStitchedReadRegionDecodesOnce guards opentile-go#140: a whole-level ReadRegion of a
// coarse stitched level must not re-decode the stored tile once per subtile.
// Before the fix it fetched outside the decoded-frame cache, so a level built
// from a single stored tile decoded it once per L0 frame: Ventana-1 L5 took
// 3.7 s, OS-1 L9 51 s, against ~10 ms now. The bound is loose enough for -race
// on a slow runner and still far below the old cost. ReadRegion must also stay
// byte-identical to StitchedTileInto over the same rectangle.
func TestStitchedReadRegionDecodesOnce(t *testing.T) {
	const maxPixels = 1024 * 1024
	const bound = 1500 * time.Millisecond
	for _, name := range []string{"Ventana-1.bif", "OS-1.bif", "OS-2.bif"} {
		t.Run(name, func(t *testing.T) {
			dir := os.Getenv("WSIREADER_TESTDIR")
			path := filepath.Join(dir, "bif", name)
			if _, err := os.Stat(path); dir == "" || err != nil {
				t.Skip(name + " absent")
			}
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			checked := 0
			for _, l := range s.Default().Levels {
				if !l.Overlapping || l.Size.W*l.Size.H > maxPixels {
					continue
				}
				start := time.Now()
				got, err := l.ReadRegion(wsireader.Region{Size: l.Size})
				elapsed := time.Since(start)
				testutil.SkipIfNoDecode(t, err)
				if err != nil {
					t.Fatalf("L%d ReadRegion: %v", l.Index, err)
				}
				if elapsed > bound {
					t.Errorf("L%d (%dx%d): whole-level ReadRegion took %v (> %v): stored tile re-decoded per subtile?", l.Index, l.Size.W, l.Size.H, elapsed, bound)
				}
				want := decoder.NewImageFormat(l.Size.W, l.Size.H, got.Format)
				if err := l.StitchedTileInto(0, 0, want); err != nil {
					t.Fatalf("L%d StitchedTileInto: %v", l.Index, err)
				}
				if !bytes.Equal(got.Pix, want.Pix) {
					t.Errorf("L%d: ReadRegion differs from StitchedTileInto", l.Index)
				}
				checked++
			}
			if checked == 0 {
				t.Fatal("no stitched level small enough to check")
			}
		})
	}
}
