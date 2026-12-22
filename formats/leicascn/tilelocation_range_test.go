package leicascn

import (
	"bytes"
	"io"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// A tile's location is checked as Tile checks its bytes: unchecked, a
// stored offset of 2⁶³ or more was reported as a negative offset, and a
// range past the end of the file as a location although Tile refuses it.
func TestTileLocationRange(t *testing.T) {
	file := make([]byte, 64)
	for i := range file {
		file[i] = byte(i)
	}
	tile := wsireader.Size{W: 4, H: 4}
	region := &tiledRegion{
		tileSize:  tile,
		grid:      wsireader.Size{W: 4, H: 1},
		pixelSize: wsireader.Size{W: 16, H: 4},
		perChannel: []channelData{{
			offsets: []uint64{8, 1 << 63, 56, 1 << 63},
			counts:  []uint64{16, 16, 16, 1<<63 + 16},
		}},
		reader:   bytes.NewReader(file),
		fileSize: int64(len(file)),
	}
	l := &compositeLevel{
		tileSize:     tile,
		grid:         wsireader.Size{W: 4, H: 1},
		sizeC:        1,
		regions:      []*tiledRegion{region},
		regionBounds: []regionBound{{PixelSizeX: 16, PixelSizeY: 4}},
		blanks:       &blankTiles{},
	}
	for x, want := range []error{nil, io.ErrUnexpectedEOF, io.ErrUnexpectedEOF, io.ErrUnexpectedEOF} {
		testutil.CheckRawReads(t, l, x, 0, want)
		testutil.CheckLocation(t, l, l.tileLocation, file, x, 0, want)
	}
}
