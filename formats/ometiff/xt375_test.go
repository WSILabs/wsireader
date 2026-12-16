package ometiff_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/deflate"
)

// XT375 (#42 step 2, local only): 22 16-bit fluorescence channels, one
// 1-sample Deflate directory per channel (little-endian BigTIFF, predictor
// 1) with 3 SubIFD levels, all tiled 1024 × 1024. Names, no colors, no
// SignificantBits, no associated images.
//
// Expected values come from tifffile 2026.12.12 (series 0, levels[k]
// .asarray(), channel c), as SHA-256 of the H×W little-endian uint16 bytes.

const xt375 = "XT375.ome.tif"

var xt375Names = []string{
	"DNA1", "AF1_1", "CD45", "Ki67", "CD3e", "Podocin", "CD20", "CD163", "CD8a", "CD56", "NKG2A",
	"PD1_2", "CD4", "FOXP3", "CD68", "beta-catenin", "CD11b", "HLA-DR", "CD16", "CD31_p", "Col III", "SMA",
}

var xt375Sizes = []wsireader.Size{{W: 5712, H: 4779}, {W: 2856, H: 2390}, {W: 1428, H: 1195}, {W: 714, H: 598}}

// xt375Level3SHA[c] is channel c's whole level 3.
var xt375Level3SHA = [22]string{
	"5f6d41ffb4cdde24e99d528fe508505bd6cf772ae72773db6b260d759bde251c",
	"e9bfd1b54520a017c960957ded0eae1802e885ee0084250e9fb206adbd04ff08",
	"87757deaa3c60485898f9f3b0e3335a5a5f41b9d67216ce92013a22c5d4858ca",
	"d7a93e18a241d49feab7bb2c2fa647ace8c6225c0e4bace0cde29f125829a875",
	"ae5c5f586dd813a431a30cf96547243b22ecf49242c99ff4dc34ad9a318e107c",
	"565d9013fb3c154fadafb3769bb4d92abcee836cb35165a6422f7656ab71c13d",
	"5bb244a8d2fff5a1c447516808332979562be34fc1d69029753ad15237a8e5ac",
	"d2a2bdbc129996132434520bba05277ed369b16074507609ae4f96200ce9d8a2",
	"4e2ef029452e659a49a0e8c0d2d59e97b6563edb254e62598a924f427c8b4fcc",
	"12d491435ac13846aa16cfb704324b842de021049fcf46b89858f780bdb0f511",
	"298d35c66f2bfaca24dd84bdd0f81af45f7f03f00367450195c560fd81c7da9a",
	"9b9b488be185978f80df335b7db8d0e6fb12be1350a6477e4d436ef7b97b7bef",
	"b55f66d9cf62ba5e4f61ff1ddb3854d31dfe73efaaf6374e0f87d70ff87bf830",
	"eb8003ea93b252eee6e0c634be141359d8788e8b84216f8288de10b8ec85a725",
	"99af0c811197fe3cb3473b0247bdc0a52ad1e54208523ca9ab9f96d6a467ac96",
	"bfff72f6cf64a2caf09fe1c23044d007c16e84e2944c42b68702e3d21c92346c",
	"97f3f4b14d67d2325ad7500d0c17aeb44e0a64986e4c6aa3d43194962159e1d1",
	"9577f5340ea7a5dbf1aea2ac6025e5a62d3a4eb1415805a573e81b0d2c2d9cf6",
	"fe4ddf8d27ab117d378bcc18654efb5b65f79e139c15a17583bf647f5fe4c209",
	"f4e8b5bd49b2325201f688c4a1d52957d7c0325ec62282707e62ccc9c2b3d854",
	"7d4a99a4e0e544aa264ed955d91167bc40d6af54e31847dea038aff6ea56178e",
	"01ebaad0289be0393e98d8b5fdb4350eb19fe3131d6581be2fbd4671e7e5f7d6",
}

