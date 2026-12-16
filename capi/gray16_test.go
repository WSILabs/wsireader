package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

// #42 step 2: 16-bit channel planes (Gray16, little-endian) through the C
// entry points, against the core's reads, on the XT375 crop (22 Gray16
// channels, 4 levels, 1024-px tiles).

const xt375Fixture = "ome-tiff/XT375_crop.ome.tif"

var (
	optsGray16 = &testOpts{samples: 1, bits: 16}
	optsRGB16  = &testOpts{samples: 3, bits: 16}
	// What a 16-bit plane can't produce: 8 bits (16 never narrows) and 4 x
	// 16 (no such format).
	refused16 = []*testOpts{{samples: 1, bits: 8}, {samples: 3, bits: 8}, {samples: 4, bits: 8}, {samples: 4, bits: 16}}
)

// replicated16 reports whether rgb (3 x 16) is gray (1 x 16) with each
// sample repeated three times.
func replicated16(gray, rgb []byte) bool {
	if len(gray)%2 != 0 || len(rgb) != 3*len(gray) {
		return false
	}
	for i := 0; i < len(gray)/2; i++ {
		g := gray[2*i : 2*i+2]
		for k := 0; k < 3; k++ {
			if !bytes.Equal(rgb[6*i+2*k:6*i+2*k+2], g) {
				return false
			}
		}
	}
	return true
}

// checkRefused16 checks that every refused16 request fails with
// WR_ERR_UNSUPPORTED, as a size query and as a read into capacity bytes.
func checkRefused16(t *testing.T, what string, capacity int, call func(o *testOpts, capacity int) testPixels) {
	t.Helper()
	for _, o := range refused16 {
		for _, c := range []int{-1, capacity} {
			if r := call(o, c); r.status != errUnsupported {
				t.Errorf("%s as %d x %d (capacity %d): status %d, want WR_ERR_UNSUPPORTED", what, o.samples, o.bits, c, r.status)
			}
		}
	}
}

