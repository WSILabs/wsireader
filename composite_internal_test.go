package wsireader

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/fastpath"
	"github.com/wsilabs/wsireader/resample"
)

// chanReader is a fake slideReader with one pyramid of channel planes:
// planes[i] = (c, z) is the plane with image id i, and every plane has the
// levels in sizes (finest first) as uncompressed tiles of tile×tile pixels
// whose samples are pix(c, z, level, x, y) (replicated for a 3-sample
// channel). A channel with BitsStored > 8 is 16-bit: its samples are
// pix16(c, z, level, x, y), little-endian. Tile padding past a level holds
// 0xEE (0xEEEE), which no read may show. Raw tile reads are counted.
type chanReader struct {
	knownPixelReader
	channels []Channel
	focal    int      // focal planes; 0 means 1
	planes   [][2]int // (c, z) per image id; nil means one per channel at z 0
	sizes    []Size
	tile     int
	pix      func(c, z, level, x, y int) byte
	pix16    func(c, z, level, x, y int) uint16
	icc      []byte
	reads    atomic.Int64
}

func (r *chanReader) planeList() [][2]int {
	if r.planes != nil {
		return r.planes
	}
	out := make([][2]int, len(r.channels))
	for c := range out {
		out[c] = [2]int{c, 0}
	}
	return out
}

func (r *chanReader) level(i int) Level {
	sz := r.sizes[i]
	return Level{
		Index: i, Size: sz, TileSize: Size{W: r.tile, H: r.tile},
		Grid:       Size{W: (sz.W + r.tile - 1) / r.tile, H: (sz.H + r.tile - 1) / r.tile},
		Downsample: float64(r.sizes[0].W) / float64(sz.W), Compression: CompressionNone,
	}
}

func (r *chanReader) Pyramids() []Pyramid {
	pl := r.planeList()
	planes := make([]Plane, len(pl))
	for i, cz := range pl {
		lv := make([]Level, len(r.sizes))
		for j := range lv {
			lv[j] = r.level(j)
		}
		planes[i] = Plane{C: cz[0], Z: cz[1], Levels: lv}
	}
	focal := make([]FocalPlane, max(r.focal, 1))
	return []Pyramid{{Channels: r.channels, FocalPlanes: focal, Planes: planes}}
}

func (r *chanReader) Level(image, level int) (Level, error) {
	if image < 0 || image >= len(r.planeList()) || level < 0 || level >= len(r.sizes) {
		return Level{}, ErrLevelOutOfRange
	}
	return r.level(level), nil
}

func (r *chanReader) ICCProfile() []byte { return r.icc }

func (r *chanReader) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	r.reads.Add(1)
	cz := r.planeList()[image]
	spp := r.channels[cz[0]].Samples
	sz := r.sizes[level]
	if r.channels[cz[0]].BitsStored > 8 {
		b := make([]byte, 0, 2*r.tile*r.tile*spp)
		for y := 0; y < r.tile; y++ {
			for x := 0; x < r.tile; x++ {
				X, Y := tx*r.tile+x, ty*r.tile+y
				v := uint16(0xEEEE)
				if X < sz.W && Y < sz.H {
					v = r.pix16(cz[0], cz[1], level, X, Y)
				}
				for k := 0; k < spp; k++ {
					b = binary.LittleEndian.AppendUint16(b, v)
				}
			}
		}
		return b, nil
	}
	b := make([]byte, 0, r.tile*r.tile*spp)
	for y := 0; y < r.tile; y++ {
		for x := 0; x < r.tile; x++ {
			X, Y := tx*r.tile+x, ty*r.tile+y
			v := byte(0xEE)
			if X < sz.W && Y < sz.H {
				v = r.pix(cz[0], cz[1], level, X, Y)
			}
			for k := 0; k < spp; k++ {
				b = append(b, v)
			}
		}
	}
	return b, nil
}

// ImageDecodedTile declines the fast path, so reads decode the raw tiles.
func (r *chanReader) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	return nil, fastpath.ErrUnsupported
}

func grayChannels(n int) []Channel {
	ch := make([]Channel, n)
	for i := range ch {
		ch[i] = Channel{Name: fmt.Sprintf("C%d", i), Samples: 1, BitsStored: 8, Component: -1}
	}
	return ch
}

