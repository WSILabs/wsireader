package main

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

// API 2.1: channel display settings, composites, and reads of channel
// planes through the C entry points, against the core's results.

const (
	lucaFixture       = "ome-tiff/LuCa-7color_crop.ome.tiff" // 5 Gray8 channels (#42)
	brightfieldSample = "svs/CMU-1-Small-Region.svs"
)

// openSlide opens a sample under WSIREADER_TESTDIR (skipping when it's
// missing) and registers it as wr_open does; cleanup is wr_close.
func openSlide(t *testing.T, rel string) (*wsireader.Slide, uint64) {
	t.Helper()
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if _, err := os.Stat(path); err != nil {
		t.Skipf("fixture missing: %s", path)
	}
	s, err := wsireader.OpenFile(path, wsireader.WithBacking(wsireader.BackingAuto))
	if err != nil {
		t.Fatalf("OpenFile(%s): %v", path, err)
	}
	h := handles.addSlide(s)
	t.Cleanup(func() {
		if st := testClose(h); st != statusOK {
			t.Errorf("wr_close: %d", st)
		}
	})
	return s, h
}

func pyramid0(t *testing.T, s *wsireader.Slide) *wsireader.Pyramid {
	t.Helper()
	p, err := s.Pyramid(0)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// lastError runs call on a locked thread and returns its status and that
// thread's last error message.
func lastError(call func() int) (int, string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	st := call()
	return st, testLastError()
}

// pixRows returns img's rows without stride padding.
func pixRows(img *decoder.Image) []byte {
	row := img.Width * img.Format.BytesPerPixel()
	out := make([]byte, 0, row*img.Height)
	for y := 0; y < img.Height; y++ {
		out = append(out, img.Pix[y*img.Stride:y*img.Stride+row]...)
	}
	return out
}

// rows returns the rows of a strided C result, without padding.
func (r testPixels) rows() []byte {
	row := r.width * r.samples * r.bits / 8
	out := make([]byte, 0, row*r.height)
	for y := 0; y < r.height; y++ {
		out = append(out, r.data[y*r.stride:y*r.stride+row]...)
	}
	return out
}

func tightSize(w, h, samples int) int { return w * h * samples }

func allBytes(b []byte, v byte) bool {
	for _, x := range b {
		if x != v {
			return false
		}
	}
	return true
}

func TestChannelDisplayLayout(t *testing.T) {
	// 4 + 4 + 3 (+1 padding) + 4 + 4 × 8, no tail padding.
	if got := testSizeofChannelDisplay(); got != 48 {
		t.Errorf("sizeof(wr_channel_display) = %d, want 48", got)
	}
	if minChannelDisplay != 48 {
		t.Errorf("minimum wr_channel_display size %d, want 48 (API 2.1)", minChannelDisplay)
	}
}

// WR_DECODE_SRGB is a no-op on single-sample planes and composites, as
// the core's WithSRGB is.
func TestForSource(t *testing.T) {
	on := decodeOpts{srgb: true}
	for _, c := range []struct {
		native decoder.PixelFormat
		want   bool
	}{
		{decoder.RGB8, true}, {decoder.RGBA8, true}, {decoder.RGB16, true},
		{decoder.Gray8, false}, {decoder.Gray16, false},
	} {
		if got := on.forSource(profiled(c.native)).srgb; got != c.want {
			t.Errorf("forSource(%v).srgb = %v, want %v", c.native, got, c.want)
		}
	}
	if (decodeOpts{}).forSource(true).srgb {
		t.Error("forSource turned WR_DECODE_SRGB on")
	}
}

func TestDisplayDefaults(t *testing.T) {
	s, h := openSlide(t, lucaFixture)
	pyr := pyramid0(t, s)
	want, err := pyr.DisplayDefaults(0)
	if err != nil {
		t.Fatal(err)
	}
	n := len(pyr.Channels)
	if n != 5 || len(want) != n {
		t.Fatalf("%d channels, %d defaults; want 5", n, len(want))
	}

	// Size query: out NULL.
	if count, st := testDisplayDefaults(h, 0, 0, nil, 0, false); st != statusOK || count != int32(n) {
		t.Errorf("size query: count %d, status %d", count, st)
	}

	// Too small: WR_ERR_BUFFER with the count, nothing written.
	d := newTestDisplays(n, 0)
	defer d.free()
	if count, st := testDisplayDefaults(h, 0, 0, d, int32(n-1), false); st != errBuffer || count != int32(n) {
		t.Errorf("cap %d: count %d, status %d; want %d, WR_ERR_BUFFER", n-1, count, st, n)
	}
	for i := 0; i < n; i++ {
		if !allBytes(d.raw(i)[4:], 0xAB) {
			t.Errorf("cap too small: element %d written", i)
		}
	}

	// Values: the core's, with struct_size kept.
	if count, st := testDisplayDefaults(h, 0, 0, d, int32(n), false); st != statusOK || count != int32(n) {
		t.Fatalf("read: count %d, status %d", count, st)
	}
	for i := 0; i < n; i++ {
		if got := d.get(i); got != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got, want[i])
		}
		if d.size(i) != uint32(testSizeofChannelDisplay()) {
			t.Errorf("entry %d struct_size changed to %d", i, d.size(i))
		}
	}

	// Extra room: elements past the count are left alone.
	big := newTestDisplays(n+2, 0)
	defer big.free()
	if count, st := testDisplayDefaults(h, 0, 0, big, int32(n+2), false); st != statusOK || count != int32(n) {
		t.Errorf("cap %d: count %d, status %d", n+2, count, st)
	}
	for i := n; i < n+2; i++ {
		if !allBytes(big.raw(i)[4:], 0xAB) {
			t.Errorf("element %d past the count written", i)
		}
	}

	// A newer caller's larger struct: stepped by its size, tail zeroed.
	newer := newTestDisplays(n, testSizeofChannelDisplay()+16)
	defer newer.free()
	if _, st := testDisplayDefaults(h, 0, 0, newer, int32(n), false); st != statusOK {
		t.Fatalf("larger struct_size: status %d", st)
	}
	for i := 0; i < n; i++ {
		if got := newer.get(i); got != want[i] {
			t.Errorf("larger struct: entry %d = %+v, want %+v", i, got, want[i])
		}
		if !allBytes(newer.tail(i), 0) || newer.size(i) != uint32(newer.stride) {
			t.Errorf("larger struct: entry %d tail %x, struct_size %d", i, newer.tail(i), newer.size(i))
		}
	}

	// Bad struct_size: below the 2.1 size, or not the same in every element.
	small := newTestDisplays(n, 0)
	defer small.free()
	small.setSize(0, 8)
	if _, st := testDisplayDefaults(h, 0, 0, small, int32(n), false); st != errArg {
		t.Errorf("struct_size 8: status %d, want WR_ERR_ARG", st)
	}
	mixed := newTestDisplays(n, 0)
	defer mixed.free()
	mixed.setSize(3, uint32(testSizeofChannelDisplay())-8)
	if st, msg := lastError(func() int { _, st := testDisplayDefaults(h, 0, 0, mixed, int32(n), false); return st }); st != errArg || !strings.Contains(msg, "[3]") {
		t.Errorf("mixed struct_size: status %d %q, want WR_ERR_ARG naming element 3", st, msg)
	}
	if !allBytes(mixed.raw(0)[4:], 0xAB) {
		t.Error("mixed struct_size: element 0 written before the check")
	}

	// Arguments and ranges.
	if _, st := testDisplayDefaults(h, 0, 0, nil, 0, true); st != errArg {
		t.Errorf("NULL count: status %d", st)
	}
	if _, st := testDisplayDefaults(h, 0, 0, d, -1, false); st != errArg {
		t.Errorf("cap -1: status %d", st)
	}
	if _, st := testDisplayDefaults(h, 0, int32(len(pyr.FocalPlanes)), nil, 0, false); st != errRange {
		t.Errorf("z out of range: status %d", st)
	}
	if _, st := testDisplayDefaults(h, 0, -1, nil, 0, false); st != errRange {
		t.Errorf("z -1: status %d", st)
	}
	if _, st := testDisplayDefaults(h, int32(len(s.Pyramids())), 0, nil, 0, false); st != errRange {
		t.Errorf("pyramid out of range: status %d", st)
	}
	if _, st := testDisplayDefaults(h+1000, 0, 0, nil, 0, false); st != errHandle {
		t.Errorf("bogus handle: status %d", st)
	}
}

