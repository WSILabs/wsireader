//go:build cgo && !nocgo && !nojxl

package jpegxl

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// TestSizeHeaderMatchesLibjxl: libjxl decodes every JPEG XL header test
// file, bare or in a container, to the size internal/codestream reads from
// its SizeHeader. The core refuses a tile or associated image whose header
// declares more than its file allows (#155) by that reading, before libjxl
// allocates the declared size.
func TestSizeHeaderMatchesLibjxl(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", "*.jxl"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no test files: %v", err)
	}
	paths = append(paths, filepath.Join("testdata", "sample_tile.jxl"))
	d := (&factory{}).New()
	defer d.Close()
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		w, h, ok, err := codestream.Size(codestream.JXL, b)
		if err != nil || !ok {
			t.Errorf("%s: header: ok=%v err=%v", filepath.Base(p), ok, err)
			continue
		}
		img, err := d.Decode(b, decoder.DecodeOptions{})
		if err != nil {
			t.Errorf("%s: decode: %v", filepath.Base(p), err)
			continue
		}
		if img.Width != w || img.Height != h {
			t.Errorf("%s: header %d×%d, libjxl decodes %d×%d", filepath.Base(p), w, h, img.Width, img.Height)
		}
	}
}
