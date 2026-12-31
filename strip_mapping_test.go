package wsireader_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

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

// wholeFactor is level i's whole-number factor along x and y, as scaled
// reads map it, or 0 where it maps by its size ratio.
func wholeFactor(pl *wsireader.Plane, i int) (nx, ny int) {
	fx, fy := wsireader.PlaneFactorsForTest(pl)
	return fx[i], fy[i]
}

// Each level of a pyramid made by reducing the one before by 2 (or 4)
// maps by 2^i (or 4^i), the coarse ones too. A level smaller than its own
// factor fits more than one whole number, and rounding its size ratio
// picked 257 for CMU-1.tiff's 179 × 128 level 8 (46000/256 rounded down,
// and 46000/257 rounded up), which drifted up to a level pixel across the
// image (#211). Leica-2.scn's stitched height isn't level 0's over a
// whole number, so only its width is checked.
func TestLevelFactorsFollowThePyramid(t *testing.T) {
	for _, c := range []struct {
		dir, file string
		base      int
		yToo      bool
	}{
		{"generic-tiff", "CMU-1.tiff", 2, true},
		{"mrxs", "CMU-1.mrxs", 2, true},
		{"mrxs", "CMU-1-Saved-1_2.mrxs", 2, true},
		{"bif", "OS-1.bif", 2, true},
		{"scn", "Leica-2.scn", 4, false},
	} {
		t.Run(c.file, func(t *testing.T) {
			s := openFixture(t, c.dir, c.file)
			defer s.Close()
			pl := s.Default()
			fx, fy := wsireader.PlaneFactorsForTest(pl)
			n := 1
			for i := range pl.Levels {
				if fx[i] != n || (c.yToo && fy[i] != n) {
					t.Errorf("level %d (%v of %v): factors %d × %d, want %d", i, pl.Levels[i].Size, pl.Levels[0].Size, fx[i], fy[i], n)
				}
				n *= c.base
			}
		})
	}
}

// The area a reduced level covers (n level-0 pixels per level pixel, for
// a level made by reducing level 0 by n) scaled to the level's size is
// that level's pixels, through both APIs and every kernel (#211). Before,
// strips were stretched by a source pixel. CMU-1.tiff's level 8 and
// CMU-1.mrxs's level 9 are smaller than their factors (planeFactors).
func TestLevelAreaOntoLevel(t *testing.T) {
	for _, c := range []struct{ dir, file string }{
		{"svs", "239551.svs"},
		{"generic-tiff", "CMU-1.tiff"},
		{"mrxs", "CMU-1.mrxs"},
	} {
		t.Run(c.file, func(t *testing.T) {
			s := openFixture(t, c.dir, c.file)
			defer s.Close()
			levelAreasOntoLevels(t, s.Default())
		})
	}
}

