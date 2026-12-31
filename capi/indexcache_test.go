package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
)

// A DICOM level indexed on a tile read keeps its index after wr_close: the
// file opened again reports the level's tile_max_bytes from
// wr_level_info_get at open. With the cache off it is 0 again until the
// level is indexed (#220). Leica-4 has no offset table.
func TestIndexCacheOutlivesTheSlide(t *testing.T) {
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	path := filepath.Join(base, "dicom", "Leica-4")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("fixture missing: %s", path)
	}
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_MEMORY", "")
	if st := testIndexCacheClear(); st != statusOK {
		t.Fatalf("wr_dicom_index_cache_clear: %d", st)
	}
	t.Cleanup(func() {
		testIndexCacheSet(-1)
		testIndexCacheClear()
	})

	// level1 opens the slide and returns level 1's tile_max_bytes from
	// wr_level_info_get at open, then from wr_level_tile_max_bytes, which
	// indexes the level; then it closes the slide.
	level1 := func() (atOpen, indexed uint64) {
		t.Helper()
		s, err := wsireader.OpenFile(path)
		if err != nil {
			t.Fatal(err)
		}
		h := handles.addSlide(s)
		defer func() {
			if st := testClose(h); st != statusOK {
				t.Errorf("wr_close: %d", st)
			}
		}()
		pl, st := testDefaultPlane(h)
		if st != statusOK {
			t.Fatalf("wr_default_plane: %d", st)
		}
		lv, st := testLevelGet(pl, 1)
		if st != statusOK {
			t.Fatalf("wr_level_get: %d", st)
		}
		atOpen, ist, indexed, dst := testTileMax(lv)
		if ist != statusOK || dst != statusOK {
			t.Fatalf("wr_level_info_get %d, wr_level_tile_max_bytes %d", ist, dst)
		}
		return atOpen, indexed
	}

	if n, st := testIndexCacheGet(); st != statusOK || n != 64<<20 {
		t.Errorf("default limit %d (status %d), want 64 MiB", n, st)
	}
	atOpen, want := level1()
	if atOpen != 0 || want == 0 {
		t.Fatalf("first open: %d at open, %d indexed, want 0 then the bound", atOpen, want)
	}
	if atOpen, _ := level1(); atOpen != want {
		t.Errorf("opened again: %d at open, want %d from the cache", atOpen, want)
	}
	if st := testIndexCacheClear(); st != statusOK {
		t.Fatalf("wr_dicom_index_cache_clear: %d", st)
	}
	if atOpen, _ := level1(); atOpen != 0 {
		t.Errorf("after wr_dicom_index_cache_clear: %d at open, want 0", atOpen)
	}

	if st := testIndexCacheSet(0); st != statusOK {
		t.Fatalf("wr_dicom_index_cache_memory_set(0): %d", st)
	}
	if n, _ := testIndexCacheGet(); n != 0 {
		t.Errorf("limit %d after turning the cache off", n)
	}
	// Turning it off empties it, so the second open tells off from empty.
	for i := 0; i < 2; i++ {
		if atOpen, _ := level1(); atOpen != 0 {
			t.Errorf("cache off, open %d: %d at open, want 0", i+1, atOpen)
		}
	}
	if st := testIndexCacheGetNull(); st != errArg {
		t.Errorf("NULL out: status %d, want %d", st, errArg)
	}
}
