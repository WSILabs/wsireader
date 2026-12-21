package leicascn_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	"github.com/wsilabs/wsireader/formats/leicascn"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestSyntheticChannelPlanes: testdata/channels.scn (make_channel_scn.py)
// stores a two-channel fluorescence main scan as Leica-Fluorescence-1 does,
// one 1-sample JPEG directory per (level, channel), and opens as two Gray8
// planes (#42 step 3). Every tile decodes to what tifffile decodes from the
// stored JPEG (hashes printed by the generator); the channel planes report
// their own directories in TIFFDirectories and their own byte ranges in
// TileLocation.
func TestSyntheticChannelPlanes(t *testing.T) {
	s, err := wsireader.OpenFile("testdata/channels.scn")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pyr, err := s.Pyramid(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pyr.Channels) != 2 || len(pyr.FocalPlanes) != 1 || len(pyr.Planes) != 2 {
		t.Fatalf("%d channels, %d focal planes, %d planes; want 2, 1, 2", len(pyr.Channels), len(pyr.FocalPlanes), len(pyr.Planes))
	}
	for c, want := range []struct {
		name  string
		color wsireader.RGB
		exp   string
	}{{"DAPI", wsireader.RGB{B: 255}, "1000"}, {"FITC", wsireader.RGB{G: 255}, "2000"}} {
		ch := pyr.Channels[c]
		if ch.Name != want.name || ch.Color == nil || *ch.Color != want.color || ch.Samples != 1 || ch.BitsStored != 8 {
			t.Errorf("channel %d = %+v, want %q %v, 1 sample of 8 bits", c, ch, want.name, want.color)
		}
		if got := ch.Properties["leica.exposure_time"]; got != want.exp {
			t.Errorf("channel %d exposure %q, want %q", c, got, want.exp)
		}
		if f := pyr.Planes[c].Format(); f != decoder.Gray8 {
			t.Errorf("plane %d format %v, want Gray8", c, f)
		}
	}
	if md, ok := leicascn.MetadataOf(s); !ok || len(md.Channels) != 2 {
		t.Errorf("MetadataOf: ok %v, channels %v", ok, md)
	}

	for _, tc := range []struct {
		c, level, x, y int
		want           string
	}{
		{0, 0, 0, 0, "4f92f47e38b7eb0847db7baa05e1e5dc8e808dffbcf29619d8e8cf6c95e8f3bf"},
		{0, 0, 1, 0, "e014089b18ce96a24bdbb9e0671dbae9cf877c667a0e110a49261867b6110bf0"},
		{0, 0, 2, 0, "79ea73cec692547adee8ccb119e875165fac8423a90e917163c0219fbe0589df"},
		{0, 0, 0, 1, "bb5473f1f998dfaaf793ee09742ac209fa7caa6c7798829389f517de0acd1731"},
		{0, 0, 1, 1, "26b37412513e43192dfc9869da87d4c6cfd675306686aab3f7dcad3d1ab45072"},
		{0, 0, 2, 1, "6a6d7944657dfd46c140d5b790bf77104efb16206c7519706b22a71208e341cb"},
		{1, 0, 0, 0, "db8d28a677f5b9ae77360917cc99efd7ac41bae87c8e38813aaecc45cd4316fe"},
		{1, 0, 1, 0, "6949192f36204a98b863f67ce45e9225ea2ac3ee4ca31af202c34fb3c2bc79bc"},
		{1, 0, 2, 0, "56ed7f0c0083f877a5b796a3300db3f78e0c295a2ca572778e71e013f85ccf13"},
		{1, 0, 0, 1, "d0b02a1c9cc3755f925b7d7de3ad5222f8f4cea5a719468f89d1a4a8cc6278e1"},
		{1, 0, 1, 1, "414838e7541a379610042ba0a974129eb0bf23548136a8566bfc15c453f32e3e"},
		{1, 0, 2, 1, "3cc7ff9b17fd1fbdcff6497579227af45c81c50bfd458471541ec73346d773db"},
		{0, 1, 0, 0, "2324f16e223bee223ea48b691e313c88584712679d215134c2b9dd7d21b0238f"},
		{1, 1, 0, 0, "9655eda78ca224808a95be411e2fdf825963e247aa477db3797cf321f0784795"},
	} {
		l, err := pyr.Planes[tc.c].Level(tc.level)
		if err != nil {
			t.Fatal(err)
		}
		img, err := l.DecodedTile(tc.x, tc.y)
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatalf("channel %d level %d tile (%d, %d): %v", tc.c, tc.level, tc.x, tc.y, err)
		}
		if img.Format != decoder.Gray8 || img.Width != 64 || img.Height != 64 {
			t.Fatalf("channel %d level %d tile (%d, %d): %v %dx%d, want Gray8 64x64", tc.c, tc.level, tc.x, tc.y, img.Format, img.Width, img.Height)
		}
		h := sha256.New()
		for y := 0; y < img.Height; y++ {
			h.Write(img.Pix[y*img.Stride : y*img.Stride+img.Width])
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != tc.want {
			t.Errorf("channel %d level %d tile (%d, %d): sha256 %s, want %s (tifffile)", tc.c, tc.level, tc.x, tc.y, got, tc.want)
		}
		// The stored bytes are where TileLocation says.
		raw, err := l.Tile(tc.x, tc.y)
		if err != nil {
			t.Fatal(err)
		}
		loc, err := l.TileLocation(tc.x, tc.y)
		if err != nil {
			t.Fatalf("channel %d level %d TileLocation: %v", tc.c, tc.level, err)
		}
		if loc.Length != int64(len(raw)) {
			t.Errorf("channel %d level %d tile (%d, %d): location length %d, tile %d bytes", tc.c, tc.level, tc.x, tc.y, loc.Length, len(raw))
		}
	}

	// Directories: IFD 1..4 are (level 0, c 0), (0, 1), (1, 0), (1, 1).
	levels := map[[2]int]bool{}
	dirs, ok := s.TIFFDirectories()
	if !ok {
		t.Fatal("TIFFDirectories: not available")
	}
	for _, d := range dirs {
		if d.Type == wsireader.DirLevel {
			levels[[2]int{d.Image, d.Level}] = true
		}
	}
	for _, k := range [][2]int{{0, 0}, {1, 0}, {0, 1}, {1, 1}} {
		if !levels[k] {
			t.Errorf("TIFFDirectories: no DirLevel for plane %d level %d (have %v)", k[0], k[1], levels)
		}
	}
}

