package dicom

import (
	"fmt"

	"github.com/wsilabs/wsireader"
)

// Validate checks each level's frames against its instance file. DICOM is
// multi-file, so each level reads its own instance; the Slide-level
// p.Size() is 0 for a DICOM series and MUST NOT be used here. It walks every
// fragment item header of every level (reading 8 bytes per frame), flags a
// walk that fails or overruns the file, and flags offset-table entries that
// fall outside the file.
//
// Sparse DICOM (TILED_SPARSE): absent tile positions have no tileMap entry
// and no frame, so the frames walked are exactly the ones on disk.
//
// Implements [wsireader.Validator]; discovered by the validation engine
// directly via type-assertion on s.r (*Tiler is stored unwrapped in the
// Slide for DICOM, with no fileCloser/mmapCloser wrapper).
func (t *Tiler) Validate(p *wsireader.ValidationProbe) {
	for level, e := range t.levels {
		fi := e.frames
		if _, _, err := fi.walk(); err != nil {
			p.Flag(wsireader.CheckOffsetsOutOfBounds, 0, level,
				fmt.Sprintf("level %d: %v", level, err))
		}
		for i, off := range fi.offsets {
			end := off + 8
			if fi.lengths != nil {
				end += fi.lengths[i]
			}
			if off < fi.first || end < off || end > fi.size {
				p.Flag(wsireader.CheckOffsetsOutOfBounds, 0, level,
					fmt.Sprintf("level %d frame %d offset=%d exceeds instance size %d",
						level, i, off, fi.size))
			}
		}
	}
}
