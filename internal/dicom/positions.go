package dicom

import (
	"encoding/binary"
	"fmt"
	"io"
)

// Tags read by readFramePositions.
const (
	tagItem          = 0xFFFEE000
	tagItemDelim     = 0xFFFEE00D
	tagSeqDelim      = 0xFFFEE0DD
	tagPlanePosSlide = 0x0048021A // Plane Position (Slide) Sequence
	tagColumnPos     = 0x0048021E // Column Position In Total Image Pixel Matrix (SL)
	tagRowPos        = 0x0048021F // Row Position In Total Image Pixel Matrix (SL)
)

// readFramePositions reads one FramePos per item of the Per-Frame Functional
// Groups Sequence (5200,9230) that h locates: each item's first Plane
// Position (Slide) item's Column/Row Position, or a zero FramePos when the
// item has none. That is what the dataset parser's tree gave
// (parseFramePositions), without building a generic element for every
// nested attribute of every frame: on an 8,004-frame Leica GT450 level that
// cost ~280 ms, this ~ms (#27).
func readFramePositions(r io.ReaderAt, size int64, h headerLayout) ([]FramePos, error) {
	span := h.perFrame
	if span.start == 0 {
		return nil, nil
	}
	c := &cursor{r: r, size: size, off: span.valueStart, inPerFrame: true}
	defined := span.el.length != UndefinedLength
	var out []FramePos
	for {
		if defined && c.off >= span.end {
			return out, nil
		}
		it, err := c.header(true)
		if err != nil {
			return nil, err
		}
		if it.tag == tagSeqDelim {
			return out, nil
		}
		if it.tag != tagItem {
			return nil, fmt.Errorf("dicom: per-frame functional groups: expected an item at %d, got (%04X,%04X)", c.off-8, it.tag>>16, it.tag&0xFFFF)
		}
		var pos FramePos
		err = c.walkItem(it, h.implicit, func(el element) (bool, error) {
			if el.tag != tagPlanePosSlide {
				return false, nil
			}
			p, err := c.firstItemPosition(el, h.implicit)
			pos = p
			return err == nil, err
		})
		if err != nil {
			return nil, fmt.Errorf("dicom: per-frame functional groups item %d: %w", len(out), err)
		}
		out = append(out, pos)
	}
}

// walkItem walks the elements of the item whose header it was just read,
// calling visit for each element with the cursor on its value. When visit
// returns true it has consumed the value; otherwise walkItem skips it. The
// cursor ends after the item.
func (c *cursor) walkItem(it element, implicit bool, visit func(element) (bool, error)) error {
	end := int64(-1) // undefined length: ends at an Item Delimitation Item
	if it.length != UndefinedLength {
		end = c.off + int64(it.length)
		if end > c.size {
			return fmt.Errorf("item length %d at %d overruns file: %w", it.length, c.off, io.ErrUnexpectedEOF)
		}
	}
	for {
		if end >= 0 && c.off >= end {
			c.off = end
			return nil
		}
		if end < 0 {
			b, err := c.read(4)
			if err != nil {
				return err
			}
			if uint32(binary.LittleEndian.Uint16(b))<<16|uint32(binary.LittleEndian.Uint16(b[2:])) == tagItemDelim {
				c.off += 8
				return nil
			}
		}
		el, err := c.header(implicit)
		if err != nil {
			return err
		}
		start := c.off
		done, err := visit(el)
		if err != nil {
			return err
		}
		if done {
			// The visitor read inside the value; skip the whole value from its
			// start so the walk resumes after it.
			c.off = start
		}
		if err := c.skipValue(el, implicit, 0); err != nil {
			return err
		}
	}
}

// firstItemPosition reads Column/Row Position from the first item of the
// Plane Position (Slide) Sequence el, whose value the cursor sits on. It may
// leave the cursor anywhere inside the value (walkItem rewinds and skips).
func (c *cursor) firstItemPosition(el element, implicit bool) (FramePos, error) {
	var pos FramePos
	if el.length == 0 {
		return pos, nil
	}
	it, err := c.header(true)
	if err != nil {
		return pos, err
	}
	if it.tag != tagItem {
		return pos, nil // an empty sequence: no position
	}
	err = c.walkItem(it, implicit, func(e element) (bool, error) {
		if (e.tag != tagColumnPos && e.tag != tagRowPos) || e.length != 4 {
			return false, nil
		}
		b, err := c.read(4)
		if err != nil {
			return false, err
		}
		v := int(int32(binary.LittleEndian.Uint32(b)))
		if e.tag == tagColumnPos {
			pos.Col = v
		} else {
			pos.Row = v
		}
		return false, nil // walkItem skips the 4 bytes
	})
	return pos, err
}
