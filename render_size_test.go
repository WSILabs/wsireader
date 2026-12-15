package wsireader

import (
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// renderSizeBounds covers RenderThumbnail/RenderMacro's bounds conventions:
// fit-box, width-only, height-only, larger than L0 (thumbnail never upscales),
// and the invalid no-axis case.
var renderSizeBounds = []struct {
	name   string
	bounds Size
}{
	{"fit-box", Size{W: 64, H: 64}},
	{"fit-box tall", Size{W: 30, H: 200}},
	{"width only", Size{W: 64}},
	{"height only", Size{H: 50}},
	{"larger than L0", Size{W: 1000, H: 1000}},
	{"negative axis unconstrained", Size{W: -5, H: 40}},
	{"no axis", Size{}},
}

// sameErr asserts a size function and its render function agree on failure.
func sameErr(t *testing.T, sizeErr, renderErr error) bool {
	t.Helper()
	if (sizeErr == nil) != (renderErr == nil) {
		t.Fatalf("size err %v, render err %v: must agree", sizeErr, renderErr)
	}
	if sizeErr != nil && sizeErr.Error() != renderErr.Error() {
		t.Fatalf("size err %q != render err %q", sizeErr, renderErr)
	}
	return sizeErr != nil
}

// TestThumbnailSizeMatchesRender: ThumbnailSize reports exactly the rendered
// RenderThumbnail dimensions (and the same error), on a non-square slide.
func TestThumbnailSizeMatchesRender(t *testing.T) {
	f := newFakeSubtileReader()
	f.levelH = 100 // 128×100: non-square
	s := &Slide{r: f, readBudget: 64 << 20}
	for _, c := range renderSizeBounds {
		t.Run(c.name, func(t *testing.T) {
			sz, sErr := s.ThumbnailSize(c.bounds)
			img, rErr := s.RenderThumbnail(c.bounds)
			if sameErr(t, sErr, rErr) {
				return
			}
			if img.Width != sz.W || img.Height != sz.H {
				t.Errorf("ThumbnailSize %v, RenderThumbnail %dx%d", sz, img.Width, img.Height)
			}
			pyr, err := s.Pyramid(0)
			if err != nil {
				t.Fatal(err)
			}
			psz, err := pyr.ThumbnailSize(c.bounds)
			if err != nil || psz != sz {
				t.Errorf("Pyramid.ThumbnailSize = %v, %v; Slide.ThumbnailSize = %v", psz, err, sz)
			}
		})
	}
	if sz, _ := s.ThumbnailSize(Size{W: 1000, H: 1000}); sz != (Size{W: 128, H: 100}) {
		t.Errorf("ThumbnailSize larger than L0 = %v, want L0 128x100", sz)
	}
}

// TestMacroSizeMatchesRender: MacroSize reports exactly the rendered
// RenderMacro canvas (and the same error); on a slide with neither MPP nor
// magnification both fail identically.
func TestMacroSizeMatchesRender(t *testing.T) {
	f := newFakeSubtileReader()
	f.levelH = 100
	f.md = Metadata{MPP: MPP{X: 0.25, Y: 0.25}}
	s := &Slide{r: f, readBudget: 64 << 20}
	for _, c := range renderSizeBounds {
		t.Run(c.name, func(t *testing.T) {
			sz, sErr := s.MacroSize(c.bounds)
			img, rErr := s.RenderMacro(c.bounds, WithFormat(decoder.RGBA8))
			if sameErr(t, sErr, rErr) {
				return
			}
			if img.Width != sz.W || img.Height != sz.H {
				t.Errorf("MacroSize %v, RenderMacro %dx%d", sz, img.Width, img.Height)
			}
		})
	}

	t.Run("no MPP", func(t *testing.T) {
		g := newFakeSubtileReader() // empty Metadata: no MPP, no magnification
		s := &Slide{r: g, readBudget: 64 << 20}
		_, sErr := s.MacroSize(Size{W: 400})
		_, rErr := s.RenderMacro(Size{W: 400})
		if sErr == nil {
			t.Fatal("MacroSize without MPP succeeded")
		}
		sameErr(t, sErr, rErr)
	})
}
