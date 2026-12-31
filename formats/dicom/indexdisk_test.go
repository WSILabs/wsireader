package dicom

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// freshDiskCache turns the disk cache on in a new folder, with the default
// limit and an empty memory cache, and turns it back off (unset, as at
// start) when the test ends.
func freshDiskCache(t *testing.T) string {
	t.Helper()
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", "")
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DISK", "")
	freshIndexCache(t)
	dir := filepath.Join(t.TempDir(), "cache")
	if err := SetIndexCacheDir(dir); err != nil {
		t.Fatal(err)
	}
	SetIndexCacheDisk(-1)
	t.Cleanup(resetDiskCache)
	return dir
}

// evict runs an eviction of dir to limit bytes, as a write does.
func evict(dir string, limit int64) {
	diskCache.io.Lock()
	defer diskCache.io.Unlock()
	diskCache.evictLocked(dir, limit, "")
}

func resetDiskCache() {
	d := &diskCache
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dir, d.dirSet, d.limit, d.limitSet = "", false, 0, false
	d.envRaw, d.envAbs = "", ""
}

// clearMemoryOnly empties the memory cache, leaving the disk's: as a new
// process starts.
func clearMemoryOnly() {
	c := &indexCache
	c.mu.Lock()
	defer c.mu.Unlock()
	c.trimLocked(0)
}

// cacheFiles lists dir's entry and temporary files.
func cacheFiles(t *testing.T, dir string) (entries, temps []string) {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, de := range des {
		if !de.Type().IsRegular() {
			continue
		}
		switch {
		case diskEntryName.MatchString(de.Name()):
			entries = append(entries, de.Name())
		case diskTempName.MatchString(de.Name()):
			temps = append(temps, de.Name())
		}
	}
	return entries, temps
}

// A walked index is written to the disk cache, holding no path or UID,
// and a reopen with the memory cache empty takes it from there (#220).
func TestIndexDiskReuse(t *testing.T) {
	dir := freshDiskCache(t)
	p, _ := writeInstance(t, t.TempDir(), "a.dcm", cacheFrames)
	checkFrames(t, openFileIndex(t, p, cacheInstance), cacheFrames)
	entries, temps := cacheFiles(t, dir)
	if len(entries) != 1 || len(temps) != 0 {
		t.Fatalf("after the walk: entries %v, temporary files %v", entries, temps)
	}
	b, err := os.ReadFile(filepath.Join(dir, entries[0]))
	if err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs(p)
	for _, s := range []string{abs, filepath.Base(p), cacheInstance.SOPInstanceUID, cacheInstance.TransferSyntax} {
		if bytes.Contains(b, []byte(s)) {
			t.Errorf("the entry holds %q", s)
		}
	}
	if len(b) != diskEntryHeader+4*len(cacheFrames)+4 {
		t.Errorf("entry of %d bytes for %d frames", len(b), len(cacheFrames))
	}

	clearMemoryOnly()
	fi := openFileIndex(t, p, cacheInstance)
	if !fi.cached {
		t.Fatal("not taken from the disk cache")
	}
	checkFrames(t, fi, cacheFrames)
	if n, _ := indexCacheUsage(); n != 1 {
		t.Errorf("the disk entry wasn't kept in memory: %d entries", n)
	}

	// With the memory cache off, every open reads the disk.
	SetIndexCacheMemory(0)
	for i := 0; i < 2; i++ {
		if !openFileIndex(t, p, cacheInstance).cached {
			t.Errorf("memory cache off, open %d: not from disk", i+1)
		}
	}

	// With the disk cache off, nothing is read or written there.
	if err := SetIndexCacheDir(""); err != nil {
		t.Fatal(err)
	}
	if openFileIndex(t, p, cacheInstance).cached {
		t.Error("disk cache off: used")
	}
}

