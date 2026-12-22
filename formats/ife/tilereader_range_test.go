package ife

import (
	"bytes"
	"io"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// Tile, TileInto and TileReader check a tile's byte range alike. IFE
// offsets are 40-bit, so none turns negative as in the TIFF readers, but a
// tile past the end of the file streamed short from TileReader without an
// error, while Tile failed. Its location was reported too.
func TestTileReaderRange(t *testing.T) {
	file := make([]byte, 64)
	for i := range file {
		file[i] = byte(i)
	}
	for _, r := range []struct {
		name string
		r    io.ReaderAt
	}{{"bytes.Reader", bytes.NewReader(file)}, {"EOF at the end", eofAtEnd{bytes.NewReader(file)}}} {
		t.Run(r.name, func(t *testing.T) {
			tr := &tiler{
				layerExtentsFile: []LayerExtent{{XTiles: 4, YTiles: 1}},
				layerExtentsAPI:  []LayerExtent{{XTiles: 4, YTiles: 1}},
				layerCumulative:  []uint64{0},
				tileOffsets: []TileEntry{
					{Offset: 8, Size: 16}, {Offset: 1 << 39, Size: 16}, {Offset: 56, Size: 16},
					{Offset: 48, Size: 16}, // ends at the end of the file
				},
				r:    r.r,
				size: int64(len(file)),
			}
			tr.levelImpls = []*levelImpl{{tiler: tr}}
			l := tr.levelImpls[0]
			loc := func(x, y int) (int64, int64, error) {
				_, off, n, err := tr.ImageTileLocation(0, 0, x, y)
				return off, n, err
			}
			for x, want := range []error{nil, io.ErrUnexpectedEOF, io.ErrUnexpectedEOF, nil} {
				testutil.CheckRawReads(t, l, x, 0, want)
				testutil.CheckLocation(t, l, loc, file, x, 0, want)
			}
		})
	}
}

// eofAtEnd returns io.EOF with a read that reaches the end of the source,
// as io.ReaderAt allows. Tile and TileInto failed on the last tile then.
type eofAtEnd struct{ *bytes.Reader }

func (r eofAtEnd) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.Reader.ReadAt(p, off)
	if err == nil && off+int64(n) == r.Size() {
		err = io.EOF
	}
	return n, err
}
