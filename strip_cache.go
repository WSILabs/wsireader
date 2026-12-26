package wsireader

import (
	"container/list"
	"context"
	"sync"

	"github.com/wsilabs/wsireader/decoder"
)

// tileKey identifies a single source-level tile within an iterator's
// scope. The source-level index is implicit (one iterator = one level).
type tileKey struct {
	tx, ty int
}

// tileEntry holds a cached tile's decoded data + error. ready is
// closed when the entry has been populated via put().
type tileEntry struct {
	img      *decoder.Image
	err      error
	ready    chan struct{} // closed when img/err populated; nil when entry is born ready
	refCount int           // > 0 means "in use; do not evict"
	lruElem  *list.Element // back-pointer into the LRU list
}

// tileCache is a per-iterator LRU cache keyed by (tx, ty). Bounded
// by entry count. Eviction policy: evict the least-recently-used
// entry whose refCount == 0. If capacity is hit and all entries are
// referenced, put() blocks until release() frees an entry.
//
// All methods are safe for concurrent use.
type tileCache struct {
	mu       sync.Mutex
	cond     *sync.Cond
	capacity int
	entries  map[tileKey]*tileEntry
	lru      *list.List // front = most recently used
	waiting  int        // callers waiting in makeRoomLocked (tests)
	shut     bool       // set by shutdown: nothing new is cached or waited for
}

func newTileCache(capacity int) *tileCache {
	if capacity < 1 {
		capacity = 1
	}
	c := &tileCache{
		capacity: capacity,
		entries:  make(map[tileKey]*tileEntry, capacity),
		lru:      list.New(),
	}
	c.cond = sync.NewCond(&c.mu)
	return c
}

// reserve marks a key as in-flight. waitGet will block on it until
// put() resolves the entry. Returns true if the reservation was
// taken; false if the key already exists (no-op).
func (c *tileCache) reserve(k tileKey) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.makeRoomLocked(k) != nil || c.shut {
		return false
	}
	e := &tileEntry{ready: make(chan struct{})}
	e.lruElem = c.lru.PushFront(k)
	c.entries[k] = e
	return true
}

// reserveOrAcquire ensures k has an entry and pins it for the caller
// (refCount++), atomically under the lock — so no concurrent eviction can drop
// k between reserving it and the caller's subsequent waitGet/use. Returns
// created=true when the entry was newly reserved (the caller must then send a
// decode request); false when k already existed (in-flight or produced). The
// caller MUST release(k) when done with the tile.
//
// This closes the window the plain reserve()+waitGet() sequence left open: an
// unpinned, produced entry could be evicted between the two lock holds, making
// waitGet() report the tile "missing from cache".
func (c *tileCache) reserveOrAcquire(k tileKey) (created bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.makeRoomLocked(k); e != nil {
		e.refCount++
		c.lru.MoveToFront(e.lruElem)
		return false
	}
	if c.shut {
		return false // the caller's waitGet finds no entry
	}
	e := &tileEntry{ready: make(chan struct{}), refCount: 1}
	e.lruElem = c.lru.PushFront(k)
	c.entries[k] = e
	return true
}

// put stores a decoded tile (or error) at k. If k was reserved,
// closes the ready channel so waiting waitGet() callers unblock.
// If k was not reserved, the entry is born ready (no ready channel).
func (c *tileCache) put(k tileKey, img *decoder.Image, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing := c.makeRoomLocked(k); existing != nil {
		existing.img = img
		existing.err = err
		if existing.ready != nil {
			close(existing.ready)
			existing.ready = nil
		}
		c.lru.MoveToFront(existing.lruElem)
		c.cond.Broadcast()
		return
	}
	if c.shut {
		return
	}
	e := &tileEntry{img: img, err: err}
	e.lruElem = c.lru.PushFront(k)
	c.entries[k] = e
	c.cond.Broadcast()
}

// tryGet returns the cached value if present and ready. Does NOT
// block on in-flight entries. ok=false means "not in cache yet."
func (c *tileCache) tryGet(k tileKey) (*decoder.Image, error, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[k]
	if !ok || e.ready != nil {
		return nil, nil, false
	}
	c.lru.MoveToFront(e.lruElem)
	return e.img, e.err, true
}

