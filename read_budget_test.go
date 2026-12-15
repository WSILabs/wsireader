package wsireader

import "testing"

// budgetReader records the read budget the Slide hands it.
type budgetReader struct {
	planesReader
	budget int64
}

func (r *budgetReader) SetReadBudget(bytes int64) { r.budget = bytes }

// wrapped stands in for the fileCloser/mmapCloser wrappers OpenFile adds.
type wrapped struct{ *budgetReader }

func (w wrapped) UnwrapReader() any { return w.budgetReader }

// TestSlidePassesReadBudget: a reader that sizes a cache from the read
// budget (NDPI's raw-tile frames) receives the Slide's resolved budget,
// also through an UnwrapReader wrapper.
func TestSlidePassesReadBudget(t *testing.T) {
	r := &budgetReader{planesReader: planesReader{pyramids: []Pyramid{{Planes: []Plane{{Levels: navLevels(256)}}}}}}
	if _, err := newSlide(wrapped{r}, 0, 320<<20); err != nil {
		t.Fatal(err)
	}
	if r.budget != 320<<20 {
		t.Errorf("SetReadBudget got %d, want %d", r.budget, int64(320<<20))
	}
}
