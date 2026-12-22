package dzi_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// Only a regular file is a tile. A directory where a tile file should be
// opens on Windows with size 0, and TileInto returned it as an empty tile
// while Tile failed.
func TestTileNotARegularFile(t *testing.T) {
	dir := t.TempDir()
	dziPath := writeSyntheticDZI(t, dir, "img", 256, 256, 256, 0)
	tile := filepath.Join(dir, "img_files", "8", "0_0.jpeg")
	if err := os.Remove(tile); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(tile, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := wsireader.OpenFile(dziPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l, err := s.Default().Level(0)
	if err != nil {
		t.Fatal(err)
	}
	_, tileErr := l.Tile(0, 0)
	_, intoErr := l.TileInto(0, 0, make([]byte, l.TileMaxSize()))
	rc, readerErr := l.TileReader(0, 0)
	if readerErr == nil {
		_, readerErr = io.ReadAll(rc)
		rc.Close()
	}
	for name, err := range map[string]error{"Tile": tileErr, "TileInto": intoErr, "TileReader": readerErr} {
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("%s of a directory: err = %v, want not a regular file", name, err)
		}
	}
}
