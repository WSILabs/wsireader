package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

// API 2.3's advisory rotations (#37) on the public MIRAX quick save:
// stored portrait without VIMSLIDE_SLIDE_ROTATION, so 90 by convention, and
// a label, 180 by convention. A 2.0-sized wr_slide_info doesn't get them.
func TestSlideRotation(t *testing.T) {
	s, h := openSlide(t, "mrxs/CMU-1-Saved-1_16.mrxs")
	got, old, st := testSlideRotation(h)
	if st != statusOK || got != [4]int{90, 2, 180, 2} || old != [4]int{7, 7, 7, 7} {
		t.Errorf("wr_slide_info rotations %v (2.0 struct: %v), status %d; want [90 2 180 2], untouched", got, old, st)
	}
	b, err := metadataJSON(s)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{
		"slide_rotation": map[string]any{"degrees": float64(90), "source": "convention"},
		"label_rotation": map[string]any{"degrees": float64(180), "source": "convention"},
	} {
		if !reflect.DeepEqual(doc[key], want) {
			t.Errorf("metadata JSON %s = %v, want %v", key, doc[key], want)
		}
	}
}
