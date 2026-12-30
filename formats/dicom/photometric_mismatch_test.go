package dicom

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// The messages photometricContradiction gives, without the location
// Validate puts before them.
const (
	pmTail = "; JPEG XL decoders ignore the label (PS3.5 8.2.15), so the frames read the same, but a copier that keeps the label passes on "
	// (a): labeled RGB, coded in XYB. No word on validity: unsettled.
	pmRGBasXYB = "Photometric Interpretation (0028,0004) is RGB and the first frame is coded in XYB" + pmTail + "RGB"
	// (b): labeled RGB, coded in YCbCr.
	pmRGBasYCbCr = "Photometric Interpretation (0028,0004) is RGB and the first frame is coded in YCbCr; PS3.3 C.8.12.4.1.5 says RGB \"is not used when the compressed components are actually YBR\"" + pmTail + "RGB"
	// (c): labeled XYB, coded in RGB or YCbCr.
	pmXYBasRGB   = "Photometric Interpretation (0028,0004) is XYB and the first frame is coded in RGB, not XYB" + pmTail + "XYB"
	pmXYBasYCbCr = "Photometric Interpretation (0028,0004) is XYB and the first frame is coded in YCbCr, not XYB" + pmTail + "XYB"
	// (d): labeled YBR_FULL_422 under .111, coded in RGB or XYB.
	pmYBRasRGB = "Photometric Interpretation (0028,0004) is YBR_FULL_422 and the first frame is coded in RGB, not YCbCr" + pmTail + "YBR_FULL_422"
	pmYBRasXYB = "Photometric Interpretation (0028,0004) is YBR_FULL_422 and the first frame is coded in XYB, not YCbCr" + pmTail + "YBR_FULL_422"
	// (e): labeled YBR_FULL_422 under .110 or .112.
	pmYBRUnder = "Photometric Interpretation (0028,0004) is YBR_FULL_422 under transfer syntax "
	pmYBROnly  = ", and PS3.5 Table 8.2.15-1 allows YBR_FULL_422 for three samples only under 1.2.840.10008.1.2.4.111 (JPEG XL JPEG Recompression)"
	pmYBR110   = pmYBRUnder + "1.2.840.10008.1.2.4.110 (JPEG XL Lossless)" + pmYBROnly
	pmYBR112   = pmYBRUnder + "1.2.840.10008.1.2.4.112 (JPEG XL)" + pmYBROnly
)

// TestPhotometricContradiction: which label and coded color contradict
// each other under each JPEG XL transfer syntax, and what is said.
func TestPhotometricContradiction(t *testing.T) {
	const (
		rgb   = decoder.ColorRGB
		ycbcr = decoder.ColorYCbCr
		xyb   = decoder.ColorXYB
		gray  = decoder.ColorGrayscale
		unk   = decoder.ColorUnknown
	)
	for _, c := range []struct {
		syntax, label string
		coded         decoder.ColorEncoding
		want          string
	}{
		// (a)
		{jxlSyntax, "RGB", xyb, pmRGBasXYB},
		{jxlLosslessSyntax, "RGB", xyb, pmRGBasXYB},
		{jxlRecompressionSyntax, "RGB", xyb, pmRGBasXYB},
		// (b)
		{jxlRecompressionSyntax, "RGB", ycbcr, pmRGBasYCbCr},
		{jxlSyntax, "RGB", ycbcr, pmRGBasYCbCr},
		// (c)
		{jxlSyntax, "XYB", rgb, pmXYBasRGB},
		{jxlLosslessSyntax, "XYB", ycbcr, pmXYBasYCbCr},
		// (d)
		{jxlRecompressionSyntax, "YBR_FULL_422", rgb, pmYBRasRGB},
		{jxlRecompressionSyntax, "YBR_FULL_422", xyb, pmYBRasXYB},
		// (e), and with (d) in one finding
		{jxlSyntax, "YBR_FULL_422", ycbcr, pmYBR112 + pmTail + "YBR_FULL_422"},
		{jxlLosslessSyntax, "YBR_FULL_422", unk, pmYBR110 + pmTail + "YBR_FULL_422"},
		{jxlSyntax, "YBR_FULL_422", rgb, pmYBR112 + "; the first frame is coded in RGB, not YCbCr" + pmTail + "YBR_FULL_422"},
		{jxlLosslessSyntax, "YBR_FULL_422", xyb, pmYBR110 + "; the first frame is coded in XYB, not YCbCr" + pmTail + "YBR_FULL_422"},
		// The label matches the coding.
		{jxlSyntax, "RGB", rgb, ""},
		{jxlLosslessSyntax, "RGB", rgb, ""},
		{jxlSyntax, "XYB", xyb, ""},
		{jxlRecompressionSyntax, "YBR_FULL_422", ycbcr, ""},
		// The coded color is unknown, or one channel.
		{jxlSyntax, "RGB", unk, ""},
		{jxlSyntax, "XYB", unk, ""},
		{jxlRecompressionSyntax, "YBR_FULL_422", unk, ""},
		{jxlSyntax, "RGB", gray, ""},
		{jxlSyntax, "XYB", gray, ""},
		{jxlRecompressionSyntax, "YBR_FULL_422", gray, ""},
	} {
		if got := photometricContradiction(c.syntax, c.label, c.coded); got != c.want {
			t.Errorf("%s, %s, coded %v:\n got %q\nwant %q", c.syntax, c.label, c.coded, got, c.want)
		}
	}
	// (a) states facts: whether such a file is valid is unsettled.
	for _, w := range []string{"invalid", "wrong", "incorrect", "not used", "conform", "allow"} {
		if strings.Contains(strings.ToLower(pmRGBasXYB), w) {
			t.Errorf("the RGB-labeled XYB message says %q: %s", w, pmRGBasXYB)
		}
	}
}

