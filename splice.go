package wsireader

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/wsilabs/wsireader/internal/jpeg"
)

// ErrBadJPEGSplice is returned by SpliceJPEGTile, UnspliceJPEGTile and
// ReferencedJPEGTables when their input bytes don't conform to the
// expected SOS-bearing JPEG layout.
var ErrBadJPEGSplice = errors.New("wsireader: bad JPEG splice input")

// SpliceJPEGTile reconstitutes a complete JPEG from a level's
// TilePrefix bytes and one tile's TileBodyInto output. Inserts the
// prefix at the on-disk tile's SOS boundary (the same operation
// wsireader does internally during Tile/TileInto).
//
// Returns body verbatim (defensively copied) if prefix is empty / nil
// — degenerate case for levels without splice (e.g., non-JPEG
// compressions, NDPI stripped levels, IFE).
//
// Returns ErrBadJPEGSplice if body is empty or doesn't contain an
// SOS marker (0xFF 0xDA per JPEG spec).
//
// Algorithm (documented for non-Go consumers reimplementing
// client-side):
//
//  1. If prefix is empty: return body verbatim.
//  2. Find offset of the first 0xFF 0xDA byte sequence in body
//     ("Start of Scan" marker).
//  3. Output = body[0:sosIdx] + prefix + body[sosIdx:]
//
// Added in v0.13 alongside Level.TilePrefix and Level.TileBodyInto.
// UnspliceJPEGTile undoes it.
func SpliceJPEGTile(prefix, body []byte) ([]byte, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("%w: body is empty", ErrBadJPEGSplice)
	}
	if len(prefix) == 0 {
		out := make([]byte, len(body))
		copy(out, body)
		return out, nil
	}
	sosIdx := bytes.Index(body, []byte{0xFF, 0xDA})
	if sosIdx < 0 {
		return nil, fmt.Errorf("%w: SOS marker (0xFF 0xDA) not found in body", ErrBadJPEGSplice)
	}
	out := make([]byte, len(body)+len(prefix))
	copy(out[0:sosIdx], body[0:sosIdx])
	copy(out[sosIdx:sosIdx+len(prefix)], prefix)
	copy(out[sosIdx+len(prefix):], body[sosIdx:])
	return out, nil
}

