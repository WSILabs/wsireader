package dicom

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"
)

// The disk cache of frame indexes (#220). With a folder set, a walked
// index is also written there, one file per instance, so another process,
// or this one after the memory cache dropped it, can use it. It is opt-in
// (decided): a library writing into the user's cache folder unasked would
// surprise command-line callers. An entry is checked as a memory entry is
// (indexcache.go), and an entry file that fails any check is deleted; one
// that can't be read just now is left.
//
// Entry files hold no path or UID in readable form: the file name is a
// hash of the slide file's path, and the entry holds a hash of the path,
// SOP Instance UID, transfer syntax, size and modification time. Someone
// who can read the folder and knows a slide's path can still tell whether
// it is cached, and when it was last opened (the entry's file time). An
// entry file, little-endian:
//
//	magic   8 bytes, "WRDCMIX1"
//	key     32 bytes, SHA-256 of path, UID, syntax, size and time (entryKeyHash)
//	count   uint32, frames
//	lengths count × uint32, each frame's item length
//	crc     uint32, CRC-32C of everything before it
//
// It is written to a temporary file in the folder and renamed into place,
// so a reader never sees half of one. The least recently used entries (by
// file time, set on each use) are deleted past the folder's limit. The
// folder is scanned for that on this process's first write, then only when
// what it has written since may have reached the limit, or after
// rescanAge: other processes' entries can take it past the limit until
// then.

const (
	diskEntryMagic  = "WRDCMIX1"
	diskEntryHeader = 8 + 32 + 4
	diskEntrySuffix = ".wsiidx"

	// defaultIndexCacheDisk is the disk cache's limit unless
	// SetIndexCacheDisk or WSIREADER_DICOM_INDEX_CACHE_DISK sets one:
	// about 64 million frames.
	defaultIndexCacheDisk = 256 << 20

	// staleTempAge is how old a temporary entry file must be before the
	// cache deletes it: one left by a process that stopped mid-write.
	staleTempAge = time.Hour

	// rescanAge is how long a scan of the folder's size is trusted.
	rescanAge = 10 * time.Minute
)

var (
	castagnoli    = crc32.MakeTable(crc32.Castagnoli)
	diskEntryName = regexp.MustCompile(`^[0-9a-f]{32}\.wsiidx$`)
	diskTempName  = regexp.MustCompile(`^[0-9a-f]{32}\.wsiidx\.tmp-[0-9]+$`)
)

type diskIndexCache struct {
	mu       sync.Mutex // guards the settings below; held for no I/O
	dir      string     // set by SetIndexCacheDir when dirSet; "" = off
	dirSet   bool
	limit    int64 // set by SetIndexCacheDisk when limitSet
	limitSet bool
	envRaw   string // WSIREADER_DICOM_INDEX_CACHE_DIR as last read
	envAbs   string // and that value made absolute, once

	io       sync.Mutex // serializes this process's writes, scans and clears
	scanDir  string     // the folder last scanned
	scanned  time.Time  // when
	estimate int64      // its entries' bytes then, plus what this process wrote since
	scans    int        // scans so far (tests)
}

var diskCache diskIndexCache

// SetIndexCacheDir turns on the disk cache of DICOM frame indexes, in
// folder dir, or turns it off with "". With it on, the index of a level
// whose instance has no usable offset table (see SetIndexCacheMemory) is
// also written to dir when it is built, and opening the file in any
// process that uses the same folder reads it from there instead of every
// frame's item header. An entry is used only for the same file: path, size
// and modification time, SOP Instance UID and transfer syntax must match,
// and three item headers are read back first; one that fails is deleted.
// Entries hold 4 bytes per frame and no path or UID in readable form, only
// hashes; someone who can read the folder and knows a slide's path can
// still tell whether it is cached.
//
// dir is created if missing, with access for the user only where the
// system applies Unix permissions (not on Windows, where it takes its
// parent's); an existing folder is left as it is. It fails if the folder
// can't be created, leaving the setting unchanged. Use a folder of its
// own, such as DefaultIndexCacheDir: the cache deletes only its own files,
// but it counts and evicts them as if it owned the folder. Off by default,
// unless WSIREADER_DICOM_INDEX_CACHE_DIR names a folder.
func SetIndexCacheDir(dir string) error {
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return fmt.Errorf("dicom: index cache folder %s: %w", dir, err)
		}
		if err := os.MkdirAll(abs, 0o700); err != nil {
			return fmt.Errorf("dicom: index cache folder: %w", err)
		}
		dir = abs
	}
	d := &diskCache
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dir, d.dirSet = dir, true
	return nil
}

// IndexCacheDir returns the folder of the disk cache of DICOM frame
// indexes in effect, or "" when it is off (see SetIndexCacheDir).
func IndexCacheDir() string {
	dir, _ := diskCache.config()
	return dir
}