// waitGet returns the cached value, blocking until the entry is
// populated (after reserve+put cycle). If ctx is non-nil, cancellation
// returns (nil, ctx.Err(), false).
func (c *tileCache) waitGet(k tileKey, ctx context.Context) (*decoder.Image, error, bool) {
	c.mu.Lock()
	e, ok := c.entries[k]
	if !ok {
		c.mu.Unlock()
		return nil, nil, false
	}
	if e.ready == nil {
		c.lru.MoveToFront(e.lruElem)
		img, err := e.img, e.err
		c.mu.Unlock()
		return img, err, true
	}
	ready := e.ready
	c.mu.Unlock()

	if ctx != nil {
		select {
		case <-ready:
		case <-ctx.Done():
			return nil, ctx.Err(), false
		}
	} else {
		<-ready
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	e2 := c.entries[k]
	if e2 == nil {
		return nil, nil, false
	}
	c.lru.MoveToFront(e2.lruElem)
	return e2.img, e2.err, true
}

// acquire increments an entry's refCount, pinning it against
// eviction. No-op if the key is absent.
func (c *tileCache) acquire(k tileKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[k]; ok {
		e.refCount++
	}
}

// release decrements an entry's refCount. If it reaches 0, the
// entry becomes eligible for eviction. Wakes any put() callers
// blocked on capacity.
func (c *tileCache) release(k tileKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[k]; ok && e.refCount > 0 {
		e.refCount--
		if e.refCount == 0 {
			c.cond.Broadcast()
		}
	}
}

// makeRoomLocked makes room for a new entry at k, or returns k's entry
// if there is one. While the cache is full it evicts the LRU entry that
// is both unpinned (refCount==0) and already produced (ready==nil). If
// none qualifies (capacity full + all entries either pinned or still
// in-flight), it blocks via cond until put() produces an in-flight entry
// or release() drops a refCount, then retries.
//
// Waiting releases c.mu, so another caller can insert k meanwhile; k is
// checked again after every wait. Without that, two callers waiting to
// insert the same key both inserted it: the second overwrote the map
// entry and left the first's LRU element without one, and a later
// eviction scan dereferenced the missing entry (#159).
//
// In-flight entries (ready!=nil) are NEVER evicted: a concurrent
// waitGet() may already hold that entry's ready channel, and evicting
// it would orphan the waiter forever (the producing put() creates a
// fresh entry whose ready is a different channel). Skipping them is
// safe for liveness while workers run, because they produce reserved
// entries, at which point they become evictable. Once the workers stop,
// nothing would: so after shutdown it returns nil without making room
// or waiting, and the caller must check c.shut before inserting.
//
// Caller must hold c.mu.
func (c *tileCache) makeRoomLocked(k tileKey) *tileEntry {
	for {
		if e, ok := c.entries[k]; ok {
			return e
		}
		if len(c.entries) < c.capacity || c.shut {
			return nil
		}
		// Scan LRU back-to-front for an unpinned, produced entry.
		var victim *list.Element
		for e := c.lru.Back(); e != nil; e = e.Prev() {
			ent := c.entries[e.Value.(tileKey)]
			if ent.refCount == 0 && ent.ready == nil {
				victim = e
				break
			}
		}
		if victim != nil {
			c.lru.Remove(victim)
			delete(c.entries, victim.Value.(tileKey))
			continue
		}
		// All entries pinned or in-flight — wait for put()/release().
		c.waiting++
		c.cond.Wait()
		c.waiting--
	}
}

// shutdown stops the cache from caching or waiting for anything new and
// wakes every caller waiting for room. StripIterator.Close calls it once
// it has cancelled the workers: the lookahead could otherwise wait for
// room in a cache full of requests no worker would decode, and Close
// would wait for the lookahead forever.
func (c *tileCache) shutdown() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shut = true
	c.cond.Broadcast()
}

// close marks the cache as closed and wakes all waiters. After
// close, tryGet/waitGet on absent keys return (nil, nil, false);
// in-flight reserve() callers see closed ready channels with
// the entries' img/err preserved as-is (may be nil).
func (c *tileCache) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Close all ready channels so waitGet() callers unblock.
	for _, e := range c.entries {
		if e.ready != nil {
			close(e.ready)
			e.ready = nil
		}
	}
	c.cond.Broadcast()
}
