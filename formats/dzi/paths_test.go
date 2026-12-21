package dzi_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestFormatStaysInTileFolder: a tile's path ends in "." + the manifest's
// Format, so a crafted Format could name any file: before the check, this
// slide opened and Level.Tile(0, 0) returned outside/secret.txt.
func TestFormatStaysInTileFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "outside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "outside", "secret.txt"), []byte("SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "slide", "img_files", "0"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := `<Image xmlns="http://schemas.microsoft.com/deepzoom/2008" Format="jpeg/../../../../outside/secret.txt" ` +
		`Overlap="0" TileSize="256"><Size Width="1" Height="1"/></Image>`
	path := filepath.Join(dir, "slide", "img.dzi")
	if err := os.WriteFile(path, []byte(m), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := wsireader.OpenFile(path)
	if err == nil {
		defer s.Close()
		l, _ := s.Default().Level(0)
		b, err := l.Tile(0, 0)
		t.Fatalf("opened; Tile(0, 0) = %q, %v", b, err)
	}
	if !strings.Contains(err.Error(), "want a file extension") {
		t.Errorf("err = %v, want the Format refused", err)
	}
}
