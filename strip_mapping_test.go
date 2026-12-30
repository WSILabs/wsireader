package wsireader_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/resample"
)

// #211: ScaledStrips resamples every strip with the region's one mapping,
// so the strips join into the image a single resample of the region makes,
// whatever their height. Before, each strip resampled its own window,
// including one extra source row and column, onto itself: the output was
// stretched by about a source pixel and changed with the strip height.

var mappingKernels = []struct {
	name string
	k    resample.Kernel
}{{"Nearest", resample.Nearest}, {"Bilinear", resample.Bilinear}, {"Lanczos", resample.Lanczos}, {"Box", resample.Box}}

// stripsImage reads region scaled to out in strips of h rows and joins
// them. It reports the level the iterator read.
func stripsImage(t *testing.T, pl *wsireader.Plane, region wsireader.Region, out wsireader.Size, h int, opts ...wsireader.StripOption) (*decoder.Image, int) {
	t.Helper()
	it := pl.ScaledStrips(region, out, h, opts...)
	defer it.Close()
	img := decoder.NewImageFormat(out.W, out.H, pl.Format())
	bpp := img.Format.BytesPerPixel()
	y := 0
	for {
		s, err := it.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			testutil.SkipIfNoDecode(t, err)
			t.Fatalf("strip at row %d: %v", y, err)
		}
		for r := 0; r < s.Height; r++ {
			copy(img.Pix[(y+r)*img.Stride:], s.Pix[r*s.Stride:r*s.Stride+s.Width*bpp])
		}
		y += s.Height
	}
	if y != out.H {
		t.Fatalf("strips cover %d rows, want %d", y, out.H)
	}
	return img, it.SourceLevelForTest()
}

// samePixels compares two images' pixels, row padding aside, and says how
// many bytes differ and by how much at most.
func samePixels(a, b *decoder.Image) (ok bool, desc string) {
	if a.Width != b.Width || a.Height != b.Height || a.Format != b.Format {
		return false, fmt.Sprintf("%dx%d %v vs %dx%d %v", a.Width, a.Height, a.Format, b.Width, b.Height, b.Format)
	}
	bpp := a.Format.BytesPerPixel()
	n, worst := 0, 0
	for y := 0; y < a.Height; y++ {
		ra := a.Pix[y*a.Stride : y*a.Stride+a.Width*bpp]
		rb := b.Pix[y*b.Stride : y*b.Stride+b.Width*bpp]
		if bytes.Equal(ra, rb) {
			continue
		}
		for i := range ra {
			if d := int(ra[i]) - int(rb[i]); d != 0 {
				n++
				worst = max(worst, d, -d)
			}
		}
	}
	return n == 0, fmt.Sprintf("%d of %d bytes differ, by up to %d", n, a.Height*a.Width*bpp, worst)
}

// At level 0 without codec scaling, ScaledStrips is exactly
// resample.ImageInto of ReadRegion(region), for every kernel, output size
// and strip height, including a region that starts off the tile grid and
// one that runs past the slide's edge (its outside reads as background in
// both).
func TestScaledStripsAreOneResample(t *testing.T) {
	s := openFixture(t, "svs", "CMU-1-Small-Region.svs")
	defer s.Close()
	pl := s.Default()
	l0 := &pl.Levels[0]
	inside := wsireader.Region{Origin: wsireader.Point{X: 37, Y: 101}, Size: wsireader.Size{W: 1500, H: 1200}}
	past := wsireader.Region{Origin: wsireader.Point{X: l0.Size.W - 300, Y: l0.Size.H - 200}, Size: wsireader.Size{W: 600, H: 400}}
	for _, c := range []struct {
		name   string
		region wsireader.Region
		outs   []wsireader.Size
	}{
		{"inside", inside, []wsireader.Size{{W: 750, H: 600}, {W: 450, H: 360}, {W: 1000, H: 800}, {W: 511, H: 700}}},
		{"past the edge", past, []wsireader.Size{{W: 300, H: 200}, {W: 180, H: 120}}},
	} {
		full, err := l0.ReadRegion(c.region)
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatal(err)
		}
		for _, out := range c.outs {
			for _, k := range mappingKernels {
				want := resample.Image(full, out.W, out.H, k.k)
				for _, h := range []int{out.H, 64, 7, 1} {
					got, level := stripsImage(t, pl, c.region, out, h, wsireader.WithStripKernel(k.k), wsireader.WithStripIDCTScale(1))
					if level != 0 {
						t.Fatalf("%s %v: read level %d, want 0", c.name, out, level)
					}
					if ok, desc := samePixels(got, want); !ok {
						t.Errorf("%s %s %v, strips of %d: %s from one resample", c.name, k.name, out, h, desc)
					}
				}
			}
		}
	}
}

