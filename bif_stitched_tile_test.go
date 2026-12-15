package wsireader_test

import (
	"github.com/wsilabs/wsireader/internal/testutil"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
)

func TestBIFStitchedTileEqualsReadRegion(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	path := filepath.Join(dir, "bif", "Ventana-1.bif")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	var lvl *wsireader.Level
	for i := range s.Default().Levels {
		if l := &s.Default().Levels[i]; l.Overlapping {
			lvl = l
			break
		}
	}
	if lvl == nil {
		t.Skip("no overlapping level in fixture")
	}

	g := lvl.StitchedGrid()
	tw, th := lvl.TileSize.W, lvl.TileSize.H
	if g.W != (lvl.Size.W+tw-1)/tw || g.H != (lvl.Size.H+th-1)/th {
		t.Fatalf("StitchedGrid %v does not tile Size %v with TileSize %v", g, lvl.Size, lvl.TileSize)
	}

	coords := [][2]int{{0, 0}, {1, 0}, {0, 1}, {1, 1}, {g.W / 2, g.H / 2}}
	for _, c := range coords {
		vx, vy := c[0], c[1]
		if vx >= g.W || vy >= g.H {
			continue
		}
		st, err := lvl.StitchedTile(vx, vy)
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatalf("StitchedTile(%d,%d): %v", vx, vy, err)
		}
		rr, err := lvl.ReadRegion(wsireader.Region{
			Origin: wsireader.Point{X: vx * tw, Y: vy * th},
			Size:   wsireader.Size{W: tw, H: th},
		})
		if err != nil {
			t.Fatalf("ReadRegion(%d,%d): %v", vx, vy, err)
		}
		if len(st.Pix) != len(rr.Pix) {
			t.Fatalf("tile (%d,%d): len %d != region len %d", vx, vy, len(st.Pix), len(rr.Pix))
		}
		for i := range st.Pix {
			if st.Pix[i] != rr.Pix[i] {
				t.Fatalf("tile (%d,%d): pixel %d differs (stitched %d, region %d)", vx, vy, i, st.Pix[i], rr.Pix[i])
			}
		}
	}
}
