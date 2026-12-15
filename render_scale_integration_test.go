package wsireader_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// openRel opens WSIREADER_TESTDIR/rel ("sub/name") via openFixture, skipping
// when it is absent, and closes it at test cleanup.
func openRel(t *testing.T, rel string) *wsireader.Slide {
	t.Helper()
	sub, name := filepath.Split(rel)
	s := openFixture(t, sub, name)
	t.Cleanup(func() { s.Close() })
	return s
}

// renderScaleFixtures: Ventana-1 runs in CI; the legacy iScan OS-1/OS-2 are
// local-only. CMU-1-Small-Region is a regular tile grid, where WithScale(2)
// used to fail (a scaled tile decoded into a full-size scratch).
var renderScaleFixtures = []string{
	"bif/Ventana-1.bif",
	"bif/OS-1.bif",
	"bif/OS-2.bif",
	"svs/CMU-1-Small-Region.svs",
}

// TestRenderIgnoresScale guards opentile-go#146: RenderThumbnail and RenderMacro ignore
// WithScale, so WithScale(2) renders byte-identically to the default. Before,
// on stitched BIF it re-decoded the stored tile per L0 frame (OS-1: ~40 s)
// and composited half-size tiles at full-resolution origins (wrong pixels);
// on a regular grid it errored. ThumbnailSize/MacroSize match the render.
func TestRenderIgnoresScale(t *testing.T) {
	bounds := wsireader.Size{W: 320, H: 320}
	for _, rel := range renderScaleFixtures {
		t.Run(rel, func(t *testing.T) {
			s := openRel(t, rel)

			want, err := s.RenderThumbnail(bounds)
			testutil.SkipIfNoDecode(t, err)
			if err != nil {
				t.Fatalf("RenderThumbnail: %v", err)
			}
			got, err := s.RenderThumbnail(bounds, wsireader.WithScale(2))
			if err != nil {
				t.Fatalf("RenderThumbnail WithScale(2): %v", err)
			}
			if got.Width != want.Width || got.Height != want.Height || !bytes.Equal(got.Pix, want.Pix) {
				t.Errorf("RenderThumbnail WithScale(2) %dx%d differs from default %dx%d", got.Width, got.Height, want.Width, want.Height)
			}
			if sz, err := s.ThumbnailSize(bounds); err != nil || sz != (wsireader.Size{W: want.Width, H: want.Height}) {
				t.Errorf("ThumbnailSize = %v, %v; rendered %dx%d", sz, err, want.Width, want.Height)
			}

			mwant, err := s.RenderMacro(bounds)
			if err != nil {
				t.Fatalf("RenderMacro: %v", err)
			}
			mgot, err := s.RenderMacro(bounds, wsireader.WithScale(2))
			if err != nil {
				t.Fatalf("RenderMacro WithScale(2): %v", err)
			}
			if !bytes.Equal(mgot.Pix, mwant.Pix) {
				t.Error("RenderMacro WithScale(2) differs from default")
			}
			if sz, err := s.MacroSize(bounds); err != nil || sz != (wsireader.Size{W: mwant.Width, H: mwant.Height}) {
				t.Errorf("MacroSize = %v, %v; rendered %dx%d", sz, err, mwant.Width, mwant.Height)
			}
		})
	}
}

// TestRenderSizesMatchFixture: ThumbnailSize/MacroSize equal the rendered
// dimensions across the bounds conventions on a real (non-square) slide.
func TestRenderSizesMatchFixture(t *testing.T) {
	s := openRel(t, "svs/CMU-1-Small-Region.svs")
	l0 := s.Default().Levels[0].Size
	for _, b := range []wsireader.Size{
		{W: 256, H: 256}, {W: 256}, {H: 256}, {W: 100, H: 400},
		{W: l0.W * 2, H: l0.H * 2}, // larger than L0: thumbnail is L0's extent
	} {
		img, err := s.RenderThumbnail(b)
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatalf("RenderThumbnail(%v): %v", b, err)
		}
		if sz, err := s.ThumbnailSize(b); err != nil || sz != (wsireader.Size{W: img.Width, H: img.Height}) {
			t.Errorf("bounds %v: ThumbnailSize = %v, %v; rendered %dx%d", b, sz, err, img.Width, img.Height)
		}
		m, err := s.RenderMacro(b)
		if err != nil {
			t.Fatalf("RenderMacro(%v): %v", b, err)
		}
		if sz, err := s.MacroSize(b); err != nil || sz != (wsireader.Size{W: m.Width, H: m.Height}) {
			t.Errorf("bounds %v: MacroSize = %v, %v; rendered %dx%d", b, sz, err, m.Width, m.Height)
		}
	}
	if sz, _ := s.ThumbnailSize(wsireader.Size{W: l0.W * 2, H: l0.H * 2}); sz != l0 {
		t.Errorf("ThumbnailSize larger than L0 = %v, want L0 %v", sz, l0)
	}
}

// TestReadRegionScaleUnsupported: ReadRegion / ReadRegionInto with scale > 1
// return ErrUnsupportedScale (as StitchedTile does) on every format. On a
// stitched BIF level they used to composite half-size tiles at
// full-resolution origins (opentile-go#146); on a regular grid (SVS, NDPI) they failed
// with a size-mismatch decode error (#16).
func TestReadRegionScaleUnsupported(t *testing.T) {
	for _, rel := range []string{"bif/Ventana-1.bif", "bif/OS-1.bif",
		"svs/CMU-1-Small-Region.svs", "ndpi/CMU-1.ndpi"} {
		t.Run(rel, func(t *testing.T) {
			s := openRel(t, rel)
			for _, l := range s.Default().Levels {
				r := wsireader.Region{Size: wsireader.Size{W: 256, H: 256}}
				for _, sc := range []int{2, 4, 8} {
					_, err := l.ReadRegion(r, wsireader.WithScale(sc))
					if !errors.Is(err, decoder.ErrUnsupportedScale) {
						t.Errorf("L%d ReadRegion WithScale(%d) err = %v, want ErrUnsupportedScale", l.Index, sc, err)
					}
				}
				dst := decoder.NewImageFormat(64, 64, decoder.RGB8)
				if err := l.ReadRegionInto(wsireader.Point{}, dst, wsireader.WithScale(2)); !errors.Is(err, decoder.ErrUnsupportedScale) {
					t.Errorf("L%d ReadRegionInto WithScale(2) err = %v, want ErrUnsupportedScale", l.Index, err)
				}
			}
			l := &s.Default().Levels[len(s.Default().Levels)-1]
			_, err := l.ReadRegion(wsireader.Region{Size: wsireader.Size{W: 64, H: 64}})
			testutil.SkipIfNoDecode(t, err)
			if err != nil {
				t.Errorf("L%d ReadRegion scale 1: %v", l.Index, err)
			}
		})
	}
}