// UnspliceJPEGTile undoes SpliceJPEGTile (#156): it takes prefix back out
// of a JPEG that SpliceJPEGTile(prefix, body) made and returns body, byte
// for byte. A JPEG restored from an archive (JPEG XL with JPEG
// reconstruction data, say) can then be stored again beside its level's
// JPEGTables.
//
// prefix is the one spliced in: the level's TilePrefix, or
// ReferencedJPEGTables of it. Returns ErrBadJPEGSplice unless prefix sits
// right before an SOS marker, ahead of any other FF DA bytes, so that
// splicing the result again gives jpeg back exactly. Returns jpeg
// verbatim (copied) if prefix is empty.
//
// Also returns ErrBadJPEGSplice when two bodies splice to jpeg, since
// which one was spliced can't be told. That needs a prefix starting with
// a DA byte, spliced in after an FF: prefix DA turns both DA FF FF DA and
// FF DA FF DA into DA FF DA FF DA. A prefix of marker segments, such as a
// TilePrefix or ReferencedJPEGTables of one, starts with FF, so every body
// it splices into comes back.
//
// Algorithm: find the first s, at most the offset of jpeg's first FF DA,
// where jpeg[s:] starts with prefix followed by FF DA; then body =
// jpeg[:s] + jpeg[s+len(prefix):], checked by splicing it again. The only
// other offset a body could have been spliced at is the one right after
// the FF of jpeg's first FF DA; if prefix followed by FF DA starts there
// too, jpeg is refused.
func UnspliceJPEGTile(prefix, jpeg []byte) ([]byte, error) {
	if len(jpeg) == 0 {
		return nil, fmt.Errorf("%w: jpeg is empty", ErrBadJPEGSplice)
	}
	if len(prefix) == 0 {
		return bytes.Clone(jpeg), nil
	}
	sos := []byte{0xFF, 0xDA}
	// SpliceJPEGTile put prefix at the body's first FF DA, s, so jpeg[:s]
	// holds no FF DA and prefix follows at s. jpeg's own first FF DA is
	// at s or inside prefix, so s is at most that offset, and one search
	// of the bytes up to there finds it (time linear in len(jpeg)) —
	// unless the body's byte before s is FF and prefix starts with DA:
	// then jpeg's first FF DA is at s-1, and s is right after its FF.
	first := bytes.Index(jpeg, sos)
	if first < 0 {
		return nil, fmt.Errorf("%w: SOS marker (0xFF 0xDA) not found in jpeg", ErrBadJPEGSplice)
	}
	needle := append(append(make([]byte, 0, len(prefix)+2), prefix...), sos...)
	s := bytes.Index(jpeg[:min(len(jpeg), first+len(needle))], needle)
	if s >= 0 && s <= first {
		body := make([]byte, 0, len(jpeg)-len(prefix))
		body = append(append(body, jpeg[:s]...), jpeg[s+len(prefix):]...)
		if again, err := SpliceJPEGTile(prefix, body); err == nil && bytes.Equal(again, jpeg) {
			// A body spliced right after the FF of jpeg's first FF DA
			// would have its own first FF DA there and splice to jpeg too.
			if bytes.HasPrefix(jpeg[first+1:], needle) {
				return nil, fmt.Errorf("%w: two bodies splice to jpeg with this prefix (it starts with DA after an FF)", ErrBadJPEGSplice)
			}
			return body, nil
		}
	}
	return nil, fmt.Errorf("%w: the prefix isn't spliced in before jpeg's first SOS marker", ErrBadJPEGSplice)
}

// ReferencedJPEGTables returns prefix, a level's TilePrefix, keeping only
// the DQT and DHT tables tile's frame and scans use and tile doesn't
// define itself before its frame header (#156); of a table the prefix
// defines twice, only the last. Other segments, such as Aperio's Adobe
// APP14, stay. Splice the result into the tile for a JPEG to recompress as
// JPEG XL with reconstruction data:
//
//	ref, err := wsireader.ReferencedJPEGTables(l.TilePrefix(), body)
//	jpg, err := wsireader.SpliceJPEGTile(ref, body)
//	// ... recompress jpg; record its digest (jpegxl.AddJPEGDigest) ...
//	jpg, err = jpegxl.ReconstructJPEG(jxl, l.TileSize.W, l.TileSize.H)
//	ref, err = wsireader.ReferencedJPEGTables(l.TilePrefix(), jpg)
//	body, err = wsireader.UnspliceJPEGTile(ref, jpg)
//
// libjxl can't keep reconstruction data for a JPEG defining a
// quantization table it doesn't use whose values differ from the used
// one. Philips TIFF, ImageScope SVS and other writers' JPEGTables define
// such a table. On the local samples, a full splice of their tiles
// couldn't be recompressed with reconstruction data, and the referenced
// splice reconstructed byte for byte (1,052 tiles of 263 levels).
//
// tile is a tile body (Level.TileBodyInto) or the JPEG spliced from it.
// The tables are spliced in after the frame header, so both give the same
// result, and a reconstructed JPEG gives back the prefix to take out
// again. That holds when the tile's first FF DA bytes are its SOS marker,
// where SpliceJPEGTile splices, as in every local sample; FF DA inside an
// earlier segment would put the tables inside it. Returns prefix verbatim
// (copied) if it is empty, and ErrBadJPEGSplice if prefix or tile isn't a
// JPEG this can read.
func ReferencedJPEGTables(prefix, tile []byte) ([]byte, error) {
	if len(prefix) == 0 {
		return bytes.Clone(prefix), nil
	}
	ref, err := jpeg.ReferencedTables(prefix, tile)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadJPEGSplice, err)
	}
	return ref, nil
}
