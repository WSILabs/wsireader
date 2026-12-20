package tiffstrip

import (
	"bytes"
	"compress/zlib"
	"math"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// bombSize is how far the crafted strips below inflate: a few KB of LZW or
// Deflate holding a run of zeros.
const bombSize = 8 << 20

// maxAlloc is what a bounded decode of the tests' tiny images may allocate.
// Unbounded, they allocated 2–3 × bombSize (or the declared raster).
const maxAlloc = 1 << 20

func zlibEncode(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A 1×1 image whose one strip inflates to bombSize decodes its pixel
// without decoding the rest of the strip.
func TestDecodeStopsAtTheRows(t *testing.T) {
	bomb := make([]byte, bombSize)
	bomb[0] = 0x80
	for _, c := range []struct {
		name string
		comp int
		data []byte
	}{
		{"LZW", CompLZW, lzwEncode(t, bomb)},
		{"Deflate", CompDeflate, zlibEncode(t, bomb)},
	} {
		t.Run(c.name, func(t *testing.T) {
			var img *decoder.Image
			var err error
			n := testutil.AllocatedBytes(func() {
				img, err = Decode(Params{Width: 1, Height: 1, Samples: 1, Photometric: 1,
					Compression: c.comp, Strips: [][]byte{c.data}}, decoder.DecodeOptions{})
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := img.Pix[0]; got != 0x80 {
				t.Errorf("pixel = %#x, want 0x80", got)
			}
			if n > maxAlloc {
				t.Errorf("%d-byte strip inflating to %d bytes allocated %d bytes for a 1×1 image, want ≤ %d",
					len(c.data), bombSize, n, maxAlloc)
			}
		})
	}
}

// Tags declaring a large image over tiny strips allocate nothing for it:
// the raster grows only as strips decode.
func TestDeclaredSizeAllocatesNothing(t *testing.T) {
	tiny := lzwEncode(t, []byte{1, 2, 3})
	for _, c := range []struct {
		name string
		p    Params
	}{
		{"chunky", Params{Width: 8192, Height: 8192, Samples: 3, Photometric: 2,
			Compression: CompLZW, RowsPerStrip: 8192, Strips: [][]byte{tiny}}},
		{"planar", Params{Width: 8192, Height: 8192, Samples: 3, Photometric: 2, Planar: PlanarSeparate,
			Compression: CompLZW, RowsPerStrip: 8192, Strips: [][]byte{tiny, tiny, tiny}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var err error
			n := testutil.AllocatedBytes(func() { _, err = Decode(c.p, decoder.DecodeOptions{}) })
			if err == nil || !strings.Contains(err.Error(), "short") {
				t.Fatalf("err = %v, want a short strip", err)
			}
			if n > maxAlloc {
				t.Errorf("allocated %d bytes for a 3-byte strip, want ≤ %d", n, maxAlloc)
			}
		})
	}
}

// Dimensions whose byte size overflows an int are refused, not allocated.
func TestSizeOutOfRange(t *testing.T) {
	_, err := Decode(Params{Width: math.MaxInt / 2, Height: 3, Samples: 1,
		Compression: CompNone, Strips: [][]byte{{0}}}, decoder.DecodeOptions{})
	if err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("err = %v, want size out of range", err)
	}
}

// Inflate returns the strip's first want bytes, or all of a shorter one, and
// still checks the end of a stream holding exactly want bytes.
func TestInflate(t *testing.T) {
	raw := []byte("0123456789")
	z := zlibEncode(t, raw)
	for _, c := range []struct {
		name string
		comp int
		data []byte
		want int
		got  string
	}{
		{"none longer", CompNone, raw, 4, "0123"},
		{"none shorter", CompNone, raw, 20, "0123456789"},
		{"LZW longer", CompLZW, lzwEncode(t, raw), 4, "0123"},
		{"LZW exact", CompLZW, lzwEncode(t, raw), 10, "0123456789"},
		{"LZW shorter", CompLZW, lzwEncode(t, raw), 20, "0123456789"},
		{"Deflate longer", CompDeflate, z, 4, "0123"},
		{"Deflate exact", CompDeflate, z, 10, "0123456789"},
		{"Adobe Deflate shorter", CompAdobeDeflate, z, 20, "0123456789"},
	} {
		got, err := Inflate(c.comp, c.data, c.want)
		if err != nil || string(got) != c.got {
			t.Errorf("%s: Inflate = %q, %v; want %q", c.name, got, err, c.got)
		}
	}

	// A flushed stream: the data's block, then an empty final block, so the
	// reader returns the 10 bytes before it reaches the end and checks the
	// Adler-32. Only reading past want gets there.
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	zw.Write(raw)
	zw.Flush()
	zw.Close()
	bad := buf.Bytes()
	bad[len(bad)-1] ^= 0xff // the Adler-32 checksum
	if _, err := Inflate(CompDeflate, bad, len(raw)); err == nil {
		t.Error("Inflate of exactly want bytes with a bad checksum succeeded")
	}
	// Past want, the stream isn't read: its end goes unchecked.
	if got, err := Inflate(CompDeflate, bad, 4); err != nil || string(got) != "0123" {
		t.Errorf("Inflate of 4 of a bad-checksum stream = %q, %v; want \"0123\"", got, err)
	}
	if _, err := Inflate(7, raw, 4); err == nil {
		t.Error("Inflate of compression 7 succeeded")
	}
	if _, err := Inflate(CompNone, raw, -1); err == nil {
		t.Error("Inflate of a negative size succeeded")
	}
}

// SizeHint reserves the whole raster unless the strips are too small to
// fill it: 1:1 uncompressed, maxInflateRatio:1 compressed.
func TestSizeHint(t *testing.T) {
	strips := [][]byte{make([]byte, 10), make([]byte, 5)}
	for _, c := range []struct {
		comp, total, want int
	}{
		{CompNone, 100, 15},
		{CompNone, 12, 12},
		{CompLZW, 1 << 30, 15 * maxInflateRatio},
		{CompDeflate, 1000, 1000},
		{CompLZW, math.MaxInt, 15 * maxInflateRatio},
	} {
		if got := SizeHint(c.comp, strips, c.total); got != c.want {
			t.Errorf("SizeHint(%d, 15 bytes, %d) = %d, want %d", c.comp, c.total, got, c.want)
		}
	}
}

// A valid multi-strip image allocates its raster once, at its size (not
// grown strip by strip): the decode allocates about the raster, the RGB
// output and the strips' decoded bytes.
func TestValidImageRasterAllocatedOnce(t *testing.T) {
	const w, h, rps = 512, 512, 1
	raw := makeRGB(w, h)
	var strips [][]byte
	for y := 0; y < h; y += rps {
		strips = append(strips, raw[y*w*3:(y+rps)*w*3])
	}
	p := Params{Width: w, Height: h, Samples: 3, Photometric: 2, Compression: CompNone, RowsPerStrip: rps, Strips: strips}
	var err error
	n := testutil.AllocatedBytes(func() { _, err = Decode(p, decoder.DecodeOptions{}) })
	if err != nil {
		t.Fatal(err)
	}
	if limit := uint64(len(raw)) * 5 / 2; n > limit { // grown by append: ~3.5×
		t.Errorf("decoding a %d-byte image allocated %d bytes, want ≤ %d", len(raw), n, limit)
	}
}

// A RowsPerStrip far past the height, with extra strips, decodes the one
// strip the height needs (on 32-bit, strip index × RowsPerStrip used to
// overflow and panic).
func TestHugeRowsPerStrip(t *testing.T) {
	px := []byte{10, 20, 30}
	img, err := Decode(Params{Width: 1, Height: 1, Samples: 3, Photometric: 2, Compression: CompNone,
		RowsPerStrip: 1 << 30, Strips: [][]byte{px, px, px}}, decoder.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(img.Pix[:3], px) {
		t.Errorf("pixel = %v, want %v", img.Pix[:3], px)
	}
}

// Strips past the image's height are not decoded at all.
func TestExtraStripsNotDecoded(t *testing.T) {
	raw := makeRGB(2, 2)
	img, err := Decode(Params{Width: 2, Height: 2, Samples: 3, Photometric: 2, Compression: CompDeflate,
		RowsPerStrip: 2, Strips: [][]byte{zlibEncode(t, raw), {0xff, 0xff, 0xff}}}, decoder.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(img.Pix[:len(raw)], raw) {
		t.Errorf("pixels = %v, want %v", img.Pix[:len(raw)], raw)
	}
}
