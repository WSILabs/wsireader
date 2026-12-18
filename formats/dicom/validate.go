package dicom

import (
	"fmt"

	"github.com/wsilabs/wsireader"
)

// Validate checks each level's frames against its instance file. DICOM is
// multi-file, so each level reads its own instance; the Slide-level
// p.Size() is 0 for a DICOM series and MUST NOT be used here. It walks every
// fragment item header of every level (reading 8 bytes per frame) and flags:
//
//   - a walk that fails or overruns the file (CheckOffsetsOutOfBounds);
//   - an offset table the reader ignored because it breaks PS3.5 §A.4, such
//     as the zero-filled Basic Offset Table some writers leave
//     (CheckNonConformantFormat, an Error). The slide still reads correctly,
//     through the walk, but readers that trust the table return the wrong
//     frames;
//   - an offset table the reader ignored only because it couldn't verify it
//     (CheckUnverifiedIndex, a Warning; see tableProblem);
//   - an offset table the reader uses that doesn't match the items
//     (CheckNonConformantFormat; see tableMismatches);
//   - a single-frame label, overview or thumbnail whose Total Pixel Matrix
//     disagrees with its frame (CheckNonConformantFormat, at pyramid and
//     level -1). The reader takes the frame's size; readers that trust the
//     Total Pixel Matrix report the wrong one (#87).
//
// Sparse DICOM (TILED_SPARSE): absent tile positions have no tileMap entry
// and no frame, so the frames walked are exactly the ones on disk.
//
// Implements [wsireader.Validator]; discovered by the validation engine
// directly via type-assertion on s.r (*Tiler is stored unwrapped in the
// Slide for DICOM, with no fileCloser/mmapCloser wrapper).
func (t *Tiler) Validate(p *wsireader.ValidationProbe) {
	for _, n := range t.notLevels {
		p.Flag(wsireader.CheckInconsistentPyramid, n.pyr, -1, n.msg)
	}
	for _, a := range t.associated {
		if ai, ok := a.(*associatedImage); ok && ai.mismatch != "" {
			p.Flag(wsireader.CheckNonConformantFormat, -1, -1, ai.mismatch)
		}
	}
	// A Z-stack's focal planes share their levels' frames: check each
	// level's frames once.
	done := map[*levelFrames]bool{}
	for plane, engines := range t.planes {
		for level, e := range engines {
			if done[e.frames] {
				continue
			}
			done[e.frames] = true
			t.validateLevel(p, plane, level, e)
		}
	}
}

// validateLevel checks one level's frame indexes. Messages name the
// pyramid when the series has several (EDF and Z-stack), and a channel
// plane when its pyramid has several; a Z-stack's focal planes share the
// level's frames, so they are checked once, for the whole pyramid.
func (t *Tiler) validateLevel(p *wsireader.ValidationProbe, plane, level int, e *levelEngine) {
	pyr, q := t.pyramidOf(plane)
	where := fmt.Sprintf("level %d", level)
	if pp := t.pyrs[pyr]; len(pp.Planes) > 1 && len(pp.FocalPlanes) <= 1 {
		where = fmt.Sprintf("plane %d %s", q, where)
	}
	if len(t.pyrs) > 1 {
		where = fmt.Sprintf("pyramid %d %s", pyr, where)
	}
	{
		for pi, fi := range e.frames.parts {
			path := e.info.parts[pi].Path
			if fi.nativeSize > 0 {
				continue // native frames: positions computed, no offset table to check
			}
			if fi.rejected != "" {
				code := wsireader.CheckUnverifiedIndex
				if fi.malformed {
					code = wsireader.CheckNonConformantFormat
				}
				p.Flag(code, pyr, level,
					fmt.Sprintf("%s (%s): %s; frames located by walking the items instead", where, path, fi.rejected))
			}
			bad, err := fi.tableMismatches()
			if err != nil {
				p.Flag(wsireader.CheckOffsetsOutOfBounds, pyr, level,
					fmt.Sprintf("%s (%s): %v", where, path, err))
				continue
			}
			for _, m := range bad {
				p.Flag(wsireader.CheckNonConformantFormat, pyr, level,
					fmt.Sprintf("%s (%s): %s", where, path, m))
			}
		}
	}
}

// pyramidOf returns the pyramid of image id plane and the plane's index in
// it.
func (t *Tiler) pyramidOf(plane int) (pyr, q int) {
	for k, p := range t.pyrs {
		if plane < len(p.Planes) {
			return k, plane
		}
		plane -= len(p.Planes)
	}
	return 0, plane
}

// tableMismatches walks the items and compares them with the offset table
// in use, if any: every entry must be at a fragment item, and an Extended
// Offset Table length must be its item's length (or one less, when the item
// carries the even-length pad byte). It returns one message per bad entry,
// or the walk's error.
func (fi *frameIndex) tableMismatches() ([]string, error) {
	offs, lens, err := fi.walk()
	if err != nil {
		return nil, err
	}
	if fi.offsets == nil {
		return nil, nil
	}
	itemLen := make(map[int64]int64, len(offs))
	for i, o := range offs {
		itemLen[o] = lens[i]
	}
	var out []string
	for i, off := range fi.offsets {
		l, ok := itemLen[off]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s entry %d (offset %d) is not at a fragment item", fi.table, i, off-fi.first))
		case fi.lengths != nil && fi.lengths[i] != l && fi.lengths[i]+1 != l:
			out = append(out, fmt.Sprintf("%s Lengths gives %d bytes for frame %d, but its item holds %d", fi.table, fi.lengths[i], i, l))
		}
	}
	return out, nil
}
