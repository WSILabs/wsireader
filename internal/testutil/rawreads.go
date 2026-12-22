package testutil

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// RawTiler is a level's raw-tile reads, as the format readers implement
// them.
type RawTiler interface {
	Tile(x, y int) ([]byte, error)
	TileInto(x, y int, dst []byte) (int, error)
	TileReader(x, y int) (io.ReadCloser, error)
}

// CheckRawReads checks that Tile, TileInto and TileReader agree at (x, y):
// TileInto and TileReader serve the bytes Tile returns or, when want is
// non-nil, all three fail with an error matching it (errors.Is).
func CheckRawReads(t testing.TB, l RawTiler, x, y int, want error) {
	t.Helper()
	tile, tileErr := l.Tile(x, y)
	dst := make([]byte, 1<<16)
	n, intoErr := l.TileInto(x, y, dst)
	var streamed []byte
	rc, readerErr := l.TileReader(x, y)
	if readerErr == nil {
		streamed, readerErr = io.ReadAll(rc)
		rc.Close()
	}
	errs := []struct {
		name string
		err  error
	}{{"Tile", tileErr}, {"TileInto", intoErr}, {"TileReader", readerErr}}
	if want != nil {
		for _, e := range errs {
			if !errors.Is(e.err, want) {
				t.Errorf("(%d, %d) %s: err = %v, want %v", x, y, e.name, e.err, want)
			}
		}
		return
	}
	for _, e := range errs {
		if e.err != nil {
			t.Errorf("(%d, %d) %s: %v", x, y, e.name, e.err)
			return
		}
	}
	if !bytes.Equal(dst[:n], tile) {
		t.Errorf("(%d, %d) TileInto wrote %d bytes, not the %d Tile returns", x, y, n, len(tile))
	}
	if !bytes.Equal(streamed, tile) {
		t.Errorf("(%d, %d) TileReader streamed %d bytes, not the %d Tile returns", x, y, len(streamed), len(tile))
	}
}