// Brightfield RGB has no display window: unsupported, size query too.
func TestDisplayDefaultsBrightfield(t *testing.T) {
	_, h := openSlide(t, brightfieldSample)
	d := newTestDisplays(1, 0)
	defer d.free()
	for _, out := range []*testDisplays{nil, d} {
		if count, st := testDisplayDefaults(h, 0, 0, out, 1, false); st != errUnsupported || count != -7 {
			t.Errorf("brightfield (out %v): count %d, status %d; want count untouched, WR_ERR_UNSUPPORTED", out != nil, count, st)
		}
	}
}

func TestRenderComposite(t *testing.T) {
	s, h := openSlide(t, lucaFixture)
	pyr := pyramid0(t, s)
	defaults, err := pyr.DisplayDefaults(0)
	if err != nil {
		t.Fatal(err)
	}
	n := len(defaults)
	sz := pyr.Size()
	src := wsireader.Region{Origin: wsireader.Point{X: sz.W / 4, Y: sz.H / 5}, Size: wsireader.Size{W: sz.W / 2, H: sz.H / 2}}
	out := wsireader.Size{W: 161, H: 117}
	need := tightSize(out.W, out.H, 3)

	load := func(entries []wsireader.ChannelDisplay, stride uintptr) *testDisplays {
		d := newTestDisplays(len(entries), stride)
		for i, e := range entries {
			d.set(i, e)
		}
		t.Cleanup(d.free)
		return d
	}
	custom := []wsireader.ChannelDisplay{
		{Channel: 2, Color: wsireader.RGB{R: 255, G: 128}, Start: 10, End: 90, Visible: true},
		{Channel: 0, Color: wsireader.RGB{B: 200}, Start: 30, End: 30, Visible: true},       // empty window
		{Channel: 1, Color: wsireader.RGB{G: 255}, Start: math.NaN(), Visible: false},       // invisible: not checked
		{Channel: 2, Color: wsireader.RGB{G: 40, B: 40}, Start: 0, End: 255, Visible: true}, // repeated channel
	}
	for _, c := range []struct {
		name    string
		entries []wsireader.ChannelDisplay
	}{{"defaults", defaults}, {"custom", custom}} {
		for mode, code := range combineCodes {
			want, err := pyr.RenderComposite(0, src, out, c.entries, mode)
			if err != nil {
				t.Fatalf("%s %v: core: %v", c.name, mode, err)
			}
			d := load(c.entries, 0)
			q := testRenderComposite(h, 0, 0, src, out, d, int32(len(c.entries)), code, -1, 0)
			if q.status != statusOK || q.width != out.W || q.height != out.H || q.stride != 3*out.W ||
				q.samples != 3 || q.bits != 8 || q.colorManaged {
				t.Errorf("%s %v size query: %+v", c.name, mode, q)
			}
			r := testRenderComposite(h, 0, 0, src, out, d, int32(len(c.entries)), code, need, 0)
			if r.status != statusOK || !bytes.Equal(r.rows(), pixRows(want)) {
				t.Errorf("%s %v: status %d, pixels differ from Pyramid.RenderComposite", c.name, mode, r.status)
			}
			// A newer caller's larger struct reads the same.
			nd := load(c.entries, testSizeofChannelDisplay()+24)
			if r2 := testRenderComposite(h, 0, 0, src, out, nd, int32(len(c.entries)), code, need, 0); r2.status != statusOK || !bytes.Equal(r2.rows(), pixRows(want)) {
				t.Errorf("%s %v, larger struct_size: status %d, pixels differ", c.name, mode, r2.status)
			}
		}
	}

	d := load(defaults, 0)
	add := combineCodes[wsireader.CombineAdd]

	// Capacity and stride, as for wr_read_region_scaled.
	if r := testRenderComposite(h, 0, 0, src, out, d, int32(n), add, need-1, 0); r.status != errBuffer || r.width != out.W {
		t.Errorf("capacity short by 1: status %d, width %d", r.status, r.width)
	}
	stride := 3*out.W + 13
	withStride := testRenderComposite(h, 0, 0, src, out, d, int32(n), add, stride*(out.H-1)+3*out.W, stride)
	tight := testRenderComposite(h, 0, 0, src, out, d, int32(n), add, need, 0)
	if withStride.status != statusOK || withStride.stride != stride || !bytes.Equal(withStride.rows(), tight.rows()) {
		t.Errorf("caller stride: status %d, stride %d, rows equal %v", withStride.status, withStride.stride,
			bytes.Equal(withStride.rows(), tight.rows()))
	}

	// No entries, or none visible: black.
	if r := testRenderComposite(h, 0, 0, src, out, nil, 0, add, need, 0); r.status != statusOK || !allBytes(r.rows(), 0) {
		t.Errorf("n = 0: status %d, not black", r.status)
	}

	// Errors, the same for a size query (capacity -1) and a render.
	nan := []wsireader.ChannelDisplay{{Channel: 0, Start: math.Inf(1), End: 10, Visible: true}}
	mixed := load(defaults, 0)
	mixed.setSize(1, 24)
	small := load(defaults, 0)
	small.setSize(0, 16)
	for _, c := range []struct {
		name          string
		pyr, z        int32
		src           wsireader.Region
		out           wsireader.Size
		d             *testDisplays
		n, mode       int32
		want          int
		msgContaining string
	}{
		{"mode 2", 0, 0, src, out, d, int32(n), 2, errArg, "mode"},
		{"mode -1", 0, 0, src, out, d, int32(n), -1, errArg, "mode"},
		{"z 1", 0, 1, src, out, d, int32(n), add, errRange, ""},
		{"z -1", 0, -1, src, out, d, int32(n), add, errRange, ""},
		{"pyramid OOR", int32(len(s.Pyramids())), 0, src, out, d, int32(n), add, errRange, ""},
		{"channel 5", 0, 0, src, out, load([]wsireader.ChannelDisplay{{Channel: 5, Visible: true, End: 1}}, 0), 1, add, errRange, "channel 5"},
		{"invisible channel -1", 0, 0, src, out, load([]wsireader.ChannelDisplay{{Channel: -1}}, 0), 1, add, errRange, "channel -1"},
		{"struct_size below 2.1", 0, 0, src, out, small, int32(n), add, errArg, "API 2.1"},
		{"struct_size mixed", 0, 0, src, out, mixed, int32(n), add, errArg, "[1]"},
		{"infinite window", 0, 0, src, out, load(nan, 0), 1, add, errArg, "finite"},
		{"n -1", 0, 0, src, out, d, -1, add, errArg, ""},
		{"d NULL", 0, 0, src, out, nil, 1, add, errArg, "NULL"},
		{"w 0", 0, 0, wsireader.Region{Size: wsireader.Size{W: 0, H: 10}}, out, d, int32(n), add, errArg, ""},
		{"out_h 0", 0, 0, src, wsireader.Size{W: 10}, d, int32(n), add, errArg, ""},
	} {
		for _, capacity := range []int{-1, need} {
			st, msg := lastError(func() int {
				return testRenderComposite(h, c.pyr, c.z, c.src, c.out, c.d, c.n, c.mode, capacity, 0).status
			})
			if st != c.want || !strings.Contains(msg, c.msgContaining) {
				t.Errorf("%s (capacity %d): status %d %q, want %d containing %q", c.name, capacity, st, msg, c.want, c.msgContaining)
			}
		}
	}
}

