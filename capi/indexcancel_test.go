package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// wr_level_index: with the flag already set it stops before reading and
// leaves the level WR_INDEX_NEEDED; with NULL or a flag left clear it
// indexes the level (#220 item 5).
func TestLevelIndex(t *testing.T) {
	leica4Path(t) // skips without the fixture
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_MEMORY", "")
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", "") // never a developer's real folder
	testIndexCacheSet(-1)
	testIndexCacheClear()
	t.Cleanup(func() {
		testIndexCacheSet(-1)
		testIndexCacheClear()
	})
	const built, needed = 1, 2

	_, h := openSlide(t, "dicom/Leica-4")
	pl, _ := testDefaultPlane(h)
	lv1, _ := testLevelGet(pl, 1)
	lv2, _ := testLevelGet(pl, 2)
	if st := testLevelIndex(lv1, 1, false); st != errCancelled {
		t.Errorf("flag set: status %d, want WR_ERR_CANCELLED (%d)", st, errCancelled)
	}
	if s, _ := testIndexState(lv1); s != needed {
		t.Errorf("after the stopped call: state %d, want WR_INDEX_NEEDED", s)
	}
	if st := testLevelIndex(lv1, 0, false); st != statusOK {
		t.Errorf("flag clear: status %d", st)
	}
	if s, _ := testIndexState(lv1); s != built {
		t.Errorf("after indexing: state %d, want WR_INDEX_BUILT", s)
	}
	if st := testLevelIndex(lv2, 0, true); st != statusOK {
		t.Errorf("NULL flag: status %d", st)
	}
	if s, _ := testIndexState(lv2); s != built {
		t.Errorf("after indexing with NULL: state %d, want WR_INDEX_BUILT", s)
	}
	// A level that needs no index returns at once, whatever the flag: no
	// page warming, as Warm would do on SVS.
	_, sh := openSlide(t, brightfieldSample)
	spl, _ := testDefaultPlane(sh)
	slv, _ := testLevelGet(spl, 0)
	if st := testLevelIndex(slv, 1, false); st != statusOK {
		t.Errorf("an SVS level with the flag set: status %d, want WR_OK", st)
	}
	if st := testLevelIndex(0, 0, true); st != errHandle {
		t.Errorf("handle 0: status %d, want %d", st, errHandle)
	}
	if testLastError() == "" {
		t.Error("no last error for handle 0")
	}
}

// cancelOnFlag cancels its context once the flag is set, is cancelled at
// once for a flag already set, and its stop waits for the watcher (run
// under -race).
func TestCancelOnFlag(t *testing.T) {
	var flag int32
	ctx, stop := cancelOnFlag(&flag)
	select {
	case <-ctx.Done():
		t.Fatal("cancelled with the flag clear")
	case <-time.After(20 * time.Millisecond):
	}
	atomic.StoreInt32(&flag, 1)
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("not cancelled 2 s after the flag was set")
	}
	stop()
	if ctx.Err() != context.Canceled {
		t.Errorf("err %v", ctx.Err())
	}

	ctx, stop = cancelOnFlag(&flag)
	if ctx.Err() == nil {
		t.Error("a flag already set: not cancelled at once")
	}
	stop()

	// stop returns only once the watcher has stopped reading the flag,
	// which the C caller may free as soon as wr_level_index returns.
	flag = 0
	for i := 0; i < 100; i++ {
		_, stop = cancelOnFlag(&flag)
		if i%10 == 0 {
			time.Sleep(5 * time.Millisecond) // let it poll
		}
		stop()
		if n := cancelWatchers.Load(); n != 0 {
			t.Fatalf("round %d: %d watchers left after stop", i, n)
		}
	}
	flag = 1
}
