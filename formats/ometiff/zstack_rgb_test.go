package ometiff_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// RGB focal planes (#122): an RGB Image of SizeZ > 1, one 3-sample
// directory per focal plane. The synthetic files come from
// testdata/make_rgb_zstack.py; the sample is Bio-Formats' OME-TIFF of the
// DICOM Z-stack crop (see bfZStack).

// checkRGBZPlane reads every level of focal plane z whole and checks each
// sample against zstackValue at the level's step (1 at level 0, 2 at 1),
// with the RGB component as the channel.
func checkRGBZPlane(t *testing.T, pyr *wsireader.Pyramid, z, valueZ int) {
	t.Helper()
	p, err := pyr.Plane(0, z)
	if err != nil {
		t.Fatal(err)
	}
	if p.Format() != decoder.RGB8 {
		t.Fatalf("plane z %d: format %v, want RGB8", z, p.Format())
	}
	for k := range p.Levels {
		lvl, _ := p.Level(k)
		img, err := lvl.ReadRegion(wsireader.Region{Size: lvl.Size})
		if err != nil {
			t.Fatalf("plane z %d level %d: %v", z, k, err)
		}
		step := 1 << k
		for y := 0; y < lvl.Size.H; y++ {
			for x := 0; x < lvl.Size.W; x++ {
				for c := 0; c < 3; c++ {
					if got, want := img.Pix[y*img.Stride+3*x+c], zstackValue(x*step, y*step, c, valueZ); got != want {
						t.Fatalf("plane z %d level %d (%d, %d) component %d = %d, want %d", z, k, x, y, c, got, want)
					}
				}
			}
		}
	}
}

// rgb-zstack.ome.tif: 3 RGB focal planes 2 µm apart with a SubIFD level,
// then a single-plane RGB Image, as Bio-Formats writes a DICOM Z-stack and
// its EDF image, and a label in JPEG tiles.
func TestRGBZStack(t *testing.T) {
	s := openSynthetic(t, "rgb-zstack.ome.tif")
	pyrs := s.Pyramids()
	if len(pyrs) != 2 {
		t.Fatalf("%d pyramids, want 2", len(pyrs))
	}
	pyr := pyrs[0]
	if len(pyr.Channels) != 1 || len(pyr.FocalPlanes) != 3 || pyr.NominalFocalPlane != 1 ||
		len(pyr.Planes) != 3 || pyr.LevelCount() != 2 {
		t.Fatalf("pyramid 0: %d channels, %d focal planes, nominal %d, %d planes, %d levels",
			len(pyr.Channels), len(pyr.FocalPlanes), pyr.NominalFocalPlane, len(pyr.Planes), pyr.LevelCount())
	}
	if ch := pyr.Channels[0]; ch.Samples != 3 || ch.BitsStored != 8 || ch.Component != -1 || ch.Name != "" || ch.Color != nil {
		t.Errorf("pyramid 0 channel: %+v, want the brightfield RGB channel", ch)
	}
	for z, want := range []float64{-2, 0, 2} {
		if got := pyr.FocalPlanes[z].OffsetMicrons; got != want {
			t.Errorf("focal plane %d: offset %v µm, want %v", z, got, want)
		}
		checkRGBZPlane(t, pyr, z, z)
	}
	if pyr.FocalPlaneSpacingUnknown {
		t.Error("FocalPlaneSpacingUnknown with PhysicalSizeZ given")
	}
	if d := s.Default(); d.Pyramid() != pyr || d.Z != 1 || d.FocalPlane.OffsetMicrons != 0 {
		t.Errorf("Default() is plane (%d, %d) at %v µm, want pyramid 0's nominal plane 1", d.C, d.Z, d.FocalPlane.OffsetMicrons)
	}

	edf := pyrs[1]
	if len(edf.Channels) != 1 || len(edf.FocalPlanes) != 1 || len(edf.Planes) != 1 || edf.LevelCount() != 2 {
		t.Fatalf("pyramid 1: %d channels, %d focal planes, %d planes, %d levels",
			len(edf.Channels), len(edf.FocalPlanes), len(edf.Planes), edf.LevelCount())
	}
	checkRGBZPlane(t, edf, 0, 9)
}

