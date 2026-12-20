package ife

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestFuzzSeeds writes a seed for tests/fuzz (see testutil.FuzzSeedEnv):
// a two-layer IFE file whose tiles are one 256×256 JPEG, with attributes,
// a JPEG thumbnail, a PNG label and an ICC profile.
func TestFuzzSeeds(t *testing.T) {
	label := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for i := range label.Pix {
		label.Pix[i] = byte(i * 3)
	}
	label.Set(0, 0, color.RGBA{255, 0, 0, 255})
	var p bytes.Buffer
	if err := png.Encode(&p, label); err != nil {
		t.Fatal(err)
	}
	mb := &metadataBuilder{
		codecMajor: 2025, codecMinor: 2,
		mpp:           2,
		magnification: 10,
		attrs:         []kv{{"aperio.AppMag", "20"}, {"scanner", "synthetic"}},
		images: []synthImage{
			{W: 16, H: 12, Encoding: 2, Title: "thumbnail", ImageBytes: testutil.JPEG(t, 16, 12, 1)},
			{W: 8, H: 6, Encoding: 1, Title: "label", ImageBytes: p.Bytes()},
		},
		icc: testutil.ICCProfile(),
		layers: []synthLayer{
			{xTiles: 1, yTiles: 1, scale: 1},
			{xTiles: 2, yTiles: 2, scale: 2},
		},
		tile: testutil.JPEG(t, 256, 256, 0),
	}
	testutil.WriteFuzzSeed(t, "ife-jpeg.iris", mb.build())
}
