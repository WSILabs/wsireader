package leicascn

import (
	"os"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/internal/tiff"
)

// TestNewTiledRegionIFDOutOfRange: a region's IFD numbers come from the
// SCN XML, so a crafted file can name a directory the file doesn't have.
// Each is refused with an error, the first channel's included (it was
// read before the range check and panicked).
func TestNewTiledRegionIFDOutOfRange(t *testing.T) {
	f, err := os.Open("testdata/channels.scn")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	tf, err := tiff.Open(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	n := len(tf.Pages())
	for _, ifds := range [][]int{{n}, {-1}, {n + 100}, {1, n}, {n, 1}} {
		_, err := newTiledRegion(RegionLevel{IFDPerChannel: ifds}, tf, f)
		if err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Errorf("IFDs %v (%d pages): err = %v, want an out-of-range error", ifds, n, err)
		}
	}
}