// TestRGBZStackSpacingUnknown: rgb-zstack's Z Image without PhysicalSizeZ
// opens with the same planes and pixels, the spacing marked unknown and
// every offset 0 (#125). It was refused (#122): the schema makes
// PhysicalSizeZ optional, and Bio-Formats writes none when it converts a
// DICOM Z-stack.
func TestRGBZStackSpacingUnknown(t *testing.T) {
	s := openSynthetic(t, "rgb-zstack-nophysz.ome.tif")
	pyrs := s.Pyramids()
	if len(pyrs) != 2 {
		t.Fatalf("%d pyramids, want 2", len(pyrs))
	}
	pyr := pyrs[0]
	if len(pyr.FocalPlanes) != 3 || pyr.NominalFocalPlane != 1 || len(pyr.Planes) != 3 || !pyr.FocalPlaneSpacingUnknown {
		t.Fatalf("pyramid 0: %d focal planes, nominal %d, %d planes, spacing unknown %v; want 3, 1, 3, true",
			len(pyr.FocalPlanes), pyr.NominalFocalPlane, len(pyr.Planes), pyr.FocalPlaneSpacingUnknown)
	}
	for z := range pyr.FocalPlanes {
		if got := pyr.FocalPlanes[z].OffsetMicrons; got != 0 {
			t.Errorf("focal plane %d: offset %v µm, want 0 (unknown)", z, got)
		}
		checkRGBZPlane(t, pyr, z, z)
	}
	// One focal plane has no spacing to know.
	if pyrs[1].FocalPlaneSpacingUnknown {
		t.Error("pyramid 1 (one focal plane): FocalPlaneSpacingUnknown")
	}
}

// A label stored in JPEG tiles (Bio-Formats' tiled OME-TIFF): Decode places
// each tile and cuts the edge tiles at the image's size; there is no single
// stream for Bytes or Encoding.
func TestTiledAssociatedImage(t *testing.T) {
	s := openSynthetic(t, "rgb-zstack.ome.tif")
	as := s.AssociatedImages()
	if len(as) != 1 || as[0].Type() != wsireader.AssociatedLabel || as[0].Size() != (wsireader.Size{W: 40, H: 24}) ||
		as[0].Compression() != wsireader.CompressionJPEG {
		t.Fatalf("associated images: %d, first %v", len(as), as)
	}
	a := as[0]
	img, err := a.Decode(decoder.DecodeOptions{})
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	if img.Width != 40 || img.Height != 24 || img.Format != decoder.RGB8 {
		t.Fatalf("Decode: %dx%d %v, want 40x24 RGB8", img.Width, img.Height, img.Format)
	}
	// LABEL_COLORS in make_rgb_zstack.py; each tile's color at the middle of
	// what shows of it (JPEG keeps a flat tile's middle within a few levels).
	colors := [2][3][3]int{
		{{200, 40, 40}, {40, 200, 40}, {40, 40, 200}},
		{{220, 220, 40}, {40, 220, 220}, {220, 40, 220}},
	}
	for ty := 0; ty < 2; ty++ {
		for tx := 0; tx < 3; tx++ {
			x, y := tx*16+min(8, (40-tx*16)/2), ty*16+min(8, (24-ty*16)/2)
			for c := 0; c < 3; c++ {
				got := int(img.Pix[y*img.Stride+3*x+c])
				if d := got - colors[ty][tx][c]; d < -6 || d > 6 {
					t.Errorf("tile (%d, %d) at (%d, %d) component %d = %d, want %d ± 6", tx, ty, x, y, c, got, colors[ty][tx][c])
				}
			}
		}
	}
	rgba, err := a.Decode(decoder.DecodeOptions{Format: decoder.RGBA8})
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 24; y++ {
		for x := 0; x < 40; x++ {
			p, q := img.Pix[y*img.Stride+3*x:], rgba.Pix[y*rgba.Stride+4*x:]
			if p[0] != q[0] || p[1] != q[1] || p[2] != q[2] || q[3] != 0xFF {
				t.Fatalf("RGBA8 (%d, %d) = %v, want RGB8's %v and alpha 255", x, y, q[:4], p[:3])
			}
		}
	}
	if _, err := a.Bytes(); err == nil {
		t.Error("Bytes() on a tiled image: no error")
	}
	if _, ok := a.Encoding(); ok {
		t.Error("Encoding() on a tiled image: ok")
	}
}

