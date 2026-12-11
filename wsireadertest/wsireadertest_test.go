package wsireadertest_test

import (
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/wsireadertest"
)

func TestNewConfigZeroSizeUnset(t *testing.T) {
	c := wsireadertest.NewConfig(wsireader.Size{}, wsireader.CorruptTileError)
	_, ok := c.TileSize()
	if ok {
		t.Errorf("TileSize ok: got true, want false (zero size means unset)")
	}
}

func TestNewConfigExplicitSize(t *testing.T) {
	c := wsireadertest.NewConfig(wsireader.Size{W: 512, H: 256}, wsireader.CorruptTileError)
	sz, ok := c.TileSize()
	if !ok {
		t.Fatal("TileSize ok: got false, want true (explicit size)")
	}
	if sz != (wsireader.Size{W: 512, H: 256}) {
		t.Errorf("TileSize: got %v, want {512, 256}", sz)
	}
}