func openChannels(t *testing.T, r *chanReader) (*Slide, *Pyramid) {
	t.Helper()
	s, err := newSlide(r, 0, 64<<20)
	if err != nil {
		t.Fatalf("newSlide: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	pyr, err := s.Pyramid(0)
	if err != nil {
		t.Fatal(err)
	}
	return s, pyr
}

// mathValues are the samples of the three channels of mathReader, pixel
// i = y*4 + x of a 4×2 image.
var mathValues = [3][8]byte{
	{0, 50, 100, 150, 200, 250, 255, 128},
	{255, 200, 150, 100, 50, 0, 255, 64},
	{0, 99, 100, 101, 255, 10, 100, 200},
}

func mathReader() *chanReader {
	return &chanReader{
		channels: grayChannels(3), sizes: []Size{{W: 4, H: 2}}, tile: 4,
		pix: func(c, z, level, x, y int) byte { return mathValues[c][y*4+x] },
	}
}

// refComposite is the composite math written out per pixel, without
// lookup tables: planes[c] holds channel c's Gray8 or Gray16 samples.
func refComposite[T byte | uint16](planes map[int][]T, n int, d []ChannelDisplay, mode Combine) []byte {
	out := make([]byte, 3*n)
	for i := 0; i < n; i++ {
		var acc [3]float64
		for _, e := range d {
			if !e.Visible {
				continue
			}
			x := float64(planes[e.Channel][i])
			var v float64
			if e.End <= e.Start {
				if x >= e.End {
					v = 1
				}
			} else {
				v = math.Min(math.Max((x-e.Start)/(e.End-e.Start), 0), 1)
			}
			col := [3]float64{float64(e.Color.R), float64(e.Color.G), float64(e.Color.B)}
			for k := range acc {
				c := float64(v * col[k]) // rounded: no fused multiply-add
				if mode == CombineAdd {
					acc[k] += c
				} else {
					acc[k] = math.Max(acc[k], c)
				}
			}
		}
		for k := range acc {
			out[3*i+k] = byte(math.Min(255, math.Floor(acc[k]+0.5)))
		}
	}
	return out
}

func rgbPixels(px ...[3]byte) []byte {
	var out []byte
	for _, p := range px {
		out = append(out, p[:]...)
	}
	return out
}

// TestRenderCompositeMath: exact pixels, hand-computed from the math in
// RenderComposite's doc.
func TestRenderCompositeMath(t *testing.T) {
	_, pyr := openChannels(t, mathReader())
	src, out := Region{Size: Size{W: 4, H: 2}}, Size{W: 4, H: 2}

	// A: blue through [50, 250]: v = 0, 0, .25, .5, .75, 1, 1 (clamped), .39.
	A := ChannelDisplay{Channel: 0, Color: RGB{0, 0, 255}, Start: 50, End: 250, Visible: true}
	// B: orange through [0, 255]: v = x/255.
	B := ChannelDisplay{Channel: 1, Color: RGB{255, 128, 0}, Start: 0, End: 255, Visible: true}
	// C: an inverted window (End < Start): v = 1 where x ≥ End (100), else 0.
	C := ChannelDisplay{Channel: 2, Color: RGB{0, 100, 0}, Start: 120, End: 100, Visible: true}
	// R: channel 1 again, red; with B it adds past 255.
	R := ChannelDisplay{Channel: 1, Color: RGB{255, 0, 0}, Start: 0, End: 255, Visible: true}
	hidden := B
	hidden.Visible = false

	cases := []struct {
		name string
		d    []ChannelDisplay
		mode Combine
		want []byte
	}{
		{"add", []ChannelDisplay{A, B, C}, CombineAdd, rgbPixels(
			// i2: (0,0,63.75)+(150,75.29,0)+(0,100,0); i7: (0,0,99.45)+(64,32.13,0)+(0,100,0)
			[3]byte{255, 128, 0}, [3]byte{200, 100, 0}, [3]byte{150, 175, 64}, [3]byte{100, 150, 128},
			[3]byte{50, 125, 191}, [3]byte{0, 0, 255}, [3]byte{255, 228, 255}, [3]byte{64, 132, 99})},
		{"max", []ChannelDisplay{A, B, C}, CombineMax, rgbPixels(
			[3]byte{255, 128, 0}, [3]byte{200, 100, 0}, [3]byte{150, 100, 64}, [3]byte{100, 100, 128},
			[3]byte{50, 100, 191}, [3]byte{0, 0, 255}, [3]byte{255, 128, 255}, [3]byte{64, 100, 99})},
		{"add out of order", []ChannelDisplay{C, A, B}, CombineAdd, rgbPixels(
			[3]byte{255, 128, 0}, [3]byte{200, 100, 0}, [3]byte{150, 175, 64}, [3]byte{100, 150, 128},
			[3]byte{50, 125, 191}, [3]byte{0, 0, 255}, [3]byte{255, 228, 255}, [3]byte{64, 132, 99})},
		{"max out of order", []ChannelDisplay{B, C, A}, CombineMax, rgbPixels(
			[3]byte{255, 128, 0}, [3]byte{200, 100, 0}, [3]byte{150, 100, 64}, [3]byte{100, 100, 128},
			[3]byte{50, 100, 191}, [3]byte{0, 0, 255}, [3]byte{255, 128, 255}, [3]byte{64, 100, 99})},
		{"invisible entry", []ChannelDisplay{A, hidden, C}, CombineAdd, rgbPixels(
			[3]byte{0, 0, 0}, [3]byte{0, 0, 0}, [3]byte{0, 100, 64}, [3]byte{0, 100, 128},
			[3]byte{0, 100, 191}, [3]byte{0, 0, 255}, [3]byte{0, 100, 255}, [3]byte{0, 100, 99})},
		// Channel 1 twice: red adds past 255 and saturates (i0: 255+255).
		{"add saturates", []ChannelDisplay{B, R}, CombineAdd, rgbPixels(
			[3]byte{255, 128, 0}, [3]byte{255, 100, 0}, [3]byte{255, 75, 0}, [3]byte{200, 50, 0},
			[3]byte{100, 25, 0}, [3]byte{0, 0, 0}, [3]byte{255, 128, 0}, [3]byte{128, 32, 0})},
		// The same entry twice adds before rounding: G at i1 is
		// 2 × 100.39 = 200.78 → 201, not 2 × 100.
		{"same entry twice", []ChannelDisplay{B, B}, CombineAdd, rgbPixels(
			[3]byte{255, 255, 0}, [3]byte{255, 201, 0}, [3]byte{255, 151, 0}, [3]byte{200, 100, 0},
			[3]byte{100, 50, 0}, [3]byte{0, 0, 0}, [3]byte{255, 255, 0}, [3]byte{128, 64, 0})},
		{"max same channel twice", []ChannelDisplay{B, R}, CombineMax, rgbPixels(
			[3]byte{255, 128, 0}, [3]byte{200, 100, 0}, [3]byte{150, 75, 0}, [3]byte{100, 50, 0},
			[3]byte{50, 25, 0}, [3]byte{0, 0, 0}, [3]byte{255, 128, 0}, [3]byte{64, 32, 0})},
		{"empty", nil, CombineAdd, make([]byte, 24)},
		{"all invisible", []ChannelDisplay{hidden}, CombineMax, make([]byte, 24)},
	}
	planes := map[int][]byte{0: mathValues[0][:], 1: mathValues[1][:], 2: mathValues[2][:]}
	for _, c := range cases {
		img, err := pyr.RenderComposite(0, src, out, c.d, c.mode)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if img.Format != decoder.RGB8 || img.Width != 4 || img.Height != 2 || img.Stride != 12 {
			t.Fatalf("%s: got %v %dx%d stride %d, want RGB8 4x2", c.name, img.Format, img.Width, img.Height, img.Stride)
		}
		if !bytes.Equal(img.Pix, c.want) {
			t.Errorf("%s:\n got  %v\n want %v", c.name, img.Pix, c.want)
		}
		if ref := refComposite(planes, 8, c.d, c.mode); !bytes.Equal(ref, c.want) {
			t.Errorf("%s: reference math disagrees with the hand-computed values:\n ref  %v\n want %v", c.name, ref, c.want)
		}
	}
}

// TestRenderCompositeMatchesReference: random windows (fractional,
// inverted, empty), colors, visibility and repeated channels over random
// samples, at identity and resampled sizes: the lookup tables give exactly
// the per-pixel formula over each channel's ReadRegionScaled.
func TestRenderCompositeMatchesReference(t *testing.T) {
	const w, h = 37, 23
	rng := rand.New(rand.NewSource(42))
	vals := make([][]byte, 4)
	for c := range vals {
		vals[c] = make([]byte, w*h)
		rng.Read(vals[c])
	}
	r := &chanReader{
		channels: grayChannels(4), sizes: []Size{{W: w, H: h}}, tile: 16,
		pix: func(c, z, level, x, y int) byte { return vals[c][y*w+x] },
	}
	_, pyr := openChannels(t, r)
	for _, out := range []Size{{W: w, H: h}, {W: 17, H: 9}} {
		src := Region{Size: Size{W: w, H: h}}
		planes := map[int][]byte{}
		for c := range vals {
			pl, _ := pyr.Plane(c, 0)
			img, err := pl.ReadRegionScaled(src, out)
			if err != nil || img.Format != decoder.Gray8 {
				t.Fatalf("channel %d read: %v, %v", c, img, err)
			}
			planes[c] = img.Pix
		}
		for trial := 0; trial < 200; trial++ {
			d := make([]ChannelDisplay, rng.Intn(6))
			for i := range d {
				e := ChannelDisplay{
					Channel: rng.Intn(4),
					Color:   RGB{byte(rng.Intn(256)), byte(rng.Intn(256)), byte(rng.Intn(256))},
					Start:   rng.Float64()*300 - 20,
					End:     rng.Float64()*300 - 20,
					Visible: rng.Intn(5) > 0,
				}
				switch rng.Intn(4) {
				case 0:
					e.End = e.Start // empty window
				case 1:
					e.Start, e.End = math.Round(e.Start), math.Round(e.End)
				}
				d[i] = e
			}
			for _, mode := range []Combine{CombineAdd, CombineMax} {
				img, err := pyr.RenderComposite(0, src, out, d, mode)
				if err != nil {
					t.Fatalf("out %v trial %d %v: %v", out, trial, mode, err)
				}
				if want := refComposite(planes, out.W*out.H, d, mode); !bytes.Equal(img.Pix, want) {
					t.Fatalf("out %v trial %d %v: differs from the reference (d = %+v)", out, trial, mode, d)
				}
			}
		}
	}
}

// TestRenderCompositeErrors: the documented failures.
func TestRenderCompositeErrors(t *testing.T) {
	_, pyr := openChannels(t, mathReader())
	src, out := Region{Size: Size{W: 4, H: 2}}, Size{W: 4, H: 2}
	ok := ChannelDisplay{Channel: 0, Color: RGB{255, 255, 255}, Start: 0, End: 255, Visible: true}

	for _, z := range []int{-1, 1} {
		if _, err := pyr.RenderComposite(z, src, out, []ChannelDisplay{ok}, CombineAdd); !errors.Is(err, ErrPlaneOutOfRange) {
			t.Errorf("z=%d: err = %v, want ErrPlaneOutOfRange", z, err)
		}
		if _, err := pyr.DisplayDefaults(z); !errors.Is(err, ErrPlaneOutOfRange) {
			t.Errorf("DisplayDefaults(z=%d): err = %v, want ErrPlaneOutOfRange", z, err)
		}
	}
	for _, c := range []int{-1, 3} {
		for _, vis := range []bool{true, false} {
			e := ok
			e.Channel, e.Visible = c, vis
			if _, err := pyr.RenderComposite(0, src, out, []ChannelDisplay{ok, e}, CombineAdd); !errors.Is(err, ErrPlaneOutOfRange) {
				t.Errorf("channel %d visible %v: err = %v, want ErrPlaneOutOfRange", c, vis, err)
			}
		}
	}
	for _, mode := range []Combine{-1, 2} {
		_, err := pyr.RenderComposite(0, src, out, []ChannelDisplay{ok}, mode)
		if err == nil || errors.Is(err, ErrPlaneOutOfRange) {
			t.Errorf("mode %v: err = %v, want an argument error", mode, err)
		}
	}
	for _, bad := range []Region{{Size: Size{W: 0, H: 2}}, {Size: Size{W: 4, H: -1}}} {
		if _, err := pyr.RenderComposite(0, bad, out, nil, CombineAdd); !errors.Is(err, ErrRegionEmpty) {
			t.Errorf("src %v: err = %v, want ErrRegionEmpty", bad, err)
		}
	}
	for _, bad := range []Size{{W: 0, H: 2}, {W: 4, H: -3}} {
		if _, err := pyr.RenderComposite(0, src, bad, nil, CombineAdd); err == nil {
			t.Errorf("out %v: no error", bad)
		}
	}
	for _, bad := range [][2]float64{{math.NaN(), 10}, {0, math.Inf(1)}, {math.Inf(-1), 0}} {
		e := ok
		e.Start, e.End = bad[0], bad[1]
		if _, err := pyr.RenderComposite(0, src, out, []ChannelDisplay{e}, CombineAdd); err == nil {
			t.Errorf("window %v: no error", bad)
		}
		e.Visible = false // an invisible entry's window isn't used
		if _, err := pyr.RenderComposite(0, src, out, []ChannelDisplay{e}, CombineAdd); err != nil {
			t.Errorf("invisible window %v: %v", bad, err)
		}
	}

	// An RGB channel has no display window.
	_, rgb := openChannels(t, &chanReader{
		channels: []Channel{{Samples: 3, BitsStored: 8, Component: -1}}, sizes: []Size{{W: 4, H: 2}}, tile: 4,
		pix: func(c, z, level, x, y int) byte { return 9 },
	})
	if _, err := rgb.RenderComposite(0, src, out, []ChannelDisplay{ok}, CombineAdd); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("RGB channel: err = %v, want ErrUnsupportedPixelFormat", err)
	}
	if _, err := rgb.DisplayDefaults(0); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("RGB DisplayDefaults: err = %v, want ErrUnsupportedPixelFormat", err)
	}
	// Nor does a 16-bit RGB channel.
	_, wide := openChannels(t, &chanReader{
		channels: []Channel{{Samples: 3, BitsStored: 16, Component: -1}}, sizes: []Size{{W: 4, H: 2}}, tile: 4,
		pix16: func(c, z, level, x, y int) uint16 { return 9 },
	})
	if _, err := wide.RenderComposite(0, src, out, []ChannelDisplay{ok}, CombineAdd); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("RGB16 channel: err = %v, want ErrUnsupportedPixelFormat", err)
	}
	if _, err := wide.DisplayDefaults(0); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("RGB16 DisplayDefaults: err = %v, want ErrUnsupportedPixelFormat", err)
	}

	// A channel with no plane at z (channel 1 is stored at z 0 only).
	_, zs := openChannels(t, &chanReader{
		channels: grayChannels(2), focal: 2, planes: [][2]int{{0, 0}, {0, 1}, {1, 0}},
		sizes: []Size{{W: 4, H: 2}}, tile: 4,
		pix: func(c, z, level, x, y int) byte { return byte(10*c + z) },
	})
	e := ok
	e.Channel = 1
	if _, err := zs.RenderComposite(1, src, out, []ChannelDisplay{ok, e}, CombineAdd); !errors.Is(err, ErrPlaneOutOfRange) {
		t.Errorf("channel without a plane at z: err = %v, want ErrPlaneOutOfRange", err)
	}
	if _, err := zs.DisplayDefaults(1); !errors.Is(err, ErrPlaneOutOfRange) {
		t.Errorf("DisplayDefaults, channel without a plane at z: err = %v, want ErrPlaneOutOfRange", err)
	}
	// z selects the planes: channel 0 at z 1 holds 1, at z 0 holds 0.
	for z, want := range []byte{0, 1} {
		img, err := zs.RenderComposite(z, src, out, []ChannelDisplay{ok}, CombineAdd)
		if err != nil || img.Pix[0] != want {
			t.Errorf("z=%d: %v, first sample %d, want %d", z, err, img.Pix[0], want)
		}
	}
}