// xt375Tiles are single tiles: part is the in-image part of the tile,
// padded the whole 1024 × 1024 tile with 0 past the level ("" when the
// tile lies inside the level). A decoded edge tile is the stored tile, full
// size; tifffile pads stored edge tiles with 0 (checked on every edge tile
// of every channel and level), so it equals padded. Level 0 (5,0), (3,4)
// and (5,4), level 1 (2,2), level 2 (1,1) and level 3 (0,0) are edge tiles;
// level 0 (5,4) is blank in every channel.
var xt375Tiles = []struct {
	c, level, tx, ty int
	part, padded     string
}{
	{0, 0, 2, 2, "2352573bb6293eec52b0804acca50ecffc9ee8e7104a7721198e69153ae37bee", ""},
	{0, 0, 5, 0, "805de0cab130d563e8f855436e4a7f52a06e448a83902344a3e62e0c08f6feca", "be4a68ca8d80765d60da175167fc1b67c70f3a423d5a429432738f03f32bddd3"},
	{0, 0, 3, 4, "815424ed7112e03a55d9d1a144c38bdad8ff0de15bc5a51466396afbb788f928", "767678c68a7d0d9b5fef90b409e52deab1529f465c012cefe6b96360bd7513b9"},
	{0, 0, 5, 4, "fd1f7789ae119a730169743b467742ec3b09e0cb8260ab6f791e988d8cbecd59", "5647f05ec18958947d32874eeb788fa396a05d0bab7c1b71f112ceb7e9b31eee"},
	{0, 1, 1, 1, "819d3f88f7d8652e2ee95de8aad8d45f895c1928516f51d4d98c70b885f88436", ""},
	{0, 1, 2, 2, "2c77c1a37ca970227a394ea8b5f783f19925d9a092e54ee19e73445516e3dfaa", "c541ad69260c2f30874c584432a91930a992df80d446091d8eecda49110ace05"},
	{0, 2, 0, 0, "680cbdafc313e1305eb9846e0e4b710e75fadfeb600541c238710119a46d091e", ""},
	{0, 2, 1, 1, "06a1769bc14a1f5fa5dcabaf728b03e48a0f7676982d18d45a6ab8ac96852ac1", "931e47726e0fb20a5c45f5a92b4f35c5652ea3c40eb813270f9f6f275650ebc6"},
	{0, 3, 0, 0, "5f6d41ffb4cdde24e99d528fe508505bd6cf772ae72773db6b260d759bde251c", "c41ca3cc6c95f22abc26c0c59889f083fd1317a6d92018b0cebd0dba6c45cc39"},
	{2, 0, 2, 2, "6ef9d74df36920beac8dea7fa7d5c6d3af04b7071b06939ad1b53a86ae712743", ""},
	{2, 0, 5, 0, "10a440a38a9fa7772864d73ac81ac686e52ea5fa343acabbde55a774e6e5e6e8", "a742becf5fa60175f9f8c3bfc0a736302811eb33c7d66533f9bca259211816e3"},
	{2, 0, 3, 4, "5c84f203ac802a6a1c831a738e4183c95f598cd15d2961a95c170b0d4febcef4", "7774e8d0d07159d36e19df6d3f12d701f867d1dfd16d57cdb61dfc549cc29f57"},
	{2, 0, 5, 4, "fd1f7789ae119a730169743b467742ec3b09e0cb8260ab6f791e988d8cbecd59", "5647f05ec18958947d32874eeb788fa396a05d0bab7c1b71f112ceb7e9b31eee"},
	{2, 1, 1, 1, "d2569323f6a6f07e2f126885db4b9e7aa6a475a5e7024ba08f447177ac19269d", ""},
	{2, 1, 2, 2, "bb991b4c2c8c4568ddcc9c7071e682e7aa9635f0ef3e05ae467a1b571e4d607a", "315ebae422bffa6c7573c667af303b743e86ee7b6f258a4a3e263de97bb27370"},
	{2, 2, 0, 0, "628903a0170bf50909c34f5c54a94d1dda43054d052663d0bea90f8ae57c087d", ""},
	{2, 2, 1, 1, "da4dc375ff95bde58347b323cc4fab8e48fc6154c70bc7a43440f93a7169eb8a", "9fb06cd27bd6522cbe5f4bf9f53b2412971f162e920f2e8cce324ee3d210b0ad"},
	{2, 3, 0, 0, "87757deaa3c60485898f9f3b0e3335a5a5f41b9d67216ce92013a22c5d4858ca", "234edc02659f3fa1db699d97f8373e07e67dc38a0ba447e5da7d32cf5ee9f45f"},
	{13, 0, 2, 2, "0c5d539086e5694353de8a3ae25011997c8f84e332e99092eedc0fcec77760f1", ""},
	{13, 0, 5, 0, "cf91ca80bf076af71103703af94fbf56d9b5ca68855a6cabc63f190385003a17", "36cb110e9c95225de868f284f292385281e08615333ced63f8d74fe7231535a7"},
	{13, 0, 3, 4, "b60909ff91ee4e58a32ae8921781d3ba41ae2b3e37abb2edf54657c3ec716f75", "8610f8eeab5ccf8b8fe14e8c67bfe14e22c1b0baebb5da41c7cd3070bd6c2407"},
	{13, 0, 5, 4, "fd1f7789ae119a730169743b467742ec3b09e0cb8260ab6f791e988d8cbecd59", "5647f05ec18958947d32874eeb788fa396a05d0bab7c1b71f112ceb7e9b31eee"},
	{13, 1, 1, 1, "e647235d60630b717963cf70845f7739ec76f96fe7bf935787cda16983d5d284", ""},
	{13, 1, 2, 2, "bd2e69ab41318b3d50eddd44b567d37b8f11c70e426c6956933a7334caa95bb3", "707707febfcfcffd6dc82415f6c858c749c5456ddfc3cf3d2789fa266118070d"},
	{13, 2, 0, 0, "0183f241f93677448abc94d115f7244481626e4ce4cb6897f42f76dd973d18c5", ""},
	{13, 2, 1, 1, "62c445cde3cde96c7b55d2517f22cdd6351c05cda3d26d1e7e85cd854921eed5", "c6ba6537b97ba90a8d8f59200e745e4258fe47a6ab581ef34b319d74c994d6c8"},
	{13, 3, 0, 0, "eb8003ea93b252eee6e0c634be141359d8788e8b84216f8288de10b8ec85a725", "edb4c0609fbdebe25e04d1812f57da33a1e4825a8241b99a16336720ca56a4df"},
	{21, 0, 2, 2, "a8dcbccafba5fb9852fd535f58fcc988033fe49b3224c4f3d52da6b73b5bf7b1", ""},
	{21, 0, 5, 0, "ff8d37077c55f7507f62aec5b21497a9a7027fab964eff9a377a4d1a4f7d4440", "3f3a7dbfa4034f80bbba415071764ec5c94c3d82858d402d7e5def5747e208af"},
	{21, 0, 3, 4, "0c3f9bdc0b878239fa6a64682f0ffb3b1d3f856d6d01600891cd49df2825cdd6", "ade0b8690334455c04958242931ccbcea3224a6ae07e1fa4d7aadcb6d7c653ba"},
	{21, 0, 5, 4, "fd1f7789ae119a730169743b467742ec3b09e0cb8260ab6f791e988d8cbecd59", "5647f05ec18958947d32874eeb788fa396a05d0bab7c1b71f112ceb7e9b31eee"},
	{21, 1, 1, 1, "87398f7f0870fed7567f91e77e27b55b380d23d7df733cc97c00b7e3974f1a90", ""},
	{21, 1, 2, 2, "a0347fb65ea06cd46b414d2f890c8c8f40638bbf9632dff396639328e9505021", "248f2dae977bf20b7e4da9f0191f401feb5dc7d91668bcb03e56a9484a783b2b"},
	{21, 2, 0, 0, "b9895185559ae403af3d71764450b7aca2dc5992ad11c5f962d8be569039ef8d", ""},
	{21, 2, 1, 1, "1c746ebae779f33f8d9be3a71c3284eceb45af4ed39a7fa6567622de5c703bb9", "50f30e1dadf177fc727d6c8a746fe86afd11a7131b44bee427b3de8f4a6ebd41"},
	{21, 3, 0, 0, "01ebaad0289be0393e98d8b5fdb4350eb19fe3131d6581be2fbd4671e7e5f7d6", "27ea537c2b838a31f33c10634b0efafab2e51b272c9c141beec025f1aa0d272e"},
}

