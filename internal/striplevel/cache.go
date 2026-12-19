package striplevel

import (
	"container/list"
	"sync"

	"github.com/wsilabs/wsireader/decoder"
)

// CacheShare is the share of the Slide's read memory budget
// (wsireader.WithMemoryBudget) that a slide's assembled strip levels may
// hold: 1/4, 256 MiB at the default 1 GiB. A reader's SetReadBudget sizes
// its Cache to the budget / CacheShare.
//
// A level stored in strips is assembled whole before any tile of it is
// served. Each level used to keep its pixels for the slide's lifetime,
// which was fine for the few small levels brightfield and channel files
// store this way (Leica-2: 48.5 MB; LuCa-7color: 88 MB over its 5
// channels). retina_large stores all 128 planes' levels in strips, 538 MB
// if a viewer focuses through the stack (#42 step 5), so the levels share
// one byte-bounded cache.
//
// The share is sized so that every sample's working set still fits: a
// composite reads every channel's level at once, and once those don't fit,
// least-recently-used order evicts each level before it is needed again (a
// review measured a 6.5x slowdown on retina at a 6 MiB cache). 256 MiB holds
// all of LuCa's stripped levels and 80 of retina's 3.2 MB full-resolution
// planes; LuCa's 5 level-3 channels (67.5 MB) fit down to a budget of about
// 260 MiB.
const CacheShare = 4

// DefaultCacheBytes is the cache size until the reader's SetReadBudget is
// called, as when the reader is used without a wsireader.Slide.
const DefaultCacheBytes = (1 << 30) / CacheShare

// Cache keeps assembled strip levels, byte-bounded, least recently
// used out first. Concurrent misses on one level share one assembly (the
// first caller loads, the rest wait). A failed assembly isn't kept: the
// next read tries again and reports the same error.
//
// Evicting a level only drops the cache's reference: a read still using its
// pixels keeps them alive. A level larger than the whole cache is kept
// alone, so reading it doesn't assemble it again for every tile. Levels
// still being assembled aren't counted, so a composite's concurrent loads
// can hold more than maxBytes until they finish.
type Cache struct {
	mu       sync.Mutex
	maxBytes int64
	curBytes int64
	entries  map[*Level]*stripEntry
	order    *list.List // values are *stripEntry; front = most recently used
}

type stripEntry struct {
	key    *Level
	ready  chan struct{} // closed once pixels/err are set
	pixels *decoder.Image
	err    error
	bytes  int64
	elem   *list.Element // nil until loaded
}

// NewCache returns an empty cache of at most maxBytes assembled pixels.
func NewCache(maxBytes int64) *Cache {
	return &Cache{
		maxBytes: maxBytes,
		entries:  make(map[*Level]*stripEntry),
		order:    list.New(),
	}
}

// SetMaxBytes resizes the cache, evicting down to the new size.
func (c *Cache) SetMaxBytes(n int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxBytes = n
	c.evictLocked()
}

// MaxBytes reports the cache's size (for tests).
func (c *Cache) MaxBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.maxBytes
}

// ResidentBytes reports the bytes the cache holds (for tests).
func (c *Cache) ResidentBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.curBytes
}

// Cached returns l's assembled pixels if the cache holds them, else nil (for
// tests). It never assembles, nor waits for an assembly in progress.
func (c *Cache) Cached(l *Level) *decoder.Image {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[l]; ok && e.elem != nil {
		return e.pixels
	}
	return nil
}

// get returns l's assembled pixels, assembling them with load on a miss.
func (c *Cache) get(l *Level, load func() (*decoder.Image, error)) (*decoder.Image, error) {
	c.mu.Lock()
	if e, ok := c.entries[l]; ok {
		if e.elem != nil {
			c.order.MoveToFront(e.elem)
		}
		c.mu.Unlock()
		<-e.ready
		return e.pixels, e.err
	}
	e := &stripEntry{key: l, ready: make(chan struct{})}
	c.entries[l] = e
	c.mu.Unlock()

	pixels, err := load()

	c.mu.Lock()
	e.pixels, e.err = pixels, err
	if err != nil || pixels == nil {
		delete(c.entries, l)
	} else {
		e.bytes = int64(len(pixels.Pix))
		e.elem = c.order.PushFront(e)
		c.curBytes += e.bytes
		c.evictLocked()
	}
	c.mu.Unlock()
	close(e.ready)
	return pixels, err
}

// evictLocked drops least recently used levels until the cache fits,
// keeping the most recent one even when it alone is too big. Levels still
// loading aren't in order and are never evicted.
func (c *Cache) evictLocked() {
	for c.curBytes > c.maxBytes && c.order.Len() > 1 {
		e := c.order.Remove(c.order.Back()).(*stripEntry)
		e.elem = nil
		c.curBytes -= e.bytes
		delete(c.entries, e.key)
	}
}