// A brightfield plane is RGB, not a channel to composite.
func TestRenderCompositeBrightfield(t *testing.T) {
	s, h := openSlide(t, brightfieldSample)
	sz := pyramid0(t, s).Size()
	src := wsireader.Region{Size: sz}
	out := wsireader.Size{W: 64, H: 48}
	d := newTestDisplays(1, 0)
	defer d.free()
	d.set(0, wsireader.ChannelDisplay{Channel: 0, Color: wsireader.RGB{R: 255}, End: 255, Visible: true})
	for _, capacity := range []int{-1, 64 * 48 * 3} {
		if r := testRenderComposite(h, 0, 0, src, out, d, 1, 0, capacity, 0); r.status != errUnsupported {
			t.Errorf("brightfield channel (capacity %d): status %d, want WR_ERR_UNSUPPORTED", capacity, r.status)
		}
	}
	if r := testRenderComposite(h, 0, 0, src, out, nil, 0, 0, 64*48*3, 0); r.status != statusOK || !allBytes(r.rows(), 0) {
		t.Errorf("brightfield, no entries: status %d, not black", r.status)
	}
}

// wr_thumbnail of a fluorescence slide is the RGB8 composite (it used to
// default to the default plane's Gray8, which the composite refuses).
func TestThumbnailChannels(t *testing.T) {
	s, h := openSlide(t, lucaFixture)
	bounds := wsireader.Size{W: 256, H: 256}
	want, err := s.RenderThumbnail(bounds)
	if err != nil {
		t.Fatal(err)
	}
	if want.Format != decoder.RGB8 {
		t.Fatalf("core thumbnail is %v", want.Format)
	}
	need := tightSize(want.Width, want.Height, 3)
	q := testThumbnail(h, 256, 256, nil, -1)
	if q.status != statusOK || q.samples != 3 || q.bits != 8 || q.width != want.Width || q.height != want.Height {
		t.Errorf("size query: %+v", q)
	}
	r := testThumbnail(h, 256, 256, nil, need)
	if r.status != statusOK || !bytes.Equal(r.rows(), pixRows(want)) {
		t.Errorf("native thumbnail: status %d, pixels differ from Slide.RenderThumbnail", r.status)
	}
	// WR_DECODE_SRGB is a no-op on a composite.
	sr := testThumbnail(h, 256, 256, &testOpts{flags: decodeSRGB}, need)
	if sr.status != statusOK || sr.colorManaged || !bytes.Equal(sr.rows(), pixRows(want)) {
		t.Errorf("srgb thumbnail: status %d, color_managed %v", sr.status, sr.colorManaged)
	}
	rgba, err := s.RenderThumbnail(bounds, wsireader.WithFormat(decoder.RGBA8))
	if err != nil {
		t.Fatal(err)
	}
	if r := testThumbnail(h, 256, 256, &testOpts{samples: 4, bits: 8}, tightSize(want.Width, want.Height, 4)); r.status != statusOK || !bytes.Equal(r.rows(), pixRows(rgba)) {
		t.Errorf("rgba thumbnail: status %d, pixels differ", r.status)
	}
	for _, capacity := range []int{-1, need} {
		if r := testThumbnail(h, 256, 256, &testOpts{samples: 1, bits: 8}, capacity); r.status != errUnsupported {
			t.Errorf("gray8 thumbnail (capacity %d): status %d, want WR_ERR_UNSUPPORTED", capacity, r.status)
		}
	}
}

