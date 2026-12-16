package ometiff_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/lzw"
)

// LuCa-7color (#42): a 5-channel 8-bit fluorescence OME-TIFF, one 1-sample
// LZW directory per channel with 5 SubIFD levels; levels 0-2 tiled 512 × 512,
// levels 3-5 stripped one row per strip. The crop (public fixture) keeps the
// original's structure; see its .PROVENANCE.
//
// Expected values come from tifffile 2026.12.12 (series 0, levels[k]
// .asarray(), channel c), as SHA-256 of the H×W uint8 bytes.

const lucaCrop = "LuCa-7color_crop.ome.tiff"

var lucaChannels = []struct {
	name  string
	color wsireader.RGB // from the OME Color ints 65535, 16711935, -65281, -8388353, -16776961
}{
	{"DAPI", wsireader.RGB{R: 0, G: 0, B: 255}},
	{"FITC", wsireader.RGB{R: 0, G: 255, B: 0}},
	{"CY3", wsireader.RGB{R: 255, G: 255, B: 0}},
	{"Texas Red", wsireader.RGB{R: 255, G: 128, B: 0}},
	{"CY5", wsireader.RGB{R: 255, G: 0, B: 0}},
}

var lucaCropSizes = []wsireader.Size{
	{W: 2528, H: 2656}, {W: 1264, H: 1328}, {W: 632, H: 664},
	{W: 316, H: 332}, {W: 158, H: 166}, {W: 79, H: 83},
}

// lucaCropLevelSHA[k][c] is channel c's whole level k.
var lucaCropLevelSHA = [6][5]string{
	{"e5da0537175ae636387e0e973b3bdedd02497abc59b78cb6c23706b04feccb39", "e8a46cdb2eb795e5c5099ca6721fd621def430323166800268b2970ea2171d05", "92af39fdb15d5e4493408eb57595cc80a2470716c075e0cf9156014c15217d63", "fc1d20ca993e79d70a69a9736d06f80bd1a5e1eaaff0caf107e594aca4a2cf65", "e1193dc78bac7952e1b65f0eb8b20e76f797ef1912b56d08bb330c4e765ce764"},
	{"5ef90ef2ae7e683f0640ea4f2c1f8a7efacaa7c444ff5e3f0a785619aa1f6192", "4ea964c2fd99fed408dbc75f4b7d4596b469c6a0c3a47113cd0d73f7b87464cb", "39872f71d3ff6f3f533d6ff79d0e4f8a3085a7f9837db75fabdb325c7d3249a9", "dd75b5cc788376629fbe66a030c073578caf57c762cd9424da763016214814c0", "528fa8dd78e7f52bfe6e44cfc353d42955e5a83bed704e0319ce5ea75a25b795"},
	{"5a011f59da92ce81859264bdd07b10c3d7e0565c015b36264593f87baa56a172", "831dd70548eca54f1d6bbc69d3456d05ca443c0c383505319b0d5f37cf2048af", "9e3fb5b16571ec4ed85bdcc2bdeb0836d839ace2452c09d791f907caa9be04a0", "652cf70709921aa881f00a2e96b156dc2c261d7deafd093a296398ef919eb911", "1c9833573be58522e71c407f6e78e4cc960c09b7098b700b9ccb849a7600223c"},
	{"de2ef71a8dd470105254569123d23ebf51174d5dee9ef70097e40db1dda50a2d", "abdf6f9933c6bc106d42497c798d46027441a4807f0be8bec0e31d67b2c1ec83", "2cf68c720f70c83053b97a47f8220fcf47d59217e8c3b69177cced26079c513b", "354c7f56cd5435765565844b58226099f1b7ce616181b8dc71c6d07cb94a517a", "fbd35222f61a7ef5d92c425f305e232ea167321d2b57c0ba8307e9004dc7cc2d"},
	{"5a14aa9a75d818972038839d165448e81d898c8dd7ae7597c8c3726c1f7a8659", "36563a5f812a7fc5a129a399af31a6f803af19e8cd8fd176cb7e5b863ec88dba", "47c9e87bd05e8da891ece2815703aaf2da1b84945d0294522dcb975bbd8bbfe1", "7051682b562bb0f5b567dc6b65f0cd470b03ba600d31086a4cf828625683cb8d", "e5c51a29319477b86bb4c450f6ca679e6c3019838285fa91c0945fd2f1fa637a"},
	{"f3e427bd24b134d5ceb99586b5e84037d242b0aff02c95eba16f7b960cb1ad91", "7cb0d1561eeeaf57cc6e15d0a4fcf6fbeb55e2fe0d54b424ede98155070de797", "6babd45c828b2a4c3f4f8db60c735cbbfb6484156d0cc89a15d21cbe5c637960", "3c4e8e0752c67cdc7044e1d76f5e4581401d146d08210ee58f99141e5ed5b46b", "a4b44c2c781ed4b3864e693930f8dc394cb9bd58147072ab6b875265019ade08"},
}

