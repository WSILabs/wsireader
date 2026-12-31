package dicom

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// freshIndexCache empties the frame-index cache and restores its default
// limit, now and when the test ends.
func freshIndexCache(t *testing.T) {
	t.Helper()
	// Off the disk, so a developer's WSIREADER_DICOM_INDEX_CACHE_DIR is
	// neither written nor cleared.
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", "")
	resetDiskCache()
	SetIndexCacheMemory(-1)
	ClearIndexCache()
	t.Cleanup(func() {
		resetDiskCache()
		SetIndexCacheMemory(-1)
		ClearIndexCache()
	})
}

func indexCacheUsage() (entries int, used int64) {
	c := &indexCache
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.byKey), c.used
}

// cacheFrames are the frames of the synthetic instances: seven, so the
// read-back check (frames 0, 3 and 6) leaves frames between its reads.
var cacheFrames = [][]byte{{1, 1}, {2, 2, 2, 2}, {3, 3}, {4, 4, 4, 4, 4, 4}, {5, 5}, {6, 6, 6, 6}, {7, 7}}

var cacheInstance = idicom.Instance{SOPInstanceUID: "1.2.3.4", TransferSyntax: "1.2.840.10008.1.2.4.50"}

// writeInstance writes a synthetic instance of frames with no offset table
// to a file in dir and returns its path and modification time.
func writeInstance(t *testing.T, dir, name string, frames [][]byte) (string, time.Time) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, append([]byte("HEADER"), buildEncapsulated(frames)...), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return p, st.ModTime()
}