// An entry file is used only when it is intact and for the same instance
// and file; otherwise it is deleted, and the walk writes a new one.
func TestIndexDiskChecks(t *testing.T) {
	walked := func(t *testing.T) (dir, p, entry string, mtime time.Time) {
		t.Helper()
		dir = freshDiskCache(t)
		p, mtime = writeInstance(t, t.TempDir(), "a.dcm", cacheFrames)
		checkFrames(t, openFileIndex(t, p, cacheInstance), cacheFrames)
		entries, _ := cacheFiles(t, dir)
		if len(entries) != 1 {
			t.Fatalf("setup: entries %v", entries)
		}
		clearMemoryOnly()
		return dir, p, filepath.Join(dir, entries[0]), mtime
	}
	// refused opens p, which must not use the disk entry, and checks the
	// entry file was deleted, then rewritten by the walk.
	refused := func(t *testing.T, dir, p, entry string, in idicom.Instance) {
		t.Helper()
		fi := openFileIndex(t, p, in)
		if fi.cached {
			t.Fatal("used")
		}
		if _, err := os.Stat(entry); !os.IsNotExist(err) {
			t.Errorf("the entry file wasn't deleted: %v", err)
		}
		if _, err := fi.frame(0); err == nil {
			if entries, _ := cacheFiles(t, dir); len(entries) != 1 {
				t.Errorf("the walk didn't write a new entry: %v", entries)
			}
		}
	}
	edit := func(t *testing.T, entry string, f func([]byte) []byte) {
		t.Helper()
		b, err := os.ReadFile(entry)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(entry, f(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name string
		edit func([]byte) []byte
	}{
		{"a length changed", func(b []byte) []byte { b[diskEntryHeader] ^= 2; return b }},
		{"the checksum changed", func(b []byte) []byte { b[len(b)-1] ^= 1; return b }},
		{"truncated", func(b []byte) []byte { return b[:len(b)-4] }},
		{"empty", func(b []byte) []byte { return nil }},
		{"another magic", func(b []byte) []byte { b[7] = '2'; return reseal(b) }},
		{"another key", func(b []byte) []byte { b[8] ^= 1; return reseal(b) }},
		{"a count that disagrees", func(b []byte) []byte { b[40]++; return reseal(b) }},
		{"too large for the slide", func(b []byte) []byte { return append(b, make([]byte, 4096)...) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, p, entry, _ := walked(t)
			edit(t, entry, c.edit)
			refused(t, dir, p, entry, cacheInstance)
		})
	}
	t.Run("another SOP Instance UID", func(t *testing.T) {
		dir, p, entry, _ := walked(t)
		in := cacheInstance
		in.SOPInstanceUID = "1.2.3.5"
		refused(t, dir, p, entry, in)
	})
	t.Run("the slide file's size changed", func(t *testing.T) {
		// Two bytes after the sequence delimiter: the items read back the
		// same, but a file of another size is another file.
		dir, p, entry, mtime := walked(t)
		blob, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		rewrite(t, p, append(blob, 0, 0), mtime)
		refused(t, dir, p, entry, cacheInstance)
	})
	t.Run("the slide file's time changed", func(t *testing.T) {
		dir, p, entry, mtime := walked(t)
		if err := os.Chtimes(p, mtime, mtime.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		refused(t, dir, p, entry, cacheInstance)
	})
	t.Run("rewritten with the same size and time", func(t *testing.T) {
		// The entry is intact and for this file, but the read-back sees
		// frames 0 and 1 trade lengths.
		dir, p, entry, mtime := walked(t)
		frames := append([][]byte{{1, 1, 1, 1}, {2, 2}}, cacheFrames[2:]...)
		rewrite(t, p, append([]byte("HEADER"), buildEncapsulated(frames)...), mtime)
		refused(t, dir, p, entry, cacheInstance)
	})
}

// locateBlob is locate without a *testing.T, for goroutines.
func locateBlob(blob []byte) idicom.PixelData {
	pos := bytes.LastIndex(blob, pixelDataHeader[:4])
	return idicom.PixelData{Offset: int64(pos), ValueOffset: int64(pos + 12), Length: idicom.UndefinedLength, Encapsulated: true}
}

// reseal recomputes an entry's checksum after an edit.
func reseal(b []byte) []byte {
	body := b[:len(b)-4]
	binary.LittleEndian.PutUint32(b[len(b)-4:], crc32.Checksum(body, castagnoli))
	return b
}

// decodeDiskEntry refuses an entry claiming more frames than the slide
// file could hold, however well formed.
func TestDecodeDiskEntryBounds(t *testing.T) {
	want := &indexEntry{key: indexKey{path: "/x.dcm", size: 80, mtime: 5}, sopUID: "1", syntax: "2"}
	for n, ok := range map[int]bool{10: true, 11: false} {
		e := *want
		e.lengths = make([]uint32, n)
		if got := decodeDiskEntry(encodeDiskEntry(&e), want); (got != nil) != ok {
			t.Errorf("%d frames in an 80-byte file: decoded %v, want %v", n, got != nil, ok)
		}
	}
	e := *want
	if decodeDiskEntry(encodeDiskEntry(&e), want) != nil {
		t.Error("an entry of no frames decoded")
	}
	// A count short of the lengths that follow, resealed.
	e.lengths = make([]uint32, 4)
	b := encodeDiskEntry(&e)
	b[40]--
	if decodeDiskEntry(reseal(b), want) != nil {
		t.Error("an entry whose count is short of its lengths decoded")
	}
}

// An entry file larger than any entry for the slide file could be isn't
// read: a 16 MiB file in its place allocates nothing like it, and is
// deleted.
func TestIndexDiskOversizedEntry(t *testing.T) {
	dir := freshDiskCache(t)
	want := &indexEntry{key: indexKey{path: filepath.Join(t.TempDir(), "x.dcm"), size: 1 << 10, mtime: 7}}
	p := entryPath(dir, want.key.path)
	if err := os.WriteFile(p, make([]byte, 16<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	got := diskCache.load(want)
	runtime.ReadMemStats(&after)
	if got != nil {
		t.Fatal("decoded")
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > 1<<20 {
		t.Errorf("loading allocated %d bytes", n)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("not deleted: %v", err)
	}

	// Nor is one past the folder's limit, for however large a slide.
	SetIndexCacheDisk(1 << 10)
	want.key.size = 1 << 40
	if err := os.WriteFile(p, make([]byte, 16<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	runtime.ReadMemStats(&before)
	got = diskCache.load(want)
	runtime.ReadMemStats(&after)
	if got != nil {
		t.Fatal("decoded")
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > 1<<20 {
		t.Errorf("an entry past the disk limit: loading allocated %d bytes", n)
	}
}

// The disk cache keeps its folder within its limit, deleting the least
// recently used entries and stale temporary files, and nothing else.
func TestIndexDiskEvict(t *testing.T) {
	dir := freshDiskCache(t)
	now := time.Now()
	put := func(name string, size int, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return p
	}
	name := func(c byte) string { return strings.Repeat(string(c), 32) + diskEntrySuffix }
	oldest := put(name('a'), 100, 3*time.Hour)
	middle := put(name('b'), 100, 2*time.Hour)
	newest := put(name('c'), 100, time.Hour)
	staleTemp := put(name('d')+".tmp-123", 100, 2*time.Hour)
	freshTemp := put(name('e')+".tmp-456", 100, time.Minute)
	foreign := []string{
		put("notes.txt", 1000, 5*time.Hour),
		put(strings.Repeat("z", 32)+diskEntrySuffix, 1000, 5*time.Hour), // not hex
		put(name('f')+".bak", 1000, 5*time.Hour),
	}
	if err := os.Mkdir(filepath.Join(dir, name('0')), 0o700); err != nil {
		t.Fatal(err)
	}

	evict(dir, 250)
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	if exists(oldest) || !exists(middle) || !exists(newest) {
		t.Errorf("kept oldest %v, middle %v, newest %v; want only the two newest", exists(oldest), exists(middle), exists(newest))
	}
	if exists(staleTemp) || !exists(freshTemp) {
		t.Errorf("stale temporary file kept %v, fresh one kept %v", exists(staleTemp), exists(freshTemp))
	}
	for _, p := range foreign {
		if !exists(p) {
			t.Errorf("deleted %s, not the cache's", filepath.Base(p))
		}
	}

	// Using an entry makes it the most recent.
	want := &indexEntry{key: indexKey{path: "/slide.dcm"}}
	used := put(filepath.Base(entryPath(dir, want.key.path)), 100, 4*time.Hour)
	diskCache.used(want)
	evict(dir, 250)
	if !exists(used) || exists(middle) {
		t.Errorf("after use: used entry kept %v, the older one kept %v", exists(used), exists(middle))
	}

	ClearIndexCache()
	if entries, temps := cacheFiles(t, dir); len(entries)+len(temps) != 0 {
		t.Errorf("cleared: entries %v, temporary files %v left", entries, temps)
	}
	for _, p := range foreign {
		if !exists(p) {
			t.Errorf("clearing deleted %s, not the cache's", filepath.Base(p))
		}
	}
	if !exists(filepath.Join(dir, name('0'))) {
		t.Error("clearing deleted a folder")
	}
}

// An entry larger than the limit isn't written, and lowering the limit
// evicts at once.
func TestIndexDiskLimit(t *testing.T) {
	dir := freshDiskCache(t)
	src := t.TempDir()
	var paths []string
	for _, n := range []string{"a.dcm", "b.dcm", "c.dcm"} {
		p, _ := writeInstance(t, src, n, cacheFrames)
		paths = append(paths, p)
	}
	entrySize := int64(diskEntryHeader + 4*len(cacheFrames) + 4)
	SetIndexCacheDisk(entrySize - 1)
	checkFrames(t, openFileIndex(t, paths[0], cacheInstance), cacheFrames)
	if entries, _ := cacheFiles(t, dir); len(entries) != 0 {
		t.Errorf("an entry over the limit was written: %v", entries)
	}
	SetIndexCacheDisk(-1)
	ClearIndexCache()
	for _, p := range paths {
		checkFrames(t, openFileIndex(t, p, cacheInstance), cacheFrames)
	}
	if entries, _ := cacheFiles(t, dir); len(entries) != 3 {
		t.Fatalf("entries %v, want 3", entries)
	}
	SetIndexCacheDisk(2 * entrySize)
	if entries, _ := cacheFiles(t, dir); len(entries) != 2 {
		t.Errorf("lowering the limit left %v", entries)
	}
	// A new entry evicts the least recently used.
	p4, _ := writeInstance(t, src, "d.dcm", cacheFrames)
	checkFrames(t, openFileIndex(t, p4, cacheInstance), cacheFrames)
	entries, _ := cacheFiles(t, dir)
	if len(entries) != 2 {
		t.Errorf("after a new entry: %v, want 2", entries)
	}
	if _, err := os.Stat(entryPath(dir, absPath(t, p4))); err != nil {
		t.Errorf("the new entry was evicted: %v", err)
	}
	// An entry larger than the limit isn't written, and so evicts nothing.
	big := make([][]byte, 40) // an entry of 64 + 4·40 bytes, over the 2·92 limit
	for i := range big {
		big[i] = []byte{9, 9}
	}
	p5, _ := writeInstance(t, src, "e.dcm", big)
	checkFrames(t, openFileIndex(t, p5, cacheInstance), big)
	if after, _ := cacheFiles(t, dir); strings.Join(after, " ") != strings.Join(entries, " ") {
		t.Errorf("an entry over the limit changed the folder: %v, then %v", entries, after)
	}
	SetIndexCacheDisk(0)
	if entries, _ := cacheFiles(t, dir); len(entries) != 0 {
		t.Errorf("a limit of 0 left %v", entries)
	}
}

// The folder and limit come from SetIndexCacheDir and SetIndexCacheDisk,
// else the environment, else off and 256 MiB.
func TestIndexDiskConfig(t *testing.T) {
	freshDiskCache(t)
	resetDiskCache()
	if got := IndexCacheDir(); got != "" {
		t.Errorf("default folder %q, want off", got)
	}
	if got := IndexCacheDisk(); got != defaultIndexCacheDisk {
		t.Errorf("default limit %d", got)
	}
	envDir := t.TempDir()
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", envDir)
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DISK", "4096")
	if got := IndexCacheDir(); got != envDir {
		t.Errorf("folder from the environment %q, want %q", got, envDir)
	}
	if got := IndexCacheDisk(); got != 4096 {
		t.Errorf("limit from the environment %d", got)
	}
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DISK", "much")
	if got := IndexCacheDisk(); got != defaultIndexCacheDisk {
		t.Errorf("unreadable limit: %d, want the default", got)
	}
	if err := SetIndexCacheDir(""); err != nil || IndexCacheDir() != "" {
		t.Errorf("turned off over the environment: %v, %q", err, IndexCacheDir())
	}

	// A relative folder is made absolute, and created.
	wd := t.TempDir()
	t.Chdir(wd)
	if err := SetIndexCacheDir(filepath.Join("x", "y")); err != nil {
		t.Fatal(err)
	}
	if got, want := IndexCacheDir(), filepath.Join(wd, "x", "y"); !sameFile(t, got, want) {
		t.Errorf("relative folder: %q, want %q", got, want)
	}
	if st, err := os.Stat(filepath.Join(wd, "x", "y")); err != nil || !st.IsDir() {
		t.Errorf("not created: %v", err)
	}
	// A folder that can't be made fails and leaves the setting.
	file := filepath.Join(wd, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := IndexCacheDir()
	if err := SetIndexCacheDir(filepath.Join(file, "sub")); err == nil {
		t.Error("a folder under a file: no error")
	}
	if IndexCacheDir() != before {
		t.Error("a failed SetIndexCacheDir changed the folder")
	}

	def, err := DefaultIndexCacheDir()
	if err != nil {
		t.Skipf("no user cache folder: %v", err)
	}
	if !strings.HasSuffix(filepath.ToSlash(def), "/wsireader/dicom-index") {
		t.Errorf("default folder %q", def)
	}
}

func absPath(t *testing.T, p string) string {
	t.Helper()
	a, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

// Writes, reads, evictions and clears from many goroutines at once keep
// the folder consistent (run under -race).
func TestIndexDiskConcurrent(t *testing.T) {
	dir := freshDiskCache(t)
	SetIndexCacheMemory(0)
	src := t.TempDir()
	var paths []string
	for _, n := range []string{"a.dcm", "b.dcm", "c.dcm", "d.dcm"} {
		p, _ := writeInstance(t, src, n, cacheFrames)
		paths = append(paths, p)
	}
	SetIndexCacheDisk(int64(3 * (diskEntryHeader + 4*len(cacheFrames) + 4)))
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for round := 0; round < 15; round++ {
				p := paths[(g+round)%len(paths)]
				src, closeFn, err := fileOpener(p)
				if err != nil {
					t.Error(err)
					return
				}
				blob := make([]byte, src.Size())
				src.ReadAt(blob, 0)
				fi, err := newFrameIndex(src, src.Size(), locateBlob(blob))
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
				if round%5 == 4 {
					ClearIndexCache()
				}
				closeFn()
			}
		}()
	}
	wg.Wait()
	if entries, _ := cacheFiles(t, dir); len(entries) > 3 {
		t.Errorf("%d entries past the limit of 3", len(entries))
	}
}

// FuzzDecodeDiskEntry: decoding never panics, and what it accepts is a
// well-formed entry for the instance, within the slide file's bound.
func FuzzDecodeDiskEntry(f *testing.F) {
	want := &indexEntry{key: indexKey{path: "/slide.dcm", size: 1 << 16, mtime: 42}, sopUID: "1.2", syntax: "1.2.840.10008.1.2.4.50"}
	e := *want
	e.lengths = []uint32{2, 4, 6, 8}
	f.Add(encodeDiskEntry(&e))
	f.Add([]byte(diskEntryMagic))
	f.Fuzz(func(t *testing.T, b []byte) {
		got := decodeDiskEntry(b, want)
		if got == nil {
			return
		}
		if int64(len(got)) > want.key.size/8 {
			t.Fatalf("%d frames for a %d-byte file", len(got), want.key.size)
		}
		e := *want
		e.lengths = got
		if !bytes.Equal(encodeDiskEntry(&e), b) {
			t.Fatal("accepted bytes that aren't the entry's encoding")
		}
	})
}

// failingReader fails every read, as a network drive does for a moment.
type failingReader struct{}

func (failingReader) ReadAt([]byte, int64) (int, error) {
	return 0, errors.New("the network name is no longer available")
}

// A slide that can't be read just now keeps its entries, in memory and on
// disk: a passing I/O error is no reason to walk the file again later.
func TestIndexCacheUnreadableSlideKeepsEntries(t *testing.T) {
	dir := freshDiskCache(t)
	p, _ := writeInstance(t, t.TempDir(), "a.dcm", cacheFrames)
	checkFrames(t, openFileIndex(t, p, cacheInstance), cacheFrames)

	unreadable := func() *frameIndex {
		t.Helper()
		src, closeFn, err := fileOpener(p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { closeFn() })
		blob := make([]byte, src.Size())
		src.ReadAt(blob, 0)
		fi, err := newFrameIndex(src, src.Size(), locateBlob(blob))
		if err != nil {
			t.Fatal(err)
		}
		fi.src = failingReader{}
		fi.useCache(src, cacheInstance)
		return fi
	}
	if unreadable().cached {
		t.Fatal("used an entry it couldn't check")
	}
	if n, _ := indexCacheUsage(); n != 1 {
		t.Errorf("the memory entry was dropped: %d entries", n)
	}
	clearMemoryOnly()
	if unreadable().cached {
		t.Fatal("used a disk entry it couldn't check")
	}
	if entries, _ := cacheFiles(t, dir); len(entries) != 1 {
		t.Errorf("the disk entry was deleted: %v", entries)
	}
	if !openFileIndex(t, p, cacheInstance).cached {
		t.Error("readable again, the entry wasn't used")
	}
}

// The entry just written is kept even when a coarse file clock gives it
// the same time as, or an earlier one than, the entries it is evicting.
func TestIndexDiskKeepsTheNewEntry(t *testing.T) {
	dir := freshDiskCache(t)
	entrySize := int64(diskEntryHeader + 4*len(cacheFrames) + 4)
	SetIndexCacheDisk(2 * entrySize)
	src := t.TempDir()
	future := time.Now().Add(time.Hour)
	for _, n := range []string{"a.dcm", "b.dcm"} {
		p, _ := writeInstance(t, src, n, cacheFrames)
		checkFrames(t, openFileIndex(t, p, cacheInstance), cacheFrames)
		e := entryPath(dir, absPath(t, p))
		if err := os.Chtimes(e, future, future); err != nil {
			t.Fatal(err)
		}
	}
	p, _ := writeInstance(t, src, "c.dcm", cacheFrames)
	checkFrames(t, openFileIndex(t, p, cacheInstance), cacheFrames)
	entries, _ := cacheFiles(t, dir)
	if _, err := os.Stat(entryPath(dir, absPath(t, p))); err != nil || len(entries) != 2 {
		t.Errorf("entries %v; the new one: %v", entries, err)
	}
}

// An index the memory cache supplies is written to disk if its entry is
// missing there: walked before the folder was set, or evicted by another
// process.
func TestIndexDiskWritesFromMemory(t *testing.T) {
	dir := freshDiskCache(t)
	if err := SetIndexCacheDir(""); err != nil {
		t.Fatal(err)
	}
	p, _ := writeInstance(t, t.TempDir(), "a.dcm", cacheFrames)
	checkFrames(t, openFileIndex(t, p, cacheInstance), cacheFrames)
	if err := SetIndexCacheDir(dir); err != nil {
		t.Fatal(err)
	}
	if !openFileIndex(t, p, cacheInstance).cached {
		t.Fatal("the memory entry wasn't used")
	}
	if entries, _ := cacheFiles(t, dir); len(entries) != 1 {
		t.Errorf("entries %v, want the memory entry written", entries)
	}
}

// The folder is scanned on this process's first write, and after that
// only when what it wrote since may have reached the limit.
func TestIndexDiskScans(t *testing.T) {
	freshDiskCache(t)
	entrySize := int64(diskEntryHeader + 4*len(cacheFrames) + 4)
	SetIndexCacheDisk(3 * entrySize)
	diskCache.io.Lock()
	diskCache.scanDir, diskCache.scans = "", 0
	diskCache.io.Unlock()
	src := t.TempDir()
	for i, n := range []string{"a.dcm", "b.dcm", "c.dcm", "d.dcm"} {
		p, _ := writeInstance(t, src, n, cacheFrames)
		checkFrames(t, openFileIndex(t, p, cacheInstance), cacheFrames)
		want := 1
		if i == 3 {
			want = 2 // the fourth entry takes the folder past three
		}
		if diskCache.scans != want {
			t.Errorf("after %d writes: %d scans, want %d", i+1, diskCache.scans, want)
		}
	}
}

// A relative WSIREADER_DICOM_INDEX_CACHE_DIR is made absolute once: a
// process that changes its working folder keeps its cache.
func TestIndexDiskEnvFolderResolvedOnce(t *testing.T) {
	freshDiskCache(t)
	resetDiskCache()
	first := t.TempDir()
	t.Chdir(first)
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", "rel-cache")
	want := IndexCacheDir()
	if !strings.HasSuffix(want, "rel-cache") || !filepath.IsAbs(want) {
		t.Fatalf("folder %q", want)
	}
	t.Chdir(t.TempDir())
	if got := IndexCacheDir(); got != want {
		t.Errorf("after changing folder: %q, want %q", got, want)
	}
}
