package dicom

import (
	"bytes"
	"sync"
	"testing"

	"github.com/wsilabs/wsireader"
)

// A frame index reports whether its positions are known, reading nothing:
// not needed with an offset table or native Pixel Data, needed until the
// walk or the cache supplies them, built after, failed when the walk
// failed (#220).
func TestFrameIndexState(t *testing.T) {
	withBOT := append([]byte("HDR"), buildEncapsulatedBOT(testFrames, true)...)
	if s := newIndex(t, withBOT, locate(t, withBOT)).indexState(); s != wsireader.IndexNotNeeded {
		t.Errorf("Basic Offset Table: %v", s)
	}
	payload := []byte("aaaabbbbcccc")
	native := buildNativePixelData(payload)
	nfi, err := newNativeFrameIndex(int64(len(native)), bytes.NewReader(native), locate(t, native), 4, 3)
	if err != nil {
		t.Fatal(err)
	}
	if s := nfi.indexState(); s != wsireader.IndexNotNeeded {
		t.Errorf("native: %v", s)
	}

	plain := append([]byte("HDR"), buildEncapsulated(testFrames)...)
	fi := newIndex(t, plain, locate(t, plain))
	if s := fi.indexState(); s != wsireader.IndexNeeded {
		t.Errorf("no table, before any read: %v", s)
	}
	if fi.walkOffsets != nil {
		t.Fatal("asking walked the items")
	}
	if _, err := fi.frame(0); err != nil {
		t.Fatal(err)
	}
	if s := fi.indexState(); s != wsireader.IndexBuilt {
		t.Errorf("no table, after a read: %v", s)
	}

	pd := locate(t, plain)
	truncated := plain[:len(plain)-12]
	bad := newIndex(t, truncated, pd)
	if _, err := bad.frame(0); err == nil {
		t.Fatal("setup: the truncated file read")
	}
	if s := bad.indexState(); s != wsireader.IndexFailed {
		t.Errorf("truncated, after a read: %v", s)
	}

	// From the frame-index cache: built at open.
	freshIndexCache(t)
	p, _ := writeInstance(t, t.TempDir(), "a.dcm", cacheFrames)
	checkFrames(t, openFileIndex(t, p, cacheInstance), cacheFrames)
	if s := openFileIndex(t, p, cacheInstance).indexState(); s != wsireader.IndexBuilt {
		t.Errorf("from the cache: %v", s)
	}

	// A concatenation's state over its parts.
	needed := func() *frameIndex { return newIndex(t, plain, locate(t, plain)) }
	table := newIndex(t, withBOT, locate(t, withBOT))
	for _, c := range []struct {
		name  string
		parts []*frameIndex
		want  wsireader.IndexState
	}{
		{"two tables", []*frameIndex{table, table}, wsireader.IndexNotNeeded},
		{"a table and a walk to do", []*frameIndex{table, needed()}, wsireader.IndexNeeded},
		{"a table and a walk done", []*frameIndex{table, fi}, wsireader.IndexBuilt},
		{"a walk done and one to do", []*frameIndex{fi, needed()}, wsireader.IndexNeeded},
		{"a walk to do and one done", []*frameIndex{needed(), fi}, wsireader.IndexNeeded},
		{"a walk to do and one failed", []*frameIndex{needed(), bad}, wsireader.IndexFailed},
		{"a failed walk and a table", []*frameIndex{bad, table}, wsireader.IndexFailed},
	} {
		lf := &levelFrames{parts: c.parts, starts: []int{0, 3}}
		if s := lf.indexState(); s != c.want {
			t.Errorf("%s: %v, want %v", c.name, s, c.want)
		}
	}
}

// The state can be read while another goroutine walks (run under -race):
// it is needed or built, never anything else, and built once the walk is
// done.
func TestFrameIndexStateDuringWalk(t *testing.T) {
	frames := make([][]byte, 5000)
	for i := range frames {
		frames[i] = []byte{byte(i), byte(i >> 8)}
	}
	blob := append([]byte("HDR"), buildEncapsulated(frames)...)
	for round := 0; round < 20; round++ {
		fi := newIndex(t, blob, locate(t, blob))
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := fi.frame(len(frames) - 1); err != nil {
				t.Error(err)
			}
		}()
		for i := 0; i < 50; i++ {
			if s := fi.indexState(); s != wsireader.IndexNeeded && s != wsireader.IndexBuilt {
				t.Fatalf("during the walk: %v", s)
			}
		}
		wg.Wait()
		if s := fi.indexState(); s != wsireader.IndexBuilt {
			t.Fatalf("after the walk: %v", s)
		}
	}
}