// Brightfield thumbnails are unchanged: RGB8, the core's render.
func TestThumbnailBrightfield(t *testing.T) {
	s, h := openSlide(t, brightfieldSample)
	bounds := wsireader.Size{W: 200, H: 0}
	want, err := s.RenderThumbnail(bounds)
	if err != nil {
		t.Fatal(err)
	}
	r := testThumbnail(h, 200, 0, nil, tightSize(want.Width, want.Height, 3))
	if r.status != statusOK || r.samples != 3 || !bytes.Equal(r.rows(), pixRows(want)) {
		t.Errorf("brightfield thumbnail: status %d, samples %d, pixels equal %v", r.status, r.samples,
			r.status == statusOK && bytes.Equal(r.rows(), pixRows(want)))
	}
	if len(s.ICCProfile()) > 0 && s.CheckSRGB() == nil {
		conv, err := s.RenderThumbnail(bounds, wsireader.WithSRGB())
		if err != nil {
			t.Fatal(err)
		}
		r := testThumbnail(h, 200, 0, &testOpts{flags: decodeSRGB}, tightSize(want.Width, want.Height, 3))
		if r.status != statusOK || !r.colorManaged || !bytes.Equal(r.rows(), pixRows(conv)) {
			t.Errorf("brightfield srgb thumbnail: status %d, color_managed %v", r.status, r.colorManaged)
		}
	}
}

