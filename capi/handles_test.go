package main

import (
	"testing"
	"time"

	"github.com/wsilabs/wsireader"
)

// navigation builds a plane with two levels, as a slide's navigation would
// hand them out (stable pointers).
func navigation() (*wsireader.Plane, *wsireader.Level, *wsireader.Level) {
	p := &wsireader.Plane{Levels: make([]wsireader.Level, 2)}
	return p, &p.Levels[0], &p.Levels[1]
}

func TestHandleSameOnRepeatedGet(t *testing.T) {
	tab := newHandleTable()
	sh := tab.addSlide(nil)
	r, ok := tab.acquire(sh, kindSlide)
	if !ok {
		t.Fatal("acquire of a new slide handle failed")
	}
	defer r.e.release()
	p, l0, l1 := navigation()

	ph, ok := tab.child(r.e, kindPlane, p, nil)
	if !ok || ph == 0 || ph == sh {
		t.Fatalf("plane handle %d ok=%v (slide %d)", ph, ok, sh)
	}
	if again, _ := tab.child(r.e, kindPlane, p, nil); again != ph {
		t.Errorf("same plane: handle %d, then %d", ph, again)
	}
	h0, _ := tab.child(r.e, kindLevel, p, l0)
	h1, _ := tab.child(r.e, kindLevel, p, l1)
	if h0 == h1 || h0 == ph || h1 == ph {
		t.Errorf("handles not distinct: plane %d, levels %d %d", ph, h0, h1)
	}
	if again, _ := tab.child(r.e, kindLevel, p, l1); again != h1 {
		t.Errorf("same level: handle %d, then %d", h1, again)
	}
	if n := len(tab.refs); n != 4 {
		t.Errorf("table holds %d handles, want 4 (slide, plane, 2 levels)", n)
	}

	// Each handle resolves to what it was made for, and only as its kind.
	if pr, ok := tab.acquire(ph, kindPlane); !ok || pr.plane != p || pr.e != r.e {
		t.Errorf("plane handle resolves to %+v, %v", pr, ok)
	} else {
		pr.e.release()
	}
	if lr, ok := tab.acquire(h1, kindLevel); !ok || lr.level != l1 || lr.plane != p || lr.e != r.e {
		t.Errorf("level handle resolves to %+v, %v", lr, ok)
	} else {
		lr.e.release()
	}
	for _, c := range []struct {
		h uint64
		k handleKind
	}{{sh, kindPlane}, {sh, kindLevel}, {ph, kindSlide}, {ph, kindLevel}, {h0, kindSlide}, {h0, kindPlane}, {0, kindSlide}} {
		if _, ok := tab.acquire(c.h, c.k); ok {
			t.Errorf("handle %d accepted as a %v handle", c.h, c.k)
		}
	}
}

func TestHandleInvalidAfterClose(t *testing.T) {
	tab := newHandleTable()
	sh := tab.addSlide(nil)
	r, _ := tab.acquire(sh, kindSlide)
	p, l0, _ := navigation()
	ph, _ := tab.child(r.e, kindPlane, p, nil)
	lh, _ := tab.child(r.e, kindLevel, p, l0)
	r.e.release()

	if _, ok := tab.remove(ph); ok {
		t.Error("remove accepted a plane handle")
	}
	if _, ok := tab.remove(sh); !ok {
		t.Fatal("remove of an open slide failed")
	}
	for h, k := range map[uint64]handleKind{sh: kindSlide, ph: kindPlane, lh: kindLevel} {
		if _, ok := tab.acquire(h, k); ok {
			t.Errorf("%v handle %d still valid after close", k, h)
		}
	}
	if _, ok := tab.remove(sh); ok {
		t.Error("double close succeeded")
	}
	if n := len(tab.refs); n != 0 {
		t.Errorf("table holds %d handles after close", n)
	}
	// An in-flight call that asks for a child handle after close started
	// gets none.
	if _, ok := tab.child(r.e, kindPlane, p, nil); ok {
		t.Error("child handle made for a closed slide")
	}
	// Handles are never reused.
	if next := tab.addSlide(nil); next <= lh {
		t.Errorf("new slide handle %d reuses a value (last was %d)", next, lh)
	}
}

// TestCloseDrainsLevelCall: wr_close (remove) must not return while a call
// through a level handle of the slide is in flight, and the handle must
// already be unusable for new calls while it waits.
func TestCloseDrainsLevelCall(t *testing.T) {
	tab := newHandleTable()
	sh := tab.addSlide(nil)
	r, _ := tab.acquire(sh, kindSlide)
	p, l0, _ := navigation()
	lh, _ := tab.child(r.e, kindLevel, p, l0)
	r.e.release()

	call, ok := tab.acquire(lh, kindLevel) // a level call starts
	if !ok {
		t.Fatal("acquire level failed")
	}
	done := make(chan struct{})
	go func() {
		tab.remove(sh)
		close(done)
	}()

	// Once close has unregistered the handles, new calls fail...
	deadline := time.Now().Add(5 * time.Second)
	for {
		x, ok := tab.acquire(lh, kindLevel)
		if !ok {
			break
		}
		x.e.release()
		if time.Now().After(deadline) {
			t.Fatal("level handle still valid 5 s after close started")
		}
		time.Sleep(time.Millisecond)
	}
	// ...but close waits for the one in flight.
	select {
	case <-done:
		t.Fatal("close returned while a level call was in flight")
	case <-time.After(50 * time.Millisecond):
	}
	call.e.release() // the call returns
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("close did not return after the level call finished")
	}
}