// lucaCropTiles are single tiles: part is the in-image part of the tile,
// padded the tile filled to 512 × 512 with 0. Level 0 (4,5) and level 2
// (1,1) are partial edge tiles; levels 3 and 5 are stripped, so (0,0) is a
// virtual tile padded by wsireader.
var lucaCropTiles = []struct {
	c, level, tx, ty int
	part, padded     string
}{
	{1, 0, 4, 5, "d0c45d37483c8f8ff24f28a7a5f7bedb730272a1b02b9a4436075c207d09fe61", "4cf99c4ec24009d11c7bde3ba70c36c9c95daa97089815ebc4a3ea61fffbfea5"},
	{1, 0, 2, 3, "ecbfe532d8593784ce2d614741a3ec47c1ed6bb656d02d1ecce9301b43332efd", "ecbfe532d8593784ce2d614741a3ec47c1ed6bb656d02d1ecce9301b43332efd"},
	{1, 2, 1, 1, "ff83f938d2d744cc42cee6d87928687e0abfb51ebbd26b2ef5bddb2f250d1578", "4a405e2cd7fc64a56a123488c29c7fd1bc84678dccbbd198011e3076cb5bfa3b"},
	{1, 3, 0, 0, "abdf6f9933c6bc106d42497c798d46027441a4807f0be8bec0e31d67b2c1ec83", "3e92be5b0d6b3ddbede6017a4f12a833d5738bab8f12c27c6c33853e24d28111"},
	{1, 5, 0, 0, "7cb0d1561eeeaf57cc6e15d0a4fcf6fbeb55e2fe0d54b424ede98155070de797", "3f998399c39014c21cf4fd508c01f78547fd76ab2cdf87571a6f39f405e1a2c6"},
	{4, 0, 4, 5, "9d108027a75c6a903b0018918636f2d43078581e2c957b843b3ce8b4b5b7caba", "092c64170a6776727fcea6fb7aff999ffe2eb26d647cba2c3f3679c8489b6e3c"},
	{4, 0, 2, 3, "3f51d514a27757b5ace7eb8455b889d73440472a9136ee8b2470d6b3ace95928", "3f51d514a27757b5ace7eb8455b889d73440472a9136ee8b2470d6b3ace95928"},
	{4, 2, 1, 1, "c93ab56963817818072d7f099fda5a960d677b484f3c76ea673ca0c138057543", "129649f4885ba55314d4703cece4f498bebb494677baa5c5596b573269cc4bec"},
	{4, 3, 0, 0, "fbd35222f61a7ef5d92c425f305e232ea167321d2b57c0ba8307e9004dc7cc2d", "44f784b6ca1cec90c57cce1fea9e1e82ab0e4c94a961d0431071a6f0789656a6"},
	{4, 5, 0, 0, "a4b44c2c781ed4b3864e693930f8dc394cb9bd58147072ab6b875265019ade08", "7595a731c3dab448891cefe1a2f776ad6a12a4c0d0fb7041dd9e2ffcb715555c"},
}

