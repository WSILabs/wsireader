package wsireader_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// The XT375 crop (#42 step 2; wsi-fixtures v13): 22 16-bit fluorescence
// channels, named, without colors, at 1200×1304, 600×652, 300×326 and
// 150×163.
const xt375Crop = "ome-tiff/XT375_crop.ome.tif"

// xt375Windows are DisplayDefaults(0) of the crop, computed independently
// with NumPy from tifffile's level-3 arrays: the nearest-rank 0.1st and
// 99.9th percentiles (Start, End) and the minimum and maximum (Min, Max).
var xt375Windows = [22][4]float64{
	{255, 9621, 229, 12989},
	{216, 1838, 211, 2083},
	{175, 3152, 130, 4704},
	{117, 2000, 60, 5907},
	{176, 1756, 157, 3903},
	{133, 784, 86, 1362},
	{140, 381, 92, 1676},
	{90, 1480, 34, 2906},
	{208, 1282, 147, 2555},
	{221, 5770, 210, 13052},
	{193, 5064, 182, 14871},
	{63, 682, 8, 18796},
	{189, 3546, 122, 5736},
	{140, 352, 75, 1759},
	{114, 924, 60, 3114},
	{78, 2771, 4, 3463},
	{214, 3785, 180, 12150},
	{56, 4996, 12, 13639},
	{30, 1796, 0, 3404},
	{252, 10810, 240, 16372},
	{0, 10770, 0, 17163},
	{80, 6406, 22, 8768},
}

// xt375Custom shows a few channels: a fractional window with a changed
// color, a hidden entry, an empty window (a step at 500), a channel listed
// twice, an inverted window (a step at 1500), and a window up to 65535.
var xt375Custom = []wsireader.ChannelDisplay{
	{Channel: 0, Color: wsireader.RGB{R: 13, G: 200, B: 77}, Start: 120.25, End: 3000.75, Visible: true},
	{Channel: 2, Color: wsireader.RGB{G: 255}, Start: 0, End: 1000, Visible: false},
	{Channel: 3, Color: wsireader.RGB{R: 255}, Start: 500, End: 500, Visible: true},
	{Channel: 7, Color: wsireader.RGB{G: 255, B: 255}, Start: 40, End: 900, Visible: true},
	{Channel: 7, Color: wsireader.RGB{G: 255, B: 255}, Start: 40, End: 900, Visible: true},
	{Channel: 12, Color: wsireader.RGB{R: 255, B: 255}, Start: 2000, End: 1500, Visible: true},
	{Channel: 21, Color: wsireader.RGB{R: 255, G: 255, B: 255}, Start: 100, End: 65535, Visible: true},
}

func openXT375(t *testing.T) (*wsireader.Slide, *wsireader.Pyramid) {
	t.Helper()
	s, err := wsireader.OpenFile(crossFixture(t, xt375Crop))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	pyr, err := s.Pyramid(0)
	if err != nil {
		t.Fatal(err)
	}
	return s, pyr
}

