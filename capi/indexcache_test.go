package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// leica4Path returns Leica-4's folder, which has no offset table, or skips.
func leica4Path(t *testing.T) string {
	t.Helper()
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	path := filepath.Join(base, "dicom", "Leica-4")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("fixture missing: %s", path)
	}
	return path
}

// level1 opens the slide at path and returns level 1's tile_max_bytes from
// wr_level_info_get at open, then from wr_level_tile_max_bytes, which
// indexes the level; then it closes the slide.
func level1(t *testing.T, path string) (atOpen, indexed uint64) {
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

// A DICOM level indexed on a tile read keeps its index after wr_close: the
// file opened again reports the level's tile_max_bytes from
// wr_level_info_get at open. With the cache off it is 0 again until the
// level is indexed (#220). Leica-4 has no offset table.
func TestIndexCacheOutlivesTheSlide(t *testing.T) {
	path := leica4Path(t)
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_MEMORY", "")
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", "")
	if st := testIndexCacheClear(); st != statusOK {
		t.Fatalf("wr_dicom_index_cache_clear: %d", st)
	}
	t.Cleanup(func() {
		testIndexCacheSet(-1)
		testIndexCacheClear()
	})

	if n, st := testIndexCacheGet(); st != statusOK || n != 64<<20 {
		t.Errorf("default limit %d (status %d), want 64 MiB", n, st)
	}
	atOpen, want := level1(t, path)
	if atOpen != 0 || want == 0 {
		t.Fatalf("first open: %d at open, %d indexed, want 0 then the bound", atOpen, want)
	}
	if atOpen, _ := level1(t, path); atOpen != want {
		t.Errorf("opened again: %d at open, want %d from the cache", atOpen, want)
	}
	if st := testIndexCacheClear(); st != statusOK {
		t.Fatalf("wr_dicom_index_cache_clear: %d", st)
	}
	if atOpen, _ := level1(t, path); atOpen != 0 {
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
		if atOpen, _ := level1(t, path); atOpen != 0 {
			t.Errorf("cache off, open %d: %d at open, want 0", i+1, atOpen)
		}
	}
	if st := testIndexCacheGetNull(); st != errArg {
		t.Errorf("NULL out: status %d, want %d", st, errArg)
	}
}

// With the disk cache on, a level indexed and closed is known at open from
// the folder, even with the memory cache off. wr_dicom_index_cache_clear
// empties the folder; a folder that can't be made is WR_ERR_IO and leaves
// the setting; NULL turns the disk cache off (#220).
func TestIndexDiskCacheThroughC(t *testing.T) {
	path := leica4Path(t)
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", "")
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DISK", "")
	dir := filepath.Join(t.TempDir(), "cache")
	if st := testIndexCacheDirSet(dir, false); st != statusOK {
		t.Fatalf("wr_dicom_index_cache_dir_set: %d", st)
	}
	t.Cleanup(func() {
		testIndexCacheClear()
		testIndexCacheDirSet("", true)
		testIndexCacheSet(-1)
		testIndexCacheDiskSet(-1)
	})
	testIndexCacheClear()
	testIndexCacheSet(0) // only the disk can supply an index

	if got, st := testIndexCacheString(false); st != statusOK || got != dir {
		t.Errorf("wr_dicom_index_cache_dir_get: %q (status %d), want %q", got, st, dir)
	}
	if n, st := testIndexCacheDiskGet(); st != statusOK || n != 256<<20 {
		t.Errorf("default disk limit %d (status %d), want 256 MiB", n, st)
	}
	atOpen, want := level1(t, path)
	if atOpen != 0 || want == 0 {
		t.Fatalf("first open: %d at open, %d indexed", atOpen, want)
	}
	entries, _ := filepath.Glob(filepath.Join(dir, "*.wsiidx"))
	if len(entries) == 0 {
		t.Fatal("no entry written")
	}
	if atOpen, _ := level1(t, path); atOpen != want {
		t.Errorf("opened again, memory cache off: %d at open, want %d from the disk", atOpen, want)
	}
	testIndexCacheClear()
	if entries, _ := filepath.Glob(filepath.Join(dir, "*.wsiidx")); len(entries) != 0 {
		t.Errorf("wr_dicom_index_cache_clear left %v", entries)
	}
	if atOpen, _ := level1(t, path); atOpen != 0 {
		t.Errorf("after clearing: %d at open, want 0", atOpen)
	}

	if st := testIndexCacheDiskSet(12345); st != statusOK {
		t.Fatalf("wr_dicom_index_cache_disk_set: %d", st)
	}
	if n, _ := testIndexCacheDiskGet(); n != 12345 {
		t.Errorf("disk limit %d, want 12345", n)
	}
	if dflt, st := testIndexCacheString(true); st != statusOK || !strings.HasSuffix(filepath.ToSlash(dflt), "/wsireader/dicom-index") {
		t.Errorf("wr_dicom_index_cache_default_dir: %q (status %d)", dflt, st)
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if st := testIndexCacheDirSet(filepath.Join(file, "sub"), false); st != errIO {
		t.Errorf("a folder under a file: status %d, want %d", st, errIO)
	}
	if got, _ := testIndexCacheString(false); got != dir {
		t.Errorf("after the failed set: %q, want %q", got, dir)
	}
	if st := testIndexCacheDirSet("", true); st != statusOK {
		t.Errorf("NULL folder: status %d", st)
	}
	if got, _ := testIndexCacheString(false); got != "" {
		t.Errorf("off: %q", got)
	}
}