// omeSample returns a sample's path under WSIREADER_TESTDIR/ome-tiff, or in
// one of the directories WSIREADER_EXTRA_SAMPLES lists (a path list of
// flat folders of local-only samples), and skips the test when it is in
// neither.
func omeSample(t *testing.T, name string) string {
	t.Helper()
	var dirs []string
	if d := os.Getenv("WSIREADER_TESTDIR"); d != "" {
		dirs = append(dirs, filepath.Join(d, "ome-tiff"))
	}
	dirs = append(dirs, filepath.SplitList(os.Getenv("WSIREADER_EXTRA_SAMPLES"))...)
	for _, d := range dirs {
		if d == "" {
			continue
		}
		p := filepath.Join(d, name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	t.Skipf("fixture missing: %s (looked in %v)", name, dirs)
	return ""
}

func openLuCa(t *testing.T, name string) *wsireader.Slide {
	t.Helper()
	s, err := wsireader.OpenFile(omeSample(t, name))
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func shaHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// grayRect hashes the w×h rectangle at (x, y) of a Gray8 image.
func grayRect(img *decoder.Image, x, y, w, h int) string {
	hs := sha256.New()
	for r := y; r < y+h; r++ {
		hs.Write(img.Pix[r*img.Stride+x : r*img.Stride+x+w])
	}
	return hex.EncodeToString(hs.Sum(nil))
}

func lucaPlane(t *testing.T, s *wsireader.Slide, c int) *wsireader.Plane {
	t.Helper()
	pyr, err := s.Pyramid(0)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pyr.Plane(c, 0)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The crop opens as one pyramid of five channel planes (#42).
func TestLuCaOpen(t *testing.T) {
	s := openLuCa(t, lucaCrop)
	pyrs := s.Pyramids()
	if len(pyrs) != 1 {
		t.Fatalf("%d pyramids, want 1", len(pyrs))
	}
	pyr := pyrs[0]
	if pyr.Name != "resolution #1" || len(pyr.FocalPlanes) != 1 || pyr.FocalPlanes[0].OffsetMicrons != 0 || pyr.NominalFocalPlane != 0 {
		t.Errorf("pyramid %q focal planes %v nominal %d", pyr.Name, pyr.FocalPlanes, pyr.NominalFocalPlane)
	}
	if len(pyr.Channels) != len(lucaChannels) || len(pyr.Planes) != len(lucaChannels) {
		t.Fatalf("%d channels, %d planes; want 5 and 5", len(pyr.Channels), len(pyr.Planes))
	}
	for c, want := range lucaChannels {
		ch := pyr.Channels[c]
		if ch.Name != want.name || ch.Color == nil || *ch.Color != want.color || ch.Samples != 1 || ch.BitsStored != 8 || ch.Component != -1 {
			t.Errorf("channel %d = %+v (color %v), want %s %v, 1 sample, 8 bits, component -1", c, ch, ch.Color, want.name, want.color)
		}
		p := lucaPlane(t, s, c)
		if p.C != c || p.Z != 0 || p.Channel.Name != want.name || p.Format() != decoder.Gray8 {
			t.Errorf("plane %d: C %d Z %d channel %q format %v", c, p.C, p.Z, p.Channel.Name, p.Format())
		}
		if len(p.Levels) != len(lucaCropSizes) {
			t.Fatalf("plane %d: %d levels, want 6", c, len(p.Levels))
		}
		for k, l := range p.Levels {
			// Every level of the crop halves the one before exactly.
			ds := float64(int(1) << k)
			wantMPP := 0.49799447890790055 * ds
			if l.Size != lucaCropSizes[k] || l.TileSize != (wsireader.Size{W: 512, H: 512}) || l.Compression != wsireader.CompressionLZW ||
				l.Predictor > 1 || l.Downsample != ds || math.Abs(l.MPP.X-wantMPP) > 1e-12 || math.Abs(l.MPP.Y-wantMPP) > 1e-12 {
				t.Errorf("plane %d level %d: size %v tile %v %v predictor %d downsample %v MPP %v", c, k, l.Size, l.TileSize, l.Compression, l.Predictor, l.Downsample, l.MPP)
			}
		}
	}
	if d := s.Default(); d.C != 0 || d.Channel.Name != "DAPI" {
		t.Errorf("Default() is plane c=%d (%q), want DAPI", d.C, d.Channel.Name)
	}
	if md := s.Metadata(); md.MPP.X != 0.49799447890790055 {
		t.Errorf("Metadata MPP %v", md.MPP)
	}
	want := map[wsireader.AssociatedType]wsireader.Size{
		wsireader.AssociatedThumbnail: {W: 195, H: 270},
		wsireader.AssociatedOverview:  {W: 2090, H: 4036},
		wsireader.AssociatedLabel:     {W: 522, H: 450},
	}
	got := map[wsireader.AssociatedType]wsireader.Size{}
	for _, a := range s.AssociatedImages() {
		got[a.Type()] = a.Size()
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("associated images %v, want %v", got, want)
	}
}

// Every plane, every level, read whole as Gray8, equals tifffile's pixels.
func TestLuCaLevelsMatchTifffile(t *testing.T) {
	s := openLuCa(t, lucaCrop)
	for c := range lucaChannels {
		p := lucaPlane(t, s, c)
		for k := range p.Levels {
			l := &p.Levels[k]
			img, err := l.ReadRegion(wsireader.Region{Size: l.Size})
			if err != nil {
				t.Fatalf("channel %d level %d: %v", c, k, err)
			}
			if img.Format != decoder.Gray8 {
				t.Fatalf("channel %d level %d: format %v, want Gray8", c, k, img.Format)
			}
			if got := grayRect(img, 0, 0, l.Size.W, l.Size.H); got != lucaCropLevelSHA[k][c] {
				t.Errorf("channel %d level %d: sha256 %s, want %s (tifffile)", c, k, got, lucaCropLevelSHA[k][c])
			}
		}
	}
}

// Single tiles, decoded and raw. A stripped level's tile is a virtual tile
// filled with 0 past the level, and its raw bytes are that tile in TIFF LZW
// (no stored location); a tiled level's raw bytes are the stored tile.
func TestLuCaTiles(t *testing.T) {
	s := openLuCa(t, lucaCrop)
	lzw, ok := decoder.GetByCompressionTag(5)
	if !ok {
		t.Fatal("no LZW decoder registered")
	}
	for _, tc := range lucaCropTiles {
		name := fmt.Sprintf("c%d/L%d/%d,%d", tc.c, tc.level, tc.tx, tc.ty)
		l := &lucaPlane(t, s, tc.c).Levels[tc.level]
		stripped := tc.level >= 3
		img, err := l.DecodedTile(tc.tx, tc.ty)
		if err != nil {
			t.Fatalf("%s: DecodedTile: %v", name, err)
		}
		if img.Format != decoder.Gray8 || img.Width != 512 || img.Height != 512 {
			t.Fatalf("%s: %v %dx%d, want Gray8 512x512", name, img.Format, img.Width, img.Height)
		}
		w, h := min(512, l.Size.W-512*tc.tx), min(512, l.Size.H-512*tc.ty)
		if got := grayRect(img, 0, 0, w, h); got != tc.part {
			t.Errorf("%s: in-image pixels sha256 %s, want %s", name, got, tc.part)
		}
		if stripped {
			if got := grayRect(img, 0, 0, 512, 512); got != tc.padded {
				t.Errorf("%s: padded tile sha256 %s, want %s (0 past the level)", name, got, tc.padded)
			}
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
		dec := lzw.New()
		direct, err := dec.Decode(raw, decoder.DecodeOptions{Dst: decoder.NewImageFormat(512, 512, decoder.Gray8)})
		dec.Close()
		if err != nil {
			t.Fatalf("%s: decoder/lzw: %v", name, err)
		}
		if got := grayRect(direct, 0, 0, w, h); got != tc.part {
			t.Errorf("%s: raw tile decodes (decoder/lzw) to sha256 %s, want %s", name, got, tc.part)
		}
		loc, err := l.TileLocation(tc.tx, tc.ty)
		if stripped {
			if got := grayRect(direct, 0, 0, 512, 512); got != tc.padded {
				t.Errorf("%s: raw tile decodes to padded sha256 %s, want %s", name, got, tc.padded)
			}
			if !errors.Is(err, wsireader.ErrTileNotStored) {
				t.Errorf("%s: TileLocation = %+v, %v; want ErrTileNotStored", name, loc, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: TileLocation: %v", name, err)
		}
		stored := make([]byte, loc.Length)
		f, err := os.Open(omeSample(t, lucaCrop))
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.ReadAt(stored, loc.Offset)
		f.Close()
		if err != nil || !bytes.Equal(stored, raw) {
			t.Errorf("%s: Tile isn't the stored bytes at %+v (%v)", name, loc, err)
		}
	}

	// tifffile's offset and byte count for channel 2, level 1, tile (1, 1).
	loc, err := lucaPlane(t, s, 2).Levels[1].TileLocation(1, 1)
	if err != nil || loc.Offset != 19881827 || loc.Length != 161754 {
		t.Errorf("channel 2 level 1 tile (1,1) location %+v, %v; want offset 19881827, length 161754", loc, err)
	}
}

// Gray8 widens to RGB8 and RGBA8 (gray replicated, alpha opaque), on tiled
// and stripped levels, in Into reads too; outside the image reads 0.
func TestLuCaFormats(t *testing.T) {
	s := openLuCa(t, lucaCrop)
	p := lucaPlane(t, s, 3)
	for _, lt := range []struct{ level, tx, ty int }{{0, 4, 5}, {3, 0, 0}} {
		l := &p.Levels[lt.level]
		gray, err := l.DecodedTile(lt.tx, lt.ty)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range []decoder.PixelFormat{decoder.RGB8, decoder.RGBA8} {
			img, err := l.DecodedTile(lt.tx, lt.ty, wsireader.WithFormat(f))
			if err != nil {
				t.Fatalf("level %d %v: %v", lt.level, f, err)
			}
			into := decoder.NewImageFormat(512, 512, f)
			if err := l.DecodedTileInto(lt.tx, lt.ty, into); err != nil {
				t.Fatalf("level %d %v Into: %v", lt.level, f, err)
			}
			if err := sameWidened(gray, img); err != nil {
				t.Errorf("level %d DecodedTile %v: %v", lt.level, f, err)
			}
			if err := sameWidened(gray, into); err != nil {
				t.Errorf("level %d DecodedTileInto %v: %v", lt.level, f, err)
			}
		}
		into := decoder.NewImageFormat(512, 512, decoder.Gray8)
		if err := l.DecodedTileInto(lt.tx, lt.ty, into); err != nil || !bytes.Equal(into.Pix, gray.Pix) {
			t.Errorf("level %d Gray8 DecodedTileInto differs from DecodedTile (%v)", lt.level, err)
		}
	}

	// A region overhanging level 5's top-left and bottom-right corners.
	l := &p.Levels[5]
	for _, r := range []wsireader.Region{
		{Origin: wsireader.Point{X: -16, Y: -16}, Size: wsireader.Size{W: 48, H: 48}},
		{Origin: wsireader.Point{X: l.Size.W - 32, Y: l.Size.H - 32}, Size: wsireader.Size{W: 48, H: 48}},
	} {
		gray, err := l.ReadRegion(r)
		if err != nil {
			t.Fatal(err)
		}
		for y := 0; y < r.Size.H; y++ {
			for x := 0; x < r.Size.W; x++ {
				gx, gy := r.Origin.X+x, r.Origin.Y+y
				if (gx < 0 || gy < 0 || gx >= l.Size.W || gy >= l.Size.H) && gray.Pix[y*gray.Stride+x] != 0 {
					t.Fatalf("region %v: pixel (%d,%d) outside the level = %d, want 0", r, gx, gy, gray.Pix[y*gray.Stride+x])
				}
			}
		}
		for _, f := range []decoder.PixelFormat{decoder.RGB8, decoder.RGBA8} {
			img, err := l.ReadRegion(r, wsireader.WithFormat(f))
			if err != nil {
				t.Fatal(err)
			}
			if err := sameWidened(gray, img); err != nil {
				t.Errorf("region %v %v: %v", r, f, err)
			}
		}
	}
	if _, err := p.Levels[0].DecodedTile(0, 0, wsireader.WithFormat(decoder.Gray16)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("Gray16 from a Gray8 plane: %v, want ErrUnsupportedPixelFormat", err)
	}
}

// sameWidened reports whether wide is gray widened: each pixel's R, G, B
// equal to the gray value and alpha (when present) 0xFF.
func sameWidened(gray, wide *decoder.Image) error {
	if wide.Width != gray.Width || wide.Height != gray.Height {
		return fmt.Errorf("%dx%d, want %dx%d", wide.Width, wide.Height, gray.Width, gray.Height)
	}
	bpp := wide.Format.BytesPerPixel()
	for y := 0; y < gray.Height; y++ {
		for x := 0; x < gray.Width; x++ {
			g := gray.Pix[y*gray.Stride+x]
			px := wide.Pix[y*wide.Stride+x*bpp:][:bpp]
			if px[0] != g || px[1] != g || px[2] != g || (bpp == 4 && px[3] != 0xFF) {
				return fmt.Errorf("pixel (%d,%d) = %v, want gray %d", x, y, px, g)
			}
		}
	}
	return nil
}

// Planes share the slide's caches but never each other's pixels: reading
// one channel's tile and then another's returns the second channel's,
// sequentially and from many goroutines at once.
func TestLuCaPlaneIsolation(t *testing.T) {
	s := openLuCa(t, lucaCrop)
	byKey := map[string]string{}
	for _, tc := range lucaCropTiles {
		byKey[fmt.Sprintf("%d/%d/%d/%d", tc.c, tc.level, tc.tx, tc.ty)] = tc.part
	}
	planes := make([]*wsireader.Plane, len(lucaChannels))
	for c := range planes {
		planes[c] = lucaPlane(t, s, c)
	}
	check := func(c, level, tx, ty int) error {
		l := &planes[c].Levels[level]
		img, err := l.DecodedTile(tx, ty)
		if err != nil {
			return err
		}
		w, h := min(512, l.Size.W-512*tx), min(512, l.Size.H-512*ty)
		if got, want := grayRect(img, 0, 0, w, h), byKey[fmt.Sprintf("%d/%d/%d/%d", c, level, tx, ty)]; got != want {
			return fmt.Errorf("channel %d level %d tile (%d,%d): sha256 %s, want %s", c, level, tx, ty, got, want)
		}
		return nil
	}
	for _, tc := range lucaCropTiles {
		if tc.c != 1 {
			continue
		}
		for _, c := range []int{1, 4, 1, 4} {
			if err := check(c, tc.level, tc.tx, tc.ty); err != nil {
				t.Error(err)
			}
		}
	}

	type job struct{ c, level int }
	var jobs []job
	for rep := 0; rep < 2; rep++ {
		for c := range lucaChannels {
			for k := range lucaCropSizes {
				jobs = append(jobs, job{c, k})
			}
		}
	}
	rand.New(rand.NewSource(42)).Shuffle(len(jobs), func(i, j int) { jobs[i], jobs[j] = jobs[j], jobs[i] })
	var wg sync.WaitGroup
	errs := make(chan error, len(jobs)+len(lucaCropTiles))
	for _, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l := &planes[j.c].Levels[j.level]
			img, err := l.ReadRegion(wsireader.Region{Size: l.Size})
			if err != nil {
				errs <- err
				return
			}
			if got := grayRect(img, 0, 0, l.Size.W, l.Size.H); got != lucaCropLevelSHA[j.level][j.c] {
				errs <- fmt.Errorf("concurrent: channel %d level %d sha256 %s, want %s", j.c, j.level, got, lucaCropLevelSHA[j.level][j.c])
			}
		}()
	}
	for _, tc := range lucaCropTiles {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := check(tc.c, tc.level, tc.tx, tc.ty); err != nil {
				errs <- fmt.Errorf("concurrent: %w", err)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// Multichannel images wsireader can't read yet are refused at open, naming
// what they have and the #42 step that brings it.
func TestOMEPlaneRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"XT375.ome.tif", []string{"16-bit channels (uint16)", "#42 step 2"}},                   // 22 channels, uint16
		{"retina_large.ome.tiff", []string{"64 focal planes: not yet supported", "#42 step 5"}}, // 2 channels × 64 Z
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := wsireader.OpenFile(omeSample(t, tc.name))
			if !errors.Is(err, wsireader.ErrUnsupportedFormat) {
				t.Fatalf("OpenFile = %v, want ErrUnsupportedFormat", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q doesn't name %q", err, w)
				}
			}
		})
	}
}

// The full LuCa-7color_Scan1.ome.tiff (2.09 GB, local only): it opens, and
// three regions per level of every channel (middle, bottom-right edge,
// top-left) match tifffile. Expected: SHA-256 over every channel's regions
// in order, each region's H×W bytes (tifffile decoding the tiles that
// cover it).
func TestLuCaOriginal(t *testing.T) {
	s := openLuCa(t, "LuCa-7color_Scan1.ome.tiff")
	want := []struct {
		size wsireader.Size
		sha  string
	}{
		{wsireader.Size{W: 24960, H: 34560}, "da0cd680da0936524113b6af5a69aa1c4ebef4aa2c92850d9c026c935c3d455c"},
		{wsireader.Size{W: 12480, H: 17280}, "81f80efc5e421f044530ae4c4dc17dbaec30222f299830cd889973e54dd5f92f"},
		{wsireader.Size{W: 6240, H: 8640}, "7fbdaed542f96b3746e091d47362537284f99c1a3f1a0673d17e777b08d23033"},
		{wsireader.Size{W: 3120, H: 4320}, "2d827ec5fb030d162b511e80ed1945c172724fdf06841cdce548edc5a0376bf8"},
		{wsireader.Size{W: 1560, H: 2160}, "983d8937f5fbd4bcfc617123a148eee4a5d41a9e3e919537ed0ab45671176630"},
		{wsireader.Size{W: 780, H: 1080}, "c8b4f062578e20f636831a343b187acf35a038252bc4df7551f1ac133797b7e1"},
	}
	pyr, err := s.Pyramid(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pyr.Planes) != 5 || pyr.LevelCount() != len(want) {
		t.Fatalf("%d planes, %d levels; want 5 and 6", len(pyr.Planes), pyr.LevelCount())
	}
	for k, w := range want {
		h := sha256.New()
		for c := range lucaChannels {
			l := &lucaPlane(t, s, c).Levels[k]
			if l.Size != w.size {
				t.Fatalf("channel %d level %d size %v, want %v", c, k, l.Size, w.size)
			}
			W, H := l.Size.W, l.Size.H
			for _, r := range []wsireader.Region{
				{Origin: wsireader.Point{X: max(W/2-350, 0), Y: max(H/2-300, 0)}, Size: wsireader.Size{W: min(700, W), H: min(600, H)}},
				{Origin: wsireader.Point{X: max(W-300, 0), Y: max(H-200, 0)}, Size: wsireader.Size{W: min(300, W), H: min(200, H)}},
				{Size: wsireader.Size{W: min(256, W), H: min(256, H)}},
			} {
				img, err := l.ReadRegion(r)
				if err != nil {
					t.Fatalf("channel %d level %d region %v: %v", c, k, r, err)
				}
				for y := 0; y < r.Size.H; y++ {
					h.Write(img.Pix[y*img.Stride : y*img.Stride+r.Size.W])
				}
			}
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != w.sha {
			t.Errorf("level %d: regions sha256 %s, want %s (tifffile)", k, got, w.sha)
		}
	}
}
