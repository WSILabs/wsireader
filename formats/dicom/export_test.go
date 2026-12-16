package dicom

import "sort"

// PartTiles returns the tiles of a level whose frames come from part p of
// the level (the parts of a concatenation, in frame order), sorted.
func PartTiles(t *Tiler, level, p int) [][2]int {
	e := t.planes[0][level]
	lo := e.frames.starts[p]
	hi := int(^uint(0) >> 1)
	if p+1 < len(e.frames.starts) {
		hi = e.frames.starts[p+1]
	}
	var out [][2]int
	for k, i := range e.tileMap {
		if i >= lo && i < hi {
			out = append(out, [2]int{k.tx, k.ty})
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a][1] != out[b][1] {
			return out[a][1] < out[b][1]
		}
		return out[a][0] < out[b][0]
	})
	return out
}

// LevelParts returns the number of instances level is stored in.
func LevelParts(t *Tiler, level int) int { return len(t.planes[0][level].frames.parts) }

// HasTile reports whether the level has a frame at (tx, ty).
func HasTile(t *Tiler, level, tx, ty int) bool {
	_, ok := t.planes[0][level].tileMap[tileKey{tx, ty}]
	return ok
}