// RGB focal planes the reader can't place or read are refused, naming why.
func TestRGBZStackRefusals(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"rgba-zstack.ome.tif", "2 focal planes of 4 samples each"},
		{"rgb16-zstack.ome.tif", "focal plane 0: BitsPerSample [16 16 16], want 8 per sample"},
		{"rgb-gray-zstack.ome.tif", "focal plane 1: 1 samples per pixel where the Image's base directory has 3 (RGB)"},
	} {
		_, err := wsireader.OpenFile(filepath.Join("testdata", tc.name))
		if !errors.Is(err, wsireader.ErrUnsupportedFormat) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want ErrUnsupportedFormat naming %q", tc.name, err, tc.want)
		}
	}
}

// bfZStack is Bio-Formats 9.0.0's OME-TIFF of the DICOM Z-stack crop
// (dicom/3DHISTECH-ZSTACK-crop, wsi-fixtures v16, CC BY 4.0):
//
//	bfconvert -noflat -precompressed -compression JPEG -tilex 1024 -tiley 1024
//
// then PhysicalSizeZ="0.001" PhysicalSizeZUnit="mm" added to Image 0 with
// Bio-Formats' tiffcomment, since Bio-Formats writes no PhysicalSizeZ for
// DICOM (#122). Image 0 is the 5-plane Z-stack, each plane a top-level
// directory of 1024 × 1024 JPEG (YCbCr) tiles with 9 SubIFD levels; Image 3
// the EDF image; the label, overview and thumbnail are in JPEG tiles too.
// Levels 0-2 are the DICOM frames copied verbatim (plus 8 bytes after each
// EOI: the next DICOM item's header); Bio-Formats re-encoded the smaller
// levels.
//
// Expected values come from tifffile 2026.12.12 (imagecodecs 2026.11.11,
// libjpeg-turbo 3.2.1) as SHA-256: over each level's raw tile bytes, every
// plane in Z order with its tiles row by row, and over its decoded RGB.
const bfZStack = "3DHISTECH-ZSTACK-crop.ome.tiff"

