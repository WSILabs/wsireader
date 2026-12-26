package codestream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// jbrdOf is the JPEG reconstruction data of one of decoder/jpegxl's test
// files.
func jbrdOf(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "decoder", "jpegxl", "testdata", "jbrd", name+".jxl"))
	if err != nil {
		t.Fatal(err)
	}
	jbrd, ok := JXLReconstructionData(b)
	if !ok {
		t.Fatalf("%s: no reconstruction data", name)
	}
	return jbrd
}

// TestJBRDMarkerBytes: the declared APP and COM marker sizes, read as
// libjxl reads them. aperio.jpg has one APP14 (Aperio's Adobe segment,
// length 14: 15 bytes with its marker byte); the Philips and CMU-1.tiff
// tiles have none.
func TestJBRDMarkerBytes(t *testing.T) {
	for name, want := range map[string]uint64{"aperio": 15, "philips": 0, "own-dqt": 0} {
		got, err := JBRDMarkerBytes(jbrdOf(t, name))
		if err != nil || got != want {
			t.Errorf("%s: %d, %v; want %d", name, got, err, want)
		}
	}
}

func TestJBRDMarkerBytesErrors(t *testing.T) {
	jbrd := jbrdOf(t, "aperio")
	// 16385 APP0 markers: 6 bits each, all 0x20.
	var w jxlBits
	w.put(0, 1)
	for i := 0; i < 16385; i++ {
		w.put(0xE0-0xC0, 6)
	}
	for name, tc := range map[string]struct {
		jbrd []byte
		msg  string
	}{
		"empty":            {nil, "marker list"},
		"cut in the list":  {jbrd[:1], "marker list"},
		"too many markers": {w.b, "more than 16384"},
		"cut in the sizes": {jbrdCutInSizes(), "marker sizes"},
	} {
		if _, err := JBRDMarkerBytes(tc.jbrd); err == nil || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: err = %v, want one about the %s", name, err, tc.msg)
		}
	}
}

// jbrdCutInSizes declares an APP0 marker, a scan and EOI, then ends before
// the APP0's size.
func jbrdCutInSizes() []byte {
	var w jxlBits
	w.put(0, 1)
	w.put(0xE0-0xC0, 6)
	w.put(0xDA-0xC0, 6)
	w.put(0xD9-0xC0, 6)
	return w.b
}

// TestJXLReconstructionData: libjxl's encoder layout (jxlp, jbrd, jxlp) is
// reconstruction data; none for a bare codestream.
func TestJXLReconstructionData(t *testing.T) {
	_ = jbrdOf(t, "philips")
	b, err := os.ReadFile(filepath.Join("testdata", "jxl", "64x40.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := JXLReconstructionData(b); ok {
		t.Error("a bare codestream has reconstruction data")
	}
	if boxes := JXLBoxes(b); boxes != nil {
		t.Errorf("a bare codestream has %d boxes", len(boxes))
	}
}
