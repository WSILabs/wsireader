package main

import "testing"

// wr_level_index_state: a Leica-4 level (no offset table) is
// WR_INDEX_NEEDED until wr_level_tile_max_bytes indexes it, then
// WR_INDEX_BUILT, also reopened from the frame-index cache; an SVS level
// is WR_INDEX_NOT_NEEDED (#220).
func TestLevelIndexState(t *testing.T) {
	leica4Path(t) // skips without the fixture
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_MEMORY", "")
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", "") // never a developer's real folder
	testIndexCacheSet(-1)
	testIndexCacheClear()
	t.Cleanup(func() {
		testIndexCacheSet(-1)
		testIndexCacheClear()
	})
	const notNeeded, built, needed = 0, 1, 2

	_, h := openSlide(t, "dicom/Leica-4")
	pl, st := testDefaultPlane(h)
	if st != statusOK {
		t.Fatalf("wr_default_plane: %d", st)
	}
	lv, _ := testLevelGet(pl, 1)
	if s, st := testIndexState(lv); st != statusOK || s != needed {
		t.Errorf("at open: state %d (status %d), want WR_INDEX_NEEDED", s, st)
	}
	if _, _, _, st := testTileMax(lv); st != statusOK {
		t.Fatalf("wr_level_tile_max_bytes: %d", st)
	}
	if s, _ := testIndexState(lv); s != built {
		t.Errorf("after wr_level_tile_max_bytes: state %d, want WR_INDEX_BUILT", s)
	}
	_, h2 := openSlide(t, "dicom/Leica-4")
	pl2, _ := testDefaultPlane(h2)
	lv2, _ := testLevelGet(pl2, 1)
	if s, _ := testIndexState(lv2); s != built {
		t.Errorf("opened again: state %d, want WR_INDEX_BUILT from the cache", s)
	}

	_, sh := openSlide(t, brightfieldSample)
	spl, _ := testDefaultPlane(sh)
	slv, _ := testLevelGet(spl, 0)
	if s, _ := testIndexState(slv); s != notNeeded {
		t.Errorf("SVS level: state %d, want WR_INDEX_NOT_NEEDED", s)
	}
	if st := testIndexStateNull(lv); st != errArg {
		t.Errorf("NULL out: status %d, want %d", st, errArg)
	}
	if _, st := testIndexState(0); st != errHandle {
		t.Errorf("handle 0: status %d, want %d", st, errHandle)
	}
}
