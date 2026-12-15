package main

import (
	"sync"

	"github.com/wsilabs/wsireader"
)

// The handle table behind wr_slide, wr_plane and wr_level. It has no cgo, so
// handles_test.go can exercise it directly.
//
// Every handle is a key into one table, drawn from one counter that never
// repeats. A plane or level handle refers to its slide's entry: a call
// through it pins that entry like a slide call does, so wr_close waits for
// it, and wr_close removes the slide's plane and level handles with the
// slide's own, so any later use fails as an unknown handle.

// entry is one open slide. inflight counts calls currently using it or one
// of its plane/level handles, so wr_close can wait for them before closing
// the slide.
type entry struct {
	slide    *wsireader.Slide
	inflight sync.WaitGroup

	// Guarded by handleTable.mu.
	closed   bool           // remove has run: no new child handles
	children map[any]uint64 // *wsireader.Plane / *wsireader.Level -> handle
}

func (e *entry) release() { e.inflight.Done() }

type handleKind int

const (
	kindSlide handleKind = iota
	kindPlane
	kindLevel
)

func (k handleKind) String() string {
	switch k {
	case kindPlane:
		return "plane"
	case kindLevel:
		return "level"
	}
	return "slide"
}

// ref is what a handle resolves to: its slide's entry, plus the plane or
// level for those handles. The plane and level pointers point into the
// slide's navigation, which is immutable while the slide is open.
type ref struct {
	e     *entry
	kind  handleKind
	plane *wsireader.Plane // kindPlane
	level *wsireader.Level // kindLevel
}

type handleTable struct {
	mu   sync.RWMutex
	refs map[uint64]*ref
	next uint64
}

func newHandleTable() *handleTable { return &handleTable{refs: map[uint64]*ref{}} }

// handles is the library's one table.
var handles = newHandleTable()

// addSlide registers an open slide and returns its new handle.
func (t *handleTable) addSlide(s *wsireader.Slide) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.next++
	t.refs[t.next] = &ref{e: &entry{slide: s, children: map[any]uint64{}}, kind: kindSlide}
	return t.next
}

// acquire resolves h, which must be a handle of kind k, and pins its slide
// until the caller's r.e.release(). ok is false for an unknown or closed
// handle, or one of another kind.
func (t *handleTable) acquire(h uint64, k handleKind) (r *ref, ok bool) {
	t.mu.RLock()
	r = t.refs[h]
	if r != nil && r.kind == k {
		// Under the read lock: happens-before remove's Wait, which runs
		// only after remove has deleted h under the write lock.
		r.e.inflight.Add(1)
	}
	t.mu.RUnlock()
	if r == nil || r.kind != k {
		return nil, false
	}
	return r, true
}

// child returns the handle of a plane (kindPlane, key the *Plane) or level
// (kindLevel, key the *Level) of e's slide: the existing one when key has
// one, so repeated lookups don't grow the table, or a new one. The caller
// holds a pin on e. ok is false once remove has started on e's slide.
func (t *handleTable) child(e *entry, k handleKind, plane *wsireader.Plane, level *wsireader.Level) (h uint64, ok bool) {
	var key any = plane
	if k == kindLevel {
		key = level
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if e.closed {
		return 0, false
	}
	if h, ok := e.children[key]; ok {
		return h, true
	}
	t.next++
	t.refs[t.next] = &ref{e: e, kind: k, plane: plane, level: level}
	e.children[key] = t.next
	return t.next, true
}

// remove unregisters slide handle h and its plane and level handles, then
// waits for every call in flight on them to return. It returns the entry
// so the caller can close the slide; ok is false when h isn't an open
// slide handle.
func (t *handleTable) remove(h uint64) (e *entry, ok bool) {
	t.mu.Lock()
	r := t.refs[h]
	if r == nil || r.kind != kindSlide {
		t.mu.Unlock()
		return nil, false
	}
	delete(t.refs, h)
	for _, ch := range r.e.children {
		delete(t.refs, ch)
	}
	r.e.children = nil
	r.e.closed = true
	t.mu.Unlock()
	r.e.inflight.Wait()
	return r.e, true
}
