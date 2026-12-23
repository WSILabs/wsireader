package bif

import (
	"bytes"
	"io"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TileReader checks a tile's byte range as Tile and TileInto do. A stored
// offset of 2⁶³ or more turned negative in io.NewSectionReader, and reading
// the tile panicked (a fuzzed BigTIFF BIF); a range past the end of the
// file streamed short without an error.
func TestTileReaderRange(t *testing.T) {
	file := make([]byte, 64)
	for i := range file {
		file[i] = byte(i)
	}
	l := &levelImpl{
		imageDepth:  1,
		grid:        wsireader.Size{W: 5, H: 1},
		compression: wsireader.CompressionLZW,
		offsets:     []uint64{8, 1 << 63, 56, 1 << 63, 1 << 63},
		counts:      []uint64{16, 16, 16, 1<<63 + 16, 0},
		reader:      bytes.NewReader(file),
		fileSize:    int64(len(file)),
	}
	testutil.CheckRawReads(t, l, 0, 0, nil)
	testutil.CheckRawReads(t, l, 1, 0, io.ErrUnexpectedEOF) // offset 2⁶³
	testutil.CheckRawReads(t, l, 2, 0, io.ErrUnexpectedEOF) // past the end
	// Offset and count both 2⁶³ or more: reading the old stream panicked.
	testutil.CheckRawReads(t, l, 3, 0, io.ErrUnexpectedEOF)
	// No bytes at 2⁶³: nothing is read, so TileInto no longer fails where
	// Tile and TileReader return the tile empty.
	testutil.CheckRawReads(t, l, 4, 0, nil)
	// Each tile's location holds the bytes Tile returns, or fails as Tile
	// does: tiles 1 and 3 were reported at negative offsets, tile 2 past the
	// end of the file.
	for x, want := range []error{nil, io.ErrUnexpectedEOF, io.ErrUnexpectedEOF, io.ErrUnexpectedEOF, nil} {
		testutil.CheckLocation(t, l, l.tileLocation, file, x, 0, want)
	}
}
