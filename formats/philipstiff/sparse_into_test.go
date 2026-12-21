package philipstiff_test

import (
	"bytes"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/decoder/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestSparseTileInto: a sparse tile reads the same through Tile and
// TileInto, and fits TileMaxSize. TileInto served the blank tile without
// the tables Tile splices into it a second time (643 bytes against Tile's
// 1197 on the fuzz seed), and TileMaxSize, the largest stored tile, didn't
// cover it.
func TestSparseTileInto(t *testing.T) {
	data := philipsSeed(t)
	sl, err := wsireader.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer sl.Close()
	l := &sl.Default().Levels[0]
	sparse := 0
	for y := 0; y < l.Grid.H; y++ {
		for x := 0; x < l.Grid.W; x++ {
			tile, err := l.Tile(x, y)
			testutil.SkipIfNoDecode(t, err) // the blank tile is filled through libjpeg-turbo
			if err != nil {
				t.Fatal(err)
			}
			if _, err := l.TileLocation(x, y); err != nil {
				sparse++
			}
			if n := l.TileMaxSize(); len(tile) > n {
				t.Errorf("tile (%d, %d): %d bytes, over TileMaxSize %d", x, y, len(tile), n)
				continue
			}
			buf := make([]byte, l.TileMaxSize())
			n, err := l.TileInto(x, y, buf)
			if err != nil || !bytes.Equal(buf[:n], tile) {
				t.Errorf("tile (%d, %d): TileInto gave %d bytes (%v), Tile %d", x, y, n, err, len(tile))
			}
			body := make([]byte, l.TileBodyMaxSize())
			if _, err := l.TileBodyInto(x, y, body); err != nil {
				t.Errorf("tile (%d, %d): TileBodyInto into TileBodyMaxSize (%d): %v", x, y, len(body), err)
			}
		}
	}
	if sparse != 1 {
		t.Errorf("%d sparse tiles, want the seed's 1", sparse)
	}
}