var bfZStackLevels = []struct {
	p, level int
	size     wsireader.Size
	raw, pix string
}{
	{0, 0, wsireader.Size{W: 8192, H: 4096}, "4c87da96253c5ab91e43770754e1da74829db59e9eda7f5cc6d242d7a7043e1c", "d5b74387f6b8ad342adb0a205dc52e344845aaed7a3678f60c0ee9d7aefce940"},
	{0, 1, wsireader.Size{W: 4096, H: 2048}, "378092a7aedad671ba4a622980d551a2942ed8dba42ce169dc1475f60b3edaec", "c9c5a3de029f6acbe72bbaf93aba6254d3afbff1ace1b27930c1d4ebe8a3e2a2"},
	{0, 2, wsireader.Size{W: 2048, H: 1024}, "ec6a0876847af2293c6d7e4d6f04e9994b98dea8f5535dc461164d3f069bf513", "e282a7a16ca700d04a6e9abc559aeaf356d5379733cc00e408b124c9ab51224a"},
	{0, 3, wsireader.Size{W: 1024, H: 512}, "ef96bc479ff6f66e24b24cbd6feeb3a8036320b45018276c4591c7d10503eb53", "c32499a7a9b00a945a5bb908467867eb1072b080a18d5958500decc6d9a89e54"},
	{0, 4, wsireader.Size{W: 512, H: 256}, "fd9d713e76d650d57db85ea0b52dcd6e81e63100e47a7a9680873d565d4e3cf4", "e699ed845e33a7e431e45d5bc9af384a28369da0bed8d0ef202aa21dfcd85dbf"},
	{0, 5, wsireader.Size{W: 256, H: 128}, "aeaced71963ad570f0e628ab3e97274770ed9b4ea97c052c61f661214c2dae66", "0977543ac389763439492b1732a056dbf6ac8e55cabc9cdeedcafdb6db38ba69"},
	{0, 6, wsireader.Size{W: 128, H: 64}, "89680011be8df4d83bc8f8969d48047da44d788bf87980087b7c9b775a9e1e2f", "db87b26b9d622abb1a621166aba2c5855cdfbb734022beada5a583b23c82fb3d"},
	{0, 7, wsireader.Size{W: 64, H: 32}, "d2e5fbd7dec22ba5592f763699e7d05996284ed11e283c302fa2cf7cca0e549a", "ce194756d46985d4a8a2f8c9545a9239b1fb04a97ecf3e9e94d58e8fa438ed68"},
	{0, 8, wsireader.Size{W: 32, H: 16}, "af44911a9f0bb50cb7f056ff65071924fc3a1b01c538c8ac72b9df7ecd0d9069", "c566769550d0946db1626a39b81e6d97ed12c0c4d747f6496d428b8f7a82ea37"},
	{0, 9, wsireader.Size{W: 16, H: 8}, "c6e7b3c377549ea4fd8590f897fc70072536ec55f38d87ea3668a1756043cee5", "57ef5db8d3ac16b755cd43574101d7a059003cf466749bb6f95696a1e7e81840"},
	{1, 0, wsireader.Size{W: 8192, H: 4096}, "5653f02f29f3d6d6739c9d5da3636b9fa33f3ad8a55ef2aa7e929290dd3cd0f9", "01d06f6d242832d07579b3e6fe162eb7cdadc453fbd6d70bfeb2d9a60f71f14e"},
	{1, 1, wsireader.Size{W: 4096, H: 2048}, "8b7fa40d9f8d06796e41ef171ac8a61bb236df32132d176220bbb1bcb5342feb", "2ff150eeeaf29496b4151b80d20391db93d2176a160e09cc229ad8c5db91b5a1"},
	{1, 2, wsireader.Size{W: 2048, H: 1024}, "e0b0ce780c1f7c8dae2d467e2e2cfb80faab69525652c0e9bad13a66226ee110", "0e939195ffe92dbfa1fd9e32e10b3948f85154b293c8c124e30f74979b1922dd"},
	{1, 3, wsireader.Size{W: 1024, H: 512}, "517211c95f38fab6f52bebeb32e779544a43ee4dc3a05b0df5a04412003c297e", "0e5946960de69f3aec224f7af3a65a9d1e2d27aeee81b55053799ed887316da3"},
	{1, 4, wsireader.Size{W: 512, H: 256}, "04c6fab42c91efe15278fb9519958906491154b430cdb9bc754c4fc5fab03fc1", "942bfb80d0d97bdff7f43d668cd1b09c04c369643ab42a8531dcab6d35ac5da6"},
	{1, 5, wsireader.Size{W: 256, H: 128}, "df635657ad20fd1f03e88b2d342f843f89bfc00a013835b115d06b3aefa371eb", "f553aa0f4ead586ed5dcccd6e8c3f93ec7d942c72eb0e590514695e737a46376"},
	{1, 6, wsireader.Size{W: 128, H: 64}, "c3d7d04df94cf9bdd0b1be9149a0ab8e1493d831c411882a9eb711b325a0e32f", "e38b1d27c9c900c8aee6af2e0b8f8553241d45c4a785ae8d768ef702803896e9"},
	{1, 7, wsireader.Size{W: 64, H: 32}, "754b33d313899898d3a0c88d6a79639854ae928ecf5e6c4c6e66a14239381451", "953df5dfba7771b8aad2f240976a7d3b57c335c290bb08a6fd945eacf77e2f88"},
	{1, 8, wsireader.Size{W: 32, H: 16}, "0ccf11b534e52ca2eaeb42273ea99c417e9ab8f0185f5c41ab2957138589839c", "f7582d79f0076a06135ba9c14df34065a7cd8e3fe966f4932ec8f53da4872b64"},
	{1, 9, wsireader.Size{W: 16, H: 8}, "789a11eeb3e65907296ea474e13810cd6dabbdb916e3af118f4752778ce76059", "964cec5f087afb16fd1f24d35f60f95f3580e0021fcb2fc74cf4cbfe35120a60"},
}

