package mrxs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// mrxsSamples returns the .mrxs files under $WSIREADER_TESTDIR/mrxs.
func mrxsSamples(t *testing.T) []string {
	t.Helper()
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	files, _ := filepath.Glob(filepath.Join(base, "mrxs", "*.mrxs"))
	if len(files) == 0 {
		t.Skip("no MRXS samples")
	}
	return files
}

// Phase 1 gate: every stored image of every zoom level decodes (header) at
// its level's declared size and format; associated images match their
// declared size and type; the camera grid has one position per frame and as
// many scanned as the scan recorded; non-zoom hierarchical layers are empty;
// fluorescence is refused.
func TestContainerSamples(t *testing.T) {
	for _, path := range mrxsSamples(t) {
		name := strings.TrimSuffix(filepath.Base(path), ".mrxs")
		t.Run(name, func(t *testing.T) {
			c, err := openContainer(path)
			if strings.Contains(name, "Fluorescence") {
				if !errors.Is(err, wsireader.ErrUnsupportedFormat) || !strings.Contains(err.Error(), "SLIDE_TYPE_FLUORESCENCE") {
					t.Fatalf("fluorescence: err = %v, want a refusal wrapping ErrUnsupportedFormat", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer c.close()

			for li, lv := range c.levels {
				for _, im := range lv.images {
					b, err := c.read(im.item)
					if err != nil {
						t.Fatalf("level %d image (%d,%d): %v", li, im.x, im.y, err)
					}
					cfg, format, err := storedConfig(b)
					if err != nil {
						t.Fatalf("level %d image (%d,%d): %v", li, im.x, im.y, err)
					}
					if cfg.Width != lv.imageW || cfg.Height != lv.imageH || compressionOf(format) != compressionOf(lv.format) {
						t.Fatalf("level %d image (%d,%d): %dx%d %s, want %dx%d %s", li, im.x, im.y, cfg.Width, cfg.Height, format, lv.imageW, lv.imageH, lv.format)
					}
				}
				t.Logf("level %d: %d images %dx%d %s, overlap %.4g, concat %d", li, len(lv.images), lv.imageW, lv.imageH, lv.format, lv.overlapX, lv.concat)
			}

			// A grid slide (CMU-1-Exported) carries none; OpenSlide lists none.
			if want := map[bool]int{false: 3, true: 0}[c.grid]; len(c.associated) != want {
				t.Errorf("%d associated images, want %d", len(c.associated), want)
			}
			for _, a := range c.associated {
				b, err := c.read(a.item)
				if err != nil {
					t.Fatalf("%s: %v", a.name, err)
				}
				cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
				if err != nil {
					t.Fatalf("%s: %v", a.name, err)
				}
				if cfg.Width != a.w || cfg.Height != a.h || !strings.EqualFold(format, a.format) {
					t.Errorf("%s (%s): %dx%d %s, declared %dx%d %s", a.name, a.typ, cfg.Width, cfg.Height, format, a.w, a.h, a.format)
				}
			}

			cols, rows := c.imagesX/c.divisions, c.imagesY/c.divisions
			if c.grid {
				cols, rows = 0, 0 // no camera layout
			}
			if len(c.positions) != cols*rows {
				t.Errorf("%d camera positions, want %d×%d", len(c.positions), cols, rows)
			}
			scanned := 0
			for _, p := range c.positions {
				if p.scanned {
					scanned++
				}
			}
			if want := c.ini.intOr("NONHIERLAYER_0_SECTION", "SCANNED_FOV_COUNT", -1); want >= 0 && scanned != want {
				t.Errorf("%d scanned camera positions, SCANNED_FOV_COUNT says %d", scanned, want)
			}
			for l, n := range c.otherLayers {
				if n != 0 {
					t.Errorf("hierarchical layer %q holds %d items; only the zoom layer is expected to", l, n)
				}
			}
			t.Logf("version %s, grid %d×%d (%d×%d camera frames, %d scanned), %d data files opened", c.slideVersion, c.imagesX, c.imagesY, cols, rows, scanned, len(c.files))
		})
	}
}

// storedConfig is image.DecodeConfig plus the uncompressed BMP header
// (24/32-bit, the layout Mirax2.2-4-BMP stores), which the standard
// library doesn't decode.
func storedConfig(b []byte) (image.Config, string, error) {
	if len(b) >= 26 && b[0] == 'B' && b[1] == 'M' {
		h := int(int32(binary.LittleEndian.Uint32(b[22:])))
		return image.Config{Width: int(int32(binary.LittleEndian.Uint32(b[18:]))), Height: max(h, -h)}, "bmp", nil
	}
	return image.DecodeConfig(bytes.NewReader(b))
}
