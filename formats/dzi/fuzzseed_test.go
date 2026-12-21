package dzi_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestFuzzSeeds writes seeds for tests/fuzz's FuzzOpenDZI (see
// testutil.FuzzSeedEnv): a manifest, the tile the target writes at every
// tile path, and a scan-properties.xml sidecar (or none).
//
//   - jpeg: 64×48 in 32-pixel JPEG tiles, no overlap, with scan properties;
//   - png-overlap: 40×30 in 16-pixel PNG tiles with a one-pixel overlap.
func TestFuzzSeeds(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 18, 18))
	for y := 0; y < 18; y++ {
		for x := 0; x < 18; x++ {
			img.Set(x, y, color.RGBA{byte(x * 13), byte(y * 11), byte(x + y), 255})
		}
	}
	var pngTile bytes.Buffer
	if err := png.Encode(&pngTile, img); err != nil {
		t.Fatal(err)
	}
	const props = `<?xml version="1.0"?>
<image xmlns="http://www.pathozoom.com/SZI" date="2024-01-01" version="1.0">
  <properties>
    <property><name>ObjectiveMagnification</name><value>20</value></property>
    <property><name>MicronsPerPixel</name><value>0.5</value></property>
  </properties>
</image>`
	for _, s := range []struct {
		name                  string
		manifest, tile, props []byte
	}{
		{"jpeg", []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Image xmlns="http://schemas.microsoft.com/deepzoom/2008" Format="jpeg" Overlap="0" TileSize="32">
  <Size Width="64" Height="48"/>
</Image>`), testutil.JPEG(t, 32, 32, 4), []byte(props)},
		{"png-overlap", []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Image xmlns="http://schemas.microsoft.com/deepzoom/2008" Format="png" Overlap="1" TileSize="16">
  <Size Width="40" Height="30"/>
</Image>`), pngTile.Bytes(), nil},
	} {
		testutil.WriteFuzzSeed(t, "dzi/"+s.name+"/img.dzi", s.manifest)
		testutil.WriteFuzzSeed(t, "dzi/"+s.name+"/tile", s.tile)
		if s.props != nil {
			testutil.WriteFuzzSeed(t, "dzi/"+s.name+"/scan-properties.xml", s.props)
		}
	}
}
