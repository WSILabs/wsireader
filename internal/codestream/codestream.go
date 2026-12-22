// Package codestream reads the image size an image codestream's header
// declares, and checks it against the size a file declares outside the
// codestream. A decoder allocates the size the header declares before it
// decodes anything, so a small codestream claiming a huge image would make
// a small file allocate without bound: JPEG allows 65535×65535 (13 GB).
// Associated images (internal/assocdecode, #137) and level tiles (the
// wsireader core) are checked through here.
package codestream

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image/png"

	"github.com/wsilabs/wsireader/internal/jpeg"
)

// Codec names a codestream family whose header Size reads.
type Codec int

const (
	// Unknown is a codec whose header Size doesn't read.
	Unknown Codec = iota
	// JPEG is read from its first SOF of any kind.
	JPEG
	// PNG is read from IHDR.
	PNG
	// J2K is JPEG 2000 or HTJ2K, read from SIZ, raw or in a JP2 box.
	J2K
)

// Fits reports whether a codestream of w×h fits an image declared as
// declW×declH: each side at most twice the declared one, or the declared
// one plus 1024, whichever is larger. A codestream may be padded past its
// image: Leica SCN stores a 101×291 overview in a 512×512 tile (the only
// mismatch among the 92 JPEG and PNG associated images of the local
// samples, measured 2026-12-21).
func Fits(w, h, declW, declH int) bool {
	limit := func(d int) int {
		d = max(d, 0)
		return max(2*d, d+1024)
	}
	return w <= limit(declW) && h <= limit(declH)
}

// FitsTile reports whether a codestream of w×h fits a tile of tileW×tileH:
// each side at most twice the tile's, so a decode allocates at most four
// times the tile. Tiles get no Fits-style +1024: a level of 32×40 tiles
// would allow 1056×1064 each, and a region read decodes many. Every tile
// header of the local samples is at most its level's tile size (695
// levels, 13 formats, JPEG, JPEG 2000, HTJ2K and PNG; measured
// 2026-12-21); smaller ones are edge tiles.
func FitsTile(w, h, tileW, tileH int) bool {
	return w <= 2*max(tileW, 0) && h <= 2*max(tileH, 0)
}

// Size reads the image size a codestream's header declares; ok is false for
// Unknown. An error means the header can't be read, which the decoder would
// fail on too.
func Size(c Codec, data []byte) (w, h int, ok bool, err error) {
	switch c {
	case JPEG:
		for seg, err := range jpeg.Scan(bytes.NewReader(data)) {
			if err != nil {
				return 0, 0, false, err
			}
			switch m := seg.Marker; {
			case m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC:
				sof, err := jpeg.ParseSOF(seg.Payload)
				if err != nil {
					return 0, 0, false, err
				}
				return int(sof.Width), int(sof.Height), true, nil
			case m == jpeg.SOS:
				return 0, 0, false, fmt.Errorf("no SOF before SOS")
			}
		}
		return 0, 0, false, fmt.Errorf("no SOF")
	case PNG:
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return 0, 0, false, err
		}
		return cfg.Width, cfg.Height, true, nil
	case J2K:
		// SOC then SIZ: Lsiz, Rsiz, Xsiz, Ysiz, XOsiz, YOsiz (PS15444-1
		// A.5.1), whether the codestream stands alone or sits in a JP2 box.
		i := bytes.Index(data, []byte{0xFF, 0x4F, 0xFF, 0x51})
		if i < 0 || len(data) < i+4+2+2+16 {
			return 0, 0, false, fmt.Errorf("no SIZ marker")
		}
		p := data[i+8:]
		be := binary.BigEndian
		xs, ys, xo, yo := int64(be.Uint32(p)), int64(be.Uint32(p[4:])), int64(be.Uint32(p[8:])), int64(be.Uint32(p[12:]))
		if xo > xs || yo > ys {
			return 0, 0, false, fmt.Errorf("SIZ offset (%d, %d) past the size (%d, %d)", xo, yo, xs, ys)
		}
		return int(xs - xo), int(ys - yo), true, nil
	}
	return 0, 0, false, nil
}
