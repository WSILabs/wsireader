package tests

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	// Register every codec (stubs under nocgo, whose errors the
	// SkipIfNoDecode calls recognize); otherwise this package registers
	// them only through a cgo-only file and nocgo reads fail with
	// ErrCodecNotRegistered.
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestRGBAScaledMatchesRGB: a scaled read in RGBA is the RGB read plus
// opaque alpha. RGBA used to skip the codec-scaled fast path and resample a
// full decode instead (~27x slower for a CMU-2 thumbnail, #53), and gave
// different pixels from RGB.
func TestRGBAScaledMatchesRGB(t *testing.T) {
	root := os.Getenv("WSIREADER_TESTDIR")
	if root == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	tested := 0
	for _, rel := range []string{"svs/CMU-1-Small-Region.svs", "svs/CMU-1.svs", "svs/CMU-2.svs", "ndpi/CMU-1.ndpi"} {
		path := filepath.Join(root, rel)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		t.Run(rel, func(t *testing.T) {
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			for _, bounds := range []wsireader.Size{{W: 64, H: 64}, {W: 300, H: 300}} {
				rgb, err := s.RenderThumbnail(bounds, wsireader.WithFormat(decoder.RGB8))
				testutil.SkipIfNoDecode(t, err)
				if err != nil {
					t.Fatal(err)
				}
				rgba, err := s.RenderThumbnail(bounds, wsireader.WithFormat(decoder.RGBA8))
				if err != nil {
					t.Fatal(err)
				}
				if rgba.Format != decoder.RGBA8 || rgba.Width != rgb.Width || rgba.Height != rgb.Height {
					t.Fatalf("%v: RGBA is %dx%d format %v, RGB %dx%d", bounds, rgba.Width, rgba.Height, rgba.Format, rgb.Width, rgb.Height)
				}
				for y := 0; y < rgb.Height; y++ {
					for x := 0; x < rgb.Width; x++ {
						p := rgb.Pix[y*rgb.Stride+3*x:][:3]
						q := rgba.Pix[y*rgba.Stride+4*x:][:4]
						if !bytes.Equal(p, q[:3]) || q[3] != 0xff {
							t.Fatalf("%v: pixel (%d,%d): RGB %v, RGBA %v", bounds, x, y, p, q)
						}
					}
				}
			}
			tested++
		})
	}
	if tested == 0 {
		t.Skip("no JPEG samples")
	}
}