// TestSyntheticChannelRefusals: layouts no SCN sample shows, refused at
// open with the reason instead of opening as something else.
func TestSyntheticChannelRefusals(t *testing.T) {
	for _, tc := range []struct {
		file, want string
		format     bool // wraps wsireader.ErrUnsupportedFormat
	}{
		{"testdata/two-regions.scn", "fluorescence channels in 2 regions: channel planes across regions aren't supported until a sample needs them (#42)", true},
		{"testdata/focal-plane.scn", `image "main0": focal plane z=1: SCN focal planes aren't supported until a sample needs them (#42)`, true},
		{"testdata/rgb-channel.scn", "level 0 channel 1 (IFD 2): 3 samples per pixel, want 1", true},
		{"testdata/missing-channel.scn", `main "main0" has no dimension for level 1 channel 1`, false},
	} {
		_, err := wsireader.OpenFile(tc.file)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one mentioning %q", tc.file, err, tc.want)
			continue
		}
		if got := errors.Is(err, wsireader.ErrUnsupportedFormat); got != tc.format {
			t.Errorf("%s: errors.Is(ErrUnsupportedFormat) = %v, want %v (err %v)", tc.file, got, tc.format, err)
		}
		if !tc.format && !errors.Is(err, leicascn.ErrUnsupportedSCN) {
			t.Errorf("%s: err %v, want ErrUnsupportedSCN", tc.file, err)
		}
		// The reader names itself once (ErrUnsupportedSCN carries the
		// prefix already).
		if n := strings.Count(err.Error(), "leicascn:"); n != 1 {
			t.Errorf("%s: err %q names the reader %d times, want once", tc.file, err, n)
		}
	}
}
