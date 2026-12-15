package szi_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
	idzi "github.com/wsilabs/wsireader/internal/dzi"
)

// A synthetic SZI (tiles stored, as the spec requires): every tile's
// location is its entry's data in the archive (#24).
func TestTileLocation(t *testing.T) {
	const w, h, ts = 300, 200, 256
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	put := func(name string, data []byte) {
		f, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		f.Write(data)
	}
	put("img/img.dzi", []byte(fmt.Sprintf(`<Image xmlns="http://schemas.microsoft.com/deepzoom/2008" Format="jpeg" Overlap="0" TileSize="%d"><Size Width="%d" Height="%d"/></Image>`, ts, w, h)))
	put("img/scan-properties.xml", []byte(`<image><properties></properties></image>`))
	for l := 0; l <= idzi.MaxLevel(w, h); l++ {
		lw, lh := idzi.LevelDims(w, h, l)
		cols, rows := idzi.GridDims(lw, lh, ts)
		for r := 0; r < rows; r++ {
			for c := 0; c < cols; c++ {
				put(idzi.TilePath("img/img_files", l, c, r, "jpeg"), []byte(fmt.Sprintf("tile %d/%d_%d", l, c, r)))
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	s, err := wsireader.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Format() != wsireader.FormatSZI {
		t.Fatalf("format %v", s.Format())
	}
	n := 0
	for _, lv := range s.Default().Levels {
		for y := 0; y < lv.Grid.H; y++ {
			for x := 0; x < lv.Grid.W; x++ {
				loc, err := lv.TileLocation(x, y)
				if err != nil {
					t.Fatalf("level %d (%d,%d): %v", lv.Index, x, y, err)
				}
				want, _ := lv.Tile(x, y)
				if got := data[loc.Offset : loc.Offset+loc.Length]; loc.Source != 0 || !bytes.Equal(got, want) {
					t.Errorf("level %d (%d,%d): %+v gives %q, want %q", lv.Index, x, y, loc, got, want)
				}
				n++
			}
		}
	}
	if n == 0 {
		t.Fatal("no tiles")
	}
	lv := &s.Default().Levels[0]
	if _, err := lv.TileLocation(lv.Grid.W, 0); !errors.Is(err, wsireader.ErrTileOutOfBounds) {
		t.Errorf("past the grid: %v", err)
	}
}