// gray16Rect hashes the w×h rectangle at (x, y) of a Gray16 image.
func gray16Rect(img *decoder.Image, x, y, w, h int) string {
	hs := sha256.New()
	for r := y; r < y+h; r++ {
		hs.Write(img.Pix[r*img.Stride+2*x : r*img.Stride+2*(x+w)])
	}
	return hex.EncodeToString(hs.Sum(nil))
}

// sameWidened16 reports whether wide (RGB16) is gray (Gray16) replicated.
func sameWidened16(gray, wide *decoder.Image) error {
	if wide.Format != decoder.RGB16 || wide.Width != gray.Width || wide.Height != gray.Height {
		return fmt.Errorf("%v %dx%d, want RGB16 %dx%d", wide.Format, wide.Width, wide.Height, gray.Width, gray.Height)
	}
	for y := 0; y < gray.Height; y++ {
		for x := 0; x < gray.Width; x++ {
			g := binary.LittleEndian.Uint16(gray.Pix[y*gray.Stride+2*x:])
			px := wide.Pix[y*wide.Stride+6*x:][:6]
			for s := 0; s < 3; s++ {
				if v := binary.LittleEndian.Uint16(px[2*s:]); v != g {
					return fmt.Errorf("pixel (%d,%d) sample %d = %d, want gray %d", x, y, s, v, g)
				}
			}
		}
	}
	return nil
}

