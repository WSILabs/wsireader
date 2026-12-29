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
	// JXL is JPEG XL, read from the SizeHeader of a bare codestream or of
	// the codestream in a container's jxlc or jxlp boxes.
	JXL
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
// 2026-12-21); smaller ones are edge tiles. So is every JPEG XL tile of
// the local samples (wsitools' DICOM samples for #155 and a wsitools TIFF:
// 1,161 tiles and images, each also decoded by libjxl at the size its
// header declares; measured 2026-12-25).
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
	case JXL:
		return jxlSize(data)
	}
	return 0, 0, false, nil
}

// jxlSignature starts a JPEG XL codestream; jxlContainer, the signature
// box, starts a JPEG XL container (ISO/IEC 18181-2).
var (
	jxlSignature = []byte{0xFF, 0x0A}
	jxlContainer = []byte{0, 0, 0, 0x0C, 'J', 'X', 'L', ' ', 0x0D, 0x0A, 0x87, 0x0A}
)

// jxlSize reads the image size from a JPEG XL codestream's SizeHeader
// (ISO/IEC 18181-1), which follows its 2-byte signature: a bit choosing the
// small form (sizes in multiples of 8, up to 256), the height, a 3-bit
// aspect ratio, and the width when that ratio is 0. libjxl allocates the
// image at this size before decoding anything. The size is before any
// orientation is applied, so a transposing orientation swaps the decoded
// width and height.
func jxlSize(data []byte) (w, h int, ok bool, err error) {
	cs, err := jxlCodestream(data, 64)
	if err != nil {
		return 0, 0, false, err
	}
	if !bytes.HasPrefix(cs, jxlSignature) {
		return 0, 0, false, fmt.Errorf("no JPEG XL signature")
	}
	r := bitReader{data: cs[len(jxlSignature):]}
	xsize, ysize := readSizeHeader(&r)
	if r.short {
		return 0, 0, false, fmt.Errorf("JPEG XL SizeHeader truncated")
	}
	// At most 2^31 (2 × 2^30, ratio 2:1), which fits an int on 64-bit builds.
	return int(xsize), int(ysize), true, nil
}

// readSizeHeader reads a SizeHeader (also the intrinsic size's form).
func readSizeHeader(r *bitReader) (xsize, ysize uint64) {
	small := r.read(1) == 1
	dim := func() uint64 {
		if small {
			return (r.read(5) + 1) * 8
		}
		// U32(BitsOffset(9, 1), BitsOffset(13, 1), BitsOffset(18, 1),
		// BitsOffset(30, 1)): a 2-bit selector, then that many bits plus 1.
		return r.read([4]int{9, 13, 18, 30}[r.read(2)]) + 1
	}
	ysize = dim()
	if ratio := r.read(3); ratio != 0 {
		return aspectWidth(ratio, ysize), ysize
	}
	return dim(), ysize
}

// aspectWidth is the width a SizeHeader or PreviewHeader's aspect ratio
// (1 to 7) gives a height.
func aspectWidth(ratio, ysize uint64) uint64 {
	num := [8]uint64{0, 1, 12, 4, 3, 16, 5, 2}
	den := [8]uint64{1, 1, 10, 3, 2, 9, 4, 1}
	return ysize * num[ratio] / den[ratio]
}

// jxlCodestream returns the codestream data holds: data itself when it
// isn't a container, else the payload of its jxlc box, or of its jxlp
// boxes joined (each after its 4-byte index). With limit ≥ 0, jxlp
// payloads are joined only up to limit bytes: 64 covers any SizeHeader.
//
// The jxlp boxes must come in index order (0, 1, 2, ..., the last with the
// top bit set), and a jxlc box can't follow them. libjxl 0.12 joins jxlp
// boxes by index when the ftyp minor version is 1, and takes a jxlc after
// an unfinished jxlp as the rest of the codestream, so reading such a
// container in file order would check a different SizeHeader from the one
// libjxl decodes (#155 review: a 64×40 decoy before a 4096×4096
// codestream). No writer is known to produce either, so both are refused.
// The boxes after the last jxlp box aren't read: the codestream is
// complete, and libjxl decodes it without them (TestJPEGDigest in
// decoder/jpegxl: a damaged box after it).
func jxlCodestream(data []byte, limit int) ([]byte, error) {
	if !bytes.HasPrefix(data, jxlContainer) {
		return data, nil
	}
	enough := limit
	if limit < 0 {
		enough = len(data)
	}
	var parts []byte
	next := uint32(0) // the next jxlp index
	for p := data; len(p) >= 8; {
		size, hdr := uint64(binary.BigEndian.Uint32(p)), uint64(8)
		switch size {
		case 0: // the box runs to the end
			size = uint64(len(p))
		case 1: // a 64-bit size follows the type
			if len(p) < 16 {
				return nil, fmt.Errorf("JPEG XL box header truncated")
			}
			size, hdr = binary.BigEndian.Uint64(p[8:]), 16
		}
		if size < hdr {
			return nil, fmt.Errorf("JPEG XL box of %d bytes", size)
		}
		// A box past the end of data is read as far as it goes: the
		// decoder fails on the rest anyway.
		size = min(size, uint64(len(p)))
		payload := p[hdr:size]
		switch string(p[4:8]) {
		case "jxlc":
			if next > 0 {
				return nil, fmt.Errorf("JPEG XL jxlc box after jxlp boxes")
			}
			return payload, nil
		case "jxlp":
			if len(payload) < 4 {
				return nil, fmt.Errorf("JPEG XL jxlp box without its index")
			}
			index := binary.BigEndian.Uint32(payload)
			if index&0x7FFFFFFF != next {
				return nil, fmt.Errorf("JPEG XL jxlp box %d out of order (want %d)", index&0x7FFFFFFF, next)
			}
			next++
			payload = payload[4:]
			parts = append(parts, payload[:min(len(payload), enough-len(parts))]...)
			if len(parts) >= enough || index>>31 == 1 {
				return parts, nil
			}
		}
		p = p[size:]
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("JPEG XL container without a codestream box")
	}
	return parts, nil
}

// bitReader reads a JPEG XL bit stream: each byte's bits from the least
// significant, and a value's bits from its least significant. Reading past
// the end gives zeros and sets short.
type bitReader struct {
	data  []byte
	pos   int // bits read
	short bool
}

func (r *bitReader) read(n int) uint64 {
	var v uint64
	for i := 0; i < n; i++ {
		byteAt := r.pos >> 3
		if byteAt >= len(r.data) {
			r.short = true
			return v
		}
		v |= uint64(r.data[byteAt]>>(r.pos&7)&1) << i
		r.pos++
	}
	return v
}

// peek returns the next n bits (n ≤ 56) as read(n) would, without reading
// them; bits past the end are zeros. With consume, it lets a prefix code
// look at more bits than its code uses, as libjxl's BitReader.PeekBits.
func (r *bitReader) peek(n int) uint64 {
	i := r.pos >> 3
	var w uint64
	if i+8 <= len(r.data) {
		w = binary.LittleEndian.Uint64(r.data[i:])
	} else {
		for k := 0; i+k < len(r.data); k++ {
			w |= uint64(r.data[i+k]) << (8 * k)
		}
	}
	return w >> (r.pos & 7) & (1<<n - 1)
}

// consume reads n bits: what read(n) would read, peeked before.
func (r *bitReader) consume(n int) {
	r.pos += n
	if r.pos > 8*len(r.data) {
		r.pos, r.short = 8*len(r.data), true
	}
}