var bfZStackAssociated = []struct {
	typ  wsireader.AssociatedType
	size wsireader.Size
	pix  string
}{
	{wsireader.AssociatedThumbnail, wsireader.Size{W: 2024, H: 896}, "e39dd3ebfa6fcf91743857136468267978931e48ee75e30631b41ee18951b59e"},
	{wsireader.AssociatedLabel, wsireader.Size{W: 1577, H: 1250}, "e1a3cfae4acffe6e6a2c7c9cf938ea31300eb96931b8db6caeeee2a8e9880e04"},
	{wsireader.AssociatedOverview, wsireader.Size{W: 2000, H: 5585}, "14b438f9d2ad13eeb1524b06b2747760511876d2e7e8ff20ca9fcbf86efe76b5"},
}

// rgbRows hashes an RGB8 image's rows (its pixels without row padding).
func rgbRows(h interface{ Write([]byte) (int, error) }, img *decoder.Image) {
	for r := 0; r < img.Height; r++ {
		h.Write(img.Pix[r*img.Stride : r*img.Stride+3*img.Width])
	}
}

// readWholeRGB reads one plane's level whole as RGB8.
func readWholeRGB(t *testing.T, pyr *wsireader.Pyramid, z, level int) *decoder.Image {
	t.Helper()
	p, err := pyr.Plane(0, z)
	if err != nil {
		t.Fatal(err)
	}
	lvl, err := p.Level(level)
	if err != nil {
		t.Fatal(err)
	}
	img, err := lvl.ReadRegion(wsireader.Region{Size: lvl.Size})
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatalf("pyramid %d z %d level %d: %v", pyr.Index, z, level, err)
	}
	if img.Format != decoder.RGB8 {
		t.Fatalf("pyramid %d z %d level %d: format %v, want RGB8", pyr.Index, z, level, img.Format)
	}
	return img
}

// The sample opens as the Z-stack (5 RGB focal planes 1 µm apart, the
// middle nominal) and the EDF image, with its three associated images.
func TestBFZStackOpen(t *testing.T) {
	s := openLuCa(t, bfZStack)
	pyrs := s.Pyramids()
	if len(pyrs) != 2 {
		t.Fatalf("%d pyramids, want 2", len(pyrs))
	}
	for i, want := range []struct{ z, nominal int }{{5, 2}, {1, 0}} {
		pyr := pyrs[i]
		if pyr.Name != "VOLUME" || len(pyr.FocalPlanes) != want.z || pyr.NominalFocalPlane != want.nominal ||
			len(pyr.Channels) != 1 || pyr.Channels[0].Samples != 3 || len(pyr.Planes) != want.z || pyr.LevelCount() != 10 ||
			pyr.ExtendedDepthOfField {
			t.Fatalf("pyramid %d: %q, %d focal planes, nominal %d, %d channels, %d planes, %d levels, EDF %v",
				i, pyr.Name, len(pyr.FocalPlanes), pyr.NominalFocalPlane, len(pyr.Channels), len(pyr.Planes), pyr.LevelCount(), pyr.ExtendedDepthOfField)
		}
		for z, fp := range pyr.FocalPlanes {
			if want := float64(z - want.nominal); fp.OffsetMicrons != want {
				t.Errorf("pyramid %d focal plane %d: offset %v µm, want %v", i, z, fp.OffsetMicrons, want)
			}
		}
		// The fixture copy gives PhysicalSizeZ (#125).
		if pyr.FocalPlaneSpacingUnknown {
			t.Errorf("pyramid %d: FocalPlaneSpacingUnknown with PhysicalSizeZ given", i)
		}
		for _, l := range pyr.Planes[0].Levels {
			if l.Compression != wsireader.CompressionJPEG {
				t.Errorf("pyramid %d level %d: %v, want JPEG", i, l.Index, l.Compression)
			}
		}
	}
	if d := s.Default(); d.Pyramid().Index != 0 || d.Z != 2 {
		t.Errorf("Default() is pyramid %d plane z %d, want the Z-stack's nominal plane 2", d.Pyramid().Index, d.Z)
	}
	as := s.AssociatedImages()
	if len(as) != len(bfZStackAssociated) {
		t.Fatalf("%d associated images, want %d", len(as), len(bfZStackAssociated))
	}
	for i, want := range bfZStackAssociated {
		if as[i].Type() != want.typ || as[i].Size() != want.size {
			t.Errorf("associated %d: %s %v, want %s %v", i, as[i].Type(), as[i].Size(), want.typ, want.size)
		}
	}
}

