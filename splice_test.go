package wsireader

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

func TestSpliceJPEGTile_HappyPath(t *testing.T) {
	// body = SOI(FF D8) + APP0(FF E0 00 04 00 00) + SOS(FF DA 01 02) + scan + EOI(FF D9)
	body := []byte{
		0xFF, 0xD8, // SOI
		0xFF, 0xE0, 0x00, 0x04, 0x00, 0x00, // pre-SOS metadata
		0xFF, 0xDA, 0x01, 0x02, // SOS + scan
		0xAA, 0xBB, // entropy
		0xFF, 0xD9, // EOI
	}
	// prefix = DQT(FF DB 00 02) + DHT(FF C4 00 02)
	prefix := []byte{0xFF, 0xDB, 0x00, 0x02, 0xFF, 0xC4, 0x00, 0x02}

	out, err := SpliceJPEGTile(prefix, body)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		0xFF, 0xD8,
		0xFF, 0xE0, 0x00, 0x04, 0x00, 0x00,
		0xFF, 0xDB, 0x00, 0x02, 0xFF, 0xC4, 0x00, 0x02,
		0xFF, 0xDA, 0x01, 0x02,
		0xAA, 0xBB,
		0xFF, 0xD9,
	}
	if !bytes.Equal(out, want) {
		t.Errorf("output mismatch:\ngot  % x\nwant % x", out, want)
	}
}

func TestSpliceJPEGTile_NilPrefix_ReturnsBodyCopy(t *testing.T) {
	body := []byte{0xFF, 0xD8, 0xFF, 0xDA, 0x01, 0xFF, 0xD9}
	out, err := SpliceJPEGTile(nil, body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, body) {
		t.Errorf("output != body: % x vs % x", out, body)
	}
	out[0] = 0x00
	if body[0] == 0x00 {
		t.Error("SpliceJPEGTile returned a shared slice; output mutation leaked back to body")
	}
}

func TestSpliceJPEGTile_EmptyPrefix_ReturnsBodyCopy(t *testing.T) {
	body := []byte{0xFF, 0xD8, 0xFF, 0xDA, 0x01, 0xFF, 0xD9}
	out, err := SpliceJPEGTile([]byte{}, body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, body) {
		t.Errorf("output != body: % x vs % x", out, body)
	}
}

func TestSpliceJPEGTile_EmptyBody_Errors(t *testing.T) {
	_, err := SpliceJPEGTile([]byte{0xFF, 0xDB}, nil)
	if !errors.Is(err, ErrBadJPEGSplice) {
		t.Errorf("got %v, want ErrBadJPEGSplice", err)
	}
}

func TestSpliceJPEGTile_NoSOS_Errors(t *testing.T) {
	body := []byte{0xFF, 0xD8, 0xFF, 0xD9}
	_, err := SpliceJPEGTile([]byte{0xFF, 0xDB}, body)
	if !errors.Is(err, ErrBadJPEGSplice) {
		t.Errorf("got %v, want ErrBadJPEGSplice", err)
	}
}

func TestUnspliceJPEGTile(t *testing.T) {
	body := []byte{0xFF, 0xD8, 0xFF, 0xC0, 0x00, 0x03, 0x08, 0xFF, 0xDA, 0x00, 0x02, 0x11, 0x22, 0xFF, 0xD9}
	for name, prefix := range map[string][]byte{
		"tables":             {0xFF, 0xDB, 0x00, 0x03, 0x00, 0xFF, 0xC4, 0x00, 0x03, 0x10},
		"prefix with FF DA":  {0xFF, 0xDB, 0x00, 0x04, 0xFF, 0xDA, 0xFF, 0xEE, 0x00, 0x02},
		"prefix ending FF":   {0xFF, 0xFE, 0x00, 0x03, 0xFF},
		"one byte of prefix": {0x01},
	} {
		jpg, err := SpliceJPEGTile(prefix, body)
		if err != nil {
			t.Fatal(err)
		}
		got, err := UnspliceJPEGTile(prefix, jpg)
		if err != nil || !bytes.Equal(got, body) {
			t.Errorf("%s: %x, %v; want the body back", name, got, err)
		}
	}
	if got, err := UnspliceJPEGTile(nil, body); err != nil || !bytes.Equal(got, body) || &got[0] == &body[0] {
		t.Errorf("no prefix: %x, %v; want a copy of the input", got, err)
	}
	prefix := []byte{0xFF, 0xDB, 0x00, 0x03, 0x00}
	jpg, _ := SpliceJPEGTile(prefix, body)
	for name, tc := range map[string]struct{ prefix, jpg []byte }{
		"empty jpeg":            {prefix, nil},
		"no SOS":                {prefix, body[:7]},
		"prefix not there":      {[]byte{0xFF, 0xDB, 0x00, 0x03, 0x01}, jpg},
		"prefix not before SOS": {prefix, append(append(append([]byte(nil), body[:7]...), prefix...), 0x00, 0xFF, 0xDA, 0xFF, 0xD9)},
		"prefix after SOS":      {prefix, append(append([]byte(nil), body...), prefix...)},
	} {
		if _, err := UnspliceJPEGTile(tc.prefix, tc.jpg); !errors.Is(err, ErrBadJPEGSplice) {
			t.Errorf("%s: err = %v, want ErrBadJPEGSplice", name, err)
		}
	}
}

