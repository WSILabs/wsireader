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

// CheckLocation checks a level's tile location at (x, y), loc being the
// reader's own tileLocation: the n bytes at off of file are the bytes Tile
// returns (levels without a splice prefix) or, when want is non-nil, loc
// fails with an error matching it as Tile does. For stored tiles only: a
// tile wsireader builds has no location.
func CheckLocation(t testing.TB, l RawTiler, loc func(x, y int) (int64, int64, error), file []byte, x, y int, want error) {
	t.Helper()
	tile, tileErr := l.Tile(x, y)
	off, n, err := loc(x, y)
	if want != nil {
		if !errors.Is(err, want) {
			t.Errorf("(%d, %d) location = %d, %d, %v; want %v", x, y, off, n, err, want)
		}
		if !errors.Is(tileErr, want) {
			t.Errorf("(%d, %d) Tile: err = %v, want %v", x, y, tileErr, want)
		}
		return
	}
	if err != nil || tileErr != nil {
		t.Errorf("(%d, %d) location: %v; Tile: %v", x, y, err, tileErr)
		return
	}
	if off < 0 || n < 0 || n > int64(len(file))-off {
		t.Errorf("(%d, %d) location %d, %d lies outside the %d-byte file", x, y, off, n, len(file))
		return
	}
	if !bytes.Equal(file[off:off+n], tile) {
		t.Errorf("(%d, %d) location %d, %d holds %d bytes that aren't the %d Tile returns", x, y, off, n, n, len(tile))
	}
}