// rewrite replaces the file at p with blob, keeping its modification time.
func rewrite(t *testing.T, p string, blob []byte, mtime time.Time) {
	t.Helper()
	if err := os.WriteFile(p, blob, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// openFileIndex opens p as openLevel does: through fileOpener, then the
// frame-index cache for in.
func openFileIndex(t *testing.T, p string, in idicom.Instance) *frameIndex {
	t.Helper()
	src, closeFn, err := fileOpener(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeFn() })
	blob := make([]byte, src.Size())
	if _, err := src.ReadAt(blob, 0); err != nil {
		t.Fatal(err)
	}
	fi, err := newFrameIndex(src, src.Size(), locate(t, blob))
	if err != nil {
		t.Fatal(err)
	}
	if fi.offsets != nil {
		t.Fatal("setup: the instance has an offset table")
	}
	fi.useCache(src, in)
	return fi
}

// A walked index is reused when the file is opened again: the frames read
// the same, and the largest frame is known before any read (#220).
func TestIndexCacheReuse(t *testing.T) {
	freshIndexCache(t)
	dir := t.TempDir()
	p, _ := writeInstance(t, dir, "a.dcm", cacheFrames)

	fi := openFileIndex(t, p, cacheInstance)
	if fi.cached {
		t.Fatal("an empty cache supplied an index")
	}
	if _, ok := fi.knownMaxLength(); ok {
		t.Error("the largest frame is known before the walk")
	}
	if n, _ := indexCacheUsage(); n != 0 {
		t.Errorf("%d entries before the walk", n)
	}
	checkFrames(t, fi, cacheFrames)
	if n, used := indexCacheUsage(); n != 1 || used != int64(4*len(cacheFrames)+len(fi.storeAs.key.path)+len(cacheInstance.SOPInstanceUID)+len(cacheInstance.TransferSyntax)+indexEntryOverhead) {
		t.Errorf("after the walk: %d entries, %d bytes", n, used)
	}

	again := openFileIndex(t, p, cacheInstance)
	if !again.cached {
		t.Fatal("reopening walked again")
	}
	if n, ok := again.knownMaxLength(); !ok || n != 6 {
		t.Errorf("reopened: largest frame %d, %v, want 6, true", n, ok)
	}
	checkFrames(t, again, cacheFrames)
	for i := range cacheFrames {
		o1, l1, err1 := fi.location(i)
		o2, l2, err2 := again.location(i)
		if o1 != o2 || l1 != l2 || err1 != nil || err2 != nil {
			t.Errorf("frame %d at %d+%d (%v) after the walk, %d+%d (%v) from the cache", i, o1, l1, err1, o2, l2, err2)
		}
	}

	// A copy elsewhere is another file.
	q, _ := writeInstance(t, dir, "b.dcm", cacheFrames)
	if openFileIndex(t, q, cacheInstance).cached {
		t.Error("a copy at another path used the cached index")
	}
}

// An entry is used only for the instance and file it was made from;
// anything else walks again, and an entry that fails is dropped.
func TestIndexCacheChecks(t *testing.T) {
	walked := func(t *testing.T) (string, time.Time) {
		t.Helper()
		freshIndexCache(t)
		p, mtime := writeInstance(t, t.TempDir(), "a.dcm", cacheFrames)
		checkFrames(t, openFileIndex(t, p, cacheInstance), cacheFrames)
		if n, _ := indexCacheUsage(); n != 1 {
			t.Fatalf("setup: %d entries", n)
		}
		return p, mtime
	}
	t.Run("another SOP Instance UID", func(t *testing.T) {
		p, _ := walked(t)
		in := cacheInstance
		in.SOPInstanceUID = "1.2.3.5"
		if openFileIndex(t, p, in).cached {
			t.Error("used")
		}
		if n, _ := indexCacheUsage(); n != 0 {
			t.Errorf("%d entries left", n)
		}
	})
	t.Run("another transfer syntax", func(t *testing.T) {
		p, _ := walked(t)
		in := cacheInstance
		in.TransferSyntax = "1.2.840.10008.1.2.4.90"
		if openFileIndex(t, p, in).cached {
			t.Error("used")
		}
	})
	t.Run("another modification time", func(t *testing.T) {
		p, mtime := walked(t)
		if err := os.Chtimes(p, mtime, mtime.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if openFileIndex(t, p, cacheInstance).cached {
			t.Error("used")
		}
	})
	t.Run("another first item", func(t *testing.T) {
		// The same size and time, with the header two bytes longer and
		// the last frame two bytes shorter: the first item moves, and the
		// read-back of the last frame sees its length change.
		p, mtime := walked(t)
		frames := append([][]byte(nil), cacheFrames...)
		frames[6] = []byte{}
		rewrite(t, p, append([]byte("HEADER\x00\x00"), buildEncapsulated(frames)...), mtime)
		fi := openFileIndex(t, p, cacheInstance)
		if fi.cached {
			t.Error("used")
		}
		checkFrames(t, fi, frames)
	})
	t.Run("trailing bytes moved into the header", func(t *testing.T) {
		// The same size and time, and the same items two bytes later in
		// the file: the offsets follow the first item, so the index is
		// right and used.
		freshIndexCache(t)
		p := filepath.Join(t.TempDir(), "a.dcm")
		items := buildEncapsulated(cacheFrames)
		if err := os.WriteFile(p, append(append([]byte("HEADER"), items...), 0, 0), 0o644); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		checkFrames(t, openFileIndex(t, p, cacheInstance), cacheFrames)
		rewrite(t, p, append([]byte("HEADER\x00\x00"), items...), st.ModTime())
		fi := openFileIndex(t, p, cacheInstance)
		if !fi.cached {
			t.Error("not used")
		}
		checkFrames(t, fi, cacheFrames)
	})
	t.Run("rewritten with the same size and time", func(t *testing.T) {
		// Frames 0 and 1 trade lengths: the file's size is unchanged, and
		// the read-back of frame 0 sees the change.
		p, mtime := walked(t)
		frames := append([][]byte{{1, 1, 1, 1}, {2, 2}}, cacheFrames[2:]...)
		rewrite(t, p, append([]byte("HEADER"), buildEncapsulated(frames)...), mtime)
		fi := openFileIndex(t, p, cacheInstance)
		if fi.cached {
			t.Fatal("used")
		}
		if n, _ := indexCacheUsage(); n != 0 {
			t.Errorf("%d entries left", n)
		}
		checkFrames(t, fi, frames)
		if n, _ := indexCacheUsage(); n != 1 {
			t.Errorf("the new walk wasn't stored: %d entries", n)
		}
	})
	t.Run("damaged between the frames read back", func(t *testing.T) {
		// An item tag broken at frame 1, which the read-back doesn't
		// read: the index is used, and the read it misdirects fails its
		// item-tag check, as a wrong offset table's would. Validate walks
		// the file itself and reports the damage.
		p, mtime := walked(t)
		blob, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		at := bytes.Index(blob, []byte{0xFE, 0xFF, 0x00, 0xE0, 4, 0, 0, 0, 2, 2})
		if at < 0 {
			t.Fatal("setup: frame 1 not found")
		}
		blob[at] = 0
		rewrite(t, p, blob, mtime)
		fi := openFileIndex(t, p, cacheInstance)
		if !fi.cached {
			t.Fatal("not used")
		}
		if _, err := fi.frame(0); err != nil {
			t.Errorf("frame 0: %v", err)
		}
		if _, err := fi.frame(1); err == nil {
			t.Error("frame 1: no error")
		}
		if _, _, err := fi.location(1); err == nil {
			t.Error("location of frame 1: no error")
		}
		if _, _, err := fi.location(0); err != nil {
			t.Errorf("location of frame 0: %v", err)
		}
		if _, err := fi.tableMismatches(); err == nil {
			t.Error("Validate's walk: no error")
		}
	})
	t.Run("damaged at its end", func(t *testing.T) {
		// The Sequence Delimitation Item after the last frame broken.
		p, mtime := walked(t)
		blob, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		blob[len(blob)-6] = 0 // (FFFE,E0DD) → (FFFE,00DD)
		rewrite(t, p, blob, mtime)
		if openFileIndex(t, p, cacheInstance).cached {
			t.Error("used")
		}
	})
}

// The cache keeps the most recently used entries within its limit; 0 turns
// it off; a negative limit is the environment's, else 64 MiB.
func TestIndexCacheLimit(t *testing.T) {
	freshIndexCache(t)
	entry := func(name string, frames int) *indexEntry {
		return &indexEntry{key: indexKey{path: name}, lengths: make([]uint32, frames)}
	}
	a, b, c := entry("a", 100), entry("b", 100), entry("c", 100)
	cost := a.cost()
	SetIndexCacheMemory(2 * cost)
	indexCache.put(a)
	indexCache.put(b)
	if indexCache.get(a) == nil { // a is now the most recently used
		t.Fatal("a missing")
	}
	indexCache.put(c)
	if indexCache.get(b) != nil {
		t.Error("b, the least recently used, wasn't dropped")
	}
	if indexCache.get(a) == nil || indexCache.get(c) == nil {
		t.Error("a or c dropped")
	}
	if n, used := indexCacheUsage(); n != 2 || used != 2*cost {
		t.Errorf("%d entries, %d bytes, want 2, %d", n, used, 2*cost)
	}
	indexCache.put(entry("big", 300))
	if indexCache.get(&indexEntry{key: indexKey{path: "big"}}) != nil {
		t.Error("an entry over the limit was stored")
	}
	SetIndexCacheMemory(cost)
	if n, _ := indexCacheUsage(); n != 1 || indexCache.get(c) == nil {
		t.Errorf("lowering the limit left %d entries, or dropped the newest", n)
	}
	ClearIndexCache()
	if n, used := indexCacheUsage(); n != 0 || used != 0 {
		t.Errorf("cleared: %d entries, %d bytes", n, used)
	}
	if IndexCacheMemory() != cost {
		t.Error("clearing changed the limit")
	}

	SetIndexCacheMemory(0)
	indexCache.put(entry("a", 1))
	if n, _ := indexCacheUsage(); n != 0 || IndexCacheMemory() != 0 {
		t.Errorf("off: %d entries, limit %d", n, IndexCacheMemory())
	}

	SetIndexCacheMemory(-1)
	if got := IndexCacheMemory(); got != defaultIndexCacheMemory {
		t.Errorf("default %d, want %d", got, defaultIndexCacheMemory)
	}
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_MEMORY", "12345")
	if got := IndexCacheMemory(); got != 12345 {
		t.Errorf("from the environment %d, want 12345", got)
	}
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_MEMORY", "0")
	if got := IndexCacheMemory(); got != 0 {
		t.Errorf("off from the environment: %d", got)
	}
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_MEMORY", "lots")
	if got := IndexCacheMemory(); got != defaultIndexCacheMemory {
		t.Errorf("unreadable environment value: %d, want the default", got)
	}
	SetIndexCacheMemory(7)
	if got := IndexCacheMemory(); got != 7 {
		t.Errorf("set over the environment: %d, want 7", got)
	}
}

// Files opened and read from many goroutines at once share the cache
// safely (run under -race).
func TestIndexCacheConcurrent(t *testing.T) {
	freshIndexCache(t)
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"a.dcm", "b.dcm", "c.dcm"} {
		p, _ := writeInstance(t, dir, name, cacheFrames)
		paths = append(paths, p)
	}
	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for round := 0; round < 20; round++ {
				p := paths[(g+round)%len(paths)]
				src, closeFn, err := fileOpener(p)
				if err != nil {
					t.Error(err)
					return
				}
				blob := make([]byte, src.Size())
				src.ReadAt(blob, 0)
				pos := bytes.LastIndex(blob, pixelDataHeader[:4])
				fi, err := newFrameIndex(src, src.Size(), idicom.PixelData{Offset: int64(pos), ValueOffset: int64(pos + 12), Length: idicom.UndefinedLength, Encapsulated: true})
				if err != nil {
					t.Error(err)
					closeFn()
					return
				}
				fi.useCache(src, cacheInstance)
				for i, want := range cacheFrames {
					if got, err := fi.frame(i); err != nil || !bytes.Equal(got, want) {
						t.Errorf("%s frame %d: % x, %v", p, i, got, err)
					}
				}
				if round%7 == 0 {
					ClearIndexCache()
				}
				closeFn()
			}
		}()
	}
	wg.Wait()
}
