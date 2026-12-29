package testutil

import (
	"encoding/binary"
	"sort"
)

// TIFFTag is one tag for BuildTiledTIFF: Vals as SHORT (Type 3) or LONG
// (Type 4) values, or Str as ASCII (Type 2) text.
type TIFFTag struct {
	Num, Type uint16
	Vals      []uint32
	Str       string
}

func (t TIFFTag) payload() []byte {
	le := binary.LittleEndian
	switch t.Type {
	case 2:
		return append([]byte(t.Str), 0)
	case 3:
		b := make([]byte, 2*len(t.Vals))
		for i, v := range t.Vals {
			le.PutUint16(b[2*i:], uint16(v))
		}
		return b
	default:
		b := make([]byte, 4*len(t.Vals))
		for i, v := range t.Vals {
			le.PutUint32(b[4*i:], v)
		}
		return b
	}
}

// BuildTiledTIFF writes a classic little-endian TIFF with one directory:
// tags, then TileOffsets and TileByteCounts for tiles, which follow the
// directory's out-of-line values in order.
func BuildTiledTIFF(tags []TIFFTag, tiles [][]byte) []byte {
	le := binary.LittleEndian
	offs, cnts := make([]uint32, len(tiles)), make([]uint32, len(tiles))
	all := append([]TIFFTag(nil), tags...)
	all = append(all, TIFFTag{Num: 324, Type: 4, Vals: offs}, TIFFTag{Num: 325, Type: 4, Vals: cnts})
	sort.Slice(all, func(i, j int) bool { return all[i].Num < all[j].Num })
	const ifdOff = 8
	pos := ifdOff + 2 + 12*len(all) + 4
	at := make([]int, len(all))
	for i, t := range all {
		if n := len(t.payload()); n > 4 {
			at[i] = pos
			pos += n + n%2
		}
	}
	for i, b := range tiles {
		offs[i], cnts[i] = uint32(pos), uint32(len(b))
		pos += len(b)
	}
	out := make([]byte, pos)
	copy(out, []byte{'I', 'I', 42, 0, ifdOff, 0, 0, 0})
	le.PutUint16(out[ifdOff:], uint16(len(all)))
	for i, t := range all {
		e := out[ifdOff+2+12*i:]
		count := len(t.Vals)
		if t.Type == 2 {
			count = len(t.Str) + 1
		}
		le.PutUint16(e, t.Num)
		le.PutUint16(e[2:], t.Type)
		le.PutUint32(e[4:], uint32(count))
		if at[i] != 0 {
			le.PutUint32(e[8:], uint32(at[i]))
			copy(out[at[i]:], t.payload())
		} else {
			copy(e[8:12], t.payload())
		}
	}
	for i, b := range tiles {
		copy(out[offs[i]:], b)
	}
	return out
}
