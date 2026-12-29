package codestream

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// jxlFiles returns testdata/jxl's files with the W×H each declares, from
// its name (see testdata/jxl/README.md).
func jxlFiles(t *testing.T) map[string][2]int {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", "jxl", "*.jxl"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no test files: %v", err)
	}
	out := map[string][2]int{}
	for _, p := range paths {
		var w, h int
		if _, err := fmt.Sscanf(strings.SplitN(filepath.Base(p), "-", 2)[0], "%dx%d", &w, &h); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		out[p] = [2]int{w, h}
	}
	return out
}

// TestJXLSize: the SizeHeader of every test file, bare or in a container,
// reads as the size in its name.
func TestJXLSize(t *testing.T) {
	for p, want := range jxlFiles(t) {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		w, h, ok, err := Size(JXL, b)
		if err != nil || !ok || w != want[0] || h != want[1] {
			t.Errorf("%s: %d×%d ok=%v err=%v, want %d×%d", filepath.Base(p), w, h, ok, err, want[0], want[1])
		}
	}
}

// jxlp is a jxlp box payload: the 4-byte index (top bit for the last box),
// then part of a codestream.
func jxlp(index uint32, last bool, part []byte) []byte {
	if last {
		index |= 1 << 31
	}
	return append(binary.BigEndian.AppendUint32(nil, index), part...)
}

// jxlBits writes JPEG XL bits: each value from its least significant bit,
// into bytes from their least significant bit.
type jxlBits struct {
	b []byte
	n int
}

func (w *jxlBits) put(v uint64, bits int) {
	for i := 0; i < bits; i++ {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[len(w.b)-1] |= byte(v>>i&1) << (w.n % 8)
		w.n++
	}
}

// TestJXLSizeLargest: the largest SizeHeader, 2^30 high at ratio 2:1, reads
// as 2^31 × 2^30 (and fits no tile), not a wrapped value.
func TestJXLSizeLargest(t *testing.T) {
	var w jxlBits
	w.put(0, 1)        // not small
	w.put(3, 2)        // U32 selector 3: 30 bits + 1
	w.put(1<<30-1, 30) // ysize - 1
	w.put(7, 3)        // ratio 2:1
	b := append([]byte{0xFF, 0x0A}, w.b...)
	gw, gh, ok, err := Size(JXL, b)
	if err != nil || !ok || gw != 1<<31 || gh != 1<<30 {
		t.Fatalf("%d×%d ok=%v err=%v, want %d×%d", gw, gh, ok, err, 1<<31, 1<<30)
	}
	if FitsTile(gw, gh, 512, 512) {
		t.Error("fits a 512×512 tile")
	}
}

// TestJXLSizeErrors: what isn't a readable JPEG XL header is an error, not
// a size.
func TestJXLSizeErrors(t *testing.T) {
	bare, err := os.ReadFile(filepath.Join("testdata", "jxl", "1920x1080.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	decoy, err := os.ReadFile(filepath.Join("testdata", "jxl", "64x40.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	sig := jxlContainer
	box := func(typ string, payload []byte) []byte {
		return append(binary.BigEndian.AppendUint32(nil, uint32(8+len(payload))), append([]byte(typ), payload...)...)
	}
	cat := func(parts ...[]byte) []byte {
		var out []byte
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	for name, b := range map[string][]byte{
		"empty":                       nil,
		"a JPEG":                      {0xFF, 0xD8, 0xFF, 0xE0},
		"signature only":              {0xFF, 0x0A},
		"SizeHeader cut short":        bare[:3],
		"no codestream box":           cat(sig, box("ftyp", []byte("jxl \x00\x00\x00\x00jxl "))),
		"jxlp without an index":       cat(sig, box("jxlp", []byte{0, 0})),
		"box smaller than its header": cat(sig, []byte{0, 0, 0, 4, 'j', 'x', 'l', 'c'}),
		"64-bit size cut short":       cat(sig, []byte{0, 0, 0, 1, 'j', 'x', 'l', 'c', 0, 0}),
		"codestream box, not JPEG XL": cat(sig, box("jxlc", []byte{0xFF, 0xD8, 0xFF})),
		// Out of counter order without ftyp minor version 1, which libjxl
		// refuses too.
		"jxlp out of order": cat(sig, box("jxlp", jxlp(1, true, bare[:64])), box("jxlp", jxlp(0, false, bare))),
		"jxlp not from 0":   cat(sig, box("jxlp", jxlp(1, true, bare))),
		"jxlp after the last": cat(sig, box("jxlp", jxlp(0, true, bare[:3])),
			box("jxlp", jxlp(1, true, bare[3:]))),
		// libjxl takes a jxlc after an unfinished jxlp as the rest of the
		// codestream.
		"jxlc after jxlp": cat(sig, box("jxlp", jxlp(0, false, bare[:9])), box("jxlc", decoy)),
	} {
		if w, h, _, err := Size(JXL, b); err == nil {
			t.Errorf("%s: %d×%d, want an error", name, w, h)
		}
	}
	// libjxl 0.12 and later join jxlp boxes by counter under ftyp minor
	// version 1, so the SizeHeader read is box 0's, not a decoy's first in
	// the file (#155 review).
	b := cat(sig, box("ftyp", []byte("jxl \x00\x00\x00\x01jxl ")), box("jxlp", jxlp(1, true, decoy[:64])), box("jxlp", jxlp(0, false, bare)))
	if w, h, ok, err := Size(JXL, b); err != nil || !ok || w != 1920 || h != 1080 {
		t.Errorf("jxlp out of order, ftyp minor version 1: %d×%d ok=%v err=%v, want 1920×1080", w, h, ok, err)
	}
	// A size-0 box runs to the end of the data.
	b = cat(sig, []byte{0, 0, 0, 0, 'j', 'x', 'l', 'c'}, bare)
	if w, h, ok, err := Size(JXL, b); err != nil || !ok || w != 1920 || h != 1080 {
		t.Errorf("size-0 jxlc: %d×%d ok=%v err=%v, want 1920×1080", w, h, ok, err)
	}
	// A codestream box past the end of the data is read as far as it goes.
	b = cat(sig, binary.BigEndian.AppendUint32(nil, uint32(8+len(bare)+100)), []byte("jxlc"), bare)
	if w, h, ok, err := Size(JXL, b); err != nil || !ok || w != 1920 || h != 1080 {
		t.Errorf("truncated jxlc: %d×%d ok=%v err=%v, want 1920×1080", w, h, ok, err)
	}
}
