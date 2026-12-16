package wsireader

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// Composites and display defaults of 16-bit (Gray16) channels (#42 step 2):
// the same math as 8-bit, with x a 16-bit sample and windows in 16-bit
// units, computed per pixel.

func gray16Channels(n int) []Channel {
	ch := make([]Channel, n)
	for i := range ch {
		ch[i] = Channel{Name: fmt.Sprintf("C%d", i), Samples: 1, BitsStored: 16, Component: -1}
	}
	return ch
}

// math16Values are the samples of the three channels of math16Reader,
// pixel i = y*4 + x of a 4×2 image: values above 255, 65535 and 65534.
var math16Values = [3][8]uint16{
	{0, 256, 1000, 30000, 65535, 65534, 300, 12345},
	{65535, 40000, 255, 256, 1, 0, 65000, 5000},
	{0, 999, 1000, 1001, 65535, 10, 1000, 2000},
}

func math16Reader() *chanReader {
	return &chanReader{
		channels: gray16Channels(3), sizes: []Size{{W: 4, H: 2}}, tile: 4,
		pix16: func(c, z, level, x, y int) uint16 { return math16Values[c][y*4+x] },
	}
}

// gray16Samples decodes a Gray16 image's rows into samples.
func gray16Samples(img *decoder.Image) []uint16 {
	out := make([]uint16, 0, img.Width*img.Height)
	for y := 0; y < img.Height; y++ {
		row := img.Pix[y*img.Stride:]
		for x := 0; x < img.Width; x++ {
			out = append(out, binary.LittleEndian.Uint16(row[2*x:]))
		}
	}
	return out
}

// TestRenderComposite16Math: exact pixels of 16-bit channels, computed in
// NumPy float64 from the math in RenderComposite's doc (windows in 16-bit
// units, clamping, an inverted window, a fractional window).
func TestRenderComposite16Math(t *testing.T) {
	_, pyr := openChannels(t, math16Reader())
	src, out := Region{Size: Size{W: 4, H: 2}}, Size{W: 4, H: 2}

	// A: blue through [256, 65534]: 65535 and 65534 clamp to 1, 0 and 256 to 0.
	A := ChannelDisplay{Channel: 0, Color: RGB{0, 0, 255}, Start: 256, End: 65534, Visible: true}
	// B: orange through the whole type: v = x/65535.
	B := ChannelDisplay{Channel: 1, Color: RGB{255, 128, 0}, Start: 0, End: 65535, Visible: true}
	// C: an inverted window (End < Start): v = 1 where x ≥ 1000, else 0.
	C := ChannelDisplay{Channel: 2, Color: RGB{0, 100, 0}, Start: 1200, End: 1000, Visible: true}
	// R: channel 1 again, red; with B it adds past 255.
	R := ChannelDisplay{Channel: 1, Color: RGB{255, 0, 0}, Start: 0, End: 65535, Visible: true}
	// F: a fractional window: 1000 maps to 0.5, so 127.5 rounds to 128.
	F := ChannelDisplay{Channel: 2, Color: RGB{255, 255, 255}, Start: 999.5, End: 1000.5, Visible: true}
	hidden := B
	hidden.Visible = false

	cases := []struct {
		name string
		d    []ChannelDisplay
		mode Combine
		want []byte
	}{
		{"add", []ChannelDisplay{A, B, C}, CombineAdd, rgbPixels(
			[3]byte{255, 128, 0}, [3]byte{156, 78, 0}, [3]byte{1, 100, 3}, [3]byte{1, 101, 116},
			[3]byte{0, 100, 255}, [3]byte{0, 0, 255}, [3]byte{253, 227, 0}, [3]byte{19, 110, 47})},
		{"max", []ChannelDisplay{A, B, C}, CombineMax, rgbPixels(
			[3]byte{255, 128, 0}, [3]byte{156, 78, 0}, [3]byte{1, 100, 3}, [3]byte{1, 100, 116},
			[3]byte{0, 100, 255}, [3]byte{0, 0, 255}, [3]byte{253, 127, 0}, [3]byte{19, 100, 47})},
		{"add out of order", []ChannelDisplay{C, A, B}, CombineAdd, rgbPixels(
			[3]byte{255, 128, 0}, [3]byte{156, 78, 0}, [3]byte{1, 100, 3}, [3]byte{1, 101, 116},
			[3]byte{0, 100, 255}, [3]byte{0, 0, 255}, [3]byte{253, 227, 0}, [3]byte{19, 110, 47})},
		{"invisible entry", []ChannelDisplay{A, hidden, C}, CombineAdd, rgbPixels(
			[3]byte{0, 0, 0}, [3]byte{0, 0, 0}, [3]byte{0, 100, 3}, [3]byte{0, 100, 116},
			[3]byte{0, 100, 255}, [3]byte{0, 0, 255}, [3]byte{0, 100, 0}, [3]byte{0, 100, 47})},
		{"add saturates", []ChannelDisplay{B, R}, CombineAdd, rgbPixels(
			[3]byte{255, 128, 0}, [3]byte{255, 78, 0}, [3]byte{2, 0, 0}, [3]byte{2, 1, 0},
			[3]byte{0, 0, 0}, [3]byte{0, 0, 0}, [3]byte{255, 127, 0}, [3]byte{39, 10, 0})},
		{"max same channel twice", []ChannelDisplay{B, R}, CombineMax, rgbPixels(
			[3]byte{255, 128, 0}, [3]byte{156, 78, 0}, [3]byte{1, 0, 0}, [3]byte{1, 1, 0},
			[3]byte{0, 0, 0}, [3]byte{0, 0, 0}, [3]byte{253, 127, 0}, [3]byte{19, 10, 0})},
		{"fractional", []ChannelDisplay{F}, CombineAdd, rgbPixels(
			[3]byte{0, 0, 0}, [3]byte{0, 0, 0}, [3]byte{128, 128, 128}, [3]byte{255, 255, 255},
			[3]byte{255, 255, 255}, [3]byte{0, 0, 0}, [3]byte{128, 128, 128}, [3]byte{255, 255, 255})},
		{"fractional max", []ChannelDisplay{F, A}, CombineMax, rgbPixels(
			[3]byte{0, 0, 0}, [3]byte{0, 0, 0}, [3]byte{128, 128, 128}, [3]byte{255, 255, 255},
			[3]byte{255, 255, 255}, [3]byte{0, 0, 255}, [3]byte{128, 128, 128}, [3]byte{255, 255, 255})},
		{"empty", nil, CombineAdd, make([]byte, 24)},
	}
	planes := map[int][]uint16{0: math16Values[0][:], 1: math16Values[1][:], 2: math16Values[2][:]}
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
			t.Errorf("%s: reference math disagrees with the NumPy values:\n ref  %v\n want %v", c.name, ref, c.want)
		}
	}
}