// DefaultIndexCacheDir returns the per-user folder a caller can give
// SetIndexCacheDir: wsireader/dicom-index in the user's cache folder
// (os.UserCacheDir: %LocalAppData% on Windows, ~/Library/Caches on macOS,
// $XDG_CACHE_HOME or ~/.cache elsewhere). It creates nothing.
func DefaultIndexCacheDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("dicom: no user cache folder: %w", err)
	}
	return filepath.Join(base, "wsireader", "dicom-index"), nil
}

// SetIndexCacheDisk sets how many bytes of entries the disk cache of DICOM
// frame indexes may keep in its folder; the least recently used are
// deleted first. 0 keeps none. A negative value restores the default:
// WSIREADER_DICOM_INDEX_CACHE_DISK (bytes) when set, else 256 MiB.
func SetIndexCacheDisk(bytes int64) {
	d := &diskCache
	d.mu.Lock()
	d.limit, d.limitSet = bytes, bytes >= 0
	d.mu.Unlock()
	if dir, limit := d.config(); dir != "" {
		d.io.Lock()
		defer d.io.Unlock()
		d.evictLocked(dir, limit, "")
	}
}

// IndexCacheDisk returns the disk cache's limit in effect (see
// SetIndexCacheDisk).
func IndexCacheDisk() int64 {
	_, limit := diskCache.config()
	return limit
}

// config returns the folder ("" = off) and limit in effect.
func (d *diskIndexCache) config() (dir string, limit int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dir, limit = d.dir, d.limit
	if !d.dirSet {
		dir = ""
		if v := os.Getenv("WSIREADER_DICOM_INDEX_CACHE_DIR"); v != "" {
			// Made absolute once per value, so a process that changes its
			// working folder keeps the cache where it was.
			if v != d.envRaw {
				d.envRaw, d.envAbs = v, ""
				if abs, err := filepath.Abs(v); err == nil {
					d.envAbs = abs
				}
			}
			dir = d.envAbs
		}
	}
	if !d.limitSet {
		limit = defaultIndexCacheDisk
		if v := os.Getenv("WSIREADER_DICOM_INDEX_CACHE_DISK"); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
				limit = n
			}
		}
	}
	return dir, limit
}

// entryPath is where the entry for the slide file at path lives in dir.
func entryPath(dir, path string) string {
	h := sha256.Sum256([]byte(path))
	return filepath.Join(dir, hex.EncodeToString(h[:16])+diskEntrySuffix)
}

// entryKeyHash hashes everything an entry must match: the slide file's
// path, size and modification time, and the instance's SOP Instance UID
// and transfer syntax.
func entryKeyHash(e *indexEntry) [32]byte {
	h := sha256.New()
	h.Write([]byte(e.key.path + "\x00" + e.sopUID + "\x00" + e.syntax + "\x00"))
	var n [16]byte
	binary.LittleEndian.PutUint64(n[:], uint64(e.key.size))
	binary.LittleEndian.PutUint64(n[8:], uint64(e.key.mtime))
	h.Write(n[:])
	var out [32]byte
	h.Sum(out[:0])
	return out
}

// encodeDiskEntry returns e as an entry file's bytes.
func encodeDiskEntry(e *indexEntry) []byte {
	b := make([]byte, 0, diskEntryHeader+4*len(e.lengths)+4)
	b = append(b, diskEntryMagic...)
	k := entryKeyHash(e)
	b = append(b, k[:]...)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(e.lengths)))
	for _, l := range e.lengths {
		b = binary.LittleEndian.AppendUint32(b, l)
	}
	return binary.LittleEndian.AppendUint32(b, crc32.Checksum(b, castagnoli))
}

// decodeDiskEntry returns the item lengths of entry file b when it is an
// intact entry for want, else nil. A slide file of want.key.size bytes
// holds at most size/8 items, which bounds what b may claim.
func decodeDiskEntry(b []byte, want *indexEntry) []uint32 {
	if len(b) < diskEntryHeader+4 || (len(b)-diskEntryHeader-4)%4 != 0 || string(b[:8]) != diskEntryMagic {
		return nil
	}
	body, sum := b[:len(b)-4], binary.LittleEndian.Uint32(b[len(b)-4:])
	if crc32.Checksum(body, castagnoli) != sum {
		return nil
	}
	if k := entryKeyHash(want); string(b[8:40]) != string(k[:]) {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(b[40:]))
	if n == 0 || n != (len(b)-diskEntryHeader-4)/4 || int64(n) > want.key.size/8 {
		return nil
	}
	out := make([]uint32, n)
	for i := range out {
		out[i] = binary.LittleEndian.Uint32(b[diskEntryHeader+4*i:])
	}
	return out
}