// With codec-domain scaling, including an origin that falls inside a
// scaled pixel, the strips still join into one image, whatever their
// height; and ReadRegionScaled, which takes the same path, gives that
// image too.
func TestScaledStripsCodecScaleJoin(t *testing.T) {
	s := openFixture(t, "svs", "CMU-1-Small-Region.svs")
	defer s.Close()
	pl := s.Default()
	region := wsireader.Region{Origin: wsireader.Point{X: 37, Y: 101}, Size: wsireader.Size{W: 1501, H: 1203}}
	for _, c := range []struct {
		out   wsireader.Size
		scale int // 0 = auto
	}{
		{wsireader.Size{W: 1000, H: 802}, 0}, // no codec scale: ReadRegionScaled's own path
		{wsireader.Size{W: 750, H: 601}, 0}, {wsireader.Size{W: 375, H: 300}, 0}, {wsireader.Size{W: 450, H: 361}, 0},
		{wsireader.Size{W: 450, H: 361}, 2}, {wsireader.Size{W: 333, H: 250}, 4}, {wsireader.Size{W: 150, H: 120}, 8},
	} {
		for _, k := range mappingKernels {
			opts := []wsireader.StripOption{wsireader.WithStripKernel(k.k), wsireader.WithStripIDCTScale(c.scale)}
			one, _ := stripsImage(t, pl, region, c.out, c.out.H, opts...)
			for _, h := range []int{64, 7, 1} {
				got, _ := stripsImage(t, pl, region, c.out, h, opts...)
				if ok, desc := samePixels(got, one); !ok {
					t.Errorf("%s %v codec scale %d, strips of %d: %s from one strip", k.name, c.out, c.scale, h, desc)
				}
			}
			if c.scale != 0 {
				continue
			}
			rs, err := pl.ReadRegionScaled(region, c.out, wsireader.WithResampleKernel(k.k))
			if err != nil {
				t.Fatal(err)
			}
			if ok, desc := samePixels(rs, one); !ok {
				t.Errorf("%s %v: ReadRegionScaled %s from ScaledStrips", k.name, c.out, desc)
			}
		}
	}
}

// The whole slide scaled to a level's size is that level's pixels, through
// both APIs and every kernel: each axis maps by the level's size over level
// 0's, so the slide's edges land on the level's (#211). Before, strips were
// stretched by a source pixel.
func TestWholeSlideOntoLevel(t *testing.T) {
	s := openFixture(t, "svs", "239551.svs")
	defer s.Close()
	pl := s.Default()
	l0 := pl.Levels[0].Size
	whole := wsireader.Region{Size: l0}
	n := 0
	for i := 1; i < len(pl.Levels); i++ {
		lv := &pl.Levels[i]
		if lv.Size.W*lv.Size.H > 4<<20 {
			continue // keep the test small: the coarse levels show it
		}
		want, err := lv.ReadRegion(wsireader.Region{Size: lv.Size})
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range mappingKernels {
			got, level := stripsImage(t, pl, whole, lv.Size, 97, wsireader.WithStripKernel(k.k))
			if level != i {
				t.Fatalf("level %d size: ScaledStrips read level %d", i, level)
			}
			if ok, desc := samePixels(got, want); !ok {
				t.Errorf("level %d %s: ScaledStrips %s from the level", i, k.name, desc)
			}
			rs, err := pl.ReadRegionScaled(whole, lv.Size, wsireader.WithResampleKernel(k.k))
			if err != nil {
				t.Fatal(err)
			}
			if ok, desc := samePixels(rs, want); !ok {
				t.Errorf("level %d %s: ReadRegionScaled %s from the level", i, k.name, desc)
			}
		}
		n++
	}
	if n == 0 {
		t.Fatal("no level small enough to check")
	}
}

