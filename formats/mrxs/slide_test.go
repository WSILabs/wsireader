package mrxs

import (
	"errors"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// sameAsLayout checks an RGB read of (x, y, w, h) at level n against the
// layout composite: covered pixels equal, uncovered ones white. The layout
// is what TestLayoutMatchesOpenSlide and the registration gates verify, so
// this proves the shared compositors draw it faithfully.
func sameAsLayout(t *testing.T, c *container, tl *tilerLevel, n int, img *decoder.Image, x, y, w, h int, what string) {
	t.Helper()
	want, _ := composeRGBA(t, c, tl.zl, tl.layout(), x, y, w, h)
	bad := 0
	for py := 0; py < h; py++ {
		for px := 0; px < w; px++ {
			wp := want[(py*w+px)*4:]
			gp := img.Pix[py*img.Stride+px*3:]
			exp := [3]byte{255, 255, 255}
			if wp[3] == 255 {
				exp = [3]byte{wp[0], wp[1], wp[2]}
			}
			if gp[0] != exp[0] || gp[1] != exp[1] || gp[2] != exp[2] {
				if bad == 0 {
					t.Errorf("%s level %d (%d,%d): pixel (%d,%d) = %v, want %v", what, n, x, y, px, py, gp[:3], exp)
				}
				bad++
			}
		}
	}
	if bad > 0 {
		t.Errorf("%s level %d (%d,%d) %d×%d: %d pixels differ", what, n, x, y, w, h, bad)
	}
}

func openSample(t *testing.T, name string) (*wsireader.Slide, *Tiler) {
	t.Helper()
	base := os.Getenv("WSIREADER_TESTDIR")
	path := filepath.Join(base, "mrxs", name+".mrxs")
	if base == "" || !IsMRXS(path) {
		t.Skipf("%s not available", name)
	}
	start := time.Now()
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: open %v", name, time.Since(start))
	t.Cleanup(func() { s.Close() })
	if s.Format() != wsireader.FormatMRXS {
		t.Fatalf("format %q", s.Format())
	}
	// The same slide opened directly, for its layouts.
	tl, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tl.Close() })
	return s, tl
}

func TestSlideReads(t *testing.T) {
	for _, name := range []string{"CMU-1", "CMU-1-Saved-1_2", "CMU-1-Saved-1_16", "Mirax2.2-1"} {
		t.Run(name, func(t *testing.T) {
			s, tr := openSample(t, name)
			levels := s.Levels()
			if len(levels) != len(tr.levels) {
				t.Fatalf("%d levels", len(levels))
			}
			rng := rand.New(rand.NewSource(5))
			for n, lv := range levels {
				tl := tr.levels[n]
				size := min(256, lv.Size.W, lv.Size.H)
				regions := tissueRegions(t, tr.c, tl.layout(), n, size, 2, rng)
				for _, r := range regions {
					x, y := max(r[0], 0), max(r[1], 0)
					img, err := lv.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: x, Y: y}, Size: wsireader.Size{W: size, H: size}}, wsireader.WithFormat(decoder.PixelFormatRGB))
					testutil.SkipIfNoDecode(t, err)
					if err != nil {
						t.Fatalf("level %d ReadRegion: %v", n, err)
					}
					sameAsLayout(t, tr.c, tl, n, img, x, y, size, size, "ReadRegion")
				}
				// A display tile over the first region.
				if len(regions) > 0 {
					ts := lv.TileSize
					tx, ty := max(regions[0][0], 0)/ts.W, max(regions[0][1], 0)/ts.H
					img, err := lv.StitchedTile(tx, ty, wsireader.WithFormat(decoder.PixelFormatRGB))
					testutil.SkipIfNoDecode(t, err)
					if err != nil {
						t.Fatalf("level %d StitchedTile: %v", n, err)
					}
					w, h := min(ts.W, lv.Size.W-tx*ts.W), min(ts.H, lv.Size.H-ty*ts.H)
					sameAsLayout(t, tr.c, tl, n, img, tx*ts.W, ty*ts.H, w, h, "StitchedTile")
				}
			}

			// ScaledStrips at identity over a level-0 region.
			reg := tissueRegions(t, tr.c, tr.levels[0].layout(), 0, 300, 1, rng)
			if len(reg) == 1 {
				src := wsireader.Region{Origin: wsireader.Point{X: max(reg[0][0], 0), Y: max(reg[0][1], 0)}, Size: wsireader.Size{W: 300, H: 300}}
				it := s.Pyramid(0).ScaledStrips(src, src.Size, 64)
				defer it.Close()
				row := 0
				for {
					strip, err := it.Next()
					if errors.Is(err, io.EOF) {
						break
					}
					testutil.SkipIfNoDecode(t, err)
					if err != nil {
						t.Fatalf("ScaledStrips: %v", err)
					}
					rgb := toRGB(strip)
					sameAsLayout(t, tr.c, tr.levels[0], 0, rgb, src.Origin.X, src.Origin.Y+row, rgb.Width, rgb.Height, "ScaledStrips")
					row += strip.Height
				}
				if row != 300 {
					t.Errorf("ScaledStrips gave %d rows", row)
				}
			}
		})
	}
}

// toRGB converts a strip to packed RGB if it isn't already.
func toRGB(img *decoder.Image) *decoder.Image {
	if img.Format == decoder.PixelFormatRGB {
		return img
	}
	bpp := len(img.Pix) / max(img.Height, 1) / max(img.Width, 1)
	out := decoder.NewImageFormat(img.Width, img.Height, decoder.PixelFormatRGB)
	for y := 0; y < img.Height; y++ {
		for x := 0; x < img.Width; x++ {
			copy(out.Pix[y*out.Stride+x*3:y*out.Stride+x*3+3], img.Pix[y*img.Stride+x*bpp:])
		}
	}
	return out
}

