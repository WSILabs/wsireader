package main

import (
	"bytes"
	"testing"

	"github.com/wsilabs/wsireader"
)

// 16-bit channels (#42 step 2): wr_display_defaults and wr_render_composite
// of the XT375 crop (22 Gray16 channels) give the core's results.

const xt375Crop = "ome-tiff/XT375_crop.ome.tif"

func TestComposite16(t *testing.T) {
	s, h := openSlide(t, xt375Crop)
	pyr := pyramid0(t, s)
	defaults, err := pyr.DisplayDefaults(0)
	if err != nil {
		t.Fatal(err)
	}
	n := len(defaults)
	if n != 22 {
		t.Fatalf("%d defaults, want 22", n)
	}

	// The defaults, Min and Max the coarsest level's data range.
	d := newTestDisplays(n, 0)
	t.Cleanup(d.free)
	if count, st := testDisplayDefaults(h, 0, 0, d, int32(n), false); st != statusOK || count != int32(n) {
		t.Fatalf("wr_display_defaults: count %d, status %d", count, st)
	}
	for i := 0; i < n; i++ {
		if got := d.get(i); got != defaults[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got, defaults[i])
		}
	}
	if defaults[0].Max <= 255 {
		t.Errorf("channel 0 Max %v: want the 16-bit data maximum", defaults[0].Max)
	}

	custom := []wsireader.ChannelDisplay{
		{Channel: 0, Color: wsireader.RGB{R: 13, G: 200, B: 77}, Start: 120.25, End: 3000.75, Visible: true},
		{Channel: 3, Color: wsireader.RGB{R: 255}, Start: 500, End: 500, Visible: true},
		{Channel: 7, Color: wsireader.RGB{G: 255, B: 255}, Start: 40, End: 900, Visible: true},
		{Channel: 7, Color: wsireader.RGB{G: 255, B: 255}, Start: 40, End: 900, Visible: true},
		{Channel: 12, Color: wsireader.RGB{R: 255, B: 255}, Start: 2000, End: 1500, Visible: false},
	}
	sz := pyr.Size()
	for _, c := range []struct {
		src wsireader.Region
		out wsireader.Size
	}{
		{wsireader.Region{Size: sz}, wsireader.Size{W: 300, H: 326}}, // level 2 exactly
		{wsireader.Region{Origin: wsireader.Point{X: sz.W / 4, Y: sz.H / 5}, Size: wsireader.Size{W: sz.W / 2, H: sz.H / 2}}, wsireader.Size{W: 161, H: 117}},
	} {
		need := tightSize(c.out.W, c.out.H, 3)
		for _, entries := range [][]wsireader.ChannelDisplay{defaults, custom} {
			cd := newTestDisplays(len(entries), 0)
			t.Cleanup(cd.free)
			for i, e := range entries {
				cd.set(i, e)
			}
			for mode, code := range combineCodes {
				want, err := pyr.RenderComposite(0, c.src, c.out, entries, mode)
				if err != nil {
					t.Fatalf("core %v: %v", mode, err)
				}
				q := testRenderComposite(h, 0, 0, c.src, c.out, cd, int32(len(entries)), code, -1, 0)
				if q.status != statusOK || q.width != c.out.W || q.height != c.out.H || q.samples != 3 || q.bits != 8 {
					t.Errorf("out %v %d entries %v size query: %+v", c.out, len(entries), mode, q)
				}
				r := testRenderComposite(h, 0, 0, c.src, c.out, cd, int32(len(entries)), code, need, 0)
				if r.status != statusOK || !bytes.Equal(r.rows(), pixRows(want)) {
					t.Errorf("out %v %d entries %v: status %d, pixels differ from Pyramid.RenderComposite", c.out, len(entries), mode, r.status)
				}
			}
		}
	}

	// wr_thumbnail is the core's composite thumbnail, RGB.
	want, err := s.RenderThumbnail(wsireader.Size{W: 256, H: 256})
	if err != nil {
		t.Fatal(err)
	}
	r := testThumbnail(h, 256, 256, nil, tightSize(want.Width, want.Height, 3))
	if r.status != statusOK || r.samples != 3 || r.bits != 8 || !bytes.Equal(r.rows(), pixRows(want)) {
		t.Errorf("wr_thumbnail: status %d, %d x %d bits; pixels differ from Slide.RenderThumbnail", r.status, r.samples, r.bits)
	}
}
