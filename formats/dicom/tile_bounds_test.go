package dicom_test

import (
	"errors"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestDICOMTileOutOfBounds: positions past the grid wrap ErrTileOutOfBounds
// (C: WR_ERR_RANGE), as every other format does. Before, a position past the
// grid missed the frame map and returned an unwrapped "absent" error.
func TestDICOMTileOutOfBounds(t *testing.T) {
	s, err := wsireader.OpenFile(jp2kSeries(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	lvls := s.Default().Levels
	if len(lvls) == 0 {
		t.Fatal("no levels")
	}
	l0 := lvls[0]
	if _, err := l0.Tile(0, 0); err != nil {
		t.Fatalf("Tile(0,0): %v", err)
	}
	for _, p := range []wsireader.Point{
		{X: l0.Grid.W, Y: 0}, {X: 0, Y: l0.Grid.H}, {X: -1, Y: 0}, {X: 0, Y: -1},
	} {
		_, err := l0.Tile(p.X, p.Y)
		if !errors.Is(err, wsireader.ErrTileOutOfBounds) {
			t.Errorf("Tile(%d,%d): err = %v, want ErrTileOutOfBounds", p.X, p.Y, err)
		}
	}
}