func TestCombineString(t *testing.T) {
	for c, want := range map[Combine]string{CombineAdd: "add", CombineMax: "max", Combine(5): "Combine(5)"} {
		if got := c.String(); got != want {
			t.Errorf("Combine(%d).String() = %q, want %q", int(c), got, want)
		}
	}
}

// Level 1 (the coarsest, 50×40 = 2000 samples) of defaultsReader's
// channels; level 0 is all 255, so reading the wrong level shows.
const defW, defH = 50, 40

func defaultsValue(c, i int) byte {
	switch c % 4 {
	case 0: // every value 0..255, near uniform
		return byte(i % 256)
	case 1: // skewed: 0, 5, 1996 × 100, 200, 250
		switch i {
		case 0:
			return 0
		case 1:
			return 5
		case 1998:
			return 200
		case 1999:
			return 250
		}
		return 100
	case 2: // constant
		return 77
	}
	return byte((i * 7919) % 251) // scattered
}

func defaultsReader(channels []Channel) *chanReader {
	return &chanReader{
		channels: channels, sizes: []Size{{W: 2 * defW, H: 2 * defH}, {W: defW, H: defH}}, tile: 16,
		pix: func(c, z, level, x, y int) byte {
			if level == 0 {
				return 255
			}
			return defaultsValue(c, y*defW+x)
		},
	}
}

