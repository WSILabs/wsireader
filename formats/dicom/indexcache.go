package dicom

import (
	"container/list"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// The frame-index cache (#220). A level whose instance has no usable offset
// table is indexed by walking its item headers (frameIndex.walk), which
// reads the whole file: 0.6 s for 116,000 frames in 1.2 GB from the disk
// cache, seconds from a slow disk. The walk's result is kept here after the
// slide closes, so opening the file again in the same process skips it.
//
// An entry is keyed by the file's absolute path, size and modification
// time. It also records the instance's SOP Instance UID and transfer
// syntax, which must match at open, and before it is used the item headers
// of its first, middle and last frames, and what follows the last, are read
// back (frameIndex.useCached). A UID alone doesn't key it: files sharing one
// can differ in their encoding (#15). An entry that fails any check is
// dropped, and the level is walked again.
//
// An entry holds each frame's item length, 4 bytes per frame: the walk's
// items are contiguous from the first item after the Basic Offset Table, so
// their offsets follow from where that item is in the file now.

// defaultIndexCacheMemory is the cache's limit unless SetIndexCacheMemory
// or WSIREADER_DICOM_INDEX_CACHE_MEMORY sets one: room for about 16 million
// frames, over a hundred slides like the 116,000-frame one above.
const defaultIndexCacheMemory = 64 << 20

// indexEntryOverhead is what an entry is charged beyond its lengths and
// strings: the entry, its list element and its map slot.
const indexEntryOverhead = 160

type indexKey struct {
	path  string
	size  int64
	mtime int64 // modification time, Unix nanoseconds
}

// indexEntry is a cached walk, or, with lengths nil, what a walk is to be
// stored under.
type indexEntry struct {
	key     indexKey
	sopUID  string
	syntax  string
	lengths []uint32
}

func (e *indexEntry) cost() int64 {
	return int64(4*len(e.lengths)+len(e.key.path)+len(e.sopUID)+len(e.syntax)) + indexEntryOverhead
}

func (e *indexEntry) matches(want *indexEntry) bool {
	return e.key == want.key && e.sopUID == want.sopUID && e.syntax == want.syntax
}

type frameIndexCache struct {
	mu       sync.Mutex
	limit    int64 // set by SetIndexCacheMemory when limitSet
	limitSet bool
	used     int64
	byKey    map[indexKey]*list.Element // values *indexEntry
	lru      list.List                  // most recently used first
}

var indexCache frameIndexCache

// SetIndexCacheMemory sets how many bytes the process-wide cache of DICOM
// frame indexes may hold. The cache keeps the index of a level whose
// instance has no usable Basic or Extended Offset Table, built the first
// time the level needs it (a tile read, TileMaxSize, TileLocation,
// WarmLevel), after the slide closes, so opening the file again in the
// same process reads back three item headers rather than every frame's.
// 0 turns the cache off and empties it; a negative value restores the
// default: WSIREADER_DICOM_INDEX_CACHE_MEMORY (bytes) when set, else 64 MiB.
// The least recently used indexes are dropped first. An index costs 4 bytes
// per frame: 0.5 MB for a level of 116,000 frames.
func SetIndexCacheMemory(bytes int64) {
	c := &indexCache
	c.mu.Lock()
	defer c.mu.Unlock()
	c.limit, c.limitSet = bytes, bytes >= 0
	c.trimLocked(c.limitLocked())
}

// IndexCacheMemory returns the limit of the cache of DICOM frame indexes
// in effect (see SetIndexCacheMemory).
func IndexCacheMemory() int64 {
	c := &indexCache
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.limitLocked()
}

// ClearIndexCache empties the cache of DICOM frame indexes, in memory and,
// when it is on, on disk (SetIndexCacheDir): it deletes the cache's own
// files in the folder, and nothing else. The limits are unchanged, and open
// slides keep their indexes.
func ClearIndexCache() {
	c := &indexCache
	c.mu.Lock()
	c.trimLocked(0)
	c.mu.Unlock()
	diskCache.clear()
}

func (c *frameIndexCache) limitLocked() int64 {
	if c.limitSet {
		return c.limit
	}
	if v := os.Getenv("WSIREADER_DICOM_INDEX_CACHE_MEMORY"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			return n
		}
	}
	return defaultIndexCacheMemory
}

// trimLocked drops the least recently used entries until the cache holds
// at most limit bytes.
func (c *frameIndexCache) trimLocked(limit int64) {
	for c.used > limit {
		el := c.lru.Back()
		if el == nil {
			c.used = 0
			return
		}
		c.removeLocked(el)
	}
}

func (c *frameIndexCache) removeLocked(el *list.Element) {
	e := c.lru.Remove(el).(*indexEntry)
	delete(c.byKey, e.key)
	c.used -= e.cost()
}