// XT375 opens as one pyramid of 22 Gray16 channel planes, four tiled levels
// each.
func TestXT375Open(t *testing.T) {
	s := openLuCa(t, xt375)
	pyrs := s.Pyramids()
	if len(pyrs) != 1 {
		t.Fatalf("%d pyramids, want 1", len(pyrs))
	}
	pyr := pyrs[0]
	if len(pyr.Channels) != len(xt375Names) || len(pyr.Planes) != len(xt375Names) || len(pyr.FocalPlanes) != 1 {
		t.Fatalf("%d channels, %d planes, %d focal planes; want 22, 22, 1", len(pyr.Channels), len(pyr.Planes), len(pyr.FocalPlanes))
	}
	base := xt375Sizes[0]
	for c, name := range xt375Names {
		ch := pyr.Channels[c]
		if ch.Name != name || ch.Color != nil || ch.Samples != 1 || ch.BitsStored != 16 || ch.Component != -1 {
			t.Errorf("channel %d = %+v, want %s, no color, 1 sample, 16 bits, component -1", c, ch, name)
		}
		p := lucaPlane(t, s, c)
		if p.C != c || p.Z != 0 || p.Channel.Name != name || p.Format() != decoder.Gray16 {
			t.Errorf("plane %d: C %d Z %d channel %q format %v", c, p.C, p.Z, p.Channel.Name, p.Format())
		}
		if len(p.Levels) != len(xt375Sizes) {
			t.Fatalf("plane %d: %d levels, want 4", c, len(p.Levels))
		}
		for k, l := range p.Levels {
			sz := xt375Sizes[k]
			grid := wsireader.Size{W: (sz.W + 1023) / 1024, H: (sz.H + 1023) / 1024}
			mppX := 0.65 * float64(base.W) / float64(sz.W)
			mppY := 0.65 * float64(base.H) / float64(sz.H)
			if l.Size != sz || l.TileSize != (wsireader.Size{W: 1024, H: 1024}) || l.Grid != grid || l.Compression != wsireader.CompressionDeflate ||
				l.Predictor > 1 || l.Downsample != float64(base.W)/float64(sz.W) || math.Abs(l.MPP.X-mppX) > 1e-12 || math.Abs(l.MPP.Y-mppY) > 1e-12 {
				t.Errorf("plane %d level %d: size %v tile %v grid %v %v predictor %d downsample %v MPP %v", c, k, l.Size, l.TileSize, l.Grid, l.Compression, l.Predictor, l.Downsample, l.MPP)
			}
		}
	}
	if md := s.Metadata(); md.MPP.X != 0.65 || md.MPP.Y != 0.65 {
		t.Errorf("Metadata MPP %v, want 0.65", md.MPP)
	}
	if a := s.AssociatedImages(); len(a) != 0 {
		t.Errorf("%d associated images, want none", len(a))
	}
}

