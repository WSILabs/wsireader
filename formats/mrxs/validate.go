package mrxs

import (
	"fmt"

	"github.com/wsilabs/wsireader"
)

// Validate reports index entries that can't be read: a data file that is
// missing or belongs to another slide (non-conformant-format), or an image
// past the end of its data file (offsets-out-of-bounds). Implements
// wsireader.Validator; pixel placement isn't checked here.
func (t *Tiler) Validate(p *wsireader.ValidationProbe) {
	check := func(level int, it indexItem, what string) {
		f, err := t.c.file(it.file)
		if err != nil {
			p.Flag(wsireader.CheckNonConformantFormat, 0, level, fmt.Sprintf("%s: %v", what, err))
			return
		}
		if int64(it.offset) < dataHeaderSize {
			p.Flag(wsireader.CheckOffsetsOutOfBounds, 0, level, fmt.Sprintf("%s starts at byte %d, inside the header of %s", what, it.offset, f.path))
		} else if end := int64(it.offset) + int64(it.length); end > f.size {
			p.Flag(wsireader.CheckOffsetsOutOfBounds, 0, level,
				fmt.Sprintf("%s ends at byte %d of %s, which has %d", what, end, f.path, f.size))
		}
	}
	for n, lv := range t.c.levels {
		for _, im := range lv.images {
			check(n, im.item, fmt.Sprintf("level %d image (%d,%d)", n, im.x, im.y))
		}
	}
	for _, a := range t.c.associated {
		check(-1, a.item, string(a.typ))
	}
	if t.md.MPP.IsZero() {
		p.Flag(wsireader.CheckMissingMetadata, 0, -1, "no MICROMETER_PER_PIXEL_X/Y at level 0")
	}
}