// Channel planes read as Gray8 (1 sample) natively, and as RGB8 / RGBA8
// with the gray value replicated.
func TestGrayReads(t *testing.T) {
	s, h := openSlide(t, lucaFixture)
	pyr := pyramid0(t, s)
	plane, err := pyr.Plane(1, 0)
	if err != nil {
		t.Fatal(err)
	}
	ph, st := testPlaneGet(h, 0, 1, 0)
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
		want, err := lv.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: int(x), Y: int(y)}, Size: wsireader.Size{W: w, H: ht}})
		if err != nil {
			t.Fatal(err)
		}
		gray := pixRows(want)
		q := testReadRegion(lh, x, y, int32(w), int32(ht), nil, -1)
		if q.status != statusOK || q.samples != 1 || q.bits != 8 || q.stride != w || q.width != w || q.height != ht {
			t.Errorf("L%d size query: %+v", level, q)
		}
		r := testReadRegion(lh, x, y, int32(w), int32(ht), nil, w*ht)
		if r.status != statusOK || !bytes.Equal(r.rows(), gray) {
			t.Errorf("L%d gray region: status %d, pixels differ from Level.ReadRegion", level, r.status)
		}
		if gray[len(gray)-1] != 0 {
			t.Errorf("L%d: out-of-image pixel %d, want 0", level, gray[len(gray)-1])
		}
		for _, samples := range []int32{3, 4} {
			wide := testReadRegion(lh, x, y, int32(w), int32(ht), &testOpts{samples: samples, bits: 8}, w*ht*int(samples))
			if wide.status != statusOK || wide.samples != int(samples) || wide.stride != w*int(samples) {
				t.Errorf("L%d %d-sample read: %+v", level, samples, wide.status)
				continue
			}
			for i, g := range gray {
				p := wide.data[i*int(samples) : (i+1)*int(samples)]
				if p[0] != g || p[1] != g || p[2] != g || (samples == 4 && p[3] != 0xFF) {
					t.Errorf("L%d %d-sample pixel %d = %v, gray %d", level, samples, i, p, g)
					break
				}
			}
		}
	}

	lh, _ := testLevelGet(ph, 0)
	if r := testReadRegion(lh, 0, 0, 16, 16, &testOpts{samples: 1, bits: 16}, -1); r.status != errUnsupported {
		t.Errorf("Gray16 of a Gray8 plane: status %d, want WR_ERR_UNSUPPORTED", r.status)
	}

	// WR_DECODE_SRGB: a no-op on a gray plane, widened or not.
	want, err := plane.Levels[0].ReadRegion(wsireader.Region{Size: wsireader.Size{W: 32, H: 32}}, wsireader.WithFormat(decoder.RGB8))
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range []*testOpts{{flags: decodeSRGB}, {samples: 3, bits: 8, flags: decodeSRGB}} {
		r := testReadRegion(lh, 0, 0, 32, 32, o, 32*32*3)
		if r.status != statusOK || r.colorManaged {
			t.Errorf("srgb %+v: status %d, color_managed %v", *o, r.status, r.colorManaged)
		}
		if o.samples == 3 && !bytes.Equal(r.rows(), pixRows(want)) {
			t.Error("srgb RGB8 read of a gray plane changed the pixels")
		}
	}

	// Decoded tile and scaled read.
	tile, err := plane.Levels[0].DecodedTile(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if r := testTileDecoded(lh, 0, 0, nil, tile.Width*tile.Height); r.status != statusOK || r.samples != 1 || !bytes.Equal(r.rows(), pixRows(tile)) {
		t.Errorf("gray tile: status %d, samples %d", r.status, r.samples)
	}
	sz := pyr.Size()
	src := wsireader.Region{Size: sz}
	out := wsireader.Size{W: 97, H: 71}
	scaled, err := plane.ReadRegionScaled(src, out)
	if err != nil {
		t.Fatal(err)
	}
	if r := testReadRegionScaled(ph, src, out, nil, out.W*out.H); r.status != statusOK || r.samples != 1 || !bytes.Equal(r.rows(), pixRows(scaled)) {
		t.Errorf("gray scaled: status %d, samples %d", r.status, r.samples)
	}
}
