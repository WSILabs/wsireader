package ndpi

import (
	"container/list"
	"errors"
	"sync"

	"github.com/wsilabs/wsireader/internal/jpegturbo"
)

var (
	errCoefCacheClosed = errors.New("ndpi: coefficient cache closed")
	errCoefLoadAborted = errors.New("ndpi: frame load did not complete")
)

// coefCacheShare is the share of the Slide's read memory budget
// (wsireader.WithMemoryBudget) the cache may hold: 1/16, 64 MiB at the
// default 1 GiB. That is about six 3840×480 frames (Hamamatsu-1 level 0 at
// 480-px tiles, 10.5 MiB each): a viewer's viewport and some panning, or a
// bulk walk. A server with many concurrent viewers raises the budget; on 16
// workers panning, throughput went 614 → 793 → 1,372 tiles/s at 64 MiB,
// 256 MiB and 1 GiB of cache.
const coefCacheShare = 16

// coefCacheBytes is the cache size until SetReadBudget is called, as when
// the reader is used without a wsireader.Slide.
const coefCacheBytes = (1 << 30) / coefCacheShare

// coefKey names one frame of one level.
type coefKey struct {
	level int
	frameKey
}

// coefFrameCache keeps NDPI frames decoded to DCT coefficients, so the
// several raw tiles a wide frame holds are all cropped from one decode
// (Tile path). Without it every tile decodes its whole frame: on a level
// whose strips are 8 tiles wide, 8 decodes per frame.
//
// Shared by a slide's stripped levels; byte-bounded LRU. Entries in use are
// pinned: an entry evicted while a crop is reading it is freed by the last
// release. Concurrent misses on one key share one decode (the first caller
// loads, the rest wait). A failed load is not cached: those tiles fall back
// to the tjTransform path, which reports the same error as before.
//
// Memory: resident coefficients stay within maxBytes, except that an entry
// larger than the budget is kept alone, and entries pinned by in-flight
// crops are freed only when those crops finish.
type coefFrameCache struct {
	mu       sync.Mutex
	maxBytes int64
	curBytes int64
	entries  map[coefKey]*coefEntry
	order    *list.List // values are *coefEntry; front = most recently used
	closed   bool
}

type coefEntry struct {
	key     coefKey
	ready   chan struct{} // closed once frame/err are set
	frame   *jpegturbo.Frame
	err     error
	refs    int
	evicted bool // removed from the cache; the last release frees it
	elem    *list.Element
}

func newCoefFrameCache(maxBytes int64) *coefFrameCache {
	return &coefFrameCache{
		maxBytes: maxBytes,
		entries:  make(map[coefKey]*coefEntry),
		order:    list.New(),
	}
}

// acquire returns the frame for k, loading it on a miss, and pins it until
// release. On error nothing is pinned.
func (c *coefFrameCache) acquire(k coefKey, load func() (*jpegturbo.Frame, error)) (*coefEntry, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errCoefCacheClosed
	}
	if e, ok := c.entries[k]; ok {
		e.refs++
		c.order.MoveToFront(e.elem)
		c.mu.Unlock()
		<-e.ready
		if e.err != nil {
			c.release(e)
			return nil, e.err
		}
		return e, nil
	}
	e := &coefEntry{key: k, ready: make(chan struct{}), refs: 1}
	e.elem = c.order.PushFront(e)
	c.entries[k] = e
	c.mu.Unlock()

	// If load panics or exits the goroutine, still finish the entry, so
	// callers waiting on it get an error (and fall back) instead of
	// waiting forever; the panic then continues.
	finished := false
	defer func() {
		if !finished {
			c.mu.Lock()
			e.err = errCoefLoadAborted
			close(e.ready)
			c.removeLocked(e)
			c.mu.Unlock()
			c.release(e)
		}
	}()
	fr, err := load()
	finished = true

	var free []*jpegturbo.Frame
	c.mu.Lock()
	e.frame, e.err = fr, err
	close(e.ready)
	switch {
	case err != nil:
		c.removeLocked(e) // don't cache failures; waiters see e.err
	case c.closed:
		c.curBytes += fr.Bytes()
		c.removeLocked(e) // pinned: freed by the last release
	default:
		c.curBytes += fr.Bytes()
		free = c.evictLocked(e)
	}
	c.mu.Unlock()
	closeFrames(free)
	if err != nil {
		c.release(e)
		return nil, err
	}
	return e, nil
}

// release unpins e, freeing its frame if it was evicted and this was the
// last user.
func (c *coefFrameCache) release(e *coefEntry) {
	c.mu.Lock()
	e.refs--
	free := e.refs == 0 && e.evicted && e.frame != nil
	c.mu.Unlock()
	if free {
		e.frame.Close()
	}
}

// removeLocked takes e out of the cache. It returns e's frame when nothing
// holds it, for the caller to free after unlocking (freeing megabytes
// under the lock would stall every other reader); a frame still in use is
// freed by its last release.
func (c *coefFrameCache) removeLocked(e *coefEntry) *jpegturbo.Frame {
	if e.evicted {
		return nil
	}
	e.evicted = true
	c.order.Remove(e.elem)
	delete(c.entries, e.key)
	if e.frame == nil {
		return nil
	}
	c.curBytes -= e.frame.Bytes()
	if e.refs == 0 {
		return e.frame
	}
	return nil
}

// evictLocked drops least recently used loaded entries until the cache is
// within budget, never dropping keep or an entry still loading. It returns
// the frames to free after unlocking.
func (c *coefFrameCache) evictLocked(keep *coefEntry) []*jpegturbo.Frame {
	var free []*jpegturbo.Frame
	for el := c.order.Back(); el != nil && c.curBytes > c.maxBytes; {
		prev := el.Prev()
		if e := el.Value.(*coefEntry); e != keep && e.frame != nil {
			if f := c.removeLocked(e); f != nil {
				free = append(free, f)
			}
		}
		el = prev
	}
	return free
}

func closeFrames(fs []*jpegturbo.Frame) {
	for _, f := range fs {
		f.Close()
	}
}

// close frees every frame not in use; frames in use are freed by their last
// release. Later acquires fail, so callers fall back.
func (c *coefFrameCache) close() {
	var free []*jpegturbo.Frame
	c.mu.Lock()
	c.closed = true
	for el := c.order.Front(); el != nil; {
		next := el.Next()
		if e := el.Value.(*coefEntry); e.frame != nil {
			if f := c.removeLocked(e); f != nil {
				free = append(free, f)
			}
		}
		el = next
	}
	c.mu.Unlock()
	closeFrames(free)
}

// setMaxBytes changes the budget, evicting down to it.
func (c *coefFrameCache) setMaxBytes(n int64) {
	if n < 1 {
		n = 1
	}
	c.mu.Lock()
	c.maxBytes = n
	free := c.evictLocked(nil)
	c.mu.Unlock()
	closeFrames(free)
}

// stats reports the resident bytes and entry count (tests).
func (c *coefFrameCache) stats() (bytes int64, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.curBytes, len(c.entries)
}
