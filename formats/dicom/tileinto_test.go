package dicom

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestTileIntoShortBuffer: TileInto reports a buffer too small for the
// frame as io.ErrShortBuffer, as every reader does (it returned a plain
// "dicom: dst too small" error), and a TileMaxSize buffer takes any frame.
func TestTileIntoShortBuffer(t *testing.T) {
	s, err := wsireader.OpenFile(idcFixture(t, "IDC-TCGA-HNSC"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l := &s.Default().Levels[0]
	for _, c := range [][2]int{{0, 0}, {l.Grid.W - 1, l.Grid.H - 1}} {
		tile, err := l.Tile(c[0], c[1])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.TileInto(c[0], c[1], make([]byte, len(tile)-1)); !errors.Is(err, io.ErrShortBuffer) {
			t.Errorf("tile %v: TileInto one byte short: %v, want io.ErrShortBuffer", c, err)
		}
		buf := make([]byte, l.TileMaxSize())
		if n, err := l.TileInto(c[0], c[1], buf); err != nil || !bytes.Equal(buf[:n], tile) {
			t.Errorf("tile %v: TileInto into TileMaxSize (%d): %d bytes, %v; Tile %d", c, len(buf), n, err, len(tile))
		}
	}
}