// TestPhotometricMismatch: only three-sample JPEG XL instances labeled
// RGB, XYB or YBR_FULL_422 are checked, and only their first frame is
// read, once; a frame that can't be read is a coded color unknown.
func TestPhotometricMismatch(t *testing.T) {
	xyb := colorVectorFrame(t, "xyb.jxl")
	frame := func(b []byte, err error) (func() ([]byte, error), *int) {
		n := 0
		return func() ([]byte, error) { n++; return b, err }, &n
	}
	for _, c := range []struct {
		name, syntax, label string
		samples             int
		readErr             error
		want                string
		reads               int
	}{
		{"labeled RGB", jxlSyntax, "RGB", 3, nil, pmRGBasXYB, 1},
		{"padded label", jxlSyntax, "RGB ", 3, nil, pmRGBasXYB, 1},
		{"JPEG", "1.2.840.10008.1.2.4.50", "RGB", 3, nil, "", 0},
		{"JPEG 2000", "1.2.840.10008.1.2.4.91", "RGB", 3, nil, "", 0},
		{"one sample", jxlSyntax, "RGB", 1, nil, "", 0},
		{"no Samples per Pixel", jxlSyntax, "RGB", 0, nil, "", 0},
		{"YBR_FULL", jxlSyntax, "YBR_FULL", 3, nil, "", 0},
		{"YBR_RCT", jxlLosslessSyntax, "YBR_RCT", 3, nil, "", 0},
		{"YBR_ICT", jxlSyntax, "YBR_ICT", 3, nil, "", 0},
		{"MONOCHROME2", jxlSyntax, "MONOCHROME2", 3, nil, "", 0},
		{"frame unread", jxlSyntax, "RGB", 3, errors.New("truncated"), "", 1},
		// (e) needs no frame.
		{"YBR_FULL_422 under .112, frame unread", jxlSyntax, "YBR_FULL_422", 3, errors.New("truncated"), pmYBR112 + pmTail + "YBR_FULL_422", 1},
	} {
		first, n := frame(xyb, c.readErr)
		if got := photometricMismatch(c.syntax, c.label, c.samples, first); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
		if *n != c.reads {
			t.Errorf("%s: frame read %d times, want %d", c.name, *n, c.reads)
		}
	}
	// Bytes that aren't JPEG XL are a coded color unknown.
	first, _ := frame([]byte("not a codestream"), nil)
	if got := photometricMismatch(jxlSyntax, "RGB", 3, first); got != "" {
		t.Errorf("not JPEG XL: %q", got)
	}
}