// sortedPercentile is nearest rank by sorting: the r-th smallest sample.
func sortedPercentile(vals []byte, r int) float64 {
	s := append([]byte(nil), vals...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return float64(s[r-1])
}

// TestDisplayDefaults: windows from the coarsest level's percentiles,
// colors from the file or the palette, cached per pyramid and z.
func TestDisplayDefaults(t *testing.T) {
	ch := grayChannels(9)
	ch[3].Color = &RGB{12, 34, 56}
	r := defaultsReader(ch)
	_, pyr := openChannels(t, r)
	d, err := pyr.DisplayDefaults(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(d) != 9 {
		t.Fatalf("%d entries, want 9", len(d))
	}
	// N = 2000: Start is the 2nd smallest sample (ceil(2000/1000)), End the
	// 1998th (ceil(999 × 2000 / 1000)).
	windows := map[int][2]float64{
		0: {0, 255}, // 0 and 255 occur 8 and 7 times
		1: {5, 100}, // the outliers 0, 200, 250 fall outside
		2: {77, 78}, // constant: End = Start + 1
	}
	palette := []RGB{{0, 0, 255}, {0, 255, 0}, {255, 0, 0}, {0, 255, 255}, {255, 0, 255}, {255, 255, 0}, {255, 255, 255}}
	for c, e := range d {
		vals := make([]byte, defW*defH)
		for i := range vals {
			vals[i] = defaultsValue(c, i)
		}
		start, end := sortedPercentile(vals, 2), sortedPercentile(vals, 1998)
		if end <= start {
			end = start + 1
		}
		if w, ok := windows[c%4]; ok && (w[0] != start || w[1] != end) {
			t.Fatalf("channel %d: the sorted reference gives [%v, %v], hand-computed [%v, %v]", c, start, end, w[0], w[1])
		}
		col := palette[c%len(palette)]
		if c == 3 {
			col = RGB{12, 34, 56} // the file's color
		}
		want := ChannelDisplay{Channel: c, Color: col, Start: start, End: end, Min: 0, Max: 255, Visible: true}
		if e != want {
			t.Errorf("channel %d: %+v, want %+v", c, e, want)
		}
	}

	// Cached: no more reads, and the caller's changes don't stick.
	n := r.reads.Load()
	d[1].End = 4000
	d2, err := pyr.DisplayDefaults(0)
	if err != nil {
		t.Fatal(err)
	}
	if r.reads.Load() != n {
		t.Errorf("second call read %d more tiles, want 0", r.reads.Load()-n)
	}
	if d2[1].End != 100 {
		t.Errorf("second call: End %v, want 100 (the caller's change leaked into the cache)", d2[1].End)
	}
}

// TestDisplayDefaultsBands: counting the coarsest level in bands of any
// size gives the same percentiles as reading it whole.
func TestDisplayDefaultsBands(t *testing.T) {
	_, pyr := openChannels(t, defaultsReader(grayChannels(4)))
	for c := 0; c < 4; c++ {
		pl, _ := pyr.Plane(c, 0)
		want, err := coarsestStats(pl, percentileBandBytes)
		if err != nil {
			t.Fatal(err)
		}
		for _, band := range []int{1, defW, 3 * defW * 16, defW * 17} {
			got, err := coarsestStats(pl, band)
			if err != nil || got != want {
				t.Errorf("channel %d band %d bytes: %+v, %v; want %+v", c, band, got, err, want)
			}
		}
	}
}

// TestDisplayDefaultsRanks: nearest rank on constructed histograms,
// against sorting.
func TestDisplayDefaultsRanks(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for _, n := range []int{1, 2, 999, 1000, 1001, 1999, 2000, 2001, 12345} {
		vals := make([]byte, n)
		for i := range vals {
			vals[i] = byte(rng.Intn(256) * rng.Intn(2)) // half zeros
		}
		var hist [256]int64
		for _, v := range vals {
			hist[v]++
		}
		total := int64(n)
		rlo := int(math.Ceil(float64(n) / 1000))
		rhi := int(math.Ceil(999 * float64(n) / 1000))
		if got, want := nearestRank(hist[:], (total+999)/1000), sortedPercentile(vals, rlo); float64(got) != want {
			t.Errorf("n=%d low: %d, want %v", n, got, want)
		}
		if got, want := nearestRank(hist[:], (999*total+999)/1000), sortedPercentile(vals, rhi); float64(got) != want {
			t.Errorf("n=%d high: %d, want %v", n, got, want)
		}
	}
}

// TestDisplayDefaultsConcurrent: concurrent first calls compute once and
// agree.
func TestDisplayDefaultsConcurrent(t *testing.T) {
	r := defaultsReader(grayChannels(5))
	_, pyr := openChannels(t, r)
	var wg sync.WaitGroup
	got := make([][]ChannelDisplay, 16)
	errs := make([]error, 16)
	for i := range got {
		wg.Go(func() { got[i], errs[i] = pyr.DisplayDefaults(0) })
	}
	wg.Wait()
	for i := range got {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		for c := range got[i] {
			if got[i][c] != got[0][c] {
				t.Errorf("call %d channel %d: %+v vs %+v", i, c, got[i][c], got[0][c])
			}
		}
	}
	// Each channel's coarsest level is 4×3 tiles, read once.
	if n := r.reads.Load(); n != 5*4*3 {
		t.Errorf("%d tile reads, want %d (one computation)", n, 5*4*3)
	}
}

// TestCompositeThumbnail: a pyramid of channels renders its composite with
// the default display, at the plane thumbnail's size.
func TestCompositeThumbnail(t *testing.T) {
	r := defaultsReader(grayChannels(3))
	r.icc = []byte("not an ICC profile")
	s, pyr := openChannels(t, r)
	bounds := Size{W: 25}
	size, err := pyr.ThumbnailSize(bounds)
	if err != nil || size != (Size{W: 25, H: 20}) {
		t.Fatalf("ThumbnailSize = %v, %v; want 25x20", size, err)
	}
	if ss, err := s.ThumbnailSize(bounds); err != nil || ss != size {
		t.Errorf("Slide.ThumbnailSize = %v, %v; want %v", ss, err, size)
	}
	d, err := pyr.DisplayDefaults(0)
	if err != nil {
		t.Fatal(err)
	}
	want, err := pyr.RenderComposite(0, Region{Size: Size{W: 2 * defW, H: 2 * defH}}, size, d, CombineAdd)
	if err != nil {
		t.Fatal(err)
	}
	for name, render := range map[string]func(...DecodeOption) (*decoder.Image, error){
		"Pyramid": func(o ...DecodeOption) (*decoder.Image, error) { return pyr.RenderThumbnail(bounds, o...) },
		"Slide":   func(o ...DecodeOption) (*decoder.Image, error) { return s.RenderThumbnail(bounds, o...) },
	} {
		img, err := render()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if img.Format != decoder.RGB8 || img.Width != size.W || img.Height != size.H || !bytes.Equal(img.Pix, want.Pix) {
			t.Errorf("%s: %v %dx%d, not the default composite", name, img.Format, img.Width, img.Height)
		}
		// WithSRGB is a no-op, even with a profile that can't be applied.
		img, err = render(WithSRGB(), WithFormat(decoder.RGB8))
		if err != nil || img.ColorManaged || !bytes.Equal(img.Pix, want.Pix) {
			t.Errorf("%s WithSRGB: %v, ColorManaged %v", name, err, img != nil && img.ColorManaged)
		}
		// RGBA8 is the composite with opaque alpha.
		img, err = render(WithFormat(decoder.RGBA8))
		if err != nil || img.Format != decoder.RGBA8 {
			t.Fatalf("%s RGBA8: %v, %v", name, img, err)
		}
		for i := 0; i < size.W*size.H; i++ {
			if !bytes.Equal(img.Pix[4*i:4*i+3], want.Pix[3*i:3*i+3]) || img.Pix[4*i+3] != 0xFF {
				t.Fatalf("%s RGBA8: pixel %d = %v", name, i, img.Pix[4*i:4*i+4])
			}
		}
		if _, err := render(WithFormat(decoder.Gray8)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("%s Gray8: err = %v, want ErrUnsupportedPixelFormat", name, err)
		}
		// The kernel reaches the channel reads; WithScale is ignored.
		box, err := pyr.renderComposite(0, Region{Size: Size{W: 2 * defW, H: 2 * defH}}, size, d, CombineAdd, resample.Box)
		if err != nil {
			t.Fatal(err)
		}
		img, err = render(WithResampleKernel(resample.Box), WithScale(4))
		if err != nil || !bytes.Equal(img.Pix, box.Pix) {
			t.Errorf("%s Box: %v, not the Box composite", name, err)
		}
	}
	if _, err := pyr.RenderThumbnail(Size{}); err == nil {
		t.Error("unconstrained bounds: no error")
	}

	// A plane's own thumbnail stays a plane render.
	pl, _ := pyr.Plane(1, 0)
	img, err := pl.RenderThumbnail(bounds)
	if err != nil || img.Format != decoder.Gray8 || img.Width != size.W {
		t.Errorf("Plane.RenderThumbnail: %v, %v; want Gray8 %v", img, err, size)
	}
}

// TestSingleChannelThumbnail: one fluorescence channel is a composite too
// (its palette color through its window); the plane renders gray.
func TestSingleChannelThumbnail(t *testing.T) {
	_, pyr := openChannels(t, defaultsReader(grayChannels(1)))
	img, err := pyr.RenderThumbnail(Size{W: defW})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := pyr.DisplayDefaults(0)
	want, err := pyr.RenderComposite(0, Region{Size: Size{W: 2 * defW, H: 2 * defH}}, Size{W: defW, H: defH}, d, CombineAdd)
	if err != nil {
		t.Fatal(err)
	}
	if img.Format != decoder.RGB8 || !bytes.Equal(img.Pix, want.Pix) {
		t.Errorf("single channel: %v, not the composite", img.Format)
	}
	// Channel 0 is blue: no red or green anywhere.
	for i := 0; i < len(img.Pix); i += 3 {
		if img.Pix[i] != 0 || img.Pix[i+1] != 0 {
			t.Fatalf("pixel %d = %v, want blue only", i/3, img.Pix[i:i+3])
		}
	}
}

// TestBrightfieldThumbnailUnchanged: a single RGB plane renders exactly its
// plane thumbnail, through the pyramid and the slide, whatever the options.
func TestBrightfieldThumbnailUnchanged(t *testing.T) {
	r := &chanReader{
		channels: []Channel{{Samples: 3, BitsStored: 8, Component: -1}},
		sizes:    []Size{{W: 61, H: 45}, {W: 30, H: 22}}, tile: 16,
		pix: func(c, z, level, x, y int) byte { return byte(x*7 + y*13 + level*50) },
	}
	s, pyr := openChannels(t, r)
	for _, opts := range [][]DecodeOption{nil, {WithFormat(decoder.RGBA8)}, {WithResampleKernel(resample.Bilinear)}} {
		for _, bounds := range []Size{{W: 20}, {W: 40, H: 40}, {W: 100}} {
			want, err := s.Default().RenderThumbnail(bounds, opts...)
			if err != nil {
				t.Fatal(err)
			}
			for name, img := range map[string]func() (*decoder.Image, error){
				"Pyramid": func() (*decoder.Image, error) { return pyr.RenderThumbnail(bounds, opts...) },
				"Slide":   func() (*decoder.Image, error) { return s.RenderThumbnail(bounds, opts...) },
			} {
				got, err := img()
				if err != nil || got.Format != want.Format || got.Width != want.Width || !bytes.Equal(got.Pix, want.Pix) {
					t.Errorf("%s bounds %v: differs from the plane thumbnail (%v)", name, bounds, err)
				}
			}
		}
	}
}

// TestCompositeIsolation: channel A alone, then B alone, then A again,
// through the same slide, each shows only its own plane; and concurrent
// composites agree with the serial ones (run under -race).
func TestCompositeIsolation(t *testing.T) {
	const w, h = 40, 30
	r := &chanReader{
		channels: grayChannels(3), sizes: []Size{{W: w, H: h}, {W: w / 2, H: h / 2}}, tile: 16,
		pix: func(c, z, level, x, y int) byte { return byte(37*c + 3*x + 5*y + 101*level) },
	}
	s, pyr := openChannels(t, r)
	src := Region{Size: Size{W: w, H: h}}
	white := func(c int) ChannelDisplay {
		return ChannelDisplay{Channel: c, Color: RGB{255, 255, 255}, Start: 0, End: 255, Visible: true}
	}
	for _, out := range []Size{{W: w, H: h}, {W: w / 2, H: h / 2}, {W: 13, H: 9}} {
		for _, c := range []int{0, 1, 0, 2, 1} {
			pl, _ := pyr.Plane(c, 0)
			gray, err := pl.ReadRegionScaled(src, out)
			if err != nil {
				t.Fatal(err)
			}
			img, err := pyr.RenderComposite(0, src, out, []ChannelDisplay{white(c)}, CombineAdd)
			if err != nil {
				t.Fatal(err)
			}
			// A white 0–255 window shows the samples themselves.
			if !bytes.Equal(img.Pix, widen(gray.Pix, decoder.RGB8)) {
				t.Errorf("out %v channel %d alone: not its own plane", out, c)
			}
		}
	}

	type job struct {
		d    []ChannelDisplay
		mode Combine
		out  Size
	}
	var jobs []job
	for _, out := range []Size{{W: w, H: h}, {W: 13, H: 9}} {
		for _, mode := range []Combine{CombineAdd, CombineMax} {
			jobs = append(jobs,
				job{[]ChannelDisplay{white(0)}, mode, out},
				job{[]ChannelDisplay{white(1)}, mode, out},
				job{[]ChannelDisplay{white(2), white(0), white(1)}, mode, out})
		}
	}
	want := make([][]byte, len(jobs))
	for i, j := range jobs {
		img, err := pyr.RenderComposite(0, src, j.out, j.d, j.mode)
		if err != nil {
			t.Fatal(err)
		}
		want[i] = img.Pix
	}
	var wg sync.WaitGroup
	for k := 0; k < 4; k++ {
		for i, j := range jobs {
			wg.Go(func() {
				img, err := pyr.RenderComposite(0, src, j.out, j.d, j.mode)
				if err != nil {
					t.Error(err)
					return
				}
				if !bytes.Equal(img.Pix, want[i]) {
					t.Errorf("concurrent job %d differs from the serial render", i)
				}
			})
		}
		wg.Go(func() {
			if _, err := s.RenderThumbnail(Size{W: 10}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
