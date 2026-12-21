package wsireader_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/format"
)

// Formats lists every format with formats/all imported, each once, in the
// order OpenFile tries them (#109).
func TestFormats(t *testing.T) {
	want := map[wsireader.Format]wsireader.FormatInfo{
		wsireader.FormatDICOM:       {Format: wsireader.FormatDICOM, PathOnly: true},
		wsireader.FormatDZI:         {Format: wsireader.FormatDZI, PathOnly: true},
		wsireader.FormatMRXS:        {Format: wsireader.FormatMRXS, PathOnly: true},
		wsireader.FormatSVS:         {Format: wsireader.FormatSVS},
		wsireader.FormatNDPI:        {Format: wsireader.FormatNDPI},
		wsireader.FormatPhilipsTIFF: {Format: wsireader.FormatPhilipsTIFF},
		wsireader.FormatOMETIFF:     {Format: wsireader.FormatOMETIFF},
		wsireader.FormatBIF:         {Format: wsireader.FormatBIF},
		wsireader.FormatIFE:         {Format: wsireader.FormatIFE},
		wsireader.FormatLeicaSCN:    {Format: wsireader.FormatLeicaSCN},
		wsireader.FormatSZI:         {Format: wsireader.FormatSZI},
		wsireader.FormatCOGWSI:      {Format: wsireader.FormatCOGWSI},
		wsireader.FormatQPTIFF:      {Format: wsireader.FormatQPTIFF},
		wsireader.FormatGenericTIFF: {Format: wsireader.FormatGenericTIFF, Fallback: true},
	}
	got := wsireader.Formats()
	seen := map[wsireader.Format]bool{}
	for i, fi := range got {
		w, ok := want[fi.Format]
		switch {
		case !ok:
			t.Errorf("Formats()[%d] = %+v: not a known format", i, fi)
		case seen[fi.Format]:
			t.Errorf("Formats()[%d] = %+v: listed twice", i, fi)
		case fi != w:
			t.Errorf("Formats()[%d] = %+v, want %+v", i, fi, w)
		}
		seen[fi.Format] = true
	}
	for f := range want {
		if !seen[f] {
			t.Errorf("%q is missing from Formats()", f)
		}
	}
	// The path formats come first, in OpenFile's order, and the fallback
	// last.
	if len(got) == len(want) {
		for i, f := range []wsireader.Format{wsireader.FormatDICOM, wsireader.FormatDZI, wsireader.FormatMRXS} {
			if got[i].Format != f {
				t.Errorf("Formats()[%d] = %q, want %q", i, got[i].Format, f)
			}
		}
		if last := got[len(got)-1]; last.Format != wsireader.FormatGenericTIFF {
			t.Errorf("last format = %q, want %q", last.Format, wsireader.FormatGenericTIFF)
		}
	}
}

// A file no format claims fails with ErrUnknownFormat, which also matches
// ErrUnsupportedFormat and keeps its message (#109).
func TestUnknownFormatError(t *testing.T) {
	data := []byte("not a whole-slide image")
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	opens := map[string]func() error{
		"Open":     func() error { _, err := wsireader.Open(bytes.NewReader(data), int64(len(data))); return err },
		"OpenFile": func() error { _, err := wsireader.OpenFile(path); return err },
		"OpenFile pread": func() error {
			_, err := wsireader.OpenFile(path, wsireader.WithBacking(wsireader.BackingPread))
			return err
		},
		"OpenFile mmap": func() error {
			_, err := wsireader.OpenFile(path, wsireader.WithBacking(wsireader.BackingMmap))
			return err
		},
		"Open empty":      func() error { _, err := wsireader.Open(bytes.NewReader(nil), 0); return err },
		"OpenFile folder": func() error { _, err := wsireader.OpenFile(t.TempDir()); return err },
	}
	for name, open := range opens {
		err := open()
		if !errors.Is(err, wsireader.ErrUnknownFormat) || !errors.Is(err, wsireader.ErrUnsupportedFormat) ||
			!strings.Contains(fmt.Sprint(err), "wsireader: unknown format") {
			t.Errorf("%s: err = %v, want ErrUnknownFormat, matching ErrUnsupportedFormat", name, err)
		}
	}
	// A refusal is ErrUnsupportedFormat but not ErrUnknownFormat.
	refusal := fmt.Errorf("mrxs: fluorescence: %w", wsireader.ErrUnsupportedFormat)
	if errors.Is(refusal, wsireader.ErrUnknownFormat) || errors.Is(wsireader.ErrUnsupportedFormat, wsireader.ErrUnknownFormat) {
		t.Error("ErrUnsupportedFormat matches ErrUnknownFormat")
	}
	if format.ErrUnknownFormat != wsireader.ErrUnknownFormat {
		t.Error("format.ErrUnknownFormat is not wsireader.ErrUnknownFormat")
	}
}

// OpenFile's errors say each piece once: the path, then the reason, with one
// "wsireader:" (WSILabs/wsitools#142 showed "wsireader: <path>: wsireader:
// unknown format", and a missing file's path twice).
func TestOpenFileErrorText(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(path, []byte("not a whole-slide image"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, b := range []wsireader.Backing{wsireader.BackingAuto, wsireader.BackingPread, wsireader.BackingMmap} {
		_, err := wsireader.OpenFile(path, wsireader.WithBacking(b))
		if want := path + ": wsireader: unknown format"; err == nil || err.Error() != want {
			t.Errorf("backing %v, not a slide: err = %q, want %q", b, err, want)
		}
		missing := filepath.Join(dir, "missing.svs")
		_, err = wsireader.OpenFile(missing, wsireader.WithBacking(b))
		if !errors.Is(err, os.ErrNotExist) || strings.Count(err.Error(), missing) != 1 ||
			strings.Count(err.Error(), "wsireader:") != 1 {
			t.Errorf("backing %v, missing file: err = %q, want the path and \"wsireader:\" once each, matching os.ErrNotExist", b, err)
		}
	}
}
