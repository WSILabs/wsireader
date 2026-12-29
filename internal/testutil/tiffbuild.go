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
	return BuildTIFF([]TIFFDir{{Tags: tags, Data: tiles}})
}

// TIFFDir is one directory for BuildTIFF: its tags, without the data
// offsets and byte counts, which BuildTIFF adds; its data, tiles (in
// row-major order) or, with Strips set, strips; and the directories its
// SubIFDs tag (330) lists, which BuildTIFF also adds.
type TIFFDir struct {
	Tags    []TIFFTag
	Data    [][]byte
	Strips  bool
	SubIFDs []TIFFDir
}

// BuildTIFF writes a classic little-endian TIFF: the directories dirs in a
// chain, each followed by its out-of-line values and then by its SubIFDs
// (each a directory of its own, with no next directory), then the data of
// every directory in the same order. A single directory without SubIFDs is
// laid out as BuildTiledTIFF lays it out.
func BuildTIFF(dirs []TIFFDir) []byte {
	le := binary.LittleEndian
	type laid struct {
		d          *TIFFDir
		tags       []TIFFTag
		at         []int // out-of-line value offsets, 0 when inline
		off        int   // the directory's offset
		offs, cnts []uint32
		subs       []*laid
		next       *laid // the next directory in the chain, if any
	}
	var order []*laid
	var lay func(d *TIFFDir) *laid
	lay = func(d *TIFFDir) *laid {
		l := &laid{d: d, offs: make([]uint32, len(d.Data)), cnts: make([]uint32, len(d.Data))}
		order = append(order, l)
		for i := range d.SubIFDs {
			l.subs = append(l.subs, lay(&d.SubIFDs[i]))
		}
		return l
	}
	var prev *laid
	for i := range dirs {
		l := lay(&dirs[i])
		if prev != nil {
			prev.next = l
		}
		prev = l
	}

	// Lay out the directories and their values, then the data.
	const firstIFD = 8
	pos := firstIFD
	subVals := map[*laid][]uint32{}
	for _, l := range order {
		offTag, cntTag := uint16(324), uint16(325)
		if l.d.Strips {
			offTag, cntTag = 273, 279
		}
		l.tags = append(append([]TIFFTag(nil), l.d.Tags...),
			TIFFTag{Num: offTag, Type: 4, Vals: l.offs}, TIFFTag{Num: cntTag, Type: 4, Vals: l.cnts})
		if len(l.subs) > 0 {
			subVals[l] = make([]uint32, len(l.subs))
			l.tags = append(l.tags, TIFFTag{Num: 330, Type: 4, Vals: subVals[l]})
		}
		sort.Slice(l.tags, func(i, j int) bool { return l.tags[i].Num < l.tags[j].Num })
		l.off = pos
		pos += 2 + 12*len(l.tags) + 4
		l.at = make([]int, len(l.tags))
		for i, t := range l.tags {
			if n := len(t.payload()); n > 4 {
				l.at[i] = pos
				pos += n + n%2
			}
		}
	}
	for _, l := range order {
		for i, b := range l.d.Data {
			l.offs[i], l.cnts[i] = uint32(pos), uint32(len(b))
			pos += len(b)
		}
		for i, s := range l.subs {
			subVals[l][i] = uint32(s.off)
		}
	}

	out := make([]byte, pos)
	copy(out, []byte{'I', 'I', 42, 0, firstIFD, 0, 0, 0})
	for _, l := range order {
		le.PutUint16(out[l.off:], uint16(len(l.tags)))
		for i, t := range l.tags {
			e := out[l.off+2+12*i:]
			count := len(t.Vals)
			if t.Type == 2 {
				count = len(t.Str) + 1
			}
			le.PutUint16(e, t.Num)
			le.PutUint16(e[2:], t.Type)
			le.PutUint32(e[4:], uint32(count))
			if l.at[i] != 0 {
				le.PutUint32(e[8:], uint32(l.at[i]))
				copy(out[l.at[i]:], t.payload())
			} else {
				copy(e[8:12], t.payload())
			}
		}
		if l.next != nil {
			le.PutUint32(out[l.off+2+12*len(l.tags):], uint32(l.next.off))
		}
		for i, b := range l.d.Data {
			copy(out[l.offs[i]:], b)
		}
	}
	return out
}
