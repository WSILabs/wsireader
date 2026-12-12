package mrxs

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
)

// cameraPos is one camera position: where the camera's photo was placed, in
// the slide's base-level pixels (it may be negative). scanned reports the
// flag byte: whether the slide has images for this position (from
// CURRENT_SLIDE_VERSION 1.9 on; always false in older slides).
type cameraPos struct {
	x, y    int
	scanned bool
}

// positionEntrySize is the size of one camera position entry: a flag byte,
// then x and y as little-endian int32.
const positionEntrySize = 9

// maxPositionBytes bounds an inflated position buffer (16 M camera
// positions), so a corrupt or hostile stream can't exhaust memory.
const maxPositionBytes = 16 << 20 * positionEntrySize

// decodePositions decodes a camera position buffer holding want entries
// (the camera grid's size). compressed is true for the compressed form
// (StitchingIntensityLayer, CURRENT_SLIDE_VERSION >= 2.2): a zlib stream
// (RFC 1950, header 78 9c in the sample), whose Adler-32 checksum is checked.
func decodePositions(b []byte, compressed bool, want int) ([]cameraPos, error) {
	if compressed {
		zr, err := zlib.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("mrxs: camera positions: %w", err)
		}
		d, err := io.ReadAll(io.LimitReader(zr, maxPositionBytes+1))
		if err != nil {
			return nil, fmt.Errorf("mrxs: camera positions: inflate: %w", err)
		}
		if len(d) > maxPositionBytes {
			return nil, fmt.Errorf("mrxs: camera positions: inflated data larger than %d bytes", maxPositionBytes)
		}
		b = d
	}
	if len(b)%positionEntrySize != 0 {
		return nil, fmt.Errorf("mrxs: camera positions: %d bytes isn't a whole number of %d-byte entries", len(b), positionEntrySize)
	}
	n := len(b) / positionEntrySize
	if n != want {
		return nil, fmt.Errorf("mrxs: camera positions: %d entries for a %d-position camera grid", n, want)
	}
	out := make([]cameraPos, n)
	for i := range out {
		e := b[i*positionEntrySize:]
		out[i] = cameraPos{
			scanned: e[0] != 0,
			x:       int(int32(binary.LittleEndian.Uint32(e[1:]))),
			y:       int(int32(binary.LittleEndian.Uint32(e[5:]))),
		}
	}
	return out, nil
}