// Every level of every plane of both pyramids, raw and decoded, and every
// associated image equal tifffile's.
func TestBFZStackMatchesTifffile(t *testing.T) {
	s := openLuCa(t, bfZStack)
	for _, pin := range bfZStackLevels {
		pyr, err := s.Pyramid(pin.p)
		if err != nil {
			t.Fatal(err)
		}
		raw, pix := sha256.New(), sha256.New()
		for z := range pyr.FocalPlanes {
			p, _ := pyr.Plane(0, z)
			lvl, _ := p.Level(pin.level)
			if lvl.Size != pin.size {
				t.Fatalf("pyramid %d level %d: %v, want %v", pin.p, pin.level, lvl.Size, pin.size)
			}
			for ty := 0; ty < lvl.Grid.H; ty++ {
				for tx := 0; tx < lvl.Grid.W; tx++ {
					b, err := lvl.Tile(tx, ty)
					if err != nil {
						t.Fatalf("pyramid %d z %d level %d Tile(%d, %d): %v", pin.p, z, pin.level, tx, ty, err)
					}
					raw.Write(b)
				}
			}
			rgbRows(pix, readWholeRGB(t, pyr, z, pin.level))
		}
		if got := hex.EncodeToString(raw.Sum(nil)); got != pin.raw {
			t.Errorf("pyramid %d level %d raw tiles: %s, want tifffile's %s", pin.p, pin.level, got, pin.raw)
		}
		if got := hex.EncodeToString(pix.Sum(nil)); got != pin.pix {
			t.Errorf("pyramid %d level %d pixels: %s, want tifffile's %s", pin.p, pin.level, got, pin.pix)
		}
	}
	for i, want := range bfZStackAssociated {
		img, err := s.AssociatedImages()[i].Decode(decoder.DecodeOptions{})
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatalf("associated %s: %v", want.typ, err)
		}
		h := sha256.New()
		rgbRows(h, img)
		if got := hex.EncodeToString(h.Sum(nil)); got != want.pix {
			t.Errorf("associated %s: %s, want tifffile's %s", want.typ, got, want.pix)
		}
	}
}

