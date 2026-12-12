package mrxs

import (
	"encoding/binary"
	"fmt"
)

// indexItem is one entry of an index record: where a stored image (or a
// non-hierarchical blob) lives in the data files. For hierarchical records,
// image is y*IMAGENUMBER_X + x; non-hierarchical items carry two values
// (usually zero) instead.
type indexItem struct {
	image  int    // hierarchical only
	v0, v1 uint32 // non-hierarchical only
	offset uint32
	length uint32
	file   int // [DATAFILE] FILE_<file>
}

// indexFile is a parsed index: one record per HIER_n_VAL_m and per
// NONHIER_n_VAL_m, in Slidedat.ini order (layer by layer, value by value).
type indexFile struct {
	version string
	hier    [][]indexItem
	nonhier [][]indexItem
}

// maxIndexPages bounds the pages walked per record, so a corrupt or
// malicious next-pointer chain can't loop or run for long.
const maxIndexPages = 1 << 22

// parseIndex parses the index file b. hierRecords and nonhierRecords are the
// total number of HIER and NONHIER values (the sum of each layer's COUNT);
// the root tables hold one record pointer per value.
//
// Layout (OpenSlide's format description, confirmed on four samples): a
// 5-char version, SLIDE_ID, then unaligned little-endian 32-bit values. The
// first two are the offsets of the hierarchical and non-hierarchical root
// tables. Each record pointer leads to a linked list of pages: item count,
// next-page offset (0 ends the list), then the items. Hierarchical items are
// (image index, offset, length, file); non-hierarchical items are (value,
// value, offset, length, file).
func parseIndex(b []byte, slideID string, hierRecords, nonhierRecords int) (*indexFile, error) {
	hdr := 5 + len(slideID)
	if len(b) < hdr+8 {
		return nil, fmt.Errorf("mrxs: index file too short (%d bytes)", len(b))
	}
	if got := string(b[5:hdr]); got != slideID {
		return nil, fmt.Errorf("mrxs: index file is for slide %q, not %q", got, slideID)
	}
	ix := &indexFile{version: string(b[:5])}
	u32 := func(off int) (uint32, error) {
		if off < 0 || off+4 > len(b) {
			return 0, fmt.Errorf("mrxs: index offset %d out of range (%d bytes)", off, len(b))
		}
		return binary.LittleEndian.Uint32(b[off:]), nil
	}
	hierRoot, err := u32(hdr)
	if err != nil {
		return nil, err
	}
	nonhierRoot, err := u32(hdr + 4)
	if err != nil {
		return nil, err
	}

	readRecord := func(root uint32, rec, fields int) ([]indexItem, error) {
		first, err := u32(int(root) + 4*rec)
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", rec, err)
		}
		var items []indexItem
		seen := map[uint32]bool{}
		for p, pages := first, 0; p != 0; pages++ {
			if seen[p] || pages > maxIndexPages {
				return nil, fmt.Errorf("record %d: page list loops", rec)
			}
			seen[p] = true
			n, err := u32(int(p))
			if err != nil {
				return nil, fmt.Errorf("record %d: %w", rec, err)
			}
			next, err := u32(int(p) + 4)
			if err != nil {
				return nil, fmt.Errorf("record %d: %w", rec, err)
			}
			end := int64(p) + 8 + int64(n)*int64(fields)*4
			if end > int64(len(b)) {
				return nil, fmt.Errorf("record %d: page at %d holds %d items past the end of the file", rec, p, n)
			}
			for i := 0; i < int(n); i++ {
				o := int(p) + 8 + i*fields*4
				v := func(k int) uint32 { return binary.LittleEndian.Uint32(b[o+4*k:]) }
				var it indexItem
				if fields == 4 {
					it = indexItem{image: int(int32(v(0))), offset: v(1), length: v(2), file: int(int32(v(3)))}
				} else {
					it = indexItem{v0: v(0), v1: v(1), offset: v(2), length: v(3), file: int(int32(v(4)))}
				}
				items = append(items, it)
			}
			p = next
		}
		return items, nil
	}

	for r := 0; r < hierRecords; r++ {
		items, err := readRecord(hierRoot, r, 4)
		if err != nil {
			return nil, fmt.Errorf("mrxs: index: hierarchical %w", err)
		}
		ix.hier = append(ix.hier, items)
	}
	for r := 0; r < nonhierRecords; r++ {
		items, err := readRecord(nonhierRoot, r, 5)
		if err != nil {
			return nil, fmt.Errorf("mrxs: index: non-hierarchical %w", err)
		}
		ix.nonhier = append(ix.nonhier, items)
	}
	return ix, nil
}
