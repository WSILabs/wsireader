//go:build cgo && !nocgo && !nojxl

package jpegxl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/jpeg"
	"github.com/wsilabs/wsireader/internal/codestream"
)

func colorFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "color", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestInspectCodedColor: Inspect reports how each #181 file's color is
// coded (testdata/color/README.md), and decodes to RGB or gray whatever it
// is coded in.
func TestInspectCodedColor(t *testing.T) {
	const (
		rgb   = decoder.ColorRGB
		ycbcr = decoder.ColorYCbCr
		xyb   = decoder.ColorXYB
		gray  = decoder.ColorGrayscale
		unk   = decoder.ColorUnknown
		s444  = decoder.Subsampling444
		none  = decoder.SubsamplingNone
		sunk  = decoder.SubsamplingUnknown
		lossy = decoder.LosslessNo
		lunk  = decoder.LosslessUnknown
	)
	for _, c := range []struct {
		name string
		c    decoder.ColorEncoding
		s    decoder.ChromaSubsampling
		l    decoder.Lossless
	}{
		{"xyb.jxl", xyb, s444, lossy},
		{"xyb-icc.jxl", xyb, s444, lossy},
		{"rgb-vardct.jxl", rgb, s444, lossy},
		{"rgb-vardct-2100x24.jxl", rgb, s444, lossy},
		{"rgb-vardct-progressive-ac.jxl", rgb, s444, lossy},
		{"rgb-vardct-progressive-dc.jxl", rgb, s444, lunk}, // two frames
		{"rgb-vardct-progressive-dc2.jxl", rgb, s444, lunk},
		{"rgb-vardct-filters.jxl", rgb, s444, lossy},
		{"rgb-vardct-group-order.jxl", rgb, s444, lossy}, // a permuted TOC
		{"rgb-vardct-resampling2.jxl", rgb, s444, lossy},
		{"rgb-modular-lossy.jxl", rgb, s444, lunk},
		{"rgb-modular-epf.jxl", rgb, s444, lunk},
		{"rgb-lossless.jxl", rgb, s444, lunk},
		{"rgb-lossless-custom-color.jxl", rgb, s444, lunk},
		{"rgb-lossless-group128.jxl", rgb, s444, lunk},
		{"rgb-lossless-group1024.jxl", rgb, s444, lunk},
		{"rgb16-lossless.jxl", rgb, s444, lunk},
		{"rgb-lossless-icc.jxl", rgb, s444, lunk},
		{"gray-lossless.jxl", gray, none, lunk},
		{"gray-vardct.jxl", gray, none, lossy},
		{"gray-xyb.jxl", xyb, s444, lossy}, // three channels stored
		{"animation.jxl", rgb, s444, lunk},
		{"animation-timecodes.jxl", rgb, s444, lunk},
		{"layers-alpha.jxl", rgb, s444, lunk},
		{"layers-replace.jxl", rgb, s444, lunk},
		{"extra-channels.jxl", rgb, s444, lunk},
		{"cmyk.jxl", unk, sunk, lunk},
		{"lab-lossless-icc.jxl", unk, sunk, lunk}, // a color space only the ICC profile names
		{"xyz-lossless-icc.jxl", unk, sunk, lunk},
		{"lab-vardct-icc.jxl", unk, sunk, lossy},
		{"jpeg-420.jxl", ycbcr, decoder.Subsampling420, lossy},
		{"jpeg-422.jxl", ycbcr, decoder.Subsampling422, lossy},
		{"jpeg-440.jxl", ycbcr, decoder.Subsampling440, lossy},
		{"jpeg-444.jxl", ycbcr, s444, lossy},
		{"jpeg-420-nojbrd.jxl", ycbcr, decoder.Subsampling420, lossy},
		{"jpeg-gray.jxl", gray, none, lossy},
		{"jpeg-rgb.jxl", rgb, s444, lossy},
	} {
		ci, err := (&factory{}).Inspect(colorFile(t, c.name))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if ci.ColorEncoding != c.c || ci.ChromaSubsampling != c.s || ci.Lossless != c.l {
			t.Errorf("%s: %v %v %v, want %v %v %v", c.name, ci.ColorEncoding, ci.ChromaSubsampling, ci.Lossless, c.c, c.s, c.l)
		}
		wantDecoded := rgb
		switch {
		case c.c == gray || c.name == "gray-xyb.jxl":
			wantDecoded = gray
		case strings.HasPrefix(c.name, "lab-") || strings.HasPrefix(c.name, "xyz-"):
			// libjxl hands back the Lab or XYZ samples as stored.
			wantDecoded = unk
		}
		if ci.DecodedColorSpace != wantDecoded {
			t.Errorf("%s: decoded color space %v, want %v", c.name, ci.DecodedColorSpace, wantDecoded)
		}
	}
}

// TestInspectCodedColorReconstructed: each JPEG XL file with reconstruction
// data reports the color and subsampling of the JPEG it rebuilds, which
// libjpeg-turbo reads from the JPEG's own markers.
func TestInspectCodedColorReconstructed(t *testing.T) {
	needReconstruction(t)
	jf, ok := decoder.Get("jpeg")
	if !ok {
		t.Fatal("no jpeg decoder")
	}
	jpegInspect := jf.(decoder.CodestreamInspector)
	files, err := filepath.Glob(filepath.Join("testdata", "*", "*.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range files {
		jxl, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		ci, err := (&factory{}).Inspect(jxl)
		if err != nil || !ci.JPEGReconstruction {
			continue
		}
		w, h := sizeOf(t, jxl)
		jpg, err := ReconstructJPEG(jxl, w, h)
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		want, err := jpegInspect.Inspect(jpg)
		if err != nil {
			t.Fatal(err)
		}
		if ci.ColorEncoding != want.ColorEncoding || ci.ChromaSubsampling != want.ChromaSubsampling || ci.Lossless != want.Lossless {
			t.Errorf("%s: %v %v %v, its JPEG %v %v %v", f, ci.ColorEncoding, ci.ChromaSubsampling, ci.Lossless,
				want.ColorEncoding, want.ChromaSubsampling, want.Lossless)
		}
		n++
	}
	if n < 12 {
		t.Errorf("checked %d files with reconstruction data", n)
	}
}

// TestInspectCodedColorFromHeader: on every JPEG XL file in the repository,
// the coded color the headers alone give (codestream.ReadJXLCodedColor,
// which DICOM's Validate uses without libjxl) is what Inspect reports from
// libjxl's basic info and the same headers.
func TestInspectCodedColorFromHeader(t *testing.T) {
	var files []string
	for _, pattern := range []string{
		filepath.Join("testdata", "*.jxl"),
		filepath.Join("testdata", "*", "*.jxl"),
		filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", "*.jxl"),
	} {
		m, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	n := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		ci, err := (&factory{}).Inspect(data)
		if err != nil {
			continue
		}
		c, s, l := codestream.ReadJXLCodedColor(data)
		if c != ci.ColorEncoding || s != ci.ChromaSubsampling || l != ci.Lossless {
			t.Errorf("%s: from the headers %v %v %v, Inspect %v %v %v", f, c, s, l, ci.ColorEncoding, ci.ChromaSubsampling, ci.Lossless)
		}
		n++
	}
	if n < 90 {
		t.Errorf("compared %d files", n)
	}
	t.Logf("compared %d of %d files", n, len(files))
}
