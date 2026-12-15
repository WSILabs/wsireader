package wsireader_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/format"
)

// notASlide writes a file that every format rejects.
func notASlide(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "not-a-slide.bin")
	if err := os.WriteFile(p, []byte("this is not a slide file"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// With mapping unavailable, the default backing reopens with pread (the
// error is the format rejection, which only an opened file reaches);
// BackingMmap reports ErrMmapUnavailable.
func TestOpenFileMmapUnavailable(t *testing.T) {
	p := notASlide(t)
	restore := wsireader.FailMmapForTest()
	defer restore()

	_, err := wsireader.OpenFile(p)
	if err == nil || errors.Is(err, wsireader.ErrMmapUnavailable) || !errors.Is(err, format.ErrUnknownFormat) {
		t.Errorf("default backing: err = %v, want ErrUnknownFormat from the pread open", err)
	}
	_, err = wsireader.OpenFile(p, wsireader.WithBacking(wsireader.BackingAuto))
	if !errors.Is(err, format.ErrUnknownFormat) {
		t.Errorf("BackingAuto: err = %v, want ErrUnknownFormat", err)
	}
	_, err = wsireader.OpenFile(p, wsireader.WithBacking(wsireader.BackingMmap))
	if !errors.Is(err, wsireader.ErrMmapUnavailable) {
		t.Errorf("BackingMmap: err = %v, want ErrMmapUnavailable", err)
	}
}

// A missing file reports the open error under every backing, not
// ErrMmapUnavailable.
func TestOpenFileMissing(t *testing.T) {
	p := filepath.Join(t.TempDir(), "missing.svs")
	for _, b := range []wsireader.Backing{wsireader.BackingAuto, wsireader.BackingMmap, wsireader.BackingPread} {
		_, err := wsireader.OpenFile(p, wsireader.WithBacking(b))
		if !errors.Is(err, fs.ErrNotExist) || errors.Is(err, wsireader.ErrMmapUnavailable) {
			t.Errorf("backing %d: err = %v, want fs.ErrNotExist", b, err)
		}
	}
}

// On a real slide: the default maps the file, falls back to pread when
// mapping fails, and every backing reads the same tile bytes.
func TestOpenFileBackingFallback(t *testing.T) {
	p := crossFixture(t, "svs/CMU-1-Small-Region.svs") // t.Skip if missing
	tile := func(s *wsireader.Slide) []byte {
		t.Helper()
		b, err := s.Default().Levels[0].Tile(0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	open := func(opts ...wsireader.Option) *wsireader.Slide {
		t.Helper()
		s, err := wsireader.OpenFile(p, opts...)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	s := open()
	if got := s.BackingForTest(); got != "mmap" {
		t.Errorf("default backing opened with %s, want mmap", got)
	}
	want := tile(s)
	s.Close()

	s = open(wsireader.WithBacking(wsireader.BackingPread))
	if got := s.BackingForTest(); got != "pread" {
		t.Errorf("BackingPread opened with %s", got)
	}
	if string(tile(s)) != string(want) {
		t.Error("BackingPread tile differs from mmap")
	}
	s.Close()

	restore := wsireader.FailMmapForTest()
	defer restore()
	s = open()
	if got := s.BackingForTest(); got != "pread" {
		t.Errorf("default backing with mmap failing opened with %s, want pread", got)
	}
	if string(tile(s)) != string(want) {
		t.Error("fallback tile differs from mmap")
	}
	s.Close()
	if _, err := wsireader.OpenFile(p, wsireader.WithBacking(wsireader.BackingMmap)); !errors.Is(err, wsireader.ErrMmapUnavailable) {
		t.Errorf("BackingMmap with mmap failing: err = %v, want ErrMmapUnavailable", err)
	}
}