// A region whose edges fall inside a reduced level's pixels is sampled
// where the mapping puts each output pixel: here bilinear, computed
// independently. Output pixel (x, y) is centered at L0 position
// origin + (x+0.5)·w/outW, which lands at that times levelW/l0W on the
// level, less half a pixel. Truncating the region to whole level pixels
// shifted the output by up to most of a level pixel.
func TestReducedLevelRegionIsSampledInPlace(t *testing.T) {
	s := openFixture(t, "svs", "239551.svs")
	defer s.Close()
	pl := s.Default()
	if len(pl.Levels) < 2 {
		t.Skip("one level")
	}
	l0, lv := pl.Levels[0].Size, &pl.Levels[1]
	fx := float64(lv.Size.W) / float64(l0.W)
	fy := float64(lv.Size.H) / float64(l0.H)
	region := wsireader.Region{Origin: wsireader.Point{X: 4097, Y: 6003}, Size: wsireader.Size{W: 3001, H: 2002}}
	out := wsireader.Size{W: int(float64(region.Size.W) * fx), H: int(float64(region.Size.H) * fy)}
	// The level pixels around the region, to sample from.
	bx := int(float64(region.Origin.X)*fx) - 2
	by := int(float64(region.Origin.Y)*fy) - 2
	src, err := lv.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: bx, Y: by}, Size: wsireader.Size{W: out.W + 6, H: out.H + 6}})
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	// The region's own pixels: the kernel clamps at its edges.
	x0 := float64(region.Origin.X) * fx
	y0 := float64(region.Origin.Y) * fy
	x1 := float64(region.Origin.X+region.Size.W) * fx
	y1 := float64(region.Origin.Y+region.Size.H) * fy
	sample := func(px, py float64) [3]float64 {
		px = math.Max(math.Floor(x0), math.Min(px, math.Ceil(x1)-1))
		py = math.Max(math.Floor(y0), math.Min(py, math.Ceil(y1)-1))
		ix, iy := int(math.Floor(px)), int(math.Floor(py))
		wx, wy := px-float64(ix), py-float64(iy)
		jx := min(ix+1, int(math.Ceil(x1))-1)
		jy := min(iy+1, int(math.Ceil(y1))-1)
		at := func(x, y, c int) float64 { return float64(src.Pix[(y-by)*src.Stride+(x-bx)*3+c]) }
		var v [3]float64
		for c := range v {
			v[c] = (1-wy)*((1-wx)*at(ix, iy, c)+wx*at(jx, iy, c)) + wy*((1-wx)*at(ix, jy, c)+wx*at(jx, jy, c))
		}
		return v
	}
	for _, read := range []struct {
		name string
		get  func() *decoder.Image
	}{
		{"ScaledStrips", func() *decoder.Image {
			img, level := stripsImage(t, pl, region, out, 64, wsireader.WithStripKernel(resample.Bilinear), wsireader.WithStripIDCTScale(1))
			if level != 1 {
				t.Fatalf("read level %d, want 1", level)
			}
			return img
		}},
		{"ReadRegionScaled", func() *decoder.Image {
			img, err := pl.ReadRegionScaled(region, out, wsireader.WithResampleKernel(resample.Bilinear))
			if err != nil {
				t.Fatal(err)
			}
			return img
		}},
	} {
		got := read.get()
		sx := (x1 - x0) / float64(out.W)
		sy := (y1 - y0) / float64(out.H)
		bad, worst := 0, 0.0
		for y := 0; y < out.H; y++ {
			for x := 0; x < out.W; x++ {
				want := sample(x0+(float64(x)+0.5)*sx-0.5, y0+(float64(y)+0.5)*sy-0.5)
				for c := 0; c < 3; c++ {
					d := math.Abs(float64(got.Pix[y*got.Stride+x*3+c]) - want[c])
					worst = math.Max(worst, d)
					if d > 0.5+1e-9 {
						bad++
					}
				}
			}
		}
		if bad > 0 {
			t.Errorf("%s: %d samples more than rounding from where the mapping puts them (worst %.2f)", read.name, bad, worst)
		}
	}
}

// A level whose height was rounded otherwise than its width (Leica's
// fluorescence crop: 4737 × 6338 at level 0, 1184 × 1584 at level 1)
// maps each axis by its own ratio. A region one row short of the slide
// scaled to the level's size then spans 1583.75 level rows in 1584
// output rows: it must be resampled, not copied, by both APIs alike.
func TestReadRegionScaledCopiesOnlyAtScaleOne(t *testing.T) {
	_, pyr := openSCNFluorescence(t)
	pl, err := pyr.Plane(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Levels[0].Size != (wsireader.Size{W: 4737, H: 6338}) || pl.Levels[1].Size != (wsireader.Size{W: 1184, H: 1584}) {
		t.Fatalf("fixture changed: level 0 %v, level 1 %v", pl.Levels[0].Size, pl.Levels[1].Size)
	}
	region := wsireader.Region{Size: wsireader.Size{W: 4737, H: 6337}}
	out := wsireader.Size{W: 1184, H: 1584}
	for _, k := range mappingKernels {
		strips, level := stripsImage(t, pl, region, out, 128, wsireader.WithStripKernel(k.k), wsireader.WithStripIDCTScale(1))
		if level != 1 {
			t.Fatalf("read level %d, want 1", level)
		}
		rs, err := pl.ReadRegionScaled(region, out, wsireader.WithResampleKernel(k.k))
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatal(err)
		}
		if ok, desc := samePixels(rs, strips); !ok {
			t.Errorf("%s: ReadRegionScaled %s from ScaledStrips", k.name, desc)
		}
	}
	whole, err := pl.Levels[1].ReadRegion(wsireader.Region{Size: out})
	if err != nil {
		t.Fatal(err)
	}
	rs, err := pl.ReadRegionScaled(region, out, wsireader.WithResampleKernel(resample.Bilinear))
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := samePixels(rs, whole); ok {
		t.Error("Bilinear: the level's pixels came back unresampled")
	}
}
