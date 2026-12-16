package main

import (
	"errors"
	"testing"
	"unicode/utf8"

	"github.com/wsilabs/wsireader/decoder"
)

func TestPixelFormat(t *testing.T) {
	for _, c := range []struct {
		samples, bits int32
		want          decoder.PixelFormat
		ok            bool
	}{
		{0, 0, decoder.PixelFormat{}, true},
		{3, 8, decoder.RGB8, true},
		{4, 8, decoder.RGBA8, true},
		{1, 16, decoder.Gray16, true},
		{2, 12, decoder.PixelFormat{Samples: 2, Bits: 12}, true}, // well-formed; resolve refuses it
		{3, 0, decoder.PixelFormat{}, false},
		{0, 8, decoder.PixelFormat{}, false},
		{-1, 8, decoder.PixelFormat{}, false},
		{3, 256, decoder.PixelFormat{}, false},
	} {
		got, ok := pixelFormat(c.samples, c.bits)
		if got != c.want || ok != c.ok {
			t.Errorf("pixelFormat(%d, %d) = %v, %v; want %v, %v", c.samples, c.bits, got, ok, c.want, c.ok)
		}
	}
}

// TestResolveFormat: decodeOpts.resolve follows decoder.ResolveFrom, the
// rule every wsireader read uses, and maps a refusal to WR_ERR_UNSUPPORTED.
func TestResolveFormat(t *testing.T) {
	for _, c := range []struct {
		req, native, want decoder.PixelFormat
		ok                bool
	}{
		{decoder.PixelFormat{}, decoder.RGB8, decoder.RGB8, true},
		{decoder.RGB8, decoder.RGB8, decoder.RGB8, true},
		{decoder.RGBA8, decoder.RGB8, decoder.RGBA8, true},
		{decoder.Gray8, decoder.RGB8, decoder.PixelFormat{}, false},
		{decoder.RGB16, decoder.RGB8, decoder.PixelFormat{}, false},
		{decoder.PixelFormat{Samples: 2, Bits: 12}, decoder.RGB8, decoder.PixelFormat{}, false},
		// A plane that isn't RGB8 reads in its own format and the formats
		// it widens to without loss.
		{decoder.PixelFormat{}, decoder.Gray16, decoder.Gray16, true},
		{decoder.Gray16, decoder.Gray16, decoder.Gray16, true},
		{decoder.RGB8, decoder.Gray16, decoder.PixelFormat{}, false},
		{decoder.PixelFormat{}, decoder.Gray8, decoder.Gray8, true},
		{decoder.RGB8, decoder.Gray8, decoder.RGB8, true},
		{decoder.RGBA8, decoder.Gray8, decoder.RGBA8, true},
		{decoder.Gray16, decoder.Gray8, decoder.PixelFormat{}, false},
	} {
		got, st := decodeOpts{format: c.req}.resolve(c.native)
		if c.ok {
			if st != statusOK || got != c.want {
				t.Errorf("resolve(%v, %v) = %v, status %d; want %v", c.req, c.native, got, st, c.want)
			}
			continue
		}
		if st != errUnsupported {
			t.Errorf("resolve(%v, %v) = %v, status %d; want WR_ERR_UNSUPPORTED", c.req, c.native, got, st)
		}
		// The error is the core's, wrapped as the reads wrap it.
		_, err := decoder.ResolveFrom(c.req, c.native)
		if !errors.Is(err, decoder.ErrUnsupportedPixelFormat) || codeOf(err) != errUnsupported {
			t.Errorf("ResolveFrom(%v, %v) = %v; want ErrUnsupportedPixelFormat (WR_ERR_UNSUPPORTED)", c.req, c.native, err)
		}
	}
}

func TestTruncateUTF8(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"", 63, ""},
		{"DAPI", 63, "DAPI"},
		{"DAPI", 4, "DAPI"},
		{"DAPI", 3, "DAP"},
		{"aé", 2, "a"},   // é is 2 bytes: not split
		{"aé", 3, "aé"},  // fits exactly
		{"a€b", 3, "a"},  // € is 3 bytes
		{"a€b", 4, "a€"}, // fits exactly
		{"€", 2, ""},
	} {
		got := truncateUTF8(c.s, c.n)
		if got != c.want || len(got) > c.n || !utf8.ValidString(got) {
			t.Errorf("truncateUTF8(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}
