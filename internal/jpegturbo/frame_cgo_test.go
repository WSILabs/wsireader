//go:build cgo && !nocgo

package jpegturbo

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
)

// withSegment returns src with a marker segment inserted right after SOI.
func withSegment(src []byte, marker byte, payload []byte) []byte {
	n := len(payload) + 2
	seg := append([]byte{0xFF, marker, byte(n >> 8), byte(n)}, payload...)
	out := append([]byte{}, src[:2]...)
	out = append(out, seg...)
	return append(out, src[2:]...)
}

// frameSources returns the JPEGs Frame is checked against: libjpeg-turbo
// output in every subsampling, with and without restart markers, YCbCr and
// RGB (testdata, made with tj3Compress8), stdlib-encoded ones, and copies
// carrying extra COM, APPn and duplicate JFIF markers.
func frameSources(t *testing.T) map[string][]byte {
	t.Helper()
	srcs := map[string][]byte{}
	paths, _ := filepath.Glob("testdata/*.jpg")
	if len(paths) == 0 {
		t.Fatal("no testdata/*.jpg")
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		srcs[filepath.Base(p)] = b
	}
	textured := func(w, h int, gray bool) []byte {
		var img image.Image
		if gray {
			g := image.NewGray(image.Rect(0, 0, w, h))
			for i := range g.Pix {
				g.Pix[i] = byte(i*37 + i/w*11)
			}
			img = g
		} else {
			c := image.NewRGBA(image.Rect(0, 0, w, h))
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					c.Set(x, y, color.RGBA{byte(x * 3), byte(y * 5), byte(x*y + 7), 255})
				}
			}
			img = c
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	srcs["stdlib-420"] = textured(90, 61, false)
	srcs["stdlib-gray"] = textured(90, 61, true)
	base := srcs["ycc420.jpg"]
	srcs["com"] = withSegment(base, 0xFE, []byte("a comment"))
	srcs["app5"] = withSegment(base, 0xE5, []byte("vendor data"))
	srcs["dup-jfif"] = withSegment(base, 0xE0, []byte("JFIF\x00\x01\x02\x00\x00\x01\x00\x01\x00\x00"))
	return srcs
}

// frameRegions lists iMCU-aligned regions inside the image: single iMCUs,
// 2×1 iMCU blocks, and regions that run to the right and bottom edges
// (which end mid-iMCU on these odd-sized images).
func frameRegions(f *Frame) []Region {
	var rs []Region
	for y := 0; y < f.h; y += f.mcuH {
		for x := 0; x < f.w; x += f.mcuW {
			rs = append(rs,
				Region{X: x, Y: y, Width: min(f.mcuW, f.w-x), Height: min(f.mcuH, f.h-y)},
				Region{X: x, Y: y, Width: f.w - x, Height: f.h - y},
			)
			if x+2*f.mcuW <= f.w {
				rs = append(rs, Region{X: x, Y: y, Width: 2 * f.mcuW, Height: min(f.mcuH, f.h-y)})
			}
		}
	}
	return rs
}

func TestFrameCropMatchesCrop(t *testing.T) {
	srcs := frameSources(t)
	names := make([]string, 0, len(srcs))
	for n := range srcs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		src := srcs[name]
		t.Run(name, func(t *testing.T) {
			f, err := OpenFrame(src)
			if err != nil {
				t.Fatalf("OpenFrame: %v", err)
			}
			defer f.Close()
			if f.Bytes() <= 0 {
				t.Errorf("Bytes() = %d", f.Bytes())
			}
			n := 0
			for _, r := range frameRegions(f) {
				want, err := Crop(src, r)
				if err != nil {
					t.Fatalf("Crop %+v: %v", r, err)
				}
				got, err := f.Crop(r)
				if err != nil {
					t.Fatalf("Frame.Crop %+v: %v", r, err)
				}
				if !bytes.Equal(got, want) {
					t.Fatalf("Frame.Crop %+v: %d bytes differ from Crop's %d", r, len(got), len(want))
				}
				n++
			}
			t.Logf("%d regions (iMCU %dx%d) identical", n, f.mcuW, f.mcuH)
		})
	}
}

func TestFrameCropRejects(t *testing.T) {
	f, err := OpenFrame(frameSources(t)["ycc420.jpg"]) // 100x70, iMCU 16x16
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, r := range []Region{
		{X: 8, Y: 0, Width: 16, Height: 16},  // not iMCU-aligned
		{X: 0, Y: 8, Width: 16, Height: 16},  // not iMCU-aligned
		{X: 96, Y: 0, Width: 16, Height: 16}, // past the right edge
		{X: 0, Y: 64, Width: 16, Height: 16}, // past the bottom edge
		{X: 0, Y: 0, Width: 0, Height: 16},   // empty
		{X: -16, Y: 0, Width: 16, Height: 16},
	} {
		if _, err := f.Crop(r); !errors.Is(err, ErrFrameRegion) {
			t.Errorf("Crop %+v: err = %v, want ErrFrameRegion", r, err)
		}
	}
}

// TestOpenFrameRefuses: a source tjTransform would treat differently, or
// that makes libjpeg warn, is refused so callers use Crop instead.
func TestOpenFrameRefuses(t *testing.T) {
	base := frameSources(t)["ycc420.jpg"]
	exif := withSegment(base, 0xE1, append([]byte("Exif\x00\x00"), make([]byte, 16)...))
	if _, err := OpenFrame(exif); err == nil {
		t.Error("OpenFrame accepted a source whose first marker is Exif APP1")
	}
	if _, err := OpenFrame(base[:len(base)/2]); err == nil {
		t.Error("OpenFrame accepted truncated data")
	}
	if _, err := OpenFrame(nil); err == nil {
		t.Error("OpenFrame accepted an empty source")
	}
}

// TestFrameCropConcurrent: many goroutines crop one frame at once; every
// result must equal the serial one. Run with -race.
func TestFrameCropConcurrent(t *testing.T) {
	src := frameSources(t)["ycc444-rst.jpg"]
	f, err := OpenFrame(src)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	regions := frameRegions(f)
	want := make([][]byte, len(regions))
	for i, r := range regions {
		if want[i], err = f.Crop(r); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for k := 0; k < 3*len(regions); k++ {
				i := (k*7 + g) % len(regions)
				got, err := f.Crop(regions[i])
				if err != nil || !bytes.Equal(got, want[i]) {
					errs <- fmt.Errorf("goroutine %d region %+v: err %v, equal %v", g, regions[i], err, bytes.Equal(got, want[i]))
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
