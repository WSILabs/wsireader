package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder/jpegxl"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// The API 2.8 byte functions (#156), on decoder/jpegxl's reconstruction
// test files: an Aperio, a Philips and a CMU-1.tiff tile.
func TestJPEGByteFunctions(t *testing.T) {
	dir := filepath.Join("..", "decoder", "jpegxl", "testdata", "jbrd")
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, name := range []string{"aperio", "philips", "own-dqt", "nonsquare"} {
		prefix, body, jpg, jxl := read(name+".prefix"), read(name+".body"), read(name+".jpg"), read(name+".jxl")
		wantRef, err := wsireader.ReferencedJPEGTables(prefix, body)
		if err != nil {
			t.Fatal(err)
		}
		full, err := wsireader.SpliceJPEGTile(prefix, body)
		if err != nil {
			t.Fatal(err)
		}
		w, h, _, err := codestream.Size(codestream.JPEG, jpg) // the stored tile's size
		if err != nil {
			t.Fatal(err)
		}
		if has, st := testJPEGXLHas(jxl); st != statusOK || has != 1 {
			t.Errorf("%s: has reconstruction %d, status %d; want 1", name, has, st)
		}
		withDigest, err := jpegxl.AddJPEGDigest(jxl, jpg)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			op   string
			a, b []byte
			want []byte
		}{
			{"splice", prefix, body, full},
			{"unsplice", prefix, full, body},
			{"referenced", prefix, body, wantRef},
			{"referenced", prefix, jpg, wantRef},
			{"unsplice", wantRef, jpg, body},
			{"reconstruct", jxl, nil, jpg},
			{"digest", jxl, jpg, withDigest},
			{"reconstruct", withDigest, nil, jpg},
		} {
			// A size query, then the call.
			st, n, _ := testJPEGCallSized(c.op, c.a, c.b, int32(w), int32(h), -1)
			if c.op == "reconstruct" && st == errCodec {
				// libjxl older than 0.13: reconstruction is refused (#166).
				t.Logf("%s reconstruct: WR_ERR_CODEC, no JPEG reconstruction in this build", name)
				continue
			}
			if st != statusOK || n != len(c.want) {
				t.Errorf("%s %s: size query status %d, %d bytes; want %d", name, c.op, st, n, len(c.want))
				continue
			}
			if st, n, _ := testJPEGCallSized(c.op, c.a, c.b, int32(w), int32(h), n-1); len(c.want) > 0 && (st != errBuffer || n != len(c.want)) {
				t.Errorf("%s %s: a byte short: status %d, %d bytes; want WR_ERR_BUFFER and %d", name, c.op, st, n, len(c.want))
			}
			if st, _, out := testJPEGCallSized(c.op, c.a, c.b, int32(w), int32(h), n); st != statusOK || !bytes.Equal(out, c.want) {
				t.Errorf("%s %s: status %d, %d bytes; want the %d expected", name, c.op, st, len(out), len(c.want))
			}
		}
	}
}

func TestJPEGByteFunctionErrors(t *testing.T) {
	dir := filepath.Join("..", "decoder", "jpegxl", "testdata", "jbrd")
	prefix, err := os.ReadFile(filepath.Join(dir, "aperio.prefix"))
	if err != nil {
		t.Fatal(err)
	}
	pixels, err := os.ReadFile(filepath.Join("..", "decoder", "jpegxl", "testdata", "sample_tile.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		op   string
		a, b []byte
		want int
	}{
		{"unsplice without the prefix", "unsplice", prefix, []byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00, 0x02, 0xFF, 0xD9}, errCorrupt},
		{"referenced tables of a non-JPEG", "referenced", prefix, []byte("not a JPEG"), errCorrupt},
		{"splice of an empty body", "splice", prefix, nil, errCorrupt},
		{"reconstruct without reconstruction data", "reconstruct", pixels, nil, errUnsupported},
		{"reconstruct of garbage", "reconstruct", []byte("not JPEG XL"), nil, errUnsupported},
	} {
		if st, n, _ := testJPEGCallSized(c.op, c.a, c.b, 240, 240, 64); st != c.want || n != 0 {
			t.Errorf("%s: status %d, out_len %d; want %d and 0", c.name, st, n, c.want)
		}
	}
	jxl, err := os.ReadFile(filepath.Join(dir, "aperio.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	ns, err := os.ReadFile(filepath.Join(dir, "nonsquare.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	jpg, err := os.ReadFile(filepath.Join(dir, "aperio.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	withDigest, err := jpegxl.AddJPEGDigest(jxl, jpg)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		op   string
		a, b []byte
		w, h int32
		want int
	}{
		{"reconstruct at another size", "reconstruct", jxl, nil, 240, 241, errCorrupt},
		{"reconstruct, width and height swapped", "reconstruct", ns, nil, 160, 288, errCorrupt},
		{"reconstruct of width 0", "reconstruct", jxl, nil, 0, 240, errArg},
		{"reconstruct wider than a JPEG", "reconstruct", jxl, nil, 65536, 240, errArg},
		{"digest without reconstruction data", "digest", pixels, jpg, 0, 0, errUnsupported},
		{"digest of another JPEG", "digest", withDigest, prefix, 0, 0, errCorrupt},
	} {
		if st, n, _ := testJPEGCallSized(c.op, c.a, c.b, c.w, c.h, -1); st != c.want || n != 0 {
			t.Errorf("%s: status %d, out_len %d; want %d and 0", c.name, st, n, c.want)
		}
	}
	if has, st := testJPEGXLHas(pixels); st != statusOK || has != 0 {
		t.Errorf("has reconstruction of a pixel codestream: %d, status %d; want 0", has, st)
	}
	if st := testJPEGNullInput(); st != errArg {
		t.Errorf("NULL input of nonzero length: status %d, want WR_ERR_ARG", st)
	}
}
