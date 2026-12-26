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

// TestJBRDMarkerBytesFields: crafted headers whose totals are known. APP
// types use every U32 form (0; 1; 2 plus 1 bit; 4 plus 2 bits, which
// libjxl then refuses, but its bits must still be read), COM markers count
// their lengths, and each run of data between markers (0xFF) 64 KiB.
func TestJBRDMarkerBytesFields(t *testing.T) {
	type app struct {
		selector, extraBits, extra uint64
		length                     uint64 // declared, minus 1
	}
	for name, tc := range map[string]struct {
		apps    []app
		coms    []uint64
		between int
		want    uint64
	}{
		"type 0":                {apps: []app{{0, 0, 0, 13}}, want: 14},
		"type 1":                {apps: []app{{1, 0, 0, 99}}, want: 100},
		"type 2 or 3":           {apps: []app{{2, 1, 1, 9}}, want: 10},
		"types 4 to 7":          {apps: []app{{3, 2, 3, 99}, {0, 0, 0, 4}}, want: 105},
		"COM markers":           {coms: []uint64{4, 65535}, want: 5 + 65536},
		"data between":          {between: 2, want: 2 << 16},
		"all of them, in order": {apps: []app{{2, 1, 0, 1}, {3, 2, 1, 2}}, coms: []uint64{3}, between: 1, want: 2 + 3 + 4 + 1<<16},
	} {
		var w jxlBits
		w.put(0, 1)
		for range tc.apps {
			w.put(0xE1-0xC0, 6)
		}
		for range tc.coms {
			w.put(0xFE-0xC0, 6)
		}
		for i := 0; i < tc.between; i++ {
			w.put(0xFF-0xC0, 6)
		}
		w.put(0xDA-0xC0, 6)
		w.put(0xD9-0xC0, 6)
		for _, a := range tc.apps {
			w.put(a.selector, 2)
			w.put(a.extra, int(a.extraBits))
			w.put(a.length, 16)
		}
		for _, c := range tc.coms {
			w.put(c, 16)
		}
		got, err := JBRDMarkerBytes(w.b)
		if err != nil || got != tc.want {
			t.Errorf("%s: %d, %v; want %d", name, got, err, tc.want)
		}
	}
}