// Bio-Formats keeps DICOM's plane order: the OME-TIFF's focal plane z is
// the DICOM series' plane z, from the glass toward the coverslip (#104), at
// every level it copied verbatim (0-2), and its EDF image is the DICOM EDF
// image.
func TestBFZStackMatchesDICOM(t *testing.T) {
	ome := openLuCa(t, bfZStack)
	dcmDir := filepath.Join(filepath.Dir(filepath.Dir(omeSample(t, bfZStack))), "dicom", "3DHISTECH-ZSTACK-crop")
	dcm, err := wsireader.OpenFile(dcmDir)
	if err != nil {
		t.Skipf("DICOM Z-stack crop: %v", err)
	}
	t.Cleanup(func() { dcm.Close() })
	// DICOM opens the EDF pyramid first (#85), Bio-Formats writes the Z-stack first.
	for _, pair := range []struct{ ome, dcm int }{{0, 1}, {1, 0}} {
		op, _ := ome.Pyramid(pair.ome)
		dp, _ := dcm.Pyramid(pair.dcm)
		if len(op.FocalPlanes) != len(dp.FocalPlanes) {
			t.Fatalf("OME pyramid %d: %d focal planes, DICOM pyramid %d: %d", pair.ome, len(op.FocalPlanes), pair.dcm, len(dp.FocalPlanes))
		}
		for z := range op.FocalPlanes {
			if op.FocalPlanes[z] != dp.FocalPlanes[z] {
				t.Errorf("focal plane %d: OME %v, DICOM %v", z, op.FocalPlanes[z], dp.FocalPlanes[z])
			}
			for level := 0; level <= 2; level++ {
				a, b := readWholeRGB(t, op, z, level), readWholeRGB(t, dp, z, level)
				if a.Width != b.Width || a.Height != b.Height {
					t.Fatalf("pyramid %d z %d level %d: OME %dx%d, DICOM %dx%d", pair.ome, z, level, a.Width, a.Height, b.Width, b.Height)
				}
				for r := 0; r < a.Height; r++ {
					if !bytes.Equal(a.Pix[r*a.Stride:r*a.Stride+3*a.Width], b.Pix[r*b.Stride:r*b.Stride+3*b.Width]) {
						t.Errorf("OME pyramid %d z %d level %d row %d differs from DICOM's", pair.ome, z, level, r)
						break
					}
				}
			}
		}
	}
}

// Level.MPP is in microns whatever unit PhysicalSizeX/Y give: Bio-Formats
// writes mm for a DICOM source, which Level.MPP took as microns (1000×
// too small) while Metadata.MPP converted it (#122).
func TestLevelMPPInMicrons(t *testing.T) {
	for _, tc := range []struct {
		open     func(*testing.T) *wsireader.Slide
		mpp      wsireader.MPP
		pyramids int // the first pyramids, whose Images give PhysicalSizeX/Y
	}{
		{func(t *testing.T) *wsireader.Slide { return openSynthetic(t, "rgb-zstack.ome.tif") }, wsireader.MPP{X: 0.25, Y: 0.25}, 1},
		{func(t *testing.T) *wsireader.Slide { return openLuCa(t, bfZStack) }, wsireader.MPP{X: 0.1912761783, Y: 0.19184946118}, 2},
	} {
		s := tc.open(t)
		if got := s.Metadata().MPP; math.Abs(got.X-tc.mpp.X) > 1e-12 || math.Abs(got.Y-tc.mpp.Y) > 1e-12 {
			t.Errorf("Metadata().MPP = %v, want %v", got, tc.mpp)
		}
		for _, pyr := range s.Pyramids()[:tc.pyramids] {
			for _, l := range pyr.Planes[0].Levels {
				want := wsireader.MPP{X: tc.mpp.X * l.Downsample, Y: tc.mpp.Y * l.Downsample}
				if math.Abs(l.MPP.X-want.X) > 1e-9 || math.Abs(l.MPP.Y-want.Y) > 1e-9 {
					t.Errorf("pyramid %d level %d: MPP %v, want %v", pyr.Index, l.Index, l.MPP, want)
				}
			}
		}
	}
}

// patchLabel returns rgb-zstack.ome.tif with the label's directory (the
// 5th top-level IFD of the classic little-endian file) given new values
// for the SHORT or LONG tags in set, each written as one LONG.
func patchLabel(t *testing.T, set map[uint16]uint32) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "rgb-zstack.ome.tif"))
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	ifd := le.Uint32(b[4:])
	for k := 0; k < 4; k++ {
		ifd = le.Uint32(b[ifd+2+12*uint32(le.Uint16(b[ifd:])):])
	}
	for e, n := uint32(0), uint32(le.Uint16(b[ifd:])); e < n; e++ {
		at := ifd + 2 + 12*e
		if v, ok := set[le.Uint16(b[at:])]; ok {
			le.PutUint16(b[at+2:], 4) // LONG
			le.PutUint32(b[at+4:], 1)
			le.PutUint32(b[at+8:], v)
			delete(set, le.Uint16(b[at:]))
		}
	}
	if len(set) > 0 {
		t.Fatalf("label directory lacks tags %v", set)
	}
	return b
}