// TestRenderComposite16MatchesReference: random windows (fractional,
// inverted, empty, past the data), colors, visibility and repeated channels
// over random 16-bit samples, with an 8-bit channel among them, at identity
// and resampled sizes: the render is exactly the per-pixel formula over
// each channel's ReadRegionScaled.
func TestRenderComposite16MatchesReference(t *testing.T) {
	const w, h = 37, 23
	rng := rand.New(rand.NewSource(43))
	vals := make([][]uint16, 4)
	for c := range vals {
		vals[c] = make([]uint16, w*h)
		for i := range vals[c] {
			switch c {
			case 0: // the whole range
				vals[c][i] = uint16(rng.Intn(65536))
			case 1: // faint: below 2000, as fluorescence often is
				vals[c][i] = uint16(rng.Intn(2000))
			case 2: // 8-bit channel
				vals[c][i] = uint16(rng.Intn(256))
			default: // near the top
				vals[c][i] = uint16(65535 - rng.Intn(300))
			}
		}
	}
	ch := gray16Channels(4)
	ch[2].BitsStored = 8
	r := &chanReader{
		channels: ch, sizes: []Size{{W: w, H: h}}, tile: 16,
		pix:   func(c, z, level, x, y int) byte { return byte(vals[c][y*w+x]) },
		pix16: func(c, z, level, x, y int) uint16 { return vals[c][y*w+x] },
	}
	_, pyr := openChannels(t, r)
	for _, out := range []Size{{W: w, H: h}, {W: 17, H: 9}} {
		src := Region{Size: Size{W: w, H: h}}
		planes := map[int][]uint16{}
		for c := range vals {
			pl, _ := pyr.Plane(c, 0)
			img, err := pl.ReadRegionScaled(src, out)
			if err != nil {
				t.Fatalf("channel %d read: %v", c, err)
			}
			switch img.Format {
			case decoder.Gray16:
				planes[c] = gray16Samples(img)
			case decoder.Gray8:
				for _, s := range img.Pix {
					planes[c] = append(planes[c], uint16(s))
				}
			default:
				t.Fatalf("channel %d read as %v", c, img.Format)
			}
			if out.W == w && c != 2 && !slices.Equal(planes[c], vals[c]) {
				t.Fatalf("channel %d: the identity read isn't the stored samples", c)
			}
		}
		for trial := 0; trial < 200; trial++ {
			d := make([]ChannelDisplay, rng.Intn(6))
			for i := range d {
				e := ChannelDisplay{
					Channel: rng.Intn(4),
					Color:   RGB{byte(rng.Intn(256)), byte(rng.Intn(256)), byte(rng.Intn(256))},
					Start:   rng.Float64()*70000 - 2000,
					End:     rng.Float64()*70000 - 2000,
					Visible: rng.Intn(5) > 0,
				}
				switch rng.Intn(5) {
				case 0:
					e.End = e.Start // empty window
				case 1:
					e.Start, e.End = math.Round(e.Start), math.Round(e.End)
				case 2: // a narrow window inside the faint range
					e.Start = rng.Float64() * 1000
					e.End = e.Start + rng.Float64()*1000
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

// defaults16Value is sample i of channel c's coarsest level (50×40 = 2000
// samples) in defaults16Reader.
func defaults16Value(c, i int) uint16 {
	switch c % 4 {
	case 0: // spread: 300, 331, …, 62269
		return uint16(300 + 31*i)
	case 1: // skewed: 0, 5000, 1996 × 1000, 40000, 65535
		switch i {
		case 0:
			return 0
		case 1:
			return 5000
		case 1998:
			return 40000
		case 1999:
			return 65535
		}
		return 1000
	case 2: // constant
		return 4321
	}
	return uint16(256 + (i*7919)%60000) // scattered
}

// defaults16Reader: 16-bit channels whose level 0 is all 65535 (so reading
// the wrong level shows) and whose coarsest level holds defaults16Value.
func defaults16Reader(channels []Channel) *chanReader {
	return &chanReader{
		channels: channels, sizes: []Size{{W: 2 * defW, H: 2 * defH}, {W: defW, H: defH}}, tile: 16,
		pix16: func(c, z, level, x, y int) uint16 {
			if level == 0 {
				return 65535
			}
			return defaults16Value(c, y*defW+x)
		},
		pix: func(c, z, level, x, y int) byte {
			if level == 0 {
				return 255
			}
			return defaultsValue(c, y*defW+x)
		},
	}
}

// TestDisplayDefaults16: windows from the coarsest level's percentiles in
// 16-bit units, Min/Max the level's actual minimum and maximum, End =
// Start + 1 for a constant channel; an 8-bit channel among them keeps 0
// and 255.
func TestDisplayDefaults16(t *testing.T) {
	ch := gray16Channels(9)
	ch[3].Color = &RGB{12, 34, 56}
	ch[5].BitsStored = 8 // an 8-bit channel: defaultsValue(5) samples
	r := defaults16Reader(ch)
	_, pyr := openChannels(t, r)
	d, err := pyr.DisplayDefaults(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(d) != 9 {
		t.Fatalf("%d entries, want 9", len(d))
	}
	// N = 2000: Start is the 2nd smallest sample, End the 1998th.
	hand := map[int][4]float64{ // Start, End, Min, Max
		0: {331, 62207, 300, 62269},
		1: {1000, 5000, 0, 65535},
		2: {4321, 4322, 4321, 4321}, // constant: End = Start + 1, past Max
	}
	palette := []RGB{{0, 0, 255}, {0, 255, 0}, {255, 0, 0}, {0, 255, 255}, {255, 0, 255}, {255, 255, 0}, {255, 255, 255}}
	for c, e := range d {
		vals := make([]int, defW*defH)
		for i := range vals {
			if c == 5 {
				vals[i] = int(defaultsValue(c, i))
			} else {
				vals[i] = int(defaults16Value(c, i))
			}
		}
		slices.Sort(vals)
		start, end := float64(vals[1]), float64(vals[1997])
		if end <= start {
			end = start + 1
		}
		lo, hi := float64(vals[0]), float64(vals[len(vals)-1])
		if c == 5 {
			lo, hi = 0, 255
		}
		if w, ok := hand[c]; ok && w != [4]float64{start, end, lo, hi} {
			t.Fatalf("channel %d: the sorted reference gives %v, hand-computed %v", c, [4]float64{start, end, lo, hi}, w)
		}
		col := palette[c%len(palette)]
		if c == 3 {
			col = RGB{12, 34, 56}
		}
		want := ChannelDisplay{Channel: c, Color: col, Start: start, End: end, Min: lo, Max: hi, Visible: true}
		if e != want {
			t.Errorf("channel %d: %+v, want %+v", c, e, want)
		}
	}

	// Counting in bands of any size gives the same statistics.
	for c := range ch {
		pl, _ := pyr.Plane(c, 0)
		want, err := coarsestStats(pl, percentileBandBytes)
		if err != nil {
			t.Fatal(err)
		}
		for _, band := range []int{1, defW, 2 * defW * 16, 3 * defW * 16, defW * 17} {
			got, err := coarsestStats(pl, band)
			if err != nil || got != want {
				t.Errorf("channel %d band %d bytes: %+v, %v; want %+v", c, band, got, err, want)
			}
		}
	}
}

// TestCompositeThumbnail16: a pyramid of 16-bit channels renders its
// default composite, RGB8, at the plane thumbnail's size; the plane's own
// thumbnail stays Gray16.
func TestCompositeThumbnail16(t *testing.T) {
	_, pyr := openChannels(t, defaults16Reader(gray16Channels(3)))
	if !pyr.RendersComposite() {
		t.Fatal("RendersComposite = false")
	}
	bounds := Size{W: 25}
	img, err := pyr.RenderThumbnail(bounds)
	if err != nil {
		t.Fatal(err)
	}
	d, err := pyr.DisplayDefaults(0)
	if err != nil {
		t.Fatal(err)
	}
	want, err := pyr.RenderComposite(0, Region{Size: Size{W: 2 * defW, H: 2 * defH}}, Size{W: 25, H: 20}, d, CombineAdd)
	if err != nil {
		t.Fatal(err)
	}
	if img.Format != decoder.RGB8 || img.Width != 25 || img.Height != 20 || !bytes.Equal(img.Pix, want.Pix) {
		t.Errorf("thumbnail: %v %dx%d, not the default composite", img.Format, img.Width, img.Height)
	}
	pl, _ := pyr.Plane(0, 0)
	g, err := pl.RenderThumbnail(bounds)
	if err != nil || g.Format != decoder.Gray16 || g.Width != 25 {
		t.Errorf("Plane.RenderThumbnail: %v, %v; want Gray16 25 wide", g, err)
	}
}

// TestThumbnailCombine: composite thumbnails add up to 7 channels (one
// default color each) and take the max beyond, where adding saturates.
func TestThumbnailCombine(t *testing.T) {
	for _, tc := range []struct {
		n    int
		want Combine
	}{{1, CombineAdd}, {5, CombineAdd}, {7, CombineAdd}, {8, CombineMax}, {22, CombineMax}} {
		_, pyr := openChannels(t, defaults16Reader(gray16Channels(tc.n)))
		if got := pyr.ThumbnailCombine(); got != tc.want {
			t.Fatalf("%d channels: ThumbnailCombine = %v, want %v", tc.n, got, tc.want)
		}
		bounds := Size{W: 25}
		img, err := pyr.RenderThumbnail(bounds)
		if err != nil {
			t.Fatal(err)
		}
		d, err := pyr.DisplayDefaults(0)
		if err != nil {
			t.Fatal(err)
		}
		pl, _ := pyr.Plane(0, 0)
		want, err := pyr.RenderComposite(0, Region{Size: pl.Levels[0].Size}, Size{W: img.Width, H: img.Height}, d, tc.want)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(img.Pix, want.Pix) {
			t.Errorf("%d channels: thumbnail isn't the %v composite", tc.n, tc.want)
		}
	}
}
