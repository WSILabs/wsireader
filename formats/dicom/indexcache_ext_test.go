package dicom_test

import (
	"crypto/sha256"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/formats/dicom"
)

// Leica-4's instances have no offset table. Once a slide has indexed its
// levels, closing it keeps the indexes: the file opened again knows every
// level's largest tile before any read, and reads the same tiles. With the
// cache off it indexes again, on every open (#220).
func TestIndexCacheReopensIndexed(t *testing.T) {
	dir := leica4(t)
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_MEMORY", "")
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", "") // never a developer's real folder
	dicom.SetIndexCacheMemory(-1)
	dicom.ClearIndexCache()
	t.Cleanup(func() {
		dicom.SetIndexCacheMemory(-1)
		dicom.ClearIndexCache()
	})

	type level struct {
		max   int
		tiles [32]byte
	}
	read := func(want []level) []level {
		t.Helper()
		s, err := wsireader.OpenFile(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		var got []level
		for i, l := range s.Default().Levels {
			n, known := l.KnownTileMaxSize()
			switch {
			case want == nil && known:
				t.Errorf("level %d known before any read", i)
			case want != nil && (!known || n != want[i].max):
				t.Errorf("level %d reopened: largest tile %d, %v, want %d, true", i, n, known, want[i].max)
			}
			h := sha256.New()
			for y := 0; y < l.Grid.H; y++ {
				for x := 0; x < l.Grid.W; x++ {
					b, err := l.Tile(x, y)
					if err != nil {
						t.Fatalf("level %d tile (%d, %d): %v", i, x, y, err)
					}
					h.Write(b)
				}
			}
			var lv level
			lv.max = l.TileMaxSize()
			copy(lv.tiles[:], h.Sum(nil))
			if want != nil && lv != want[i] {
				t.Errorf("level %d reopened reads other tiles or bound", i)
			}
			got = append(got, lv)
		}
		return got
	}
	first := read(nil)
	read(first)

	dicom.SetIndexCacheMemory(0) // which also empties it: the second read tells off from empty
	read(nil)
	read(nil)
}
