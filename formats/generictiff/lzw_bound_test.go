package generictiff

import (
	"bytes"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/internal/tifflzw"
)

func lzwOf(b []byte) []byte {
	var buf bytes.Buffer
	w := tifflzw.NewWriter(&buf, tifflzw.MSB, 8)
	w.Write(b)
	w.Close()
	return buf.Bytes()
}

// A 1×1 image whose strips inflate to 8 MiB is re-encoded from its one
// pixel, without decoding the rest of the strips; tags declaring a large
// image over tiny strips allocate nothing for it.
func TestReconstructMultiStripLZWBounded(t *testing.T) {
	const maxAlloc = 1 << 20 // unbounded: 2–3 × the inflated size
	bomb := make([]byte, 8<<20)
	copy(bomb, []byte{1, 2, 3})
	strip := lzwOf(bomb)

	var got []byte
	var err error
	info := associatedSourceInfo{width: 1, height: 1, rowsPerStrip: 1, samples: 3, compression: 5}
	n := testutil.AllocatedBytes(func() { got, err = reconstructMultiStripLZW([][]byte{strip, strip}, info) })
	if err != nil {
		t.Fatal(err)
	}
	dr := tifflzw.NewReader(bytes.NewReader(got), tifflzw.MSB, 8)
	defer dr.Close()
	if raster, err := io.ReadAll(dr); err != nil || !bytes.Equal(raster, []byte{1, 2, 3}) {
		t.Errorf("re-encoded raster = %v, %v; want [1 2 3]", raster, err)
	}
	if n > maxAlloc {
		t.Errorf("1×1 image from %d-byte strips allocated %d bytes, want ≤ %d", len(strip), n, maxAlloc)
	}

	tiny := lzwOf([]byte{1, 2, 3})
	big := associatedSourceInfo{width: 8192, height: 8192, rowsPerStrip: 4096, samples: 3, compression: 5}
	n = testutil.AllocatedBytes(func() { _, err = reconstructMultiStripLZW([][]byte{tiny, tiny}, big) })
	if err == nil || !strings.Contains(err.Error(), "short") {
		t.Fatalf("8192×8192 image from 3-byte strips: err = %v, want short", err)
	}
	if n > maxAlloc {
		t.Errorf("8192×8192 image from 3-byte strips allocated %d bytes, want ≤ %d", n, maxAlloc)
	}

	// Sizes whose product overflows an int are refused, chunky or planar. The
	// planar one used to panic: samples × strips per plane wrapped negative.
	for _, huge := range []associatedSourceInfo{
		{width: 1 << 31, height: 1 << 31, rowsPerStrip: 1, samples: 1 << 16, compression: 5},
		{width: 1, height: math.MaxUint32, rowsPerStrip: 1, samples: math.MaxUint32, compression: 5, planar: 2},
	} {
		if _, err := reconstructMultiStripLZW([][]byte{strip, strip}, huge); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Errorf("%dx%d, %d samples, planar %d: err = %v, want size out of range", huge.width, huge.height, huge.samples, huge.planar, err)
		}
	}
}