func levelAreasOntoLevels(t *testing.T, pl *wsireader.Plane) {
	l0 := pl.Levels[0].Size
	n := 0
	for i := 1; i < len(pl.Levels); i++ {
		lv := &pl.Levels[i]
		if lv.Size.W*lv.Size.H > 4<<20 {
			continue // keep the test small: the coarse levels show it
		}
		nx, ny := wholeFactor(pl, i)
		if nx == 0 || ny == 0 {
			t.Fatalf("level %d (%v of %v) isn't a whole-number reduction", i, lv.Size, l0)
		}
		area := wsireader.Region{Size: wsireader.Size{W: nx * lv.Size.W, H: ny * lv.Size.H}}
		want, err := lv.ReadRegion(wsireader.Region{Size: lv.Size})
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range mappingKernels {
			got, level := stripsImage(t, pl, area, lv.Size, 97, wsireader.WithStripKernel(k.k))
			if level != i {
				t.Fatalf("level %d area: ScaledStrips read level %d", i, level)
			}
			if ok, desc := samePixels(got, want); !ok {
				t.Errorf("level %d %s: ScaledStrips %s from the level", i, k.name, desc)
			}
			rs, err := pl.ReadRegionScaled(area, lv.Size, wsireader.WithResampleKernel(k.k))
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
// origin + (x+0.5)·w/outW, which lands at that over n on a level made by
// reducing level 0 by n, less half a pixel. Truncating the region to whole
// level pixels shifted the output by up to most of a level pixel.
func TestReducedLevelRegionIsSampledInPlace(t *testing.T) {
	s := openFixture(t, "svs", "239551.svs")
	defer s.Close()
	pl := s.Default()
	if len(pl.Levels) < 2 {
		t.Skip("one level")
	}
	l0, lv := pl.Levels[0].Size, &pl.Levels[1]
	nx, ny := wholeFactor(pl, 1)
	if nx == 0 || ny == 0 {
		t.Fatalf("level 1 (%v of %v) isn't a whole-number reduction", lv.Size, l0)
	}
	fx, fy := 1/float64(nx), 1/float64(ny)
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

// Leica's fluorescence crop is 4737 × 6338 at level 0 and 1184 × 1584 at
// level 1: reduced by 4, rounded down. A region one row short of the slide
// scaled to the level's size spans 1184.25 × 1584.25 level pixels, cut to
// the level's 1184 × 1584: as many as the output, but at a scale just off
// 1, so it must be resampled, not copied, by both APIs alike.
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

// A level rounded down covers a little less than the slide: CMU-1.svs's
// level 1 has 8228 rows for level 0's 32914, so level-0 rows 32912 and
// 32913 lie past its last pixel. A region of just those rows reads that
// last pixel, as one of the level's last row's own level-0 rows does, not
// background; through ReadRegionScaled it read ErrRegionEmpty (#211).
func TestScaledReadsPastARoundedDownLevel(t *testing.T) {
	for _, c := range []struct{ dir, file string }{
		{"svs", "CMU-1.svs"},
		{"svs", "JP2K-33003-1.svs"},
		{"svs", "239551.svs"},
	} {
		t.Run(c.file, func(t *testing.T) {
			s := openFixture(t, c.dir, c.file)
			defer s.Close()
			pl := s.Default()
			l0 := pl.Levels[0].Size
			checked := 0
			for i := 1; i < len(pl.Levels); i++ {
				lv := pl.Levels[i].Size
				nx, ny := wholeFactor(pl, i)
				if nx == 0 || ny == 0 {
					continue
				}
				for _, side := range []struct {
					name           string
					past, lastLine wsireader.Region
					out            wsireader.Size
					rows           int // level-0 lines past the level
				}{
					{"bottom", wsireader.Region{Origin: wsireader.Point{Y: ny * lv.H}, Size: wsireader.Size{W: l0.W, H: l0.H - ny*lv.H}},
						wsireader.Region{Origin: wsireader.Point{Y: ny * (lv.H - 1)}, Size: wsireader.Size{W: l0.W, H: ny}}, wsireader.Size{W: lv.W, H: 1},
						l0.H - ny*lv.H},
					{"right", wsireader.Region{Origin: wsireader.Point{X: nx * lv.W}, Size: wsireader.Size{W: l0.W - nx*lv.W, H: l0.H}},
						wsireader.Region{Origin: wsireader.Point{X: nx * (lv.W - 1)}, Size: wsireader.Size{W: nx, H: l0.H}}, wsireader.Size{W: 1, H: lv.H},
						l0.W - nx*lv.W},
				} {
					if side.rows <= 0 {
						continue // the level covers the slide on this side
					}
					checked++
					for _, k := range mappingKernels {
						// Those lines onto one output line enlarge by the
						// level's factor over rows, often past 6×, where
						// Lanczos used to give the one pixel no weight
						// (#212).
						want, err := pl.ReadRegionScaled(side.lastLine, side.out, wsireader.WithResampleKernel(k.k))
						testutil.SkipIfNoDecode(t, err)
						if err != nil {
							t.Fatal(err)
						}
						got, err := pl.ReadRegionScaled(side.past, side.out, wsireader.WithResampleKernel(k.k))
						if err != nil {
							t.Fatalf("level %d %s %s: ReadRegionScaled: %v", i, side.name, k.name, err)
						}
						// Bilinear blends the last pixel with itself, which can
						// round differently.
						tol := 0
						if k.k == resample.Bilinear {
							tol = 1
						}
						if d := maxDiff(got, want); d > tol {
							t.Errorf("level %d %s %s: ReadRegionScaled differs from the level's last line by %d", i, side.name, k.name, d)
						}
						strips, _ := stripsImage(t, pl, side.past, side.out, 64, wsireader.WithStripKernel(k.k))
						if ok, desc := samePixels(strips, got); !ok {
							t.Errorf("level %d %s %s: ScaledStrips %s from ReadRegionScaled", i, side.name, k.name, desc)
						}
					}
				}
			}
			if checked == 0 {
				t.Skip("no level rounded down")
			}
		})
	}
}

// maxDiff is the largest difference between two same-sized images' samples.
func maxDiff(a, b *decoder.Image) int {
	bpp := a.Format.BytesPerPixel()
	worst := 0
	for y := 0; y < a.Height; y++ {
		ra := a.Pix[y*a.Stride : y*a.Stride+a.Width*bpp]
		rb := b.Pix[y*b.Stride : y*b.Stride+b.Width*bpp]
		for i := range ra {
			worst = max(worst, int(ra[i])-int(rb[i]), int(rb[i])-int(ra[i]))
		}
	}
	return worst
}

// openStripped opens the stripped CMU-1-Small-Region TIFF, or returns nil
// if it isn't there.
func openStripped(t *testing.T) *wsireader.Slide {
	p := filepath.Join(os.Getenv("WSIREADER_TESTDIR"), "generic-tiff", "CMU-1-Small-Region.stripped.tiff")
	if _, err := os.Stat(p); err != nil {
		t.Logf("not checked on a stripped TIFF: %v", err)
		return nil
	}
	s, err := wsireader.OpenFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// wideRegions reads regions whose output pixels are wider than the slide:
// every kernel's window spans much of the region, but only the slide's
// pixels are read and held, the rest being the resample's background (#211).
// Held as background pixels, a 30× region took 271 MB through
// ReadRegionScaled, a 100× one would have taken 2.9 GB, and a region 2^62
// pixels wide panicked.
func wideRegions(t *testing.T, pl *wsireader.Plane) {
	t.Helper()
	l0 := pl.Levels[0].Size
	var before, after runtime.MemStats
	for _, c := range []struct {
		times int
		out   wsireader.Size
	}{{30, wsireader.Size{W: 2, H: 2}}, {100, wsireader.Size{W: 10, H: 10}}} {
		wide := wsireader.Region{
			Origin: wsireader.Point{X: l0.W/2 - c.times*l0.W/2, Y: l0.H/2 - c.times*l0.H/2},
			Size:   wsireader.Size{W: c.times * l0.W, H: c.times * l0.H},
		}
		for _, k := range mappingKernels {
			runtime.GC()
			runtime.ReadMemStats(&before)
			rs, err := pl.ReadRegionScaled(wide, c.out, wsireader.WithResampleKernel(k.k))
			if err != nil {
				t.Fatalf("%d× region %s: %v", c.times, k.name, err)
			}
			runtime.ReadMemStats(&after)
			mb := float64(after.TotalAlloc-before.TotalAlloc) / (1 << 20)
			if mb > 16 {
				t.Errorf("%d× region onto %v, %s: ReadRegionScaled allocated %.1f MB, want at most 16", c.times, c.out, k.name, mb)
			}
			strips, _ := stripsImage(t, pl, wide, c.out, 1, wsireader.WithStripKernel(k.k))
			if ok, desc := samePixels(strips, rs); !ok {
				t.Errorf("%d× region %s: ScaledStrips %s from ReadRegionScaled", c.times, k.name, desc)
			}
		}
	}
	for _, r := range []wsireader.Region{
		{Size: wsireader.Size{W: 1 << 62, H: 100}},
		{Origin: wsireader.Point{X: math.MaxInt - 5}, Size: wsireader.Size{W: 100, H: 100}},
	} {
		for _, k := range mappingKernels {
			if _, err := pl.ReadRegionScaled(r, wsireader.Size{W: 10, H: 10}, wsireader.WithResampleKernel(k.k)); err == nil {
				t.Errorf("ReadRegionScaled %v %s: no error", r, k.name)
			}
			it := pl.ScaledStrips(r, wsireader.Size{W: 10, H: 10}, 10, wsireader.WithStripKernel(k.k))
			if _, err := it.Next(); err == nil || errors.Is(err, io.EOF) {
				t.Errorf("ScaledStrips %v %s: err %v, want out of range", r, k.name, err)
			}
			it.Close()
		}
	}
	// A mapping whose source length times output length passes the largest
	// int is refused: whole-image Nearest and Box placement wrapped, and a
	// 2^50 × 16 region panicked. Along y as along x: ScaledStrips checked
	// only x and returned the y case as background.
	for _, c := range []struct {
		name          string
		long          wsireader.Region
		strips, reads wsireader.Size
	}{
		{"wide", wsireader.Region{Size: wsireader.Size{W: 1 << 50, H: 16}}, wsireader.Size{W: 1 << 14, H: 1}, wsireader.Size{W: 1 << 17, H: 1}},
		{"tall", wsireader.Region{Size: wsireader.Size{W: 16, H: 1 << 50}}, wsireader.Size{W: 1, H: 1 << 14}, wsireader.Size{W: 1, H: 1 << 17}},
		{"far up", wsireader.Region{Origin: wsireader.Point{Y: -(1 << 50)}, Size: wsireader.Size{W: 16, H: 1 << 51}}, wsireader.Size{W: 4, H: 4}, wsireader.Size{W: 1, H: 1 << 16}},
		{"far left", wsireader.Region{Origin: wsireader.Point{X: -(1 << 50)}, Size: wsireader.Size{W: 1 << 51, H: 16}}, wsireader.Size{W: 4, H: 4}, wsireader.Size{W: 1 << 16, H: 1}},
	} {
		for _, k := range mappingKernels {
			it := pl.ScaledStrips(c.long, c.strips, 1, wsireader.WithStripKernel(k.k), wsireader.WithStripIDCTScale(1))
			if _, err := it.Next(); err == nil || errors.Is(err, io.EOF) {
				t.Errorf("ScaledStrips of the %s region onto %v %s: err %v, want too large", c.name, c.strips, k.name, err)
			}
			it.Close()
			if _, err := pl.ReadRegionScaled(c.long, c.reads, wsireader.WithResampleKernel(k.k)); err == nil {
				t.Errorf("ReadRegionScaled of the %s region onto %v %s: no error", c.name, c.reads, k.name)
			}
		}
	}
}

// Weighted reads (Lanczos, and Box by area where a mapping isn't whole
// pixels, #200) so far past the slide that matching a padded source would
// add millions of background weights per held row are refused, quickly;
// Nearest and Bilinear, linear in the slide's pixels, still read them. A
// 2^22-pixel square onto 8×8 took 9 s with Lanczos, and a 2^25-row region
// onto 2220×2 would have taken minutes (#211). Box's windows are a sixth
// of Lanczos's, so it still reads the square: about 1 s, the slowest
// case, and 5.5 s under the race detector, which slows it about 5×.
func TestScaledReadsTooFarPastTheSlide(t *testing.T) {
	limit := 5 * time.Second
	if testutil.Sanitized {
		limit = 30 * time.Second
	}
	s := openFixture(t, "svs", "CMU-1-Small-Region.svs")
	defer s.Close()
	pl := s.Default()
	l0 := pl.Levels[0].Size
	for _, c := range []struct {
		name string
		r    wsireader.Region
		out  wsireader.Size
	}{
		{"2^22 square", wsireader.Region{Origin: wsireader.Point{X: l0.W/2 - 1<<21, Y: l0.H/2 - 1<<21}, Size: wsireader.Size{W: 1 << 22, H: 1 << 22}}, wsireader.Size{W: 8, H: 8}},
		{"2^25 rows", wsireader.Region{Origin: wsireader.Point{Y: -(1 << 24)}, Size: wsireader.Size{W: l0.W, H: 1 << 25}}, wsireader.Size{W: 2220, H: 2}},
	} {
		for _, k := range mappingKernels {
			start := time.Now()
			_, err := pl.ReadRegionScaled(c.r, c.out, wsireader.WithResampleKernel(k.k))
			testutil.SkipIfNoDecode(t, err)
			it := pl.ScaledStrips(c.r, c.out, 1, wsireader.WithStripKernel(k.k))
			var serr error
			for serr == nil {
				_, serr = it.Next()
			}
			it.Close()
			if errors.Is(serr, io.EOF) {
				serr = nil
			}
			if k.k == resample.Lanczos || (k.k == resample.Box && c.name == "2^25 rows") {
				for _, e := range []error{err, serr} {
					if e == nil || !strings.Contains(e.Error(), "too far past") {
						t.Errorf("%s %s: err %v, want too far past", c.name, k.name, e)
					}
				}
			} else if err != nil || serr != nil {
				t.Errorf("%s %s: ReadRegionScaled %v, ScaledStrips %v", c.name, k.name, err, serr)
			}
			if d := time.Since(start); d > limit {
				t.Errorf("%s %s took %v, want at most %v", c.name, k.name, d, limit)
			}
		}
	}
}

// A composite of a src wholly outside the image is the composite of
// out-of-image pixels, 0 in every channel, as in any render (#211):
// before, a channel ReadRegionScaled read with codec scaling rendered
// black, and one without failed with ErrRegionEmpty. A window starting
// below 0 makes those zeros light a color, the color of the columns of a
// render half off the image that lie far past it.
func TestRenderCompositeOffTheImage(t *testing.T) {
	for _, c := range []struct {
		name string
		open func(*testing.T) (*wsireader.Slide, *wsireader.Pyramid)
	}{{"Leica-Fluorescence-1 (JPEG)", openSCNFluorescence}, {"XT375 (16-bit)", openXT375}} {
		t.Run(c.name, func(t *testing.T) {
			_, pyr := c.open(t)
			pl, err := pyr.Plane(0, 0)
			if err != nil {
				t.Fatal(err)
			}
			l0 := pl.Levels[0].Size
			d := []wsireader.ChannelDisplay{{Channel: 0, Visible: true, Color: wsireader.RGB{R: 255, G: 128, B: 0}, Start: -10, End: 100}}
			side := min(l0.W, l0.H)
			away := wsireader.Region{Origin: wsireader.Point{X: l0.W + 100}, Size: wsireader.Size{W: side, H: side}}
			img, err := pyr.RenderComposite(0, away, wsireader.Size{W: 32, H: 32}, d, wsireader.CombineAdd)
			testutil.SkipIfNoDecode(t, err)
			if err != nil {
				t.Fatalf("a src wholly outside the image: %v", err)
			}
			half := wsireader.Region{Origin: wsireader.Point{X: l0.W - side/2}, Size: wsireader.Size{W: 2 * side, H: side}}
			part, err := pyr.RenderComposite(0, half, wsireader.Size{W: 64, H: 32}, d, wsireader.CombineAdd)
			if err != nil {
				t.Fatal(err)
			}
			want := part.Pix[63*3 : 64*3] // the last column of the first row, far past the image
			if bytes.Equal(want, []byte{0, 0, 0}) {
				t.Fatal("zeros rendered black: the window doesn't light them")
			}
			for i := 0; i < len(img.Pix); i += 3 {
				if !bytes.Equal(img.Pix[i:i+3], want) {
					t.Fatalf("pixel %d is %v, want %v, the render of out-of-image pixels", i/3, img.Pix[i:i+3], want)
				}
			}
		})
	}
}

// An unknown kernel is an error from both APIs, not a white image: the
// mapping's error used to be taken for an empty region.
func TestScaledReadsRefuseUnknownKernel(t *testing.T) {
	s := openFixture(t, "svs", "CMU-1-Small-Region.svs")
	defer s.Close()
	pl := s.Default()
	region := wsireader.Region{Origin: wsireader.Point{X: 37, Y: 101}, Size: wsireader.Size{W: 1500, H: 1200}}
	bad := resample.Kernel(99)
	for _, out := range []wsireader.Size{{W: 750, H: 600}, {W: 1000, H: 800}, region.Size} { // codec scale, none, and a copy
		it := pl.ScaledStrips(region, out, 64, wsireader.WithStripKernel(bad))
		_, err := it.Next()
		it.Close()
		if err == nil || !strings.Contains(err.Error(), "unknown kernel") {
			t.Errorf("ScaledStrips %v: err %v, want unknown kernel", out, err)
		}
		if _, err := pl.ReadRegionScaled(region, out, wsireader.WithResampleKernel(bad)); err == nil || !strings.Contains(err.Error(), "unknown kernel") {
			t.Errorf("ReadRegionScaled %v: err %v, want unknown kernel", out, err)
		}
	}
}

// A region mostly outside the slide resamples only the output pixels that
// read the slide; the rest is background. The pixels are those of one
// resample of the whole region (TestScaledStripsAreOneResample covers a
// region partly outside), and the cost is the slide's, not the region's:
// an 11× region of this one-level slide allocated 52 MB through
// ReadRegionScaled, against 5 MB before the mapping, however much wider
// than the slide an output pixel is (#211).
func TestScaledReadsMostlyOffSlide(t *testing.T) {
	s := openFixture(t, "svs", "CMU-1-Small-Region.svs")
	defer s.Close()
	pl := s.Default()
	l0 := pl.Levels[0].Size
	region := wsireader.Region{Origin: wsireader.Point{X: -400, Y: -300}, Size: wsireader.Size{W: 3000, H: 3500}}
	full, err := pl.Levels[0].ReadRegion(region)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	out := wsireader.Size{W: 300, H: 350}
	for _, k := range mappingKernels {
		got, _ := stripsImage(t, pl, region, out, 64, wsireader.WithStripKernel(k.k), wsireader.WithStripIDCTScale(1))
		if ok, desc := samePixels(got, resample.Image(full, out.W, out.H, k.k)); !ok {
			t.Errorf("%s: %s from one resample", k.name, desc)
		}
	}
	huge := wsireader.Region{Origin: wsireader.Point{X: -5 * l0.W, Y: -5 * l0.H}, Size: wsireader.Size{W: 11 * l0.W, H: 11 * l0.H}}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	if _, err := pl.ReadRegionScaled(huge, wsireader.Size{W: 100, H: 100}); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	mb := float64(after.TotalAlloc-before.TotalAlloc) / (1 << 20)
	t.Logf("an 11x region scaled to 100x100 allocated %.1f MB", mb)
	if mb > 16 {
		t.Errorf("an 11x region allocated %.1f MB, want at most 16", mb)
	}
	wideRegions(t, pl)
	if st := openStripped(t); st != nil { // a level no codec scales: ReadRegionScaled's other path
		defer st.Close()
		wideRegions(t, st.Default())
	}

	// Entirely outside: ErrRegionEmpty with codec scaling and without, and
	// strips of background.
	away := wsireader.Region{Origin: wsireader.Point{X: l0.W + 10, Y: 0}, Size: wsireader.Size{W: 600, H: 600}}
	for _, o := range []wsireader.Size{{W: 300, H: 300}, {W: 400, H: 400}} {
		if _, err := pl.ReadRegionScaled(away, o); !errors.Is(err, wsireader.ErrRegionEmpty) {
			t.Errorf("ReadRegionScaled outside the slide to %v: err %v, want ErrRegionEmpty", o, err)
		}
		img, _ := stripsImage(t, pl, away, o, 64)
		for _, b := range img.Pix {
			if b != 0xFF {
				t.Fatalf("ScaledStrips outside the slide to %v: not all background", o)
			}
		}
	}
}