// load returns the item lengths the disk cache holds for want, or nil.
// An entry file that isn't an intact entry for want is deleted: the slide
// file changed, or the entry was damaged. One that can't be read just now
// is left.
func (d *diskIndexCache) load(want *indexEntry) []uint32 {
	dir, limit := d.config()
	if dir == "" {
		return nil
	}
	p := entryPath(dir, want.key.path)
	// An entry holds 4 bytes per frame, and a frame takes at least 8 bytes
	// of the slide file (its item header): a larger file is no entry for
	// it, nor is one past the folder's limit, and neither is read.
	b, err := readEntryFile(p, min(diskEntryHeader+4+want.key.size/2, limit))
	switch {
	case err == nil:
		if lengths := decodeDiskEntry(b, want); lengths != nil {
			return lengths
		}
	case errors.Is(err, errEntryTooLarge):
	default:
		return nil // none, or unreadable just now (another process renaming it): left
	}
	os.Remove(p)
	return nil
}

var errEntryTooLarge = errors.New("dicom: index cache entry too large")

// readEntryFile returns the contents of the regular file at p, which must
// be at most limit bytes.
func readEntryFile(p string, limit int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, errEntryTooLarge
	}
	b := make([]byte, st.Size())
	if _, err := io.ReadFull(f, b); err != nil {
		return nil, err
	}
	return b, nil
}

// used marks e's entry file as just used, for eviction, and writes it if
// it is missing: the index was walked before the folder was set, or
// another process evicted it.
func (d *diskIndexCache) used(e *indexEntry) {
	dir, _ := d.config()
	if dir == "" {
		return
	}
	now := time.Now()
	if err := os.Chtimes(entryPath(dir, e.key.path), now, now); errors.Is(err, os.ErrNotExist) && e.lengths != nil {
		d.save(e)
	}
}

// remove deletes want's entry file, if any.
func (d *diskIndexCache) remove(want *indexEntry) {
	if dir, _ := d.config(); dir != "" {
		os.Remove(entryPath(dir, want.key.path))
	}
}

// save writes e to the disk cache, if it is on and e fits its limit, then
// evicts past the limit when the folder may have reached it. Failures
// leave the cache as it was: it is only a cache.
func (d *diskIndexCache) save(e *indexEntry) {
	dir, limit := d.config()
	if dir == "" {
		return
	}
	b := encodeDiskEntry(e)
	if int64(len(b)) > limit {
		return
	}
	d.io.Lock()
	defer d.io.Unlock()
	p := entryPath(dir, e.key.path)
	if err := writeEntryFile(dir, p, b); err != nil {
		return
	}
	if d.scanDir == dir {
		d.estimate += int64(len(b))
	}
	if d.scanDir != dir || d.estimate > limit || time.Since(d.scanned) > rescanAge {
		d.evictLocked(dir, limit, p)
	}
}

func writeEntryFile(dir, p string, b []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(p)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// evictLocked deletes the least recently used entry files in dir, other
// than keep (the one just written, which a coarse file clock can tie with
// older ones), until those left total at most limit bytes; and temporary
// files a stopped process left behind. Only the cache's own file names are
// touched. d.io must be held.
func (d *diskIndexCache) evictLocked(dir string, limit int64, keep string) {
	d.scans++
	des, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type entry struct {
		path string
		size int64
		mod  time.Time
	}
	var entries []entry
	var total int64
	for _, de := range des {
		name := de.Name()
		isEntry, isTemp := diskEntryName.MatchString(name), diskTempName.MatchString(name)
		if !isEntry && !isTemp || !de.Type().IsRegular() {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		p := filepath.Join(dir, name)
		if isTemp {
			if time.Since(info.ModTime()) > staleTempAge {
				os.Remove(p)
			}
			continue
		}
		entries = append(entries, entry{p, info.Size(), info.ModTime()})
		total += info.Size()
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].mod.Before(entries[j].mod) })
	for _, e := range entries {
		if total <= limit {
			break
		}
		if e.path == keep {
			continue
		}
		if err := os.Remove(e.path); err == nil || errors.Is(err, os.ErrNotExist) {
			total -= e.size
		}
	}
	d.scanDir, d.scanned, d.estimate = dir, time.Now(), total
}

// clear deletes every entry file, and every temporary one, in the folder.
func (d *diskIndexCache) clear() {
	dir, _ := d.config()
	if dir == "" {
		return
	}
	d.io.Lock()
	defer d.io.Unlock()
	d.evictLocked(dir, -1, "")
	des, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, de := range des {
		if diskTempName.MatchString(de.Name()) && de.Type().IsRegular() {
			os.Remove(filepath.Join(dir, de.Name()))
		}
	}
	d.estimate = 0
}
