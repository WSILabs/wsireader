package ometiff_test

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/deflate"
	_ "github.com/wsilabs/wsireader/decoder/lzw"
)

// Focal planes and palette channels (#42 step 5) on tiny synthetic
// OME-TIFFs that testdata/make_zstack.py writes. Their samples are
// zstackValue at level 0; level 1 is level 0 at every second row and column.

func zstackValue(x, y, c, z int) byte { return byte((7*x + 13*y + 50*c + 20*z) % 256) }

func openSynthetic(t *testing.T, name string, opts ...wsireader.Option) *wsireader.Slide {
	t.Helper()
	s, err := wsireader.OpenFile("testdata/"+name, opts...)
	if err != nil {
		t.Fatalf("OpenFile %s: %v", name, err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// checkZPlane reads every level of plane (c, z) whole and checks each
// sample against zstackValue at the level's step (1 at level 0, 2 at 1).
func checkZPlane(t *testing.T, pyr *wsireader.Pyramid, c, z int, opts ...wsireader.DecodeOption) {
	t.Helper()
	p, err := pyr.Plane(c, z)
	if err != nil {
		t.Fatal(err)
	}
	if p.Format() != decoder.Gray8 {
		t.Fatalf("plane (%d, %d): format %v, want Gray8", c, z, p.Format())
	}
	for k := range p.Levels {
		lvl, _ := p.Level(k)
		img, err := lvl.ReadRegion(wsireader.Region{Size: lvl.Size}, opts...)
		if err != nil {
			t.Fatalf("plane (%d, %d) level %d: %v", c, z, k, err)
		}
		step := 1 << k
		for y := 0; y < lvl.Size.H; y++ {
			for x := 0; x < lvl.Size.W; x++ {
				if got, want := img.Pix[y*img.Stride+x], zstackValue(x*step, y*step, c, z); got != want {
					t.Fatalf("plane (%d, %d) level %d (%d, %d) = %d, want %d", c, z, k, x, y, got, want)
				}
			}
		}
	}
}

// palette-zstack.ome.tif: retina_large's layout in small. Two pyramids of
// 2 channels × focal planes, every plane a palette directory in strips
// whose indices read as Gray8; the middle plane is nominal.
func TestPaletteZStack(t *testing.T) {
	s := openSynthetic(t, "palette-zstack.ome.tif")
	pyrs := s.Pyramids()
	if len(pyrs) != 2 {
		t.Fatalf("%d pyramids, want 2", len(pyrs))
	}
	for i, want := range []struct {
		name     string
		z        int
		offsets  []float64
		nominal  int
		sizes    []wsireader.Size
		channels int
	}{
		{"stack", 3, []float64{-0.5, 0, 0.5}, 1, []wsireader.Size{{W: 40, H: 30}, {W: 20, H: 15}}, 2},
		{"stack level 2", 2, []float64{0, 1}, 0, []wsireader.Size{{W: 10, H: 8}}, 2},
	} {
		pyr := pyrs[i]
		if pyr.Name != want.name || len(pyr.FocalPlanes) != want.z || pyr.NominalFocalPlane != want.nominal || len(pyr.Planes) != want.channels*want.z {
			t.Fatalf("pyramid %d: %q, %d focal planes, nominal %d, %d planes", i, pyr.Name, len(pyr.FocalPlanes), pyr.NominalFocalPlane, len(pyr.Planes))
		}
		for z, fp := range pyr.FocalPlanes {
			if math.Abs(fp.OffsetMicrons-want.offsets[z]) > 1e-12 {
				t.Errorf("pyramid %d focal plane %d offset %v, want %v", i, z, fp.OffsetMicrons, want.offsets[z])
			}
		}
		reds := []wsireader.RGB{{R: 255}, {G: 255}}
		for c, ch := range pyr.Channels {
			if ch.Samples != 1 || ch.BitsStored != 8 || ch.Color == nil || *ch.Color != reds[c] {
				t.Errorf("pyramid %d channel %d: %+v color %v", i, c, ch, ch.Color)
			}
		}
		if pyr.LevelCount() != len(want.sizes) {
			t.Fatalf("pyramid %d: %d levels, want %d", i, pyr.LevelCount(), len(want.sizes))
		}
		for c := 0; c < want.channels; c++ {
			for z := 0; z < want.z; z++ {
				p, err := pyr.Plane(c, z)
				if err != nil {
					t.Fatal(err)
				}
				if p.FocalPlane != pyr.FocalPlanes[z] || p.Channel.Color == nil {
					t.Errorf("pyramid %d plane (%d, %d): focal plane %v channel %+v", i, c, z, p.FocalPlane, p.Channel)
				}
				for k, l := range p.Levels {
					// A pyramid stored only in strips gets 512-px virtual tiles,
					// re-encoded as LZW.
					if l.Size != want.sizes[k] || l.TileSize != (wsireader.Size{W: 512, H: 512}) || l.Compression != wsireader.CompressionLZW {
						t.Errorf("pyramid %d plane (%d, %d) level %d: size %v tile %v %v", i, c, z, k, l.Size, l.TileSize, l.Compression)
					}
				}
				checkZPlane(t, pyr, c, z)
			}
		}
	}
	if d := s.Default(); d.C != 0 || d.Z != 1 {
		t.Errorf("Default() is plane (%d, %d), want (0, 1)", d.C, d.Z)
	}
	if _, err := pyrs[0].Plane(0, 3); !errors.Is(err, wsireader.ErrPlaneOutOfRange) {
		t.Errorf("Plane(0, 3) err = %v, want ErrPlaneOutOfRange", err)
	}
	// The composite renders the nominal plane's channels.
	thumb, err := pyrs[0].RenderThumbnail(wsireader.Size{W: 40, H: 30})
	if err != nil || thumb.Format != decoder.RGB8 || thumb.Width != 40 || thumb.Height != 30 {
		t.Fatalf("RenderThumbnail: %v, %+v", err, thumb)
	}
}

// WithTileSize sets the tile size of a pyramid stored only in strips; a raw
// tile is the crop re-encoded as LZW, decoding back to the same samples.
func TestPaletteZStackTileSize(t *testing.T) {
	s := openSynthetic(t, "palette-zstack.ome.tif", wsireader.WithTileSize(16, 16))
	pyr, _ := s.Pyramid(0)
	p, _ := pyr.Plane(1, 2)
	lvl, _ := p.Level(0)
	if lvl.TileSize != (wsireader.Size{W: 16, H: 16}) || lvl.Grid != (wsireader.Size{W: 3, H: 2}) {
		t.Fatalf("level 0: tile %v grid %v, want 16 × 16 in 3 × 2", lvl.TileSize, lvl.Grid)
	}
	img, err := lvl.DecodedTile(2, 1)
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			want := byte(0) // past the 40 × 30 edge: no signal
			if 32+x < 40 && 16+y < 30 {
				want = zstackValue(32+x, 16+y, 1, 2)
			}
			if got := img.Pix[y*img.Stride+x]; got != want {
				t.Fatalf("tile (2, 1) at (%d, %d) = %d, want %d", x, y, got, want)
			}
		}
	}
	checkZPlane(t, pyr, 1, 2)
}

// palette-tiled.ome.tif: palettes of index × 257, gray and blue, in tiles.
func TestPaletteTiled(t *testing.T) {
	s := openSynthetic(t, "palette-tiled.ome.tif")
	pyr, _ := s.Pyramid(0)
	if len(pyr.Channels) != 2 || len(pyr.FocalPlanes) != 1 {
		t.Fatalf("%d channels, %d focal planes", len(pyr.Channels), len(pyr.FocalPlanes))
	}
	for c := range pyr.Channels {
		p, _ := pyr.Plane(c, 0)
		if l := p.Levels[0]; l.TileSize != (wsireader.Size{W: 16, H: 16}) {
			t.Errorf("channel %d: tile size %v, want the stored 16 × 16", c, l.TileSize)
		}
		checkZPlane(t, pyr, c, 0)
	}
}

// gray-zstack.ome.tif: one BlackIsZero channel, 4 focal planes 1500 nm
// apart; nominal is plane 1, the lower middle.
func TestGrayZStack(t *testing.T) {
	s := openSynthetic(t, "gray-zstack.ome.tif")
	pyr, _ := s.Pyramid(0)
	if len(pyr.Channels) != 1 || len(pyr.FocalPlanes) != 4 || pyr.NominalFocalPlane != 1 {
		t.Fatalf("%d channels, %d focal planes, nominal %d", len(pyr.Channels), len(pyr.FocalPlanes), pyr.NominalFocalPlane)
	}
	for z, want := range []float64{-1.5, 0, 1.5, 3} {
		if got := pyr.FocalPlanes[z].OffsetMicrons; math.Abs(got-want) > 1e-12 {
			t.Errorf("focal plane %d offset %v, want %v", z, got, want)
		}
		checkZPlane(t, pyr, 0, z)
	}
	if d := s.Default(); d.Z != 1 {
		t.Errorf("Default() at z %d, want 1", d.Z)
	}
}

// A palette that isn't a ramp of its index is indexed color, refused.
func TestRefusesIndexedPalette(t *testing.T) {
	_, err := wsireader.OpenFile("testdata/palette-indexed.ome.tif")
	const want = "channel 1: palette (PhotometricInterpretation 3) whose ColorMap isn't an intensity ramp"
	if !errors.Is(err, wsireader.ErrUnsupportedFormat) || err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want ErrUnsupportedFormat mentioning %q", err, want)
	}
}

