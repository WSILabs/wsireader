package wsireader_test

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// A forced WithStripIDCTScale applies only where the codec can scale (#214).
// On a Deflate level the tiles decode at full size, so a forced 2, 4 or 8
// gives exactly the strips of scale 1 and of auto; before, the geometry
// assumed tiles decoded at 1/s and 97,772 of 97,800 samples of XT375 at a
// quarter of its size differed, with no error. On JPEG and JPEG 2000 the
// forced scale is still honored: at half size auto picks 2, which forced
// gives too, and a forced 1 differs from it. Any value but 0, 1, 2, 4 and
// 8 is an error on every codec.
func TestStripIDCTScaleForced(t *testing.T) {
	_, xt := openXT375(t)
	xtPlane, err := xt.Plane(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		plane  func(*testing.T) *wsireader.Plane
		scales bool // the codec scales
	}{
		{"XT375 (Deflate, 16-bit)", func(*testing.T) *wsireader.Plane { return xtPlane }, false},
		{"CMU-1-Small-Region (JPEG)", func(t *testing.T) *wsireader.Plane {
			s := openFixture(t, "svs", "CMU-1-Small-Region.svs")
			t.Cleanup(func() { s.Close() })
			return s.Default()
		}, true},
		{"JP2K-33003-1 (JPEG 2000)", func(t *testing.T) *wsireader.Plane {
			s := openFixture(t, "svs", "JP2K-33003-1.svs")
			t.Cleanup(func() { s.Close() })
			return s.Default()
		}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pl := c.plane(t)
			l0 := pl.Levels[0].Size
			r := wsireader.Region{Size: l0}
			if c.scales {
				// A corner, so the JPEG 2000 slide reads quickly.
				r.Size = wsireader.Size{W: min(l0.W, 4096), H: min(l0.H, 4096)}
			}
			out := wsireader.Size{W: r.Size.W / 4, H: r.Size.H / 4}
			if c.scales {
				out = wsireader.Size{W: r.Size.W / 2, H: r.Size.H / 2}
			}
			one, _ := stripsImage(t, pl, r, out, 64, wsireader.WithStripIDCTScale(1))
			auto, _ := stripsImage(t, pl, r, out, 64)
			if c.scales {
				it := pl.ScaledStrips(r, out, 64)
				picked := it.IDCTScaleForTest()
				it.Close()
				if picked != 2 {
					t.Fatalf("auto picked scale %d at half size, want 2", picked)
				}
				forced, _ := stripsImage(t, pl, r, out, 64, wsireader.WithStripIDCTScale(2))
				if ok, desc := samePixels(forced, auto); !ok {
					t.Errorf("forced scale 2: %s from auto", desc)
				}
				if ok, _ := samePixels(one, auto); ok {
					t.Errorf("forced scale 1 gives auto's scale-2 strips: the forced scale was ignored")
				}
			} else {
				for _, s := range []int{2, 4, 8} {
					got, _ := stripsImage(t, pl, r, out, 64, wsireader.WithStripIDCTScale(s))
					if ok, desc := samePixels(got, one); !ok {
						t.Errorf("forced scale %d: %s from scale 1", s, desc)
					}
				}
				if ok, desc := samePixels(auto, one); !ok {
					t.Errorf("auto: %s from scale 1", desc)
				}
			}
			for _, s := range []int{-1, 3, 16} {
				it := pl.ScaledStrips(r, out, 64, wsireader.WithStripIDCTScale(s))
				_, err := it.Next()
				it.Close()
				if err == nil || errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "WithStripIDCTScale") {
					t.Errorf("forced scale %d: err %v, want WithStripIDCTScale's error", s, err)
				}
			}
		})
	}
}
