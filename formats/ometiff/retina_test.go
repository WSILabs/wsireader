package ometiff_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

// retina_large (#42 step 5): a confocal Z-stack, 2 channels × 64 focal
// planes 0.2 µm apart, 8-bit, that Bio-Formats converted from Imaris. One
// classic-TIFF directory per (channel, plane), XYZCT, each a palette image
// (a red or green ramp of index × 256) in Deflate strips one row high, with
// 2 SubIFD levels; then Imaris' second resolution level as a second OME
// Image (2 × 32 planes at 1/8 scale, no SubIFDs). The crop (public fixture,
// wsi-fixtures v15) keeps that structure; see its .PROVENANCE.
//
// Expected values come from tifffile 2026.12.12 (each page's asarray(): the
// palette indices) as SHA-256.

const (
	retinaCrop = "retina_large_crop.ome.tiff"
	retinaFull = "retina_large.ome.tiff"
)

// retinaLevel pins one level of one pyramid: the SHA-256 over every plane's
// whole level, channel by channel, focal plane by focal plane.
type retinaLevel struct {
	p, level int
	size     wsireader.Size
	sha      string
}

var retinaCropLevels = []retinaLevel{
	{0, 0, wsireader.Size{W: 576, H: 384}, "104a27df2fc205875a31bc9b0df7e40f3c4a855db75bb9a8cab2447152419f36"},
	{0, 1, wsireader.Size{W: 288, H: 192}, "b43666348cc18905d1e6a4f97434d49aa671fe33c6067c52a5ff25410c5d308f"},
	{0, 2, wsireader.Size{W: 144, H: 96}, "f43ad8ff8c28835f46d8dff6779ba666e246384eb73e8989795424254ad82671"},
	{1, 0, wsireader.Size{W: 72, H: 48}, "979a6178ab11c2f9a51cc2cb307d2b9006dc06ca121c726f7cd4b4b36b9a7613"},
}

var retinaFullLevels = []retinaLevel{
	{0, 0, wsireader.Size{W: 2048, H: 1567}, "2a5eb717a214fba3df03eb59a1f415cecf58aebb20d82336c6082cb8f8c1dad8"},
	{0, 1, wsireader.Size{W: 1024, H: 783}, "46d011b14561bc8c191e611d1693a52ee5a582b6da4999e9bf8df3739c94baa8"},
	{0, 2, wsireader.Size{W: 512, H: 391}, "4d2ce01f5f7481d5147cdfc7716127b581f4ec18c6a69097fbeb447724bf96cf"},
	{1, 0, wsireader.Size{W: 256, H: 195}, "5974132a29d42b9c0bd62625807f0ae7ed4a2c970928ed8a9ae87d181be3bcaf"},
}

// retinaCropPlanes pins single planes of the crop: the nominal plane of
// each channel, plane 0 of the red channel (all zero in the source) and the
// last plane of the green one.
var retinaCropPlanes = []struct {
	p, c, z, level int
	sha            string
}{
	{0, 0, 31, 0, "575698d4664b115c0d6e2c7abc56cfb0723fc1b9ef00f5c7a1ad4eba2931698c"},
	{0, 0, 31, 2, "8d03bbaa6ca4267fb0fe57db61560150c2ce8b24ea60cca54d91faf6bbc8d144"},
	{0, 1, 31, 0, "1cf37abfb6d8a3dbed980685f97daa9df9eb189324f56d575922c1776c05f458"},
	{0, 1, 31, 1, "f0f986a6b58cb685d14470bff9bc36ab31ca7e1bea5af6eac056bfbaefd0361d"},
	{0, 0, 0, 0, "ee961e92ad4f21f2180e880c05620c4c651170bd8d906a75b56b3b3f3c2d4182"},
	{0, 1, 63, 2, "a2309b9abef9d1744aecd4e9f712976e4fd1b1d0d8a7afddc77881d7bb2b3cf2"},
	{1, 0, 15, 0, "9b710a898d5ff37c95865c5266c849e956e3e79f1ea47f1ab28d140d515bcf3e"},
	{1, 1, 31, 0, "480c366f4a6b2fa88c891b00cb1941888974cf89a17557975910def9b5860f4a"},
}

