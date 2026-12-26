package codestream

import (
	"encoding/binary"
	"errors"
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
	jbrd, err := JXLReconstructionData(b)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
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
	// libjxl's limit is 16384 markers, EOI included: SOS markers, which
	// declare no sizes, then EOI.
	for n, ok := range map[int]bool{16384: true, 16385: false} {
		var m jxlBits
		m.put(0, 1)
		for i := 0; i < n-1; i++ {
			m.put(0xDA-0xC0, 6)
		}
		m.put(0xD9-0xC0, 6)
		if _, err := JBRDMarkerBytes(m.b); (err == nil) != ok {
			t.Errorf("%d markers: err = %v, want ok %v", n, err, ok)
		}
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
	if _, err := JXLReconstructionData(b); !errors.Is(err, ErrNoJBRD) {
		t.Errorf("a bare codestream: err = %v, want ErrNoJBRD", err)
	}
	if boxes, _ := JXLBoxes(b); boxes != nil {
		t.Errorf("a bare codestream has %d boxes", len(boxes))
	}
}

func box(typ string, payload []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(8+len(payload)))
	return append(append(b, typ...), payload...)
}

func jxlpBox(index uint32, last bool, data string) []byte {
	return box("jxlp", jxlp(index, last, []byte(data)))
}

func boxesOf(boxes ...[]byte) []byte {
	b := box("JXL ", []byte{0x0D, 0x0A, 0x87, 0x0A})
	for _, x := range boxes {
		b = append(b, x...)
	}
	return b
}

// TestJXLReconstructionDataRules: libjxl's rules (decode.cc, measured on
// 0.11 and 0.12 by the #156 review): it reads no box after the last
// codestream part, refuses a second jbrd before then, and requires ftyp
// second and a jxlp index.
func TestJXLReconstructionDataRules(t *testing.T) {
	ftyp := box("ftyp", []byte("jxl \x00\x00\x00\x00jxl "))
	jbrd := box("jbrd", []byte("data"))
	other := box("jbrd", []byte("more"))
	for name, tc := range map[string]struct {
		src  []byte
		want string // the payload, or the error's text
		none bool   // the error wraps ErrNoJBRD
	}{
		"encoder layout":           {boxesOf(ftyp, jxlpBox(0, false, "hdr"), jbrd, jxlpBox(1, true, "frame")), "data", false},
		"before jxlc":              {boxesOf(ftyp, jbrd, box("jxlc", []byte("cs"))), "data", false},
		"a second after the end":   {boxesOf(ftyp, jbrd, box("jxlc", []byte("cs")), other), "data", false},
		"after the end only":       {boxesOf(ftyp, box("jxlc", []byte("cs")), jbrd), "only after", true},
		"after the last jxlp":      {boxesOf(ftyp, jxlpBox(0, false, "a"), jxlpBox(1, true, "b"), jbrd), "only after", true},
		"none":                     {boxesOf(ftyp, box("jxlc", []byte("cs"))), "no jbrd", true},
		"two before the end":       {boxesOf(ftyp, jbrd, other, box("jxlc", []byte("cs"))), "two jbrd", false},
		"no ftyp second":           {boxesOf(jbrd, ftyp, box("jxlc", []byte("cs"))), "not ftyp", false},
		"a jxlp without index":     {boxesOf(ftyp, box("jxlp", []byte{0, 0}), jbrd), "shorter than its index", false},
		"short jxlp after the end": {boxesOf(ftyp, jbrd, box("jxlc", []byte("cs")), box("jxlp", nil)), "data", false},
	} {
		got, err := JXLReconstructionData(tc.src)
		switch {
		case err == nil:
			if string(got) != tc.want {
				t.Errorf("%s: %q, want %q", name, got, tc.want)
			}
		case !strings.Contains(err.Error(), tc.want) || errors.Is(err, ErrNoJBRD) != tc.none:
			t.Errorf("%s: err = %v; want one about %q (ErrNoJBRD %v)", name, err, tc.want, tc.none)
		}
	}
}

func TestJXLBoxesUnread(t *testing.T) {
	ftyp := box("ftyp", []byte("jxl \x00\x00\x00\x00jxl "))
	last0 := append(binary.BigEndian.AppendUint32(nil, 0), "jxlc rest"...) // size 0: to the end
	for name, tc := range map[string]struct {
		src    []byte
		boxes  int
		unread int
	}{
		"whole":                {boxesOf(ftyp), 2, 0},
		"a size-0 last box":    {append(boxesOf(ftyp), last0...), 3, 0},
		"cut short":            {append(boxesOf(ftyp), box("jxlc", []byte("cs"))[:9]...), 3, 0},
		"DICOM's padding byte": {append(boxesOf(ftyp), 0), 2, 1},
		"a size under 8":       {append(boxesOf(ftyp), 0, 0, 0, 4, 'j', 'x', 'l', 'c'), 2, 8},
		"a short 64-bit size":  {append(boxesOf(ftyp), 0, 0, 0, 1, 'j', 'x', 'l', 'c', 0), 2, 9},
	} {
		boxes, unread := JXLBoxes(tc.src)
		if len(boxes) != tc.boxes || unread != tc.unread {
			t.Errorf("%s: %d boxes, %d bytes unread; want %d, %d", name, len(boxes), unread, tc.boxes, tc.unread)
		}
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
