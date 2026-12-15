package tests

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestSparseCellsReadWhite reads a region over an empty cell of a real
// sparse slide: the cell is white background, as outside the level, and a
// whole coarse level streams through ScaledStrips without error. Before
// this, both failed on the first empty cell.
func TestSparseCellsReadWhite(t *testing.T) {
	root := os.Getenv("WSIREADER_TESTDIR")
	if root == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	for _, rel := range []string{"dicom/3DHISTECH-2", "ife/cervix_2x_jpeg.iris"} {
		path := filepath.Join(root, rel)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		t.Run(rel, func(t *testing.T) {
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			found := false
			for _, lv := range s.Default().Levels {
				cell, ok := firstSparseCell(&lv)
				if !ok {
					continue
				}
				found = true
				ts := lv.TileSize
				img, err := lv.ReadRegion(wsireader.Region{
					Origin: wsireader.Point{X: cell.X * ts.W, Y: cell.Y * ts.H},
					Size:   wsireader.Size{W: min(ts.W, lv.Size.W-cell.X*ts.W), H: min(ts.H, lv.Size.H-cell.Y*ts.H)},
				})
				testutil.SkipIfNoDecode(t, err)
				if err != nil {
					t.Fatalf("level %d cell %v: ReadRegion: %v", lv.Index, cell, err)
				}
				for i, b := range img.Pix {
					if b != 0xFF {
						t.Fatalf("level %d cell %v: byte %d = %#x, want white", lv.Index, cell, i, b)
					}
				}
				if lv.Size.W*lv.Size.H <= 4096*4096 {
					it := s.Default().ScaledStrips(wsireader.Region{Size: s.Default().Levels[0].Size}, lv.Size, 512)
					for {
						if _, err := it.Next(); err == io.EOF {
							break
						} else if err != nil {
							it.Close()
							testutil.SkipIfNoDecode(t, err)
							t.Fatalf("level %d: ScaledStrips: %v", lv.Index, err)
						}
					}
					it.Close()
				}
			}
			if !found {
				t.Skip("no empty cell")
			}
		})
	}
}

func firstSparseCell(lv *wsireader.Level) (wsireader.Point, bool) {
	for y := 0; y < lv.Grid.H; y++ {
		for x := 0; x < lv.Grid.W; x++ {
			if _, err := lv.Tile(x, y); errors.Is(err, wsireader.ErrSparseTile) {
				return wsireader.Point{X: x, Y: y}, true
			}
		}
	}
	return wsireader.Point{}, false
}
