package jpeg

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	stdjpeg "image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// baselineJPEG encodes a small gradient with the standard library: one
// baseline scan, no restart markers.
func baselineJPEG(t *testing.T) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			im.Set(x, y, color.RGBA{uint8(x * 4), uint8(y * 5), uint8(x + y), 255})
		}
	}
	var buf bytes.Buffer
	if err := stdjpeg.Encode(&buf, im, &stdjpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sosEnd is the offset just past b's first SOS segment: where its
// entropy-coded data starts.
func sosEnd(t *testing.T, b []byte) int {
	t.Helper()
	i := bytes.Index(b, []byte{0xFF, byte(SOS)})
	if i < 0 {
		t.Fatal("no SOS")
	}
	return i + 2 + (int(b[i+2])<<8 | int(b[i+3]))
}

func TestCheckStructureWellFormed(t *testing.T) {
	base := baselineJPEG(t)
	for name, b := range map[string][]byte{
		"baseline":                 base,
		"progressive (10 scans)":   readTestdata(t, "progressive.jpg"),
		"restart markers":          readTestdata(t, "restart.jpg"),
		"DICOM even-length pad":    append(append([]byte(nil), base...), 0x00),
		"fill bytes before EOI":    append(append(append([]byte(nil), base[:len(base)-2]...), 0xFF, 0xFF), 0xFF, byte(EOI)),
		"slack after EOI":          append(append([]byte(nil), base...), "trailing"...),
		"JPEG-LS bit-stuffed scan": jpegLS(),
	} {
		if err := CheckStructure(b); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// jpegLS is a JPEG-LS skeleton (SOF55, SOS) whose scan holds 0xFF 0x7F:
// data under T.87's bit stuffing, a marker under T.81's rules.
func jpegLS() []byte {
	return []byte{
		0xFF, 0xD8,
		0xFF, 0xF7, 0x00, 0x0B, 0x08, 0x00, 0x01, 0x00, 0x01, 0x01, 0x01, 0x11, 0x00,
		0xFF, 0xDA, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00,
		0x12, 0xFF, 0x7F, 0x34,
		0xFF, 0xD9,
	}
}

func TestCheckStructureDamaged(t *testing.T) {
	base := baselineJPEG(t)
	prog := readTestdata(t, "progressive.jpg")
	// restartAt is the damage found in a 3DHISTECH overview (#88): the
	// stream is right up to k, then starts over from its own first byte,
	// cut at the original length.
	restartAt := func(b []byte, k int) []byte {
		return append(append([]byte(nil), b[:k]...), b[:len(b)-k]...)
	}
	for _, c := range []struct {
		name, b, want string
	}{
		{"restarts inside the scan", string(restartAt(base, sosEnd(t, base)+40)), "a second SOI marker"},
		{"progressive restarts inside a scan", string(restartAt(prog, sosEnd(t, prog)+20)), "a second SOI marker"},
		{"restarts between segments", string(restartAt(base, 4+(int(base[4])<<8|int(base[5])))), "a second SOI marker"},
		{"no EOI", string(base[:len(base)-2]), "without an EOI marker"},
		{"cut inside a segment", string(base[:30]), "past the end"},
		{"cut inside the SOS segment", string(base[:sosEnd(t, base)-3]), "past the end"},
		{"no SOI", string(base[2:]), "doesn't start with an SOI"},
		{"empty", "", "doesn't start with an SOI"},
		{"stuffed byte outside a scan", "\xFF\xD8\xFF\x00", "stuffed 0xFF00"},
		{"length below 2", "\xFF\xD8\xFF\xFE\x00\x01\xFF\xD9", "has length 1"},
		{"garbage between segments", "\xFF\xD8\x12\xFF\xD9", "is 0x12, not a marker"},
	} {
		err := CheckStructure([]byte(c.b))
		if err == nil || !errors.Is(err, ErrBadJPEG) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an ErrBadJPEG naming %q", c.name, err, c.want)
		}
	}
}