// labelTile0 returns the offset of the label's first tile (TileOffsets,
// 6 LONGs out of line).
func labelTile0(t *testing.T, b []byte) uint32 {
	t.Helper()
	le := binary.LittleEndian
	ifd := le.Uint32(b[4:])
	for k := 0; k < 4; k++ {
		ifd = le.Uint32(b[ifd+2+12*uint32(le.Uint16(b[ifd:])):])
	}
	for e, n := uint32(0), uint32(le.Uint16(b[ifd:])); e < n; e++ {
		at := ifd + 2 + 12*e
		if le.Uint16(b[at:]) == 324 { // TileOffsets
			return le.Uint32(b[le.Uint32(b[at+8:]):])
		}
	}
	t.Fatal("label has no TileOffsets")
	return 0
}

// decodeLabel opens b and decodes its label, reporting the bytes the
// decode allocated.
func decodeLabel(t *testing.T, b []byte) (*decoder.Image, uint64, error) {
	t.Helper()
	s, err := wsireader.Open(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	as := s.AssociatedImages()
	if len(as) != 1 {
		t.Fatalf("%d associated images, want the label", len(as))
	}
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	img, err := as[0].Decode(decoder.DecodeOptions{})
	runtime.ReadMemStats(&m1)
	return img, m1.TotalAlloc - m0.TotalAlloc, err
}

// A crafted tiled label can't panic or allocate what its tiles don't hold
// (#122 review): sizes whose raster overflows int fail; so does a tile whose
// JPEG isn't the page's tile size, before the JPEG's own size is allocated.
func TestTiledAssociatedImageCrafted(t *testing.T) {
	// ImageWidth/Length, TileWidth/Length that keep the grid at 3 × 2.
	huge := patchLabel(t, map[uint16]uint32{256: 0xFFFFFFFF, 257: 0xFFFFFFFF, 322: 0x60000000, 323: 0x80000000})
	if _, _, err := decodeLabel(t, huge); err == nil || !strings.Contains(err.Error(), "too large to decode") {
		t.Errorf("overflowing sizes: err = %v, want too large to decode", err)
	}

	// 32 × 32 tiles over the 16 × 16 JPEGs, 96 × 64 to keep the grid: each
	// tile is a quarter of its cell, which decoded black around it.
	small := patchLabel(t, map[uint16]uint32{256: 96, 257: 64, 322: 32, 323: 32})
	_, _, err := decodeLabel(t, small)
	testutil.SkipIfNoDecode(t, err)
	if !errors.Is(err, decoder.ErrDestinationSize) {
		t.Errorf("tiles smaller than TileWidth × TileLength: err = %v, want ErrDestinationSize", err)
	}

	// Tile 0's JPEG claims 8000 × 8000 (its SOF): refused before that is
	// allocated (it took 183 MB).
	sof := patchLabel(t, map[uint16]uint32{})
	off := labelTile0(t, sof)
	k := bytes.Index(sof[off:], []byte{0xFF, 0xC0})
	if k < 0 {
		t.Fatal("tile 0 has no SOF0")
	}
	binary.BigEndian.PutUint16(sof[int(off)+k+5:], 8000)
	binary.BigEndian.PutUint16(sof[int(off)+k+7:], 8000)
	_, alloc, err := decodeLabel(t, sof)
	testutil.SkipIfNoDecode(t, err)
	if !errors.Is(err, decoder.ErrDestinationSize) || alloc > 1<<20 {
		t.Errorf("an 8000 × 8000 SOF: err = %v after %d bytes, want ErrDestinationSize within 1 MiB", err, alloc)
	}
}
