package ndpi

import (
	"bytes"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// A frame whose strips overlap (each strip row covering the whole file) is
// refused before anything is read: a frame's strips are disjoint parts of
// one JPEG, and overlapping rows would cost the file once per row (#106).
func TestAssembleFrameOverlappingStrips(t *testing.T) {
	const size = 1 << 20
	half := uint64(size / 2)
	var offs, counts []uint64
	for sy := 0; sy < 8; sy++ {
		offs = append(offs, 0, half)
		counts = append(counts, half, half)
	}
	frame := wsireader.Size{W: 16, H: 64}
	l := &strippedImage{
		tileSize: frame,
		strips: &StripInfo{StripW: 8, StripH: 8, GridW: 2, GridH: 8,
			StripOffsets: offs, StripByteCounts: counts},
		reader:             bytes.NewReader(make([]byte, size)),
		fileSize:           size,
		headersByFrameSize: map[wsireader.Size][]byte{frame: {0xFF, 0xD8}},
	}
	var err error
	n := testutil.AllocatedBytes(func() { _, err = l.assembleFrame(wsireader.Size{}, frame) })
	if err == nil || !strings.Contains(err.Error(), "total more than") {
		t.Fatalf("frame of 8 strip rows each covering the file: err = %v, want strips totaling more than the file", err)
	}
	if n > 1<<20 {
		t.Errorf("allocated %d bytes before refusing, want ≤ %d", n, 1<<20)
	}
}