// colorVectorFrame is one of decoder/jpegxl's #181 files
// (testdata/color/README.md), as a frame: its headers are all a check
// reads.
func colorVectorFrame(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "decoder", "jpegxl", "testdata", "color", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestPhotometricFindings: in a synthetic series whose frames are JPEG XL
// files coded in different colors, each instance's first frame decides
// it, for levels, each part of a concatenation, and associated images.
func TestPhotometricFindings(t *testing.T) {
	coded := map[string][]byte{}
	for _, n := range []string{"xyb.jxl", "rgb-vardct.jxl", "jpeg-420.jxl", "lab-lossless-icc.jxl"} {
		coded[n] = colorVectorFrame(t, n)
	}
	// jxl makes in a JPEG XL instance labeled label, syntax .112 unless
	// given, whose frames are the files named.
	type spec struct {
		in     idicom.Instance
		label  string
		syntax string
		frames []string
	}
	build := func(specs []spec) ([]idicom.Instance, map[string][]byte) {
		blobs := map[string][]byte{}
		var insts []idicom.Instance
		for _, s := range specs {
			in := s.in
			in.Photometric, in.TransferSyntax = s.label, s.syntax
			if in.TransferSyntax == "" {
				in.TransferSyntax = jxlSyntax
			}
			in.NumFrames = len(s.frames)
			var frames [][]byte
			for _, f := range s.frames {
				frames = append(frames, coded[f])
			}
			blob := append([]byte("header"), buildEncapsulated(frames)...)
			blobs[in.Path] = blob
			in.PixelData = locate(t, blob)
			insts = append(insts, in)
		}
		return insts, blobs
	}
	level := func(path string, cols int) idicom.Instance { return dupInst(path, path, "S", cols) }
	assoc := func(path, role string) idicom.Instance {
		in := dupInst(path, path, "S", 256)
		in.ImageType = []string{"ORIGINAL", "PRIMARY", role, "NONE"}
		return in
	}
	for _, c := range []struct {
		name  string
		specs []spec
		want  []edfFinding
	}{
		{name: "the first frame decides", specs: []spec{
			{in: level("l0", 1024), label: "RGB", frames: []string{"xyb.jxl", "rgb-vardct.jxl", "rgb-vardct.jxl", "rgb-vardct.jxl"}},
			{in: level("l1", 512), label: "RGB", frames: []string{"rgb-vardct.jxl", "xyb.jxl"}},
			{in: assoc("thumb", "THUMBNAIL"), label: "RGB", frames: []string{"xyb.jxl"}},
			{in: assoc("label", "LABEL"), label: "YBR_FULL_422", syntax: jxlRecompressionSyntax, frames: []string{"jpeg-420.jxl"}},
		}, want: []edfFinding{
			{0, 0, "level 0 (l0): " + pmRGBasXYB},
			{-1, -1, "thumbnail (thumb): " + pmRGBasXYB},
		}},
		{name: "each part's first frame", specs: []spec{
			{in: part("c0a", 1, 0, 2), label: "XYB", frames: []string{"xyb.jxl", "rgb-vardct.jxl"}},
			{in: part("c0b", 2, 2, 2), label: "XYB", frames: []string{"jpeg-420.jxl", "xyb.jxl"}},
			{in: level("l1", 500), label: "XYB", frames: []string{"rgb-vardct.jxl", "rgb-vardct.jxl"}},
		}, want: []edfFinding{
			{0, 0, "level 0 (c0b): " + pmXYBasYCbCr},
			{0, 1, "level 1 (l1): " + pmXYBasRGB},
		}},
		{name: "a coded color unknown", specs: []spec{
			{in: level("l0", 1024), label: "RGB", frames: []string{"lab-lossless-icc.jxl", "xyb.jxl", "xyb.jxl", "xyb.jxl"}},
			{in: assoc("overview", "OVERVIEW"), label: "XYB", frames: []string{"lab-lossless-icc.jxl"}},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			insts, blobs := build(c.specs)
			tl, err := openSeriesFromInstances(insts, blobOpener(blobs, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer tl.Close()
			if got := tl.photometricFindings(); !reflect.DeepEqual(got, c.want) {
				t.Errorf("findings:\n got %+v\nwant %+v", got, c.want)
			}
		})
	}
}
