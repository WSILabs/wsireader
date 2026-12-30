package dicom

import (
	"bytes"
	"runtime"
	"testing"
	"time"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

// ParseInstance leaves no goroutine behind: FindElementByTagNested left one
// per nested attribute found, holding the parsed dataset (#205). The sparse
// instance's ICC profile is nested in its Optical Path Sequence.
func TestParseInstanceLeaksNoGoroutine(t *testing.T) {
	b, _, _ := sparseInstance(t, false)
	p := writeTemp(t, b)
	before := runtime.NumGoroutine()
	const parses = 20
	for range parses {
		if _, err := ParseInstance(p); err != nil {
			t.Fatal(err)
		}
	}
	// Let goroutines that are finishing anyway finish.
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		runtime.Gosched()
		time.Sleep(10 * time.Millisecond)
	}
	if grew := runtime.NumGoroutine() - before; grew > parses/4 {
		t.Errorf("%d goroutines more after %d parses", grew, parses)
	}
}

// findNested finds what the parser's FindElementByTagNested finds: the first
// in depth-first order, a nested one before a later top-level one.
func TestFindNestedMatchesParser(t *testing.T) {
	w := dsWriter{}
	w.Write(fileMeta(explicitLE))
	w.str(0x0008, 0x0016, "UI", WSMStorageUID+"\x00")
	w.openSeq(0x0040, 0x0560, "SQ")
	w.item()
	w.str(0x0040, 0x0551, "LO", "NESTED-1")
	w.endItem()
	w.item()
	w.str(0x0040, 0x0551, "LO", "NESTED-2")
	w.endItem()
	w.endSeq()
	w.str(0x0040, 0x0551, "LO", "TOP")
	b := w.Bytes()
	ds, err := dicom.Parse(bytes.NewReader(b), int64(len(b)), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range []tag.Tag{
		{Group: 0x0040, Element: 0x0551},
		{Group: 0x0040, Element: 0x0560},
		{Group: 0x0008, Element: 0x0016},
		{Group: 0x0010, Element: 0x0010}, // absent
	} {
		want, werr := ds.FindElementByTagNested(tg)
		got, gerr := findNested(ds, tg)
		if got != want || (werr == nil) != (gerr == nil) {
			t.Errorf("%v: findNested %v (%v), parser %v (%v)", tg, got, gerr, want, werr)
		}
	}
}
