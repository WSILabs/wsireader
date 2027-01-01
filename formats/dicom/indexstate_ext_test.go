package dicom_test

import (
	"context"
	"errors"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/formats/dicom"
)

// Leica-4's levels have no offset table: each reports IndexNeeded until a
// read or Warm indexes it, and IndexBuilt after, also when the file is
// opened again from the frame-index cache; with the cache off, needed
// again (#220).
func TestLevelIndexState(t *testing.T) {
	dir := leica4(t)
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_MEMORY", "")
	t.Setenv("WSIREADER_DICOM_INDEX_CACHE_DIR", "") // never a developer's real folder
	dicom.SetIndexCacheMemory(-1)
	dicom.ClearIndexCache()
	t.Cleanup(func() {
		dicom.SetIndexCacheMemory(-1)
		dicom.ClearIndexCache()
	})
	open := func() (*wsireader.Slide, []wsireader.Level) {
		t.Helper()
		s, err := wsireader.OpenFile(dir)
		if err != nil {
			t.Fatal(err)
		}
		return s, s.Default().Levels
	}
	states := func(levels []wsireader.Level) []wsireader.IndexState {
		var out []wsireader.IndexState
		for i := range levels {
			out = append(out, levels[i].IndexState())
		}
		return out
	}

	s, levels := open()
	for i, st := range states(levels) {
		if st != wsireader.IndexNeeded {
			t.Errorf("level %d at open: %v, want needed", i, st)
		}
	}
	if _, err := levels[1].Tile(0, 0); err != nil {
		t.Fatal(err)
	}
	if got := levels[1].IndexState(); got != wsireader.IndexBuilt {
		t.Errorf("level 1 after a tile read: %v", got)
	}
	if got := levels[0].IndexState(); got != wsireader.IndexNeeded {
		t.Errorf("level 0 after level 1's read: %v", got)
	}
	// WarmContext with a done ctx stops before reading (#220 item 5).
	done, stop := context.WithCancel(context.Background())
	stop()
	if err := levels[0].WarmContext(done); !errors.Is(err, context.Canceled) {
		t.Errorf("WarmContext with a done ctx: %v", err)
	}
	if got := levels[0].IndexState(); got != wsireader.IndexNeeded {
		t.Errorf("level 0 after a stopped WarmContext: %v", got)
	}
	if err := levels[0].WarmContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i := range levels {
		if err := levels[i].Warm(); err != nil {
			t.Fatal(err)
		}
	}
	for i, st := range states(levels) {
		if st != wsireader.IndexBuilt {
			t.Errorf("level %d after Warm: %v, want built", i, st)
		}
	}
	s.Close()

	s, levels = open()
	for i, st := range states(levels) {
		if st != wsireader.IndexBuilt {
			t.Errorf("level %d reopened: %v, want built from the cache", i, st)
		}
	}
	s.Close()

	dicom.SetIndexCacheMemory(0)
	s, levels = open()
	for i, st := range states(levels) {
		if st != wsireader.IndexNeeded {
			t.Errorf("level %d, cache off: %v, want needed", i, st)
		}
	}
	s.Close()
}
