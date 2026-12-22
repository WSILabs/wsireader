package codestream

import "testing"

// A tile codestream may declare at most twice its tile per side; unlike
// Fits there is no +1024, which would let a 32×40 tile declare 1056×1064.
func TestFitsTile(t *testing.T) {
	for _, c := range []struct {
		w, h, tw, th int
		ok           bool
	}{
		{512, 512, 512, 512, true},
		{288, 160, 512, 512, true}, // an SZI edge tile
		{1024, 1024, 512, 512, true},
		{1025, 1024, 512, 512, false},
		{1024, 1025, 512, 512, false},
		{64, 80, 32, 40, true},
		{1056, 1064, 32, 40, false},
		{18464, 184, 32, 40, false}, // the fuzzed BIF tile
		{1, 1, 0, 0, false},
		{0, 0, -5, -5, true},
	} {
		if got := FitsTile(c.w, c.h, c.tw, c.th); got != c.ok {
			t.Errorf("%d×%d in a %d×%d tile: %v, want %v", c.w, c.h, c.tw, c.th, got, c.ok)
		}
	}
}