func rgbHash(img *decoder.Image) string {
	h := sha256.New()
	for y := 0; y < img.Height; y++ {
		h.Write(img.Pix[y*img.Stride : y*img.Stride+3*img.Width])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// TestCompositeXT375Reference pins the crop's display defaults and
// composites to a reference computed outside Go: tifffile's level arrays
// combined in NumPy float64 with the math RenderComposite documents, x a
// 16-bit sample. The output size equals a level's size and src is the whole
// of level 0, so the channel reads are that level's samples exactly and no
// resampling enters the comparison.
func TestCompositeXT375Reference(t *testing.T) {
	_, pyr := openXT375(t)
	defs, err := pyr.DisplayDefaults(0)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 22 {
		t.Fatalf("DisplayDefaults: %d entries, want 22", len(defs))
	}
	palette := []wsireader.RGB{{B: 255}, {G: 255}, {R: 255}, {G: 255, B: 255}, {R: 255, B: 255}, {R: 255, G: 255}, {R: 255, G: 255, B: 255}}
	for c, d := range defs {
		w := xt375Windows[c]
		want := wsireader.ChannelDisplay{Channel: c, Color: palette[c%len(palette)],
			Start: w[0], End: w[1], Min: w[2], Max: w[3], Visible: true}
		if d != want {
			t.Errorf("DisplayDefaults[%d] = %+v, want %+v", c, d, want)
		}
	}

	src := wsireader.Region{Size: wsireader.Size{W: 1200, H: 1304}}
	for _, tc := range []struct {
		out  wsireader.Size
		d    []wsireader.ChannelDisplay
		mode wsireader.Combine
		want string
	}{
		{wsireader.Size{W: 600, H: 652}, defs, wsireader.CombineAdd, "710e548629367d1e4b984c48ba8cadaaa8c0a0a34cfe02632dbe8637baa2a4b2"},
		{wsireader.Size{W: 600, H: 652}, defs, wsireader.CombineMax, "f59beac818365e8621e39b0e0718ec89058025e2d3d944dfec7aab3a7388d889"},
		{wsireader.Size{W: 600, H: 652}, xt375Custom, wsireader.CombineAdd, "6363be453f948de4b5d9852d239338f9a412c9f41126dabd442d4a3f11c7790b"},
		{wsireader.Size{W: 600, H: 652}, xt375Custom, wsireader.CombineMax, "957eba8c347a21de5de5de684c3842b6ced562a0e207be79ba1204e1a07dd00b"},
		{wsireader.Size{W: 300, H: 326}, defs, wsireader.CombineAdd, "3711e6a86645786b03b5a5a070d441970c3e00dfd52d64830fc5270658a613b6"},
		{wsireader.Size{W: 300, H: 326}, defs, wsireader.CombineMax, "40dce19d5a04605c1a515a7b73e7183b702f5269a172e168091bd9776fdcbf12"},
		{wsireader.Size{W: 300, H: 326}, xt375Custom, wsireader.CombineAdd, "019257f745bb77807e5a618c2ba2c567b5f7d6cdb5f97a6b1ebf9b504c4f54e7"},
		{wsireader.Size{W: 300, H: 326}, xt375Custom, wsireader.CombineMax, "991be8fdfaaca407130f56facdb006a3d99129eb83c0f951cc3d095c75a4a78c"},
	} {
		img, err := pyr.RenderComposite(0, src, tc.out, tc.d, tc.mode)
		if err != nil {
			t.Fatalf("RenderComposite %v %v: %v", tc.out, tc.mode, err)
		}
		if img.Format != decoder.RGB8 || img.Width != tc.out.W || img.Height != tc.out.H {
			t.Fatalf("RenderComposite %v %v: %v %dx%d", tc.out, tc.mode, img.Format, img.Width, img.Height)
		}
		if got := rgbHash(img); got != tc.want {
			t.Errorf("RenderComposite out %v, %d entries, %v: sha256 %s, want %s (NumPy reference)", tc.out, len(tc.d), tc.mode, got, tc.want)
		}
	}
}

// TestCompositeXT375Thumbnail: the thumbnail of the crop (and of the
// whole XT375, local only) is its default composite, RGB8, fitted to the
// bounds, combined with CombineMax (ThumbnailCombine for 22 channels).
func TestCompositeXT375Thumbnail(t *testing.T) {
	for _, tc := range []struct {
		rel  string
		want wsireader.Size
	}{
		{xt375Crop, wsireader.Size{W: 236, H: 256}},                // 1200×1304 scaled by 256/1304
		{"ome-tiff/XT375.ome.tif", wsireader.Size{W: 256, H: 214}}, // 5712×4779 scaled by 256/5712
	} {
		t.Run(tc.rel, func(t *testing.T) {
			s, err := wsireader.OpenFile(crossFixture(t, tc.rel))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			pyr, err := s.Pyramid(0)
			if err != nil {
				t.Fatal(err)
			}
			if !pyr.RendersComposite() {
				t.Fatal("RendersComposite = false")
			}
			bounds := wsireader.Size{W: 256, H: 256}
			if sz, err := s.ThumbnailSize(bounds); err != nil || sz != tc.want {
				t.Fatalf("ThumbnailSize = %v, %v; want %v", sz, err, tc.want)
			}
			img, err := s.RenderThumbnail(bounds)
			testutil.SkipIfNoDecode(t, err)
			if err != nil {
				t.Fatal(err)
			}
			if img.Format != decoder.RGB8 || img.Width != tc.want.W || img.Height != tc.want.H {
				t.Fatalf("RenderThumbnail: %v %dx%d, want RGB8 %v", img.Format, img.Width, img.Height, tc.want)
			}
			defs, err := pyr.DisplayDefaults(0)
			if err != nil {
				t.Fatal(err)
			}
			if pyr.ThumbnailCombine() != wsireader.CombineMax {
				t.Fatalf("ThumbnailCombine = %v for 22 channels, want CombineMax", pyr.ThumbnailCombine())
			}
			comp, err := pyr.RenderComposite(0, wsireader.Region{Size: pyr.Size()}, tc.want, defs, wsireader.CombineMax)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(img.Pix, comp.Pix) {
				t.Error("RenderThumbnail isn't the default composite")
			}
		})
	}
}

// TestCompositeXT375Concurrent: on a fresh slide, concurrent first
// DisplayDefaults calls, thumbnails and composites (resampled and at
// level sizes) agree with serial renders on another slide (run under
// -race).
func TestCompositeXT375Concurrent(t *testing.T) {
	_, ref := openXT375(t)
	defs, err := ref.DisplayDefaults(0)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	type job struct {
		src  wsireader.Region
		out  wsireader.Size
		d    []wsireader.ChannelDisplay
		mode wsireader.Combine
	}
	whole := wsireader.Region{Size: wsireader.Size{W: 1200, H: 1304}}
	part := wsireader.Region{Origin: wsireader.Point{X: 301, Y: 157}, Size: wsireader.Size{W: 517, H: 611}}
	var jobs []job
	for _, mode := range []wsireader.Combine{wsireader.CombineAdd, wsireader.CombineMax} {
		for _, d := range [][]wsireader.ChannelDisplay{defs, xt375Custom} {
			jobs = append(jobs,
				job{whole, wsireader.Size{W: 300, H: 326}, d, mode},
				job{whole, wsireader.Size{W: 211, H: 229}, d, mode},
				job{part, wsireader.Size{W: 160, H: 190}, d, mode})
		}
	}
	want := make([][]byte, len(jobs))
	for i, j := range jobs {
		img, err := ref.RenderComposite(0, j.src, j.out, j.d, j.mode)
		if err != nil {
			t.Fatal(err)
		}
		want[i] = img.Pix
	}
	thumb, err := ref.RenderThumbnail(wsireader.Size{W: 128})
	if err != nil {
		t.Fatal(err)
	}

	s, pyr := openXT375(t)
	var wg sync.WaitGroup
	for k := 0; k < 2; k++ {
		for i, j := range jobs {
			wg.Go(func() {
				img, err := pyr.RenderComposite(0, j.src, j.out, j.d, j.mode)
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
			d, err := pyr.DisplayDefaults(0)
			if err != nil {
				t.Error(err)
				return
			}
			for c := range d {
				if d[c] != defs[c] {
					t.Errorf("concurrent DisplayDefaults[%d] = %+v, want %+v", c, d[c], defs[c])
				}
			}
		})
		wg.Go(func() {
			img, err := s.RenderThumbnail(wsireader.Size{W: 128})
			if err != nil {
				t.Error(err)
				return
			}
			if !bytes.Equal(img.Pix, thumb.Pix) {
				t.Error("concurrent thumbnail differs from the serial render")
			}
		})
	}
	wg.Wait()
}