func TestGray16Info(t *testing.T) {
	s, h := openSlide(t, xt375Fixture)
	pyr := pyramid0(t, s)
	if len(pyr.Channels) != 22 {
		t.Fatalf("%d channels, want 22", len(pyr.Channels))
	}
	for c := range pyr.Channels {
		samples, bits, st := testChannelInfo(h, 0, int32(c))
		if st != statusOK || samples != 1 || bits != 16 {
			t.Errorf("wr_channel_info_get(%d): samples %d, bits_stored %d, status %d; want 1, 16", c, samples, bits, st)
		}
		ph, st := testPlaneGet(h, 0, int32(c), 0)
		if st != statusOK {
			t.Fatalf("wr_plane_get(%d): %d", c, st)
		}
		if samples, bits, st := testPlaneInfo(ph); st != statusOK || samples != 1 || bits != 16 {
			t.Errorf("wr_plane_info_get(%d): %d x %d, status %d; want 1 x 16", c, samples, bits, st)
		}
	}

	b, err := metadataJSON(s)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Pyramids []struct {
			Channels []struct {
				Samples    int `json:"samples"`
				BitsStored int `json:"bits_stored"`
			} `json:"channels"`
		} `json:"pyramids"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Pyramids) != 1 || len(doc.Pyramids[0].Channels) != 22 {
		t.Fatalf("metadata JSON: %d pyramids", len(doc.Pyramids))
	}
	for c, ch := range doc.Pyramids[0].Channels {
		if ch.Samples != 1 || ch.BitsStored != 16 {
			t.Errorf("metadata JSON channel %d: samples %d, bits_stored %d; want 1, 16", c, ch.Samples, ch.BitsStored)
		}
	}
}

// Every level of a channel plane reads as Gray16 natively and as RGB16
// replicated, byte-identical to the core; 8-bit requests are refused.
func TestGray16Reads(t *testing.T) {
	s, h := openSlide(t, xt375Fixture)
	pyr := pyramid0(t, s)
	plane, err := pyr.Plane(3, 0)
	if err != nil {
		t.Fatal(err)
	}
	ph, st := testPlaneGet(h, 0, 3, 0)
	if st != statusOK {
		t.Fatalf("wr_plane_get: %d", st)
	}
	for level := range plane.Levels {
		lv := &plane.Levels[level]
		lh, st := testLevelGet(ph, int32(level))
		if st != statusOK {
			t.Fatalf("wr_level_get(%d): %d", level, st)
		}
		// A region that runs off the right and bottom edges: 0 there.
		w, ht := min(300, lv.Size.W), min(150, lv.Size.H)
		x, y := int64(lv.Size.W-w/2), int64(lv.Size.H-ht/3)
		region := wsireader.Region{Origin: wsireader.Point{X: int(x), Y: int(y)}, Size: wsireader.Size{W: w, H: ht}}
		want, err := lv.ReadRegion(region)
		if err != nil {
			t.Fatal(err)
		}
		if want.Format != decoder.Gray16 {
			t.Fatalf("L%d: core reads %v", level, want.Format)
		}
		gray := pixRows(want)
		need := 2 * w * ht

		q := testReadRegion(lh, x, y, int32(w), int32(ht), nil, -1)
		if q.status != statusOK || q.samples != 1 || q.bits != 16 || q.stride != 2*w || q.width != w || q.height != ht {
			t.Errorf("L%d size query: %+v", level, q)
		}
		for _, o := range []*testOpts{nil, optsGray16} {
			r := testReadRegion(lh, x, y, int32(w), int32(ht), o, need)
			if r.status != statusOK || r.samples != 1 || r.bits != 16 || !bytes.Equal(r.rows(), gray) {
				t.Errorf("L%d gray16 region (opts %v): status %d, pixels equal %v", level, o, r.status,
					r.status == statusOK && bytes.Equal(r.rows(), gray))
			}
		}
		if last := gray[len(gray)-2:]; last[0] != 0 || last[1] != 0 {
			t.Errorf("L%d: out-of-image pixel %v, want 0", level, last)
		}
		if r := testReadRegion(lh, x, y, int32(w), int32(ht), nil, need-1); r.status != errBuffer || r.width != w || r.bits != 16 {
			t.Errorf("L%d capacity short by 1: %+v", level, r)
		}
		stride := 2*w + 6
		if r := testReadRegionStride(lh, x, y, int32(w), int32(ht), nil, stride*(ht-1)+2*w, stride); r.status != statusOK ||
			r.stride != stride || !bytes.Equal(r.rows(), gray) {
			t.Errorf("L%d caller stride: status %d, stride %d", level, r.status, r.stride)
		}

		rgbWant, err := lv.ReadRegion(region, wsireader.WithFormat(decoder.RGB16))
		if err != nil {
			t.Fatal(err)
		}
		q = testReadRegion(lh, x, y, int32(w), int32(ht), optsRGB16, -1)
		if q.status != statusOK || q.samples != 3 || q.bits != 16 || q.stride != 6*w {
			t.Errorf("L%d RGB16 size query: %+v", level, q)
		}
		r := testReadRegion(lh, x, y, int32(w), int32(ht), optsRGB16, 3*need)
		if r.status != statusOK || !bytes.Equal(r.rows(), pixRows(rgbWant)) || !replicated16(gray, r.rows()) {
			t.Errorf("L%d RGB16 region: status %d, not the core's gray replicated", level, r.status)
		}
		checkRefused16(t, "region", 4*need, func(o *testOpts, c int) testPixels {
			return testReadRegion(lh, x, y, int32(w), int32(ht), o, c)
		})
	}

	// WR_DECODE_SRGB: a no-op on a 16-bit plane, widened or not.
	lh, _ := testLevelGet(ph, 0)
	src := wsireader.Region{Size: wsireader.Size{W: 40, H: 30}}
	for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
		want, err := plane.Levels[0].ReadRegion(src, wsireader.WithFormat(f))
		if err != nil {
			t.Fatal(err)
		}
		o := &testOpts{samples: int32(f.Samples), bits: int32(f.Bits), flags: decodeSRGB}
		r := testReadRegion(lh, 0, 0, 40, 30, o, 40*30*f.BytesPerPixel())
		if r.status != statusOK || r.colorManaged || !bytes.Equal(r.rows(), pixRows(want)) {
			t.Errorf("srgb %v: status %d, color_managed %v", f, r.status, r.colorManaged)
		}
	}

	// Decoded and stitched tiles: (1, 1) is a partial edge tile, decoded at
	// full tile size.
	l0 := &plane.Levels[0]
	for _, c := range []struct {
		name string
		core func(x, y int, o ...wsireader.DecodeOption) (*decoder.Image, error)
		call func(o *testOpts, capacity int) testPixels
	}{
		{"decoded tile", l0.DecodedTile, func(o *testOpts, capacity int) testPixels { return testTileDecoded(lh, 1, 1, o, capacity) }},
		{"stitched tile", l0.StitchedTile, func(o *testOpts, capacity int) testPixels { return testTileStitched(lh, 1, 1, o, capacity) }},
	} {
		want, err := c.core(1, 1)
		if err != nil {
			t.Fatal(err)
		}
		rgbWant, err := c.core(1, 1, wsireader.WithFormat(decoder.RGB16))
		if err != nil {
			t.Fatal(err)
		}
		need := 2 * want.Width * want.Height
		q := c.call(nil, -1)
		if q.status != statusOK || q.samples != 1 || q.bits != 16 || q.width != want.Width || q.height != want.Height || q.stride != 2*want.Width {
			t.Errorf("%s size query: %+v", c.name, q)
		}
		if r := c.call(nil, need); r.status != statusOK || !bytes.Equal(r.rows(), pixRows(want)) {
			t.Errorf("%s gray16: status %d, pixels differ from the core", c.name, r.status)
		}
		if r := c.call(optsRGB16, 3*need); r.status != statusOK || r.samples != 3 || !bytes.Equal(r.rows(), pixRows(rgbWant)) {
			t.Errorf("%s RGB16: status %d, pixels differ from the core", c.name, r.status)
		}
		checkRefused16(t, c.name, 4*need, c.call)
	}

	// Scaled reads of the whole plane, resampled from the best level.
	whole := wsireader.Region{Size: pyr.Size()}
	out := wsireader.Size{W: 97, H: 71}
	need := 2 * out.W * out.H
	q := testReadRegionScaled(ph, whole, out, nil, -1)
	if q.status != statusOK || q.samples != 1 || q.bits != 16 || q.width != out.W || q.height != out.H || q.stride != 2*out.W {
		t.Errorf("scaled size query: %+v", q)
	}
	for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
		want, err := plane.ReadRegionScaled(whole, out, wsireader.WithFormat(f))
		if err != nil {
			t.Fatal(err)
		}
		o := &testOpts{samples: int32(f.Samples), bits: int32(f.Bits)}
		if r := testReadRegionScaled(ph, whole, out, o, out.W*out.H*f.BytesPerPixel()); r.status != statusOK || !bytes.Equal(r.rows(), pixRows(want)) {
			t.Errorf("scaled %v: status %d, pixels differ from Plane.ReadRegionScaled", f, r.status)
		}
	}
	if r := testReadRegionScaled(ph, whole, out, nil, need); r.status != statusOK || r.samples != 1 || r.bits != 16 {
		t.Errorf("scaled native: %+v", r)
	}
	checkRefused16(t, "scaled", 4*need, func(o *testOpts, c int) testPixels {
		return testReadRegionScaled(ph, whole, out, o, c)
	})
}

// wr_macro is RGB at the default plane's bit depth (RGB16 here: 16 bits
// never narrow to 8); wr_thumbnail is the 8-bit composite.
func TestGray16SlideImages(t *testing.T) {
	s, h := openSlide(t, xt375Fixture)

	bounds := wsireader.Size{W: 128}
	sz, err := s.MacroSize(bounds)
	if err != nil {
		t.Fatal(err)
	}
	want, err := s.RenderMacro(bounds, wsireader.WithFormat(decoder.RGB16))
	if err != nil {
		t.Fatal(err)
	}
	need := 6 * sz.W * sz.H
	q := testMacro(h, 128, 0, nil, -1)
	if q.status != statusOK || q.samples != 3 || q.bits != 16 || q.width != sz.W || q.height != sz.H || q.stride != 6*sz.W {
		t.Errorf("macro size query: %+v", q)
	}
	for _, o := range []*testOpts{nil, optsRGB16} {
		if r := testMacro(h, 128, 0, o, need); r.status != statusOK || r.samples != 3 || r.bits != 16 || !bytes.Equal(r.rows(), pixRows(want)) {
			t.Errorf("macro (opts %v): status %d, pixels differ from Slide.RenderMacro", o, r.status)
		}
	}
	for _, o := range []*testOpts{{samples: 3, bits: 8}, {samples: 4, bits: 8}, optsGray16} {
		for _, c := range []int{-1, need} {
			if r := testMacro(h, 128, 0, o, c); r.status != errUnsupported {
				t.Errorf("macro as %d x %d (capacity %d): status %d, want WR_ERR_UNSUPPORTED", o.samples, o.bits, c, r.status)
			}
		}
	}

	// The thumbnail of a fluorescence slide is the RGB8 composite of its
	// channels, whatever their bit depth: the size query says so, and the
	// render matches the core's (an error until 16-bit composites exist).
	tb := wsireader.Size{W: 128, H: 128}
	tsz, err := s.ThumbnailSize(tb)
	if err != nil {
		t.Fatal(err)
	}
	q = testThumbnail(h, 128, 128, nil, -1)
	if q.status != statusOK || q.samples != 3 || q.bits != 8 || q.width != tsz.W || q.height != tsz.H {
		t.Errorf("thumbnail size query: %+v", q)
	}
	r := testThumbnail(h, 128, 128, nil, 3*tsz.W*tsz.H)
	if thumb, err := s.RenderThumbnail(tb); err != nil {
		if r.status != codeOf(err) {
			t.Errorf("thumbnail: status %d; the core fails with %v (%d)", r.status, err, codeOf(err))
		}
	} else if r.status != statusOK || !bytes.Equal(r.rows(), pixRows(thumb)) {
		t.Errorf("thumbnail: status %d, pixels differ from Slide.RenderThumbnail", r.status)
	}
	for _, o := range []*testOpts{optsGray16, optsRGB16} {
		if r := testThumbnail(h, 128, 128, o, -1); r.status != errUnsupported {
			t.Errorf("thumbnail as %d x %d: status %d, want WR_ERR_UNSUPPORTED", o.samples, o.bits, r.status)
		}
	}
}

// Display defaults and composites of 16-bit channels pass the core's
// answer through: its values and pixels, or its refusal.
func TestGray16Composite(t *testing.T) {
	s, h := openSlide(t, xt375Fixture)
	pyr := pyramid0(t, s)
	n := len(pyr.Channels)

	defaults, err := pyr.DisplayDefaults(0)
	count, st := testDisplayDefaults(h, 0, 0, nil, 0, false)
	if err != nil {
		if st != codeOf(err) {
			t.Errorf("display defaults size query: status %d; the core fails with %v", st, err)
		}
	} else {
		d := newTestDisplays(n, 0)
		defer d.free()
		if st != statusOK || count != int32(n) {
			t.Errorf("display defaults size query: count %d, status %d", count, st)
		}
		if _, st := testDisplayDefaults(h, 0, 0, d, int32(n), false); st != statusOK {
			t.Fatalf("display defaults: status %d", st)
		}
		for i := range defaults {
			if got := d.get(i); got != defaults[i] {
				t.Errorf("display defaults %d = %+v, want %+v", i, got, defaults[i])
			}
		}
	}

	// Windows in stored (16-bit) units.
	entries := []wsireader.ChannelDisplay{
		{Channel: 0, Color: wsireader.RGB{B: 255}, Start: 200, End: 9000, Visible: true},
		{Channel: 3, Color: wsireader.RGB{G: 255}, Start: 60, End: 4000, Visible: true},
		{Channel: 21, Color: wsireader.RGB{R: 255, G: 128}, Start: 22, End: 6000, Visible: true},
	}
	d := newTestDisplays(len(entries), 0)
	defer d.free()
	for i, e := range entries {
		d.set(i, e)
	}
	src := wsireader.Region{Size: pyr.Size()}
	out := wsireader.Size{W: 75, H: 81}
	for mode, code := range combineCodes {
		want, err := pyr.RenderComposite(0, src, out, entries, mode)
		q := testRenderComposite(h, 0, 0, src, out, d, int32(len(entries)), code, -1, 0)
		r := testRenderComposite(h, 0, 0, src, out, d, int32(len(entries)), code, 3*out.W*out.H, 0)
		if err != nil {
			if q.status != codeOf(err) || r.status != codeOf(err) {
				t.Errorf("composite %v: status %d (size query %d); the core fails with %v", mode, r.status, q.status, err)
			}
			continue
		}
		if q.status != statusOK || q.samples != 3 || q.bits != 8 {
			t.Errorf("composite %v size query: %+v", mode, q)
		}
		if r.status != statusOK || !bytes.Equal(r.rows(), pixRows(want)) {
			t.Errorf("composite %v: status %d, pixels differ from Pyramid.RenderComposite", mode, r.status)
		}
	}
}

// wr_macro of 8-bit slides stays RGB8, gray channels replicated.
func TestMacro8(t *testing.T) {
	for _, rel := range []string{lucaFixture, brightfieldSample} {
		t.Run(rel, func(t *testing.T) {
			s, h := openSlide(t, rel)
			want, err := s.RenderMacro(wsireader.Size{W: 128}, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				t.Fatal(err)
			}
			q := testMacro(h, 128, 0, nil, -1)
			if q.status != statusOK || q.samples != 3 || q.bits != 8 || q.width != want.Width || q.height != want.Height {
				t.Errorf("size query: %+v", q)
			}
			r := testMacro(h, 128, 0, nil, 3*want.Width*want.Height)
			if r.status != statusOK || !bytes.Equal(r.rows(), pixRows(want)) {
				t.Errorf("status %d, pixels differ from Slide.RenderMacro", r.status)
			}
			if r := testMacro(h, 128, 0, optsRGB16, -1); r.status != errUnsupported {
				t.Errorf("RGB16 macro of an 8-bit slide: status %d, want WR_ERR_UNSUPPORTED", r.status)
			}
		})
	}
}
