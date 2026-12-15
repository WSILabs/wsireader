package ometiff_test

import (
	"testing"

	"github.com/wsilabs/wsireader"
)

// mustLevel returns the i-th level of image 0, failing the test if the
// level index is out of range. Convenience for the v1.0 receiver-method
// read API (reads moved off *Slide onto *Level / *Pyramid).
func mustLevel(t *testing.T, s *wsireader.Slide, i int) *wsireader.Level {
	t.Helper()
	l, err := s.Default().Level(i)
	if err != nil {
		t.Fatalf("Level(%d): %v", i, err)
	}
	return l
}
