package mrxs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestFuzzSeeds writes a seed for tests/fuzz's FuzzOpenMRXS (see
// testutil.FuzzSeedEnv): the synthetic slide (an 8×4 image grid in 2×2
// camera frames, six images stored, a label, camera positions) with JPEG
// pictures, as its Slidedat.ini, Index.dat and Data0000.dat.
func TestFuzzSeeds(t *testing.T) {
	s := newSynthSlide()
	s.pictures = true
	dir := t.TempDir()
	s.write(t, dir)
	for _, name := range []string{"Slidedat.ini", "Index.dat", "Data0000.dat"} {
		b, err := os.ReadFile(filepath.Join(dir, "S", name))
		if err != nil {
			t.Fatal(err)
		}
		testutil.WriteFuzzSeed(t, "mrxs/jpeg/"+name, b)
	}
}
