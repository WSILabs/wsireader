package bif

import (
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestSubtileUnitCoversFramePitch is the fixture-free form of the opentile-go#137 gate:
// subtile units are placed at floor(L0 origin >> shift), so for every L0 frame
// pitch up to the tile size (frames overlap or abut) the unit must reach the
// next frame's origin, at every shift and every sub-pixel phase. The floored
// unit size failed this for legacy iScan's TileH=1360 from L7 on.
func TestSubtileUnitCoversFramePitch(t *testing.T) {
	for _, ts := range []wsireader.Size{{W: 1024, H: 1360}, {W: 1024, H: 1024}} {
		for sh := uint(1); sh <= 9; sh++ {
			l := &levelImpl{tileSize: ts, subtileL0: &Layout{}, subtileShift: sh}
			uw, uh := l.unitSize()
			for _, c := range []struct{ tile, unit int }{{ts.W, uw}, {ts.H, uh}} {
				n := 1 << sh
				for pitch := c.tile * 3 / 4; pitch <= c.tile; pitch++ {
					for y := 0; y < n; y++ {
						if gap := ((y + pitch) >> sh) - (y >> sh); gap > c.unit {
							t.Fatalf("tile %v shift %d: unit %d < origin step %d (pitch %d, phase %d)", ts, sh, c.unit, gap, pitch, y)
						}
					}
				}
			}
		}
	}
}