// TestUnspliceJPEGTileAmbiguous: with a prefix starting with DA, two
// bodies can splice to one JPEG, and UnspliceJPEGTile can't tell which was
// spliced, so it refuses. It returned the other body until FuzzJPEGSplice
// found it (tests/fuzz/testdata/fuzz/FuzzJPEGSplice/302dba81169c6aae).
func TestUnspliceJPEGTileAmbiguous(t *testing.T) {
	prefix := []byte{0xDA}
	jpg := []byte{0xDA, 0xFF, 0xDA, 0xFF, 0xDA}
	for _, body := range [][]byte{{0xDA, 0xFF, 0xFF, 0xDA}, {0xFF, 0xDA, 0xFF, 0xDA}} {
		if got, err := SpliceJPEGTile(prefix, body); err != nil || !bytes.Equal(got, jpg) {
			t.Fatalf("splicing %x: %x, %v; want %x", body, got, err, jpg)
		}
	}
	if got, err := UnspliceJPEGTile(prefix, jpg); !errors.Is(err, ErrBadJPEGSplice) {
		t.Errorf("%x, %v; want ErrBadJPEGSplice", got, err)
	}
	// Where only one body splices to the JPEG, a DA prefix still comes
	// back out.
	body := []byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00}
	jpg, _ = SpliceJPEGTile(prefix, body)
	if got, err := UnspliceJPEGTile(prefix, jpg); err != nil || !bytes.Equal(got, body) {
		t.Errorf("one body: %x, %v; want %x", got, err, body)
	}
}

func TestReferencedJPEGTablesErrors(t *testing.T) {
	if got, err := ReferencedJPEGTables(nil, []byte{0xFF, 0xD8}); err != nil || len(got) != 0 {
		t.Errorf("no prefix: %x, %v", got, err)
	}
	if _, err := ReferencedJPEGTables([]byte{0xFF, 0xDB, 0x00, 0x03, 0x00}, []byte("not a JPEG")); !errors.Is(err, ErrBadJPEGSplice) {
		t.Errorf("not a JPEG: err = %v, want ErrBadJPEGSplice", err)
	}
}

// TestUnspliceJPEGTileLong: the search is linear. A 256 KB prefix of
// repeated FF E0 and a 4.5 MB JPEG of the same, which took 75 s when
// every offset was compared (the review's measurement), now take
// milliseconds.
func TestUnspliceJPEGTileLong(t *testing.T) {
	seg := []byte{0xFF, 0xE0, 0x00, 0x06, 0xFF, 0xE0, 0xFF, 0xE0}
	prefix := bytes.Repeat(seg, 32768)
	body := append([]byte{0xFF, 0xD8}, bytes.Repeat(seg, 560000)...)
	body = append(body, 0xFF, 0xDA, 0x00, 0x02, 0xFF, 0xD9)
	jpg, err := SpliceJPEGTile(prefix, body)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	got, err := UnspliceJPEGTile(prefix, jpg)
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
	if err != nil || !bytes.Equal(got, body) {
		t.Errorf("%d bytes, %v; want the body", len(got), err)
	}
}
