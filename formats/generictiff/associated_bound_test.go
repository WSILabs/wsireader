package generictiff

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// Strip byte counts that run past the end of the file, or whose sum wraps
// past 2^64 below the 32 MB ceiling, are refused before anything is
// allocated (#106).
func TestAssociated_StripCountsBounded(t *testing.T) {
	const maxAlloc = 1 << 20
	r := bytes.NewReader(make([]byte, 4096))
	for _, tc := range []struct {
		name     string
		offsets  []uint64
		counts   []uint64
		fileSize int64
		want     string
	}{
		// The sum wraps to 0, so the old ceiling passed it and the first
		// strip's make panicked.
		{"sum wraps to 0", []uint64{0, 0}, []uint64{1 << 63, 1 << 63}, 4096, "past the end"},
		// The sum wraps to 1: the old ceiling passed it and the first
		// strip allocated 1 TiB.
		{"sum wraps to 1", []uint64{0, 0}, []uint64{1 << 40, math.MaxUint64 - 1<<40 + 2}, 4096, "past the end"},
		// Both strips lie in a (claimed) huge file: the ceiling refuses the
		// first before the second could wrap the sum.
		{"in-file strips over the ceiling", []uint64{0, 0}, []uint64{1 << 40, math.MaxUint64 - 1<<40 + 2}, math.MaxInt64, "max"},
		{"second strip past the end", []uint64{0, 100}, []uint64{100, 4000}, 4096, "past the end"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := associatedSourceInfo{
				width: 1, height: 1, samples: 3,
				compression:  1,
				stripOffsets: tc.offsets,
				stripCounts:  tc.counts,
			}
			var err error
			n := testutil.AllocatedBytes(func() { _, err = newAssociatedImage(TypeThumbnail, info, r, tc.fileSize, nil) })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one containing %q", err, tc.want)
			}
			if n > maxAlloc {
				t.Errorf("allocated %d bytes, want < %d", n, maxAlloc)
			}
		})
	}
}
