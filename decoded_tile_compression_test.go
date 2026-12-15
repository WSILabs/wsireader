package wsireader_test

import (
	"bytes"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// TestDecodedTileTiledNonSelfDescribing covers the allocating DecodedTile path
// on tiled levels whose codec carries no intrinsic dimensions: LZW and
// uncompressed. The ImageScope-exported SVS fixtures use LZW / RAW tile
// compression (vs SVS-standard JPEG/JP2K), which exposed a bug — the allocating
// DecodedTile errored ("Dst is required") because the decode dispatch didn't
// pass a tile-sized Dst, while RawTile / ReadRegion / DecodedTileInto worked.
func TestDecodedTileTiledNonSelfDescribing(t *testing.T) {
	for _, tc := range []struct {
		rel, comp string
	}{
		{"svs/590_crop_lzw_imagescope.tif", "lzw"},
		{"svs/590_crop_none_imagescope.tif", "uncompressed"},
	} {
		tc := tc
		t.Run(tc.comp, func(t *testing.T) {
			s, err := wsireader.OpenFile(crossFixture(t, tc.rel))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			l, err := s.Default().Level(0)
			if err != nil {
				t.Fatal(err)
			}
			// A mid-grid tile (the crop's corner tiles are blank background).
			tx, ty := l.Grid.W/2, l.Grid.H/2

			img, err := l.DecodedTile(tx, ty, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				t.Fatalf("DecodedTile(%d,%d) on %s tiled level: %v", tx, ty, tc.comp, err)
			}
			if img.Width != l.TileSize.W || img.Height != l.TileSize.H {
				t.Fatalf("decoded %dx%d, want tile %dx%d", img.Width, img.Height, l.TileSize.W, l.TileSize.H)
			}
			if img.Format != decoder.RGB8 {
				t.Fatalf("format %v, want RGB", img.Format)
			}
			mn, mx := byte(255), byte(0)
			for _, b := range img.Pix {
				if b < mn {
					mn = b
				}
				if b > mx {
					mx = b
				}
			}
			if mn == mx {
				t.Fatalf("decoded to a constant image (%d) — garbage?", mn)
			}
		})
	}
}

// TestDecodedTilePredictor: the ImageScope LZW export stores its levels with
// Predictor = 2 (horizontal differencing). The uncompressed export is the same
// crop from the same origin (80 rows shorter), so over their shared L0 area the
// decoded pixels must match exactly — through DecodedTile and through
// ReadRegion (the DecodedTileInto path). Before wsireader#50 the differenced
// bytes were returned as pixels.
func TestDecodedTilePredictor(t *testing.T) {
	level0 := func(rel string) *wsireader.Level {
		t.Helper()
		s, err := wsireader.OpenFile(crossFixture(t, rel))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		l, err := s.Default().Level(0)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	lzw, raw := level0("svs/590_crop_lzw_imagescope.tif"), level0("svs/590_crop_none_imagescope.tif")
	if lzw.Predictor != 2 || raw.Predictor > 1 {
		t.Fatalf("Predictor: lzw %d, none %d; want 2 and none", lzw.Predictor, raw.Predictor)
	}
	if lzw.Size.W != raw.Size.W || lzw.TileSize != raw.TileSize {
		t.Fatalf("geometry differs: lzw %v/%v, none %v/%v", lzw.Size, lzw.TileSize, raw.Size, raw.TileSize)
	}
	shared := wsireader.Size{W: raw.Size.W, H: min(lzw.Size.H, raw.Size.H)}

	// Every tile wholly inside the shared area.
	for ty := 0; (ty+1)*raw.TileSize.H <= shared.H; ty++ {
		for tx := 0; tx < raw.Grid.W; tx++ {
			a, err := lzw.DecodedTile(tx, ty)
			if err != nil {
				t.Fatal(err)
			}
			b, err := raw.DecodedTile(tx, ty)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(a.Pix, b.Pix) {
				t.Fatalf("tile (%d,%d): LZW+Predictor pixels != uncompressed pixels", tx, ty)
			}
		}
	}
	a, err := lzw.ReadRegion(wsireader.Region{Size: shared})
	if err != nil {
		t.Fatal(err)
	}
	b, err := raw.ReadRegion(wsireader.Region{Size: shared})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Pix, b.Pix) {
		t.Fatalf("ReadRegion %v: LZW+Predictor pixels != uncompressed pixels", shared)
	}
}
