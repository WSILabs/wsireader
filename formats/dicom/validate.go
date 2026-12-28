package dicom

import (
	"fmt"
	"strings"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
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
//     doesn't fit in its frame (CheckNonConformantFormat, at pyramid and
//     level -1). The reader takes the frame's size; readers that trust the
//     Total Pixel Matrix report the wrong one (#87);
//   - an instance whose Extended Depth of Field (0048,0012) is YES without
//     Number of Focal Planes (0048,0013) or Distance Between Focal Planes
//     (0048,0014), which PS3.3 C.8.12.4 then requires (CheckMissingMetadata,
//     a Warning, at its pyramid and level; at -1 and -1 for a label,
//     overview or thumbnail). The slide reads the same; when a level lacks
//     one, the matching Pyramid field (EDFFocalPlanes or
//     EDFFocalPlaneSpacingMicrons) is 0 (#96). Instances at one pyramid and
//     level, or several associated ones, roll up into one finding naming
//     the first;
//   - an instance whose Photometric Interpretation (0028,0004) is XYB, which
//     the Whole Slide Microscopy list (PS3.3 C.8.12.4.1.5) doesn't have yet
//     and CP 2693, in progress, would add (CheckProvisionalValue, a Warning,
//     located and rolled up as above). JPEG XL decoders ignore the label
//     (PS3.5 8.2.15), so the slide reads the same (#189).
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
		ai, ok := a.(*associatedImage)
		if !ok {
			continue
		}
		if ai.mismatch != "" {
			p.Flag(wsireader.CheckNonConformantFormat, -1, -1, ai.mismatch)
		}
		if ai.edfMissing != "" {
			p.Flag(wsireader.CheckMissingMetadata, -1, -1, ai.edfMissing)
		}
		if ai.provisional != "" {
			p.Flag(wsireader.CheckProvisionalValue, -1, -1, ai.provisional)
		}
	}
	for _, f := range t.edfFindings() {
		p.Flag(wsireader.CheckMissingMetadata, f.pyr, f.level, f.msg)
	}
	for _, f := range t.instanceFindings(provisionalPhotometric) {
		p.Flag(wsireader.CheckProvisionalValue, f.pyr, f.level, f.msg)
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

// levelWhere names level `level` of image id plane in a message: with the
// pyramid when the series has several (EDF and Z-stack), and a channel
// plane when its pyramid has several. A Z-stack's focal planes share the
// level's instances, so no focal plane is named. It returns the plane's
// pyramid too.
func (t *Tiler) levelWhere(plane, level int) (string, int) {
	pyr, q := t.pyramidOf(plane)
	where := fmt.Sprintf("level %d", level)
	if pp := t.pyrs[pyr]; len(pp.Planes) > 1 && len(pp.FocalPlanes) <= 1 {
		where = fmt.Sprintf("plane %d %s", q, where)
	}
	if len(t.pyrs) > 1 {
		where = fmt.Sprintf("pyramid %d %s", pyr, where)
	}
	return where, pyr
}

// validateLevel checks one level's frame indexes (levelWhere names it); a
// Z-stack's focal planes share the level's frames, so they are checked
// once, for the whole pyramid.
func (t *Tiler) validateLevel(p *wsireader.ValidationProbe, plane, level int, e *levelEngine) {
	where, pyr := t.levelWhere(plane, level)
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

// edfFinding is a level instance that says it is an extended-depth-of-field
// image but not how it was made (missingEDF).
type edfFinding struct {
	pyr, level int
	msg        string
}

// edfFindings lists the series' level instances, concatenation parts
// included and each once, for which missingEDF reports something.
func (t *Tiler) edfFindings() []edfFinding { return t.instanceFindings(missingEDF) }

// instanceFindings applies check to each level instance once, concatenation
// parts included, and locates what it reports at the instance's pyramid and
// level (levelWhere names them in the message).
func (t *Tiler) instanceFindings(check func(idicom.Instance) string) []edfFinding {
	var out []edfFinding
	seen := map[string]bool{}
	for plane, engines := range t.planes {
		for level, e := range engines {
			parts := e.info.parts
			if len(parts) == 0 {
				parts = []idicom.Instance{e.info.inst}
			}
			for _, in := range parts {
				if seen[in.Path] {
					continue
				}
				seen[in.Path] = true
				m := check(in)
				if m == "" {
					continue
				}
				where, pyr := t.levelWhere(plane, level)
				out = append(out, edfFinding{pyr, level, fmt.Sprintf("%s (%s): %s", where, in.Path, m)})
			}
		}
	}
	return out
}

// provisionalPhotometric describes an instance whose Photometric
// Interpretation is a value the Whole Slide Microscopy list (PS3.3
// C.8.12.4.1.5: MONOCHROME2, RGB, YBR_FULL_422, YBR_ICT, YBR_RCT) doesn't
// have yet but a change in progress would add; "" otherwise. Today that is
// XYB, which PS3.5 Table 8.2.15-1 allows for JPEG XL and CP 2693 (in Work,
// December 2026) would add to the list. Other values outside the list aren't
// checked (#189).
func provisionalPhotometric(in idicom.Instance) string {
	if strings.TrimSpace(in.Photometric) != "XYB" {
		return ""
	}
	return "Photometric Interpretation XYB isn't in the Whole Slide Microscopy list yet (PS3.3 C.8.12.4.1.5); CP 2693, in progress, would add it. JPEG XL decoders ignore the label, so the frames read the same."
}

// missingEDF describes what an instance whose Extended Depth of Field
// (0048,0012) is YES lacks of Number of Focal Planes (0048,0013) and
// Distance Between Focal Planes (0048,0014), which PS3.3 C.8.12.4 then
// requires (Type 1C: present, with a value). "" when it lacks neither, or
// isn't EDF. Only presence is checked: the standard gives no range for
// either value.
func missingEDF(in idicom.Instance) string {
	if !in.ExtendedDepthOfField {
		return ""
	}
	var missing []string
	if !in.HasEDFFocalPlanes {
		missing = append(missing, "Number of Focal Planes (0048,0013)")
	}
	if !in.HasEDFFocalPlaneDistance {
		missing = append(missing, "Distance Between Focal Planes (0048,0014)")
	}
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("Extended Depth of Field (0048,0012) is YES without %s, which PS3.3 C.8.12.4 then requires (Type 1C)",
		strings.Join(missing, " or "))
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