func readWholeLevel(t *testing.T, pyr *wsireader.Pyramid, c, z, level int) *decoder.Image {
	t.Helper()
	p, err := pyr.Plane(c, z)
	if err != nil {
		t.Fatal(err)
	}
	lvl, err := p.Level(level)
	if err != nil {
		t.Fatal(err)
	}
	img, err := lvl.ReadRegion(wsireader.Region{Size: lvl.Size})
	if err != nil {
		t.Fatalf("pyramid %d plane (%d, %d) level %d: %v", pyr.Index, c, z, level, err)
	}
	if img.Format != decoder.Gray8 {
		t.Fatalf("pyramid %d plane (%d, %d) level %d: format %v, want Gray8", pyr.Index, c, z, level, img.Format)
	}
	return img
}

// checkRetinaLevels reads every plane of every pinned level whole and
// compares the digest over all of them.
func checkRetinaLevels(t *testing.T, s *wsireader.Slide, pins []retinaLevel) {
	t.Helper()
	for _, pin := range pins {
		pyr, err := s.Pyramid(pin.p)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		for c := range pyr.Channels {
			for z := range pyr.FocalPlanes {
				img := readWholeLevel(t, pyr, c, z, pin.level)
				if img.Width != pin.size.W || img.Height != pin.size.H {
					t.Fatalf("pyramid %d level %d: %dx%d, want %v", pin.p, pin.level, img.Width, img.Height, pin.size)
				}
				for r := 0; r < img.Height; r++ {
					h.Write(img.Pix[r*img.Stride : r*img.Stride+img.Width])
				}
			}
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != pin.sha {
			t.Errorf("pyramid %d level %d: every plane hashes to %s, want tifffile's %s", pin.p, pin.level, got, pin.sha)
		}
	}
}

// The crop opens as two pyramids of 2 channels × 64 and × 32 focal
// planes, the middle plane nominal (#42 step 5).
func TestRetinaCropOpen(t *testing.T) {
	s := openLuCa(t, retinaCrop)
	pyrs := s.Pyramids()
	if len(pyrs) != 2 {
		t.Fatalf("%d pyramids, want 2", len(pyrs))
	}
	for i, want := range []struct {
		name    string
		z       int
		nominal int
		dz, mpp float64
		levels  int
	}{
		{"retina_large.ims Resolution Level 1", 64, 31, 0.19999999999999998, 0.02290576171875, 3},
		{"retina_large.ims Resolution Level 2", 32, 15, 0.39999999999999997, 0.18324609375, 1},
	} {
		pyr := pyrs[i]
		if pyr.Name != want.name || len(pyr.FocalPlanes) != want.z || pyr.NominalFocalPlane != want.nominal ||
			len(pyr.Channels) != 2 || len(pyr.Planes) != 2*want.z || pyr.LevelCount() != want.levels {
			t.Fatalf("pyramid %d: %q, %d focal planes, nominal %d, %d channels, %d planes, %d levels",
				i, pyr.Name, len(pyr.FocalPlanes), pyr.NominalFocalPlane, len(pyr.Channels), len(pyr.Planes), pyr.LevelCount())
		}
		for z, fp := range pyr.FocalPlanes {
			if want := float64(z-want.nominal) * want.dz; fp.OffsetMicrons != want {
				t.Errorf("pyramid %d focal plane %d: offset %v, want %v", i, z, fp.OffsetMicrons, want)
			}
		}
		for c, col := range []wsireader.RGB{{R: 255}, {G: 255}} {
			ch := pyr.Channels[c]
			if ch.Name != "" || ch.Color == nil || *ch.Color != col || ch.Samples != 1 || ch.BitsStored != 8 {
				t.Errorf("pyramid %d channel %d: %+v color %v", i, c, ch, ch.Color)
			}
		}
		p, _ := pyr.Plane(1, want.z-1)
		for k, l := range p.Levels {
			ds := float64(int(1) << k)
			if l.TileSize != (wsireader.Size{W: 512, H: 512}) || l.Compression != wsireader.CompressionLZW ||
				l.Downsample != ds || math.Abs(l.MPP.X-want.mpp*ds) > 1e-12 {
				t.Errorf("pyramid %d level %d: tile %v %v downsample %v MPP %v", i, k, l.TileSize, l.Compression, l.Downsample, l.MPP)
			}
		}
	}
	if d := s.Default(); d.C != 0 || d.Z != 31 || d.FocalPlane.OffsetMicrons != 0 {
		t.Errorf("Default() is plane (%d, %d) at %v µm, want (0, 31) at 0", d.C, d.Z, d.FocalPlane.OffsetMicrons)
	}
	// A strip level's tiles are virtual: re-encoded, not stored.
	lvl, _ := s.Default().Level(0)
	if _, err := lvl.Tile(1, 0); err != nil {
		t.Errorf("Tile(1, 0): %v", err)
	}
	if _, err := lvl.TileLocation(1, 0); !errors.Is(err, wsireader.ErrTileNotStored) {
		t.Errorf("TileLocation err = %v, want ErrTileNotStored", err)
	}
}

// Every plane of every level of the crop equals tifffile's.
func TestRetinaCropMatchesTifffile(t *testing.T) {
	s := openLuCa(t, retinaCrop)
	checkRetinaLevels(t, s, retinaCropLevels)
	for _, pin := range retinaCropPlanes {
		pyr, _ := s.Pyramid(pin.p)
		img := readWholeLevel(t, pyr, pin.c, pin.z, pin.level)
		if got := grayRect(img, 0, 0, img.Width, img.Height); got != pin.sha {
			t.Errorf("pyramid %d plane (%d, %d) level %d: %s, want %s", pin.p, pin.c, pin.z, pin.level, got, pin.sha)
		}
	}
}

// DisplayDefaults and the composite of a focal plane equal a NumPy
// reference (0.1/99.9 percentile windows of the coarsest level, the OME
// colors, added) at level 0, no resampling.
func TestRetinaCropComposite(t *testing.T) {
	s := openLuCa(t, retinaCrop)
	for _, want := range []struct {
		p, z   int
		ends   [2]float64
		sha    string
		thumbW int
	}{
		{0, 31, [2]float64{183, 170}, "3bf75824784291c0228dc333f114150ba81fea4433645a306e7373baee3132d6", 576},
		{1, 15, [2]float64{179, 174}, "8aaecaeb1faf344fae931c4507e05df87547976fe51fcd58a0c9999088d6da56", 72},
	} {
		pyr, _ := s.Pyramid(want.p)
		d, err := pyr.DisplayDefaults(want.z)
		if err != nil {
			t.Fatal(err)
		}
		for c, e := range d {
			if e.Start != 0 || e.End != want.ends[c] || !e.Visible {
				t.Errorf("pyramid %d z %d channel %d: window %v–%v visible %v, want 0–%v", want.p, want.z, c, e.Start, e.End, e.Visible, want.ends[c])
			}
		}
		size := pyr.Size()
		img, err := pyr.RenderComposite(want.z, wsireader.Region{Size: size}, size, d, wsireader.CombineAdd)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		for r := 0; r < img.Height; r++ {
			h.Write(img.Pix[r*img.Stride : r*img.Stride+3*img.Width])
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != want.sha {
			t.Errorf("pyramid %d z %d composite %s, want %s", want.p, want.z, got, want.sha)
		}
		// The thumbnail is the nominal plane's default composite (added: 2
		// channels), here at full size, so the same pixels.
		th, err := pyr.RenderThumbnail(size)
		if err != nil || th.Width != want.thumbW || th.Format != decoder.RGB8 {
			t.Fatalf("pyramid %d RenderThumbnail: %v, %+v", want.p, err, th)
		}
		h = sha256.New()
		for r := 0; r < th.Height; r++ {
			h.Write(th.Pix[r*th.Stride : r*th.Stride+3*th.Width])
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != want.sha {
			t.Errorf("pyramid %d thumbnail %s, want the composite's %s", want.p, got, want.sha)
		}
	}
}

// The full file (local only: 225 MB): every plane of every level equals
// tifffile's.
func TestRetinaFullMatchesTifffile(t *testing.T) {
	if testing.Short() {
		t.Skip("reads 192 planes")
	}
	s := openLuCa(t, retinaFull)
	checkRetinaLevels(t, s, retinaFullLevels)
}