// Decoded tiles equal tifffile's pixels at every level; edge tiles are the
// full stored tile, 0 past the level. Raw tiles are the stored Deflate
// bytes, at the locations tifffile gives.
func TestXT375Tiles(t *testing.T) {
	path := omeSample(t, xt375)
	s := openLuCa(t, xt375)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, tc := range xt375Tiles {
		name := fmt.Sprintf("c%d/L%d/%d,%d", tc.c, tc.level, tc.tx, tc.ty)
		l := &lucaPlane(t, s, tc.c).Levels[tc.level]
		img, err := l.DecodedTile(tc.tx, tc.ty)
		if err != nil {
			t.Fatalf("%s: DecodedTile: %v", name, err)
		}
		if img.Format != decoder.Gray16 || img.Width != 1024 || img.Height != 1024 {
			t.Fatalf("%s: %v %dx%d, want Gray16 1024x1024", name, img.Format, img.Width, img.Height)
		}
		w, h := min(1024, l.Size.W-1024*tc.tx), min(1024, l.Size.H-1024*tc.ty)
		if got := gray16Rect(img, 0, 0, w, h); got != tc.part {
			t.Errorf("%s: in-image pixels sha256 %s, want %s (tifffile)", name, got, tc.part)
		}
		padded := tc.padded
		if padded == "" {
			padded = tc.part
		}
		if got := gray16Rect(img, 0, 0, 1024, 1024); got != padded {
			t.Errorf("%s: whole tile sha256 %s, want %s (0 past the level)", name, got, padded)
		}
		into := decoder.NewImageFormat(1024, 1024, decoder.Gray16)
		if err := l.DecodedTileInto(tc.tx, tc.ty, into); err != nil || !bytes.Equal(into.Pix, img.Pix) {
			t.Errorf("%s: DecodedTileInto differs from DecodedTile (%v)", name, err)
		}

		raw, err := l.Tile(tc.tx, tc.ty)
		if err != nil {
			t.Fatalf("%s: Tile: %v", name, err)
		}
		buf := make([]byte, l.TileMaxSize())
		n, err := l.TileInto(tc.tx, tc.ty, buf)
		if err != nil || !bytes.Equal(buf[:n], raw) {
			t.Errorf("%s: TileInto = %d bytes, %v; want Tile's %d bytes", name, n, err, len(raw))
		}
		loc, err := l.TileLocation(tc.tx, tc.ty)
		if err != nil {
			t.Fatalf("%s: TileLocation: %v", name, err)
		}
		stored := make([]byte, loc.Length)
		if _, err := f.ReadAt(stored, loc.Offset); err != nil || !bytes.Equal(stored, raw) {
			t.Errorf("%s: Tile isn't the stored bytes at %+v (%v)", name, loc, err)
		}
	}

	// tifffile's offsets and byte counts (levels[k].pages[c].dataoffsets).
	for _, w := range []struct {
		c, level, tx, ty int
		off, n           int64
	}{
		{2, 0, 0, 0, 51171328, 357598},
		{2, 1, 1, 1, 529075417, 1147521},
		{21, 3, 0, 0, 681435216, 335554},
	} {
		loc, err := lucaPlane(t, s, w.c).Levels[w.level].TileLocation(w.tx, w.ty)
		if err != nil || loc.Offset != w.off || loc.Length != w.n {
			t.Errorf("channel %d level %d tile (%d,%d) location %+v, %v; want offset %d, length %d", w.c, w.level, w.tx, w.ty, loc, err, w.off, w.n)
		}
	}
}

