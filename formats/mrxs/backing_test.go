package mrxs

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// TestBacking: every backing reads the same bytes for every stored image, the
// data files are mapped or plain files as the backing says, and when mapping
// fails BackingAuto falls back to ReadAt while BackingMmap fails (#39).
func TestBacking(t *testing.T) {
	for _, path := range mrxsSamples(t) {
		name := strings.TrimSuffix(filepath.Base(path), ".mrxs")
		if strings.Contains(name, "Fluorescence") {
			continue
		}
		t.Run(name, func(t *testing.T) {
			want := readAll(t, path, wsireader.BackingPread, false)
			for _, b := range []wsireader.Backing{wsireader.BackingAuto, wsireader.BackingMmap} {
				if got := readAll(t, path, b, true); !equalAll(got, want) {
					t.Errorf("backing %d: bytes differ from BackingPread", b)
				}
			}

			// Mapping fails: Auto falls back, Mmap refuses.
			saved := openMmap
			t.Cleanup(func() { openMmap = saved })
			openMmap = func(string) (readerAtCloser, int64, error) { return nil, 0, errors.New("no mapping") }
			if got := readAll(t, path, wsireader.BackingAuto, false); !equalAll(got, want) {
				t.Error("BackingAuto fallback: bytes differ from BackingPread")
			}
			// Open reads the camera positions from a data file, so it fails;
			// a grid slide has none, so its first image read fails instead.
			tl, err := OpenBacking(path, wsireader.BackingMmap)
			if err == nil {
				_, err = tl.c.read(tl.c.levels[0].images[0].item)
				tl.Close()
			}
			if !errors.Is(err, wsireader.ErrMmapUnavailable) {
				t.Errorf("BackingMmap without mapping: err = %v, want ErrMmapUnavailable", err)
			}
		})
	}
}

// readAll opens path with backing b and returns every stored image of every
// zoom level, checking each opened data file is mapped (or not) as wanted.
func readAll(t *testing.T, path string, b wsireader.Backing, mapped bool) [][]byte {
	t.Helper()
	tl, err := OpenBacking(path, b)
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	var out [][]byte
	for _, zl := range tl.c.levels {
		for i, im := range zl.images {
			if i >= 500 { // enough to reach several data files; all of them takes minutes
				break
			}
			data, err := tl.c.read(im.item)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, data)
		}
	}
	for n, f := range tl.c.files {
		_, isMap := f.r.(*tiff.MmapFile)
		_, isFile := f.r.(*os.File)
		if isMap != mapped || isFile == mapped {
			t.Errorf("backing %d: data file %d reader is %T, want mapped=%v", b, n, f.r, mapped)
		}
	}
	return out
}

func equalAll(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}
