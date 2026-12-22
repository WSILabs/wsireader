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
// error, while Tile failed.
func TestTileReaderRange(t *testing.T) {
	file := make([]byte, 64)
	for i := range file {
		file[i] = byte(i)
	}
	tr := &tiler{
		layerExtentsFile: []LayerExtent{{XTiles: 3, YTiles: 1}},
		layerExtentsAPI:  []LayerExtent{{XTiles: 3, YTiles: 1}},
		layerCumulative:  []uint64{0},
		tileOffsets:      []TileEntry{{Offset: 8, Size: 16}, {Offset: 1 << 39, Size: 16}, {Offset: 56, Size: 16}},
		r:                bytes.NewReader(file),
		size:             int64(len(file)),
	}
	l := &levelImpl{tiler: tr}
	testutil.CheckRawReads(t, l, 0, 0, nil)
	testutil.CheckRawReads(t, l, 1, 0, io.ErrUnexpectedEOF) // far past the end
	testutil.CheckRawReads(t, l, 2, 0, io.ErrUnexpectedEOF) // past the end
}