// Level 3 of every channel, read whole as Gray16, equals tifffile's.
func TestXT375Level3(t *testing.T) {
	s := openLuCa(t, xt375)
	for c := range xt375Names {
		l := &lucaPlane(t, s, c).Levels[3]
		img, err := l.ReadRegion(wsireader.Region{Size: l.Size})
		if err != nil {
			t.Fatalf("channel %d: %v", c, err)
		}
		if img.Format != decoder.Gray16 {
			t.Fatalf("channel %d: format %v, want Gray16", c, img.Format)
		}
		if got := gray16Rect(img, 0, 0, l.Size.W, l.Size.H); got != xt375Level3SHA[c] {
			t.Errorf("channel %d: sha256 %s, want %s (tifffile)", c, got, xt375Level3SHA[c])
		}
	}
}

// Gray16 widens to RGB16 (gray replicated); 16 → 8 bits is refused.
func TestXT375Formats(t *testing.T) {
	s := openLuCa(t, xt375)
	p := lucaPlane(t, s, 13)
	for _, lt := range []struct{ level, tx, ty int }{{0, 5, 0}, {3, 0, 0}} {
		l := &p.Levels[lt.level]
		gray, err := l.DecodedTile(lt.tx, lt.ty)
		if err != nil {
			t.Fatal(err)
		}
		rgb, err := l.DecodedTile(lt.tx, lt.ty, wsireader.WithFormat(decoder.RGB16))
		if err != nil {
			t.Fatalf("level %d RGB16: %v", lt.level, err)
		}
		if err := sameWidened16(gray, rgb); err != nil {
			t.Errorf("level %d DecodedTile RGB16: %v", lt.level, err)
		}
		into := decoder.NewImageFormat(1024, 1024, decoder.RGB16)
		if err := l.DecodedTileInto(lt.tx, lt.ty, into); err != nil {
			t.Fatalf("level %d RGB16 Into: %v", lt.level, err)
		}
		if err := sameWidened16(gray, into); err != nil {
			t.Errorf("level %d DecodedTileInto RGB16: %v", lt.level, err)
		}
		for _, f := range []decoder.PixelFormat{decoder.Gray8, decoder.RGB8, decoder.RGBA8} {
			if _, err := l.DecodedTile(lt.tx, lt.ty, wsireader.WithFormat(f)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
				t.Errorf("level %d DecodedTile %v: %v, want ErrUnsupportedPixelFormat", lt.level, f, err)
			}
			if err := l.DecodedTileInto(lt.tx, lt.ty, decoder.NewImageFormat(1024, 1024, f)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
				t.Errorf("level %d DecodedTileInto %v: %v, want ErrUnsupportedPixelFormat", lt.level, f, err)
			}
		}
	}

	l := &p.Levels[3]
	gray, err := l.ReadRegion(wsireader.Region{Size: l.Size})
	if err != nil {
		t.Fatal(err)
	}
	rgb, err := l.ReadRegion(wsireader.Region{Size: l.Size}, wsireader.WithFormat(decoder.RGB16))
	if err != nil {
		t.Fatal(err)
	}
	if err := sameWidened16(gray, rgb); err != nil {
		t.Errorf("level 3 ReadRegion RGB16: %v", err)
	}
	for _, f := range []decoder.PixelFormat{decoder.Gray8, decoder.RGB8} {
		if _, err := l.ReadRegion(wsireader.Region{Size: l.Size}, wsireader.WithFormat(f)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("level 3 ReadRegion %v: %v, want ErrUnsupportedPixelFormat", f, err)
		}
	}
}
