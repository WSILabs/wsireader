package svs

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

// A 1×1 label whose strip inflates to 8 MiB is re-encoded from its one
// pixel, without decoding the rest of the strip; tags declaring a large
// label over a tiny strip allocate nothing for it.
func TestReconstructLZWLabelBounded(t *testing.T) {
	const maxAlloc = 1 << 20 // unbounded: 2–3 × the inflated size
	bomb := make([]byte, 8<<20)
	copy(bomb, []byte{1, 2, 3})
	strip := lzwOf(bomb)

	var got []byte
	var err error
	n := testutil.AllocatedBytes(func() { got, err = reconstructLZWLabel([][]byte{strip, strip}, 1, 1, 1, 3) })
	if err != nil {
		t.Fatal(err)
	}
	dr := tifflzw.NewReader(bytes.NewReader(got), tifflzw.MSB, 8)
	defer dr.Close()
	if raster, err := io.ReadAll(dr); err != nil || !bytes.Equal(raster, []byte{1, 2, 3}) {
		t.Errorf("re-encoded raster = %v, %v; want [1 2 3]", raster, err)
	}
	if n > maxAlloc {
		t.Errorf("1×1 label from a %d-byte strip allocated %d bytes, want ≤ %d", len(strip), n, maxAlloc)
	}

	n = testutil.AllocatedBytes(func() { _, err = reconstructLZWLabel([][]byte{lzwOf([]byte{1, 2, 3})}, 8192, 8192, 8192, 3) })
	if err == nil || !strings.Contains(err.Error(), "short") {
		t.Fatalf("8192×8192 label from a 3-byte strip: err = %v, want short", err)
	}
	if n > maxAlloc {
		t.Errorf("8192×8192 label from a 3-byte strip allocated %d bytes, want ≤ %d", n, maxAlloc)
	}

	if _, err := reconstructLZWLabel([][]byte{strip}, 1, math.MaxInt32, math.MaxInt32, 1<<16); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Errorf("label whose size overflows an int: err = %v, want size out of range", err)
	}
}
