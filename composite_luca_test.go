package wsireader_test

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestCompositeLuCaReference pins composites of the LuCa-7color crop (a
// public fixture: 5 fluorescence channels) to a reference computed outside
// Go: tifffile's level arrays combined in NumPy float64 with the math
// RenderComposite documents (v = clip((x-Start)/(End-Start), 0, 1), or the
// step x >= End when End <= Start; c = v*Color; add in display order or
// max; min(255, floor(acc + 0.5))). The output size equals a level's size
// and src is the whole of level 0, so the channel reads are that level's
// pixels exactly and no resampling enters the comparison. The default
// windows are the nearest-rank 0.1st/99.9th percentiles of level 5,
// computed independently with NumPy.
func TestCompositeLuCaReference(t *testing.T) {
	s, err := wsireader.OpenFile(crossFixture(t, "ome-tiff/LuCa-7color_crop.ome.tiff"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pyr, err := s.Pyramid(0)
	if err != nil {
		t.Fatal(err)
	}

	colors := []wsireader.RGB{{R: 0, G: 0, B: 255}, {R: 0, G: 255, B: 0}, {R: 255, G: 255, B: 0}, {R: 255, G: 128, B: 0}, {R: 255, G: 0, B: 0}}
	windows := [][2]float64{{5, 119}, {1, 129}, {0, 57}, {2, 169}, {1, 131}}
	defs, err := pyr.DisplayDefaults(0)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 5 {
		t.Fatalf("DisplayDefaults: %d entries, want 5", len(defs))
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
		{Channel: 3, Color: wsireader.RGB{R: 13, G: 200, B: 77}, Start: 2, End: 169, Min: 0, Max: 255, Visible: true},
		{Channel: 4, Color: colors[4], Start: 1, End: 131, Min: 0, Max: 255, Visible: true},
		{Channel: 4, Color: colors[4], Start: 1, End: 131, Min: 0, Max: 255, Visible: true}, // listed twice
	}
	src := wsireader.Region{Size: wsireader.Size{W: 2528, H: 2656}}
	for _, tc := range []struct {
		out  wsireader.Size
		d    []wsireader.ChannelDisplay
		mode wsireader.Combine
		want string
	}{
		{wsireader.Size{W: 632, H: 664}, defs, wsireader.CombineAdd, "7beabb043ce9d0df9c7a613edfbe4e32e9fe0651c7ed494dba4e9fe814f7fe10"},
		{wsireader.Size{W: 632, H: 664}, defs, wsireader.CombineMax, "aec573825cf781acb1ccc274aef14b597c01278def295206c93a7d35059900c3"},
		{wsireader.Size{W: 632, H: 664}, custom, wsireader.CombineAdd, "164f6c95a227404220861ac201bfd326da1fa6764caeb006e6a4a8458cd9fd91"},
		{wsireader.Size{W: 632, H: 664}, custom, wsireader.CombineMax, "65411f5e396380d00ab1b76c25797cb5a5b70908a60409b85f0f27fbacd645b6"},
		{wsireader.Size{W: 316, H: 332}, defs, wsireader.CombineAdd, "b39472de78a7b951e745071bf51975116c96e6d377e3ad96794fe2e624e5b9ba"},
		{wsireader.Size{W: 316, H: 332}, defs, wsireader.CombineMax, "d07df3ada9e55ed9d6785b13003f497a35abfcee757f0d90e217abfe6f497aba"},
		{wsireader.Size{W: 316, H: 332}, custom, wsireader.CombineAdd, "a35ee135c02207c91d57eaf22062f28700a354e1c8bc30d47b34586728de0322"},
		{wsireader.Size{W: 316, H: 332}, custom, wsireader.CombineMax, "737990ba45e92b27091563eedecbbc69076b7a33602559884e882ddac6e875cb"},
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
