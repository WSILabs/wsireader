package wsireader_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// openSCNFluorescence opens Leica-Fluorescence-1 (openslide-testdata; local
// only, not in wsi-fixtures) and returns its pyramid.
func openSCNFluorescence(t *testing.T) (*wsireader.Slide, *wsireader.Pyramid) {
	t.Helper()
	s, err := wsireader.OpenFile(crossFixture(t, "scn/Leica-Fluorescence-1.scn"))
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

// grayHash is the sha256 of a Gray8 image's pixel rows.
func grayHash(img *decoder.Image) string {
	h := sha256.New()
	for y := 0; y < img.Height; y++ {
		h.Write(img.Pix[y*img.Stride : y*img.Stride+img.Width])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// TestSCNChannelPlanes: Leica-Fluorescence-1's main scan (#42 step 3)
// opens as one pyramid of three Gray8 channel planes named and colored as
// its <channelSettings> say. The pinned tiles (interior and edge, at
// level 0, 1 and 3 of each channel) and whole-level reads match tifffile
// bit for bit: every tile of every channel and level was compared
// (432 tiles, 12 levels), decoding each stored JPEG tile with tifffile.
func TestSCNChannelPlanes(t *testing.T) {
	s, pyr := openSCNFluorescence(t)
	names := []string{"405|Empty", "L5|Empty", "TX2|Empty"}
	colors := []wsireader.RGB{{B: 255}, {G: 255}, {R: 255}}
	if len(pyr.Channels) != 3 || len(pyr.FocalPlanes) != 1 || len(pyr.Planes) != 3 {
		t.Fatalf("%d channels, %d focal planes, %d planes; want 3, 1, 3", len(pyr.Channels), len(pyr.FocalPlanes), len(pyr.Planes))
	}
	for c, ch := range pyr.Channels {
		if ch.Name != names[c] || ch.Color == nil || *ch.Color != colors[c] || ch.Samples != 1 || ch.BitsStored != 8 || ch.Component != -1 {
			t.Errorf("channel %d = %+v (color %v), want %q %v, 1 sample of 8 bits", c, ch, ch.Color, names[c], colors[c])
		}
	}
	wantProps := map[string]string{
		"leica.excitation_filter":  "BP 405/60",
		"leica.dichromatic_mirror": "455",
		"leica.suppression_filter": "470/50",
		"leica.exposure_time":      "105000",
		"leica.ccd_gain":           "15",
	}
	for k, v := range wantProps {
		if got := pyr.Channels[0].Properties[k]; got != v {
			t.Errorf("channel 0 Properties[%q] = %q, want %q", k, got, v)
		}
	}
	if d := s.Default(); d.C != 0 || d.Format() != decoder.Gray8 {
		t.Errorf("Default() = channel %d, %v; want channel 0, Gray8", d.C, d.Format())
	}
	if !pyr.RendersComposite() || pyr.ThumbnailCombine() != wsireader.CombineAdd {
		t.Errorf("RendersComposite %v, ThumbnailCombine %v; want true, add", pyr.RendersComposite(), pyr.ThumbnailCombine())
	}

	tiles := []struct {
		c, level, x, y int
		want           string
	}{
		{0, 0, 0, 0, "f9af1d94a9b0c8f9778f65bafeffb4f1317fa84c5c244976dfe273879885b86b"},
		{0, 0, 5, 6, "22185f1d3ff08fb88de2fe062f6870044dae84ead8778e60d67de87bc3ac09da"},
		{0, 0, 9, 12, "612dc93f50956fdf6c0961b68e708118152d8e79c9c357f302da88c494f86ece"},
		{0, 1, 2, 3, "40f5f172f9d3315ad2b7d7a5c78f827b82a0ab63b409e57e08d16c45861c64b8"},
		{0, 3, 0, 0, "2451cef3f045eaea269e0a43ddfacbb0047eb21364e189fe472696d7dfbb646f"},
		{1, 0, 0, 0, "450ed14e2603ef617ee9a13af4b252a610cf21d8eb876e4c26fd8bfb4c248568"},
		{1, 0, 5, 6, "20e454a6f0057be20f2c482087c7d2a6c12be850370de45db98ec1d3bca5d086"},
		{1, 0, 9, 12, "f3361ba5a505d1c3e392e24e7fee2c14bd24a3623672ce5a01f3eea7fcb4d1bd"},
		{1, 1, 2, 3, "b7ad26b530a250c714fb94717e97a73d63ffd79c0fb7b19699e63262f0c812b6"},
		{1, 3, 0, 0, "4caccc86fb0cd5843f756c181cb88a4ebcdbe5d93c869e9a3c3f9b3faba8d77a"},
		{2, 0, 0, 0, "69cd6f3a128d9018088741da2f8f7bd4214e080f26886174d2ae7d6dce01fc35"},
		{2, 0, 5, 6, "5374e5b28cc44317bbed56122322b27e9d3255dece0da1ab16cbdaf886ac9381"},
		{2, 0, 9, 12, "fcf5a82081869433e87f88df5ab6c996b2615bb40c720a00bb2287cf3340d533"},
		{2, 1, 2, 3, "e7cf01d13cda082e4720d381745bbff233cddbd13c61ffa92a1ab77b1cd44e5d"},
		{2, 3, 0, 0, "a395949d88cdd201713cb9bc4551ab542945f7d96e79289a5a59351bb2e8c1de"},
	}
	for _, tc := range tiles {
		p, err := pyr.Plane(tc.c, 0)
		if err != nil {
			t.Fatal(err)
		}
		l, err := p.Level(tc.level)
		if err != nil {
			t.Fatal(err)
		}
		img, err := l.DecodedTile(tc.x, tc.y)
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatalf("channel %d level %d tile (%d, %d): %v", tc.c, tc.level, tc.x, tc.y, err)
		}
		if img.Format != decoder.Gray8 || img.Width != 512 || img.Height != 512 {
			t.Errorf("channel %d level %d tile (%d, %d): %v %dx%d, want the stored 512×512 tile, Gray8", tc.c, tc.level, tc.x, tc.y, img.Format, img.Width, img.Height)
		}
		if got := grayHash(img); got != tc.want {
			t.Errorf("channel %d level %d tile (%d, %d): sha256 %s, want %s (tifffile)", tc.c, tc.level, tc.x, tc.y, got, tc.want)
		}
	}

	levels := []struct {
		c, level int
		want     string
	}{
		{0, 2, "bc3b0cf8e653ae2cb03aad4c704bd369f9ca1e9c1167e085f8e84cc7c12bf532"},
		{0, 3, "3f5c76c92fb2c04d5393bb2198fba5cbb0e3291a38de5646ab2c081b974fed26"},
		{1, 2, "b030f18853dc8926fec748868982bc246d870be6bf6f021666fd660293fb8062"},
		{1, 3, "da78b37379f16fd614655d11d05b38b41ceb6f2b7ca84e9c88e2be9cc7ebd367"},
		{2, 2, "1a341d6e11cee4a4753d2a56a4984825d107fe97f9624a4cfccbc3801d6b8904"},
		{2, 3, "60b42f054cef3083e279b5f043de00878c1a68b1e28d0e3719acba05b49ed994"},
	}
	for _, tc := range levels {
		p, _ := pyr.Plane(tc.c, 0)
		l, _ := p.Level(tc.level)
		img, err := l.ReadRegion(wsireader.Region{Size: l.Size})
		if err != nil {
			t.Fatalf("channel %d level %d ReadRegion: %v", tc.c, tc.level, err)
		}
		if got := grayHash(img); got != tc.want {
			t.Errorf("channel %d level %d whole-level read: sha256 %s, want %s (tifffile)", tc.c, tc.level, got, tc.want)
		}
	}

	// Each plane's raw tile is that channel's stored JPEG.
	var prev []byte
	for c := range pyr.Planes {
		l, _ := pyr.Planes[c].Level(0)
		b, err := l.Tile(0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) < 2 || b[0] != 0xFF || b[1] != 0xD8 || string(b) == string(prev) {
			t.Errorf("channel %d raw tile: %d bytes, not a distinct JPEG", c, len(b))
		}
		prev = b
	}
}

// TestCompositeSCNReference pins composites of Leica-Fluorescence-1 to a
// reference computed outside Go: tifffile's level arrays (directories
// found through the SCN XML) combined in NumPy float64 with the math
// RenderComposite documents. The output size equals a level's size and
// src is the whole of level 0, so the channel reads are that level's
// pixels and no resampling enters the comparison. The default windows are
// the nearest-rank 0.1st/99.9th percentiles of level 3, computed with
// NumPy. The default colors are pure blue, green and red, so add and max
// agree on the defaults; the custom display separates them.
func TestCompositeSCNReference(t *testing.T) {
	_, pyr := openSCNFluorescence(t)
	colors := []wsireader.RGB{{B: 255}, {G: 255}, {R: 255}}
	windows := [][2]float64{{5, 109}, {0, 104}, {0, 100}}
	defs, err := pyr.DisplayDefaults(0)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 3 {
		t.Fatalf("DisplayDefaults: %d entries, want 3", len(defs))
	}
	for c, d := range defs {
		want := wsireader.ChannelDisplay{Channel: c, Color: colors[c], Start: windows[c][0], End: windows[c][1], Min: 0, Max: 255, Visible: true}
		if d != want {
			t.Errorf("DisplayDefaults[%d] = %+v, want %+v", c, d, want)
		}
	}
	custom := []wsireader.ChannelDisplay{
		{Channel: 0, Color: colors[0], Start: 10.5, End: 200.25, Min: 0, Max: 255, Visible: true}, // fractional window
		{Channel: 1, Color: colors[1], Start: 1, End: 129, Min: 0, Max: 255, Visible: false},      // hidden
		{Channel: 2, Color: colors[2], Start: 40, End: 40, Min: 0, Max: 255, Visible: true},       // empty window: a step
		{Channel: 1, Color: wsireader.RGB{R: 13, G: 200, B: 77}, Start: 2, End: 169, Min: 0, Max: 255, Visible: true},
		{Channel: 2, Color: colors[2], Start: 1, End: 131, Min: 0, Max: 255, Visible: true}, // listed twice
	}
	// The area levels 1 and 2 cover: they are level 0 reduced by 4 and 16,
	// rounded down, so the slide's last column and two rows aren't in them.
	src := wsireader.Region{Size: wsireader.Size{W: 4736, H: 6336}}
	for _, tc := range []struct {
		out  wsireader.Size
		d    []wsireader.ChannelDisplay
		mode wsireader.Combine
		want string
	}{
		{wsireader.Size{W: 1184, H: 1584}, defs, wsireader.CombineAdd, "a5b14346f99d91037c77316831abee3cb1f63c2e46228a76e364187110a92a91"},
		{wsireader.Size{W: 1184, H: 1584}, defs, wsireader.CombineMax, "a5b14346f99d91037c77316831abee3cb1f63c2e46228a76e364187110a92a91"},
		{wsireader.Size{W: 1184, H: 1584}, custom, wsireader.CombineAdd, "d06466e540af274fcb6ec6030a0be755a56939280206b60fe451d0fc3250ac4c"},
		{wsireader.Size{W: 1184, H: 1584}, custom, wsireader.CombineMax, "04af679d0be80744d87841a060274da3cb0996c874751a4eed34672969203145"},
		{wsireader.Size{W: 296, H: 396}, defs, wsireader.CombineAdd, "e7dc6253f3fbd354fa76171bb11ae6196074a7a7f2d8c81b8894dd529ab18863"},
		{wsireader.Size{W: 296, H: 396}, defs, wsireader.CombineMax, "e7dc6253f3fbd354fa76171bb11ae6196074a7a7f2d8c81b8894dd529ab18863"},
		{wsireader.Size{W: 296, H: 396}, custom, wsireader.CombineAdd, "09c779cbacbf69ac3adbb9d8fb36a51679e46498634c19a54b1689e69af88c7c"},
		{wsireader.Size{W: 296, H: 396}, custom, wsireader.CombineMax, "5b82e6b426a33cc07c2f61bfc80ca442e3c65efe748f364cf3101b1fdb5c5e06"},
	} {
		img, err := pyr.RenderComposite(0, src, tc.out, tc.d, tc.mode)
		if err != nil {
			t.Fatalf("RenderComposite %v %v: %v", tc.out, tc.mode, err)
		}
		h := sha256.New()
		for y := 0; y < img.Height; y++ {
			h.Write(img.Pix[y*img.Stride : y*img.Stride+3*img.Width])
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != tc.want {
			t.Errorf("RenderComposite out %v, %d entries, %v: sha256 %s, want %s (NumPy reference)", tc.out, len(tc.d), tc.mode, got, tc.want)
		}
	}
}

// TestSCNGray8FromColorJPEGRefused: asking a brightfield SCN level (color
// JPEG tiles) for Gray8 fails before or at decode with
// ErrUnsupportedPixelFormat, never with gray pixels made from color.
func TestSCNGray8FromColorJPEGRefused(t *testing.T) {
	s, err := wsireader.OpenFile(crossFixture(t, "scn/Leica-1.scn"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l, err := s.Default().Level(0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = l.DecodedTile(l.Grid.W/2, l.Grid.H/2, wsireader.WithFormat(decoder.Gray8))
	if !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("Gray8 from a brightfield level: err %v, want ErrUnsupportedPixelFormat", err)
	}
}