// get returns the entry stored for want's key when it also matches want's
// instance, and marks it used. An entry under the key that doesn't match
// is dropped: the file was rewritten.
func (c *frameIndexCache) get(want *indexEntry) *indexEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.byKey[want.key]
	if !ok {
		return nil
	}
	e := el.Value.(*indexEntry)
	if !e.matches(want) {
		c.removeLocked(el)
		return nil
	}
	c.lru.MoveToFront(el)
	return e
}

// put stores e, replacing any entry under its key, if it fits the limit.
func (c *frameIndexCache) put(e *indexEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.byKey[e.key]; ok {
		c.removeLocked(el)
	}
	limit := c.limitLocked()
	if e.cost() > limit {
		return
	}
	c.trimLocked(limit - e.cost())
	if c.byKey == nil {
		c.byKey = make(map[indexKey]*list.Element)
	}
	c.byKey[e.key] = c.lru.PushFront(e)
	c.used += e.cost()
}

// drop removes the entry stored under key, if any.
func (c *frameIndexCache) drop(key indexKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.byKey[key]; ok {
		c.removeLocked(el)
	}
}

// fileKey identifies the file src reads, when it is a whole regular file
// opened by path (fileOpener); test readers over blobs have none.
func fileKey(src *io.SectionReader) (indexKey, bool) {
	r, off, n := src.Outer()
	f, ok := r.(*os.File)
	if !ok || off != 0 {
		return indexKey{}, false
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() != n {
		return indexKey{}, false
	}
	p, err := filepath.Abs(f.Name())
	if err != nil {
		return indexKey{}, false
	}
	return indexKey{path: p, size: n, mtime: st.ModTime().UnixNano()}, true
}

// useCache makes fi, which needs a walk, take its walk from the cache, in
// memory or else on disk, when an entry for the file src reads matches
// instance in and reads back right; otherwise its walk is stored in both
// when it succeeds.
func (fi *frameIndex) useCache(src *io.SectionReader, in idicom.Instance) {
	key, ok := fileKey(src)
	if !ok {
		return
	}
	want := &indexEntry{key: key, sopUID: in.SOPInstanceUID, syntax: in.TransferSyntax}
	fi.storeAs = want
	if e := indexCache.get(want); e != nil {
		used, stale := fi.useCached(e.lengths)
		if used {
			diskCache.used(e)
		}
		if !stale {
			return // used, or the slide can't be read just now: keep the entry
		}
		indexCache.drop(key)
	}
	if lengths := diskCache.load(want); lengths != nil {
		used, stale := fi.useCached(lengths)
		if used {
			e := *want
			e.lengths = lengths
			indexCache.put(&e)
			diskCache.used(&e)
		}
		if stale {
			diskCache.remove(want)
		}
	}
}

// useCached rebuilds the walk from cached item lengths and checks it
// against the file: the item headers of the first, middle and last frames,
// and the end of the items, where the walk stopped (the end of the file or
// a Sequence Delimitation Item). used reports whether fi took it, and
// stale whether the file disagrees with it; neither, when the file can't
// be read just now (a network drive's hiccup), so a good entry is kept.
func (fi *frameIndex) useCached(lengths []uint32) (used, stale bool) {
	n := len(lengths)
	if n == 0 {
		return false, true
	}
	offs := make([]int64, n)
	lens := make([]int64, n)
	p := fi.first
	for i, l := range lengths {
		offs[i], lens[i] = p, int64(l)
		p += 8 + int64(l)
	}
	if p > fi.size || p < fi.size && p+8 > fi.size {
		return false, true
	}
	var h [8]byte
	for _, i := range []int{0, n / 2, n - 1} {
		if _, err := fi.src.ReadAt(h[:], offs[i]); err != nil {
			return false, false
		}
		if binary.LittleEndian.Uint32(h[:]) != itemTag || int64(binary.LittleEndian.Uint32(h[4:])) != lens[i] {
			return false, true
		}
	}
	if p < fi.size {
		if _, err := fi.src.ReadAt(h[:4], p); err != nil {
			return false, false
		}
		if binary.LittleEndian.Uint32(h[:4]) != seqDelimTag {
			return false, true
		}
	}
	fi.walkMu.Lock()
	fi.walkOffsets, fi.walkLengths = offs, lens
	fi.walked.Store(true)
	fi.walkMu.Unlock()
	fi.cached = true
	return true, false
}

// store puts a successful walk in the cache, when fi has an entry to store
// it under.
func (fi *frameIndex) store() {
	if fi.storeAs == nil || len(fi.walkLengths) == 0 {
		return
	}
	e := *fi.storeAs
	e.lengths = make([]uint32, len(fi.walkLengths))
	for i, l := range fi.walkLengths {
		if l < 0 || l > 0xFFFFFFFE {
			return
		}
		e.lengths[i] = uint32(l)
	}
	indexCache.put(&e)
	diskCache.save(&e)
}