// xyczt-zstack.ome.tif: one bare <TiffData/> maps all 6 directories in
// XYCZT order, channel fastest, so DimensionOrder alone decides which
// directory is which (c, z).
func TestXYCZTZStack(t *testing.T) {
	s := openSynthetic(t, "xyczt-zstack.ome.tif")
	pyr, _ := s.Pyramid(0)
	if len(pyr.Channels) != 2 || len(pyr.FocalPlanes) != 3 || pyr.NominalFocalPlane != 1 {
		t.Fatalf("%d channels, %d focal planes, nominal %d", len(pyr.Channels), len(pyr.FocalPlanes), pyr.NominalFocalPlane)
	}
	for c := 0; c < 2; c++ {
		for z := 0; z < 3; z++ {
			checkZPlane(t, pyr, c, z)
		}
	}
}

// huge-z.ome.tif: one directory whose OME-XML claims 2^46 focal planes is
// refused at open, before anything is allocated for them (it used to
// panic in makeslice once Z was accepted).
func TestRefusesMorePlanesThanDirectories(t *testing.T) {
	_, err := wsireader.OpenFile("testdata/huge-z.ome.tif")
	const want = "1 channels × 70368744177664 focal planes × 1 time points, but the file has 1 directories"
	if !errors.Is(err, wsireader.ErrUnsupportedFormat) || err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want ErrUnsupportedFormat mentioning %q", err, want)
	}
}

