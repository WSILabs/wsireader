package ometiff

import (
	"container/list"
	"sync"

	"github.com/wsilabs/wsireader/decoder"
)

// stripCacheShare is the share of the Slide's read memory budget
// (wsireader.WithMemoryBudget) that a slide's assembled strip levels may
// hold: 1/8, 128 MiB at the default 1 GiB.
//
// A level stored in strips is assembled whole before any tile of it is
// served. Each level used to keep its pixels for the slide's lifetime,
// which was fine for the few small levels brightfield and channel files
// store this way (LuCa-7color: 88 MB over its 5 channels). retina_large
// stores all 128 planes' levels in strips, 538 MB if a viewer focuses
// through the stack (#42 step 5), so the levels share one byte-bounded
// cache. 128 MiB holds LuCa's stripped levels whole and 40 of retina's
// 3.2 MB full-resolution planes.
const stripCacheShare = 8

// stripCacheBytes is the cache size until SetReadBudget is called, as when
// the reader is used without a wsireader.Slide.
const stripCacheBytes = (1 << 30) / stripCacheShare

// stripCache keeps assembled strip levels, byte-bounded, least recently
// used out first. Concurrent misses on one level share one assembly (the
// first caller loads, the rest wait). A failed assembly isn't kept: the
// next read tries again and reports the same error.
//
// Evicting a level only drops the cache's reference: a read still using its
// pixels keeps them alive. A level larger than the whole cache is kept
// alone, so reading it doesn't assemble it again for every tile.
type stripCache struct {
	mu       sync.Mutex
	maxBytes int64
	curBytes int64
	entries  map[*stripImage]*stripEntry
	order    *list.List // values are *stripEntry; front = most recently used
}

type stripEntry struct {
	key    *stripImage
	ready  chan struct{} // closed once pixels/err are set
	pixels *decoder.Image
	err    error
	bytes  int64
	elem   *list.Element // nil until loaded
}

func newStripCache(maxBytes int64) *stripCache {
	return &stripCache{
		maxBytes: maxBytes,
		entries:  make(map[*stripImage]*stripEntry),
		order:    list.New(),
	}
}

// setMaxBytes resizes the cache, evicting down to the new size.
func (c *stripCache) setMaxBytes(n int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxBytes = n
	c.evictLocked()
}

// get returns l's assembled pixels, assembling them with load on a miss.
func (c *stripCache) get(l *stripImage, load func() (*decoder.Image, error)) (*decoder.Image, error) {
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
func (c *stripCache) evictLocked() {
	for c.curBytes > c.maxBytes && c.order.Len() > 1 {
		e := c.order.Remove(c.order.Back()).(*stripEntry)
		e.elem = nil
		c.curBytes -= e.bytes
		delete(c.entries, e.key)
	}
}

// residentBytes reports the bytes the cache holds (for tests).
func (c *stripCache) residentBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.curBytes
}
