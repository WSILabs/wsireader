package main

import "testing"

// wr_level_info_get reports tile_max_bytes as 0 (unknown) for a DICOM level
// whose instance has no offset table, rather than read every frame's
// header at open; wr_level_tile_max_bytes finds it, after which both
// report it (#213). Leica-4 has no offset table; an SVS level is known
// from the start. The frame-index cache is emptied first: a level another
// test indexed would be known from it (#220).
func TestTileMaxBytesWaitsForTheIndex(t *testing.T) {
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", "") // never a developer's real folder
	if st := testIndexCacheClear(); st != statusOK {
		t.Fatalf("wr_dicom_index_cache_clear: %d", st)
	}
	s, h := openSlide(t, "dicom/Leica-4")
	pl, st := testDefaultPlane(h)
	if st != statusOK {
		t.Fatalf("wr_default_plane: %d", st)
	}
	lv, st := testLevelGet(pl, 0)
	if st != statusOK {
		t.Fatalf("wr_level_get: %d", st)
	}
	want := uint64(s.Default().Levels[0].TileMaxSize())
	// That TileMaxSize indexed the level through the Go API, on the same
	// slide; level 1 is untouched.
	lv1, _ := testLevelGet(pl, 1)
	info, ist, direct, dst := testTileMax(lv1)
	want1 := uint64(s.Default().Levels[1].TileMaxSize())
	if ist != statusOK || dst != statusOK || info != 0 || direct != want1 || want1 == 0 {
		t.Errorf("level 1: wr_level_info_get %d (status %d), wr_level_tile_max_bytes %d (status %d), want 0 then %d", info, ist, direct, dst, want1)
	}
	if info, _, _, _ := testTileMax(lv1); info != want1 {
		t.Errorf("level 1 once indexed: wr_level_info_get %d, want %d", info, want1)
	}
	if info, _, direct, _ := testTileMax(lv); info != want || direct != want {
		t.Errorf("level 0, indexed: %d and %d, want %d", info, direct, want)
	}
	if st := testTileMaxNull(lv); st != errArg {
		t.Errorf("NULL out: status %d, want %d", st, errArg)
	}
	if _, _, _, st := testTileMax(0); st != errHandle {
		t.Errorf("handle 0: status %d, want %d", st, errHandle)
	}

	svs, sh := openSlide(t, brightfieldSample)
	spl, _ := testDefaultPlane(sh)
	slv, _ := testLevelGet(spl, 0)
	wantSVS := uint64(svs.Default().Levels[0].TileMaxSize())
	if info, _, direct, _ := testTileMax(slv); info != wantSVS || direct != wantSVS || wantSVS == 0 {
		t.Errorf("SVS level 0: %d and %d, want %d from the start", info, direct, wantSVS)
	}
}
