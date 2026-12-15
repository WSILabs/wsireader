package wsireader_test

import (
	"testing"

	"github.com/wsilabs/wsireader"
)

// mustLevel returns the i-th level of the slide's default plane, failing
// the test if the level index is out of range.
func mustLevel(t *testing.T, s *wsireader.Slide, i int) *wsireader.Level {
	t.Helper()
	l, err := s.Default().Level(i)
	if err != nil {
		t.Fatalf("Default().Level(%d): %v", i, err)
	}
	return l
}

// mustImageLevel returns the level of pyramid image's nominal plane at
// index level, failing the test if either index is out of range.
func mustImageLevel(t *testing.T, s *wsireader.Slide, image, level int) *wsireader.Level {
	t.Helper()
	pyr, err := s.Pyramid(image)
	if err != nil {
		t.Fatalf("Pyramid(%d): %v", image, err)
	}
	p, err := pyr.Plane(0, pyr.NominalFocalPlane)
	if err != nil {
		t.Fatalf("Pyramid(%d).Plane(0, %d): %v", image, pyr.NominalFocalPlane, err)
	}
	l, err := p.Level(level)
	if err != nil {
		t.Fatalf("Pyramid(%d) plane Level(%d): %v", image, level, err)
	}
	return l
}
