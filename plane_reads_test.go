package wsireader_test

import (
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestPlaneReadMethods verifies the *Plane cross-level receiver-method API:
// navigation pointer identity, scaled-region read, and best-level
// selection.
func TestPlaneReadMethods(t *testing.T) {
	s := openSampleSlide(t)

	p := s.Default()
	if p == nil {
		t.Fatal("Default() returned nil")
	}

	// Plane.Level(0) is &Plane.Levels[0].
	pl, err := p.Level(0)
	if err != nil {
		t.Fatalf("Default().Level(0): %v", err)
	}
	if pl != &p.Levels[0] {
		t.Errorf("Default().Level(0) (%p) != &Default().Levels[0] (%p)", pl, &p.Levels[0])
	}

	// ReadRegionScaled produces an image of the requested output size.
	out, err := p.ReadRegionScaled(
		wsireader.Region{Size: wsireader.Size{W: 64, H: 64}},
		wsireader.Size{W: 32, H: 32},
	)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatalf("Default().ReadRegionScaled: %v", err)
	}
	if out.Width != 32 || out.Height != 32 {
		t.Errorf("ReadRegionScaled dims = %dx%d, want 32x32", out.Width, out.Height)
	}

	// BestLevelForDownsample returns a non-nil *Level from this plane.
	best := p.BestLevelForDownsample(1.0)
	if best == nil {
		t.Fatal("BestLevelForDownsample(1.0) returned nil")
	}
	if best.Plane() != p {
		t.Errorf("BestLevelForDownsample level Plane() = %p, want %p", best.Plane(), p)
	}
}
