package wsireader_test

import (
	"errors"
	"io"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// An enlarged scaled read is black only where the slide is dark: the #211
// review read a 50×50 region onto 400×400 (8×) with the default Lanczos
// and got 70,000 of 160,000 pixels black, because enlarging narrowed the
// kernel (#212). The region holds a speck that is nearly black (0, 5, 2),
// so an output counts as wrongly black when the source pixel under it
// isn't dark. The strips still join into the same image.
func TestScaledReadsEnlarge(t *testing.T) {
	s := openFixture(t, "svs", "CMU-1-Small-Region.svs")
	defer s.Close()
	pl := s.Default()
	l0 := pl.Levels[0].Size
	r := wsireader.Region{Origin: wsireader.Point{X: l0.W/2 - 25, Y: l0.H/2 - 25}, Size: wsireader.Size{W: 50, H: 50}}
	src, err := pl.Levels[0].ReadRegion(r)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []wsireader.Size{{W: 100, H: 100}, {W: 400, H: 400}, {W: 3200, H: 50}, {W: 50, H: 3200}} {
		img, err := pl.ReadRegionScaled(r, out)
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatalf("onto %v: %v", out, err)
		}
		black := 0
		for y := 0; y < img.Height; y++ {
			row := img.Pix[y*img.Stride:]
			for x := 0; x < img.Width; x++ {
				if row[3*x] != 0 || row[3*x+1] != 0 || row[3*x+2] != 0 {
					continue
				}
				q := src.Pix[(y*50/out.H)*src.Stride+3*(x*50/out.W):]
				if int(q[0])+int(q[1])+int(q[2]) >= 100 {
					black++
				}
			}
		}
		if black > 0 {
			t.Errorf("onto %v: %d black pixels over a source pixel that isn't dark", out, black)
		}
		strips, _ := stripsImage(t, pl, r, out, 64)
		if ok, desc := samePixels(strips, img); !ok {
			t.Errorf("onto %v: ScaledStrips %s from ReadRegionScaled", out, desc)
		}
	}
}

// Scaled reads enlarge at most 64× on each axis, which no real read comes
// near; more is refused with an error matching decoder.ErrUnsupportedScale,
// by ReadRegionScaled, ScaledStrips and RenderComposite alike.
func TestScaledReadsEnlargeAtMost64(t *testing.T) {
	s := openFixture(t, "svs", "CMU-1-Small-Region.svs")
	defer s.Close()
	pl := s.Default()
	r := wsireader.Region{Origin: wsireader.Point{X: 100, Y: 100}, Size: wsireader.Size{W: 10, H: 10}}
	scaledStrips := func(out wsireader.Size) error {
		it := pl.ScaledStrips(r, out, 64)
		defer it.Close()
		for {
			if _, err := it.Next(); err != nil {
				if errors.Is(err, io.EOF) {
					return nil
				}
				return err
			}
		}
	}
	for _, c := range []struct {
		out wsireader.Size
		ok  bool
	}{
		{wsireader.Size{W: 640, H: 640}, true},
		{wsireader.Size{W: 641, H: 10}, false},
		{wsireader.Size{W: 10, H: 641}, false},
	} {
		_, err := pl.ReadRegionScaled(r, c.out)
		testutil.SkipIfNoDecode(t, err)
		serr := scaledStrips(c.out)
		for name, e := range map[string]error{"ReadRegionScaled": err, "ScaledStrips": serr} {
			switch {
			case c.ok && e != nil:
				t.Errorf("%s onto %v: %v", name, c.out, e)
			case !c.ok && !errors.Is(e, decoder.ErrUnsupportedScale):
				t.Errorf("%s onto %v: err %v, want one matching ErrUnsupportedScale", name, c.out, e)
			}
		}
	}

	_, pyr := openXT375(t)
	d := []wsireader.ChannelDisplay{{Channel: 0, Visible: true, Color: wsireader.RGB{R: 255}, Start: 0, End: 1000}}
	small := wsireader.Region{Origin: wsireader.Point{X: 10, Y: 10}, Size: wsireader.Size{W: 4, H: 4}}
	if _, err := pyr.RenderComposite(0, small, wsireader.Size{W: 256, H: 4}, d, wsireader.CombineAdd); err != nil {
		testutil.SkipIfNoDecode(t, err)
		t.Errorf("RenderComposite at 64×: %v", err)
	}
	if _, err := pyr.RenderComposite(0, small, wsireader.Size{W: 257, H: 4}, d, wsireader.CombineAdd); !errors.Is(err, decoder.ErrUnsupportedScale) {
		t.Errorf("RenderComposite past 64×: err %v, want one matching ErrUnsupportedScale", err)
	}
}
