package wsireader_test

import (
	"bytes"
	"context"
	"errors"
	"github.com/wsilabs/wsireader/internal/testutil"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// TestLevelReadMethods verifies the v1.0 *Level receiver-method read API
// delegates to the equivalent Slide.Image* method byte-for-byte and
// returns sane decoded geometry.
func TestLevelReadMethods(t *testing.T) {
	s := openSampleSlide(t)

	lvl, err := s.Default().Level(0)
	if err != nil {
		t.Fatalf("Level(0): %v", err)
	}

	// Level.Tile via two navigation paths (Slide.Default vs
	// Slide.Pyramid(0).Plane(0, nominal)) must return identical bytes.
	got, err := lvl.Tile(0, 0)
	if err != nil {
		t.Fatalf("Level.Tile(0,0): %v", err)
	}
	want, err := mustImageLevel(t, s, 0, 0).Tile(0, 0)
	if err != nil {
		t.Fatalf("Pyramid(0) nominal plane Level(0).Tile: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("Level.Tile bytes differ across navigation paths: %d vs %d bytes", len(got), len(want))
	}

	// TileMaxSize / TilePrefix are non-panicking metadata reads.
	if max := lvl.TileMaxSize(); max <= 0 {
		t.Errorf("Level.TileMaxSize() = %d, want > 0", max)
	}
	if n, ok := lvl.KnownTileMaxSize(); !ok || n != lvl.TileMaxSize() {
		t.Errorf("Level.KnownTileMaxSize() = %d, %v, want TileMaxSize, true", n, ok)
	}
	if st := lvl.IndexState(); st != wsireader.IndexNotNeeded {
		t.Errorf("Level.IndexState() = %v, want not-needed for an SVS level", st)
	}
	if err := lvl.WarmContext(context.Background()); err != nil {
		t.Errorf("Level.WarmContext: %v", err)
	}
	done, stop := context.WithCancel(context.Background())
	stop()
	if err := lvl.WarmContext(done); !errors.Is(err, context.Canceled) {
		t.Errorf("Level.WarmContext with a done ctx = %v, want context.Canceled", err)
	}

	// DecodedTile returns a tile-sized decoded image.
	img, err := lvl.DecodedTile(0, 0)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatalf("Level.DecodedTile(0,0): %v", err)
	}
	if img.Width != lvl.TileSize.W || img.Height != lvl.TileSize.H {
		t.Errorf("DecodedTile dims = %dx%d, want %dx%d",
			img.Width, img.Height, lvl.TileSize.W, lvl.TileSize.H)
	}

	// ReadRegion returns a region of the requested size.
	region, err := lvl.ReadRegion(wsireader.Region{Size: wsireader.Size{W: 64, H: 48}})
	if err != nil {
		t.Fatalf("Level.ReadRegion: %v", err)
	}
	if region.Width != 64 || region.Height != 48 {
		t.Errorf("ReadRegion dims = %dx%d, want 64x48", region.Width, region.Height)
	}
}