// tiled-then-strips.ome.tif: a strip-only Z pyramid after a tiled channel
// pyramid takes its own tile size (512, or WithTileSize), not pyramid 0's;
// pyramid 0 keeps its stored tiles.
func TestStripOnlyZStackAfterTiledPyramid(t *testing.T) {
	for _, tc := range []struct {
		opts  []wsireader.Option
		strip wsireader.Size
	}{
		{nil, wsireader.Size{W: 512, H: 512}},
		{[]wsireader.Option{wsireader.WithTileSize(8, 8)}, wsireader.Size{W: 8, H: 8}},
	} {
		s := openSynthetic(t, "tiled-then-strips.ome.tif", tc.opts...)
		pyrs := s.Pyramids()
		if len(pyrs) != 2 || len(pyrs[1].FocalPlanes) != 2 || len(pyrs[1].Channels) != 1 {
			t.Fatalf("%d pyramids", len(pyrs))
		}
		if got := pyrs[0].Planes[0].Levels[0].TileSize; got != (wsireader.Size{W: 16, H: 16}) {
			t.Errorf("pyramid 0 tile size %v, want the stored 16 × 16", got)
		}
		for z := 0; z < 2; z++ {
			p, _ := pyrs[1].Plane(0, z)
			if got := p.Levels[0].TileSize; got != tc.strip {
				t.Errorf("pyramid 1 plane %d tile size %v, want %v", z, got, tc.strip)
			}
			checkZPlane(t, pyrs[1], 0, z)
		}
		for c := 0; c < 2; c++ {
			checkZPlane(t, pyrs[0], c, 0)
		}
	}
}