func TestSlideTilesAndMetadata(t *testing.T) {
	s, tr := openSample(t, "CMU-1-Saved-1_2") // in the public corpus (wsi-fixtures v10)
	lv := s.Levels()[0]
	if !lv.Overlapping || lv.OverlapMode != wsireader.OverlapStitched {
		t.Errorf("level 0 overlap %v/%v", lv.Overlapping, lv.OverlapMode)
	}
	if lv.Size != (wsireader.Size{W: 57230, H: 117638}) || lv.TileSize != (wsireader.Size{W: 340, H: 256}) || lv.Grid != (wsireader.Size{W: 176, H: 488}) {
		t.Errorf("level 0 = size %v tile %v grid %v", lv.Size, lv.TileSize, lv.Grid)
	}
	im := tr.levels[0].zl.images[0]
	b, err := lv.Tile(im.x/2, im.y/2) // grid cells are 2 full-resolution images
	if err != nil || len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		t.Errorf("Tile(%d,%d) = %d bytes, %v", im.x/2, im.y/2, len(b), err)
	}
	if _, err := lv.Tile(0, 0); !errors.Is(err, wsireader.ErrSparseTile) && im.x+im.y != 0 {
		t.Errorf("Tile(0,0) on an unscanned cell: %v, want ErrSparseTile", err)
	}
	if _, err := lv.Tile(176, 0); !errors.Is(err, wsireader.ErrTileOutOfBounds) {
		t.Errorf("Tile past the grid: %v", err)
	}
	md := s.Metadata()
	if md.Magnification != 20 || md.MPP.X == 0 || md.ScannerManufacturer != "3DHISTECH" || md.AcquisitionDateTime.Year() != 2009 {
		t.Errorf("metadata %+v", md)
	}
	if md.Properties["mrxs.GENERAL.SLIDE_ID"] != tr.c.slideID {
		t.Error("GENERAL properties not passed through")
	}
	types := map[wsireader.AssociatedType]bool{}
	for _, a := range s.AssociatedImages() {
		types[a.Type()] = true
		img, err := a.Decode(decoder.DecodeOptions{Format: decoder.PixelFormatRGB})
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatalf("%s: %v", a.Type(), err)
		}
		if img.Width != a.Size().W || img.Height != a.Size().H {
			t.Errorf("%s decodes %d×%d, declared %v", a.Type(), img.Width, img.Height, a.Size())
		}
	}
	if !types[wsireader.AssociatedLabel] || !types[wsireader.AssociatedOverview] || !types[wsireader.AssociatedThumbnail] {
		t.Errorf("associated types %v", types)
	}
}

func TestOpenFileRefusesFluorescence(t *testing.T) {
	path := filepath.Join(os.Getenv("WSIREADER_TESTDIR"), "mrxs", "Mirax2-Fluorescence-1.mrxs")
	if !IsMRXS(path) {
		t.Skip("fluorescence sample not available")
	}
	_, err := wsireader.OpenFile(path)
	if err == nil || !errors.Is(err, wsireader.ErrUnsupportedFormat) || !strings.Contains(err.Error(), "brightfield") {
		t.Fatalf("err = %v, want the brightfield refusal", err)
	}
}

// Fresh slides read from many goroutines: data files open and layouts build
// under contention (run with -race). The data-file race needs a slide whose
// images span files not opened at open time: CMU-1-Saved-1_2 (in the public
// corpus) reports it without container.filesMu; the one-file synthetic
// slide, which runs everywhere, only covers concurrent raw reads.
func TestConcurrentReads(t *testing.T) {
	t.Run("synthetic", func(t *testing.T) {
		s, err := wsireader.OpenFile(newSynthSlide().write(t, t.TempDir()))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		lv := s.Levels()[0]
		var wg sync.WaitGroup
		for g := 0; g < 16; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if b, err := lv.Tile(1, 1); err != nil || string(b) != "image 9" {
					t.Errorf("Tile(1,1) = %q, %v", b, err)
				}
			}()
		}
		wg.Wait()
	})
	t.Run("CMU-1-Saved-1_2", func(t *testing.T) {
		s, tr := openSample(t, "CMU-1-Saved-1_2")
		regions := tissueRegions(t, tr.c, tr.levels[0].layout(), 0, 256, 16, rand.New(rand.NewSource(3)))
		// Decode once here: goroutines can't skip.
		_, err := s.Levels()[0].ReadRegion(wsireader.Region{Origin: wsireader.Point{X: regions[0][0], Y: regions[0][1]}, Size: wsireader.Size{W: 8, H: 8}})
		testutil.SkipIfNoDecode(t, err)
		for n := 0; n < 3; n++ {
			lv := s.Levels()[n]
			var wg sync.WaitGroup
			for _, r := range regions {
				wg.Add(1)
				go func() {
					defer wg.Done()
					reg := wsireader.Region{Origin: wsireader.Point{X: max(r[0]>>n, 0), Y: max(r[1]>>n, 0)}, Size: wsireader.Size{W: 128, H: 128}}
					if _, err := lv.ReadRegion(reg); err != nil {
						t.Errorf("level %d ReadRegion: %v", n, err)
					}
				}()
			}
			wg.Wait()
		}
	})
}
