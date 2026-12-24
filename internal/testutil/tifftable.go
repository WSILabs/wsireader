package testutil

import (
	"encoding/binary"
	"fmt"
)

// TileTable is one TIFF directory's TileOffsets and TileByteCounts as
// stored in a file's bytes, so a test can rewrite an entry in place.
type TileTable struct {
	order   binary.ByteOrder
	offsets tableArray
	counts  tableArray
}

// tableArray is where one tag's values sit in the file and how wide each
// is.
type tableArray struct {
	at, n, size int
}

// Len is the number of tiles in the table.
func (t TileTable) Len() int { return t.offsets.n }

// Offset returns tile i's offset as stored in file.
func (t TileTable) Offset(file []byte, i int) uint64 { return t.offsets.get(file, t.order, i) }

// Set rewrites tile i's offset and byte count in file.
func (t TileTable) Set(file []byte, i int, offset, count uint64) {
	t.offsets.put(file, t.order, i, offset)
	t.counts.put(file, t.order, i, count)
}

func (a tableArray) get(file []byte, order binary.ByteOrder, i int) uint64 {
	p := file[a.at+i*a.size:]
	switch a.size {
	case 2:
		return uint64(order.Uint16(p))
	case 4:
		return uint64(order.Uint32(p))
	}
	return order.Uint64(p)
}

func (a tableArray) put(file []byte, order binary.ByteOrder, i int, v uint64) {
	p := file[a.at+i*a.size:]
	switch a.size {
	case 2:
		order.PutUint16(p, uint16(v))
	case 4:
		order.PutUint32(p, uint32(v))
	default:
		order.PutUint64(p, v)
	}
}

// TileTables lists the tile tables of every directory in a TIFF or BigTIFF
// file (either byte order), following the IFD chain and SubIFDs (tag 330).
// It is for building test inputs from well-formed files, not a parser for
// untrusted ones.
func TileTables(file []byte) ([]TileTable, error) {
	if len(file) < 8 {
		return nil, fmt.Errorf("testutil: %d bytes is too short for a TIFF", len(file))
	}
	var order binary.ByteOrder
	switch string(file[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return nil, fmt.Errorf("testutil: not a TIFF")
	}
	w := tiffWalker{file: file, order: order}
	var first uint64
	switch order.Uint16(file[2:]) {
	case 42:
		first = uint64(order.Uint32(file[4:]))
	case 43:
		if len(file) < 16 {
			return nil, fmt.Errorf("testutil: %d bytes is too short for a BigTIFF", len(file))
		}
		w.big = true
		first = order.Uint64(file[8:])
	default:
		return nil, fmt.Errorf("testutil: not a TIFF")
	}
	seen := map[uint64]bool{}
	var out []TileTable
	queue := []uint64{first}
	for len(queue) > 0 {
		off := queue[0]
		queue = queue[1:]
		for off != 0 && !seen[off] {
			seen[off] = true
			tt, subs, next, err := w.ifd(off)
			if err != nil {
				return nil, err
			}
			if tt != nil {
				out = append(out, *tt)
			}
			queue = append(queue, subs...)
			off = next
		}
	}
	return out, nil
}

// FindTile returns the table and index of the tile stored at offset: the
// one TileTables entry whose TileOffsets value is offset.
func FindTile(file []byte, offset uint64) (TileTable, int, error) {
	tables, err := TileTables(file)
	if err != nil {
		return TileTable{}, 0, err
	}
	var found []TileTable
	var at []int
	for _, t := range tables {
		for i := 0; i < t.Len(); i++ {
			if t.Offset(file, i) == offset {
				found, at = append(found, t), append(at, i)
			}
		}
	}
	if len(found) != 1 {
		return TileTable{}, 0, fmt.Errorf("testutil: %d tiles at offset %d, want 1", len(found), offset)
	}
	return found[0], at[0], nil
}

type tiffWalker struct {
	file  []byte
	order binary.ByteOrder
	big   bool
}

// ifd reads the directory at off: its tile table (nil when it has none),
// its SubIFD offsets and the next directory's offset.
func (w tiffWalker) ifd(off uint64) (*TileTable, []uint64, uint64, error) {
	countSize, entrySize, cellSize := 2, 12, 4
	if w.big {
		countSize, entrySize, cellSize = 8, 20, 8
	}
	if off > uint64(len(w.file)-countSize) {
		return nil, nil, 0, fmt.Errorf("testutil: IFD at %d is past the end", off)
	}
	p := int(off)
	var n int
	if w.big {
		n = int(w.order.Uint64(w.file[p:]))
	} else {
		n = int(w.order.Uint16(w.file[p:]))
	}
	p += countSize
	if p+n*entrySize+cellSize > len(w.file) {
		return nil, nil, 0, fmt.Errorf("testutil: IFD at %d runs past the end", off)
	}
	arrays := map[uint16]tableArray{}
	var subs []uint64
	for e := 0; e < n; e++ {
		q := p + e*entrySize
		tag, typ := w.order.Uint16(w.file[q:]), w.order.Uint16(w.file[q+2:])
		var count uint64
		cell := q + 8
		if w.big {
			count, cell = w.order.Uint64(w.file[q+4:]), q+12
		} else {
			count = uint64(w.order.Uint32(w.file[q+4:]))
		}
		size := map[uint16]int{3: 2, 4: 4, 13: 4, 16: 8, 18: 8}[typ]
		if size == 0 || (tag != 324 && tag != 325 && tag != 330) {
			continue
		}
		a := tableArray{at: cell, n: int(count), size: size}
		if count*uint64(size) > uint64(cellSize) {
			if w.big {
				a.at = int(w.order.Uint64(w.file[cell:]))
			} else {
				a.at = int(w.order.Uint32(w.file[cell:]))
			}
		}
		if a.at < 0 || a.at+a.n*a.size > len(w.file) {
			return nil, nil, 0, fmt.Errorf("testutil: tag %d of the IFD at %d runs past the end", tag, off)
		}
		if tag == 330 {
			for i := 0; i < a.n; i++ {
				subs = append(subs, a.get(w.file, w.order, i))
			}
			continue
		}
		arrays[tag] = a
	}
	q := p + n*entrySize
	var next uint64
	if w.big {
		next = w.order.Uint64(w.file[q:])
	} else {
		next = uint64(w.order.Uint32(w.file[q:]))
	}
	offs, ok1 := arrays[324]
	counts, ok2 := arrays[325]
	if !ok1 || !ok2 {
		return nil, subs, next, nil
	}
	if offs.n != counts.n {
		return nil, nil, 0, fmt.Errorf("testutil: IFD at %d has %d tile offsets and %d byte counts", off, offs.n, counts.n)
	}
	return &TileTable{order: w.order, offsets: offs, counts: counts}, subs, next, nil
}
