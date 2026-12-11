package dicom

import (
	"io"
	"os"
	"sort"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// Conflict is a SOP Instance UID that several files in a folder carry while
// describing different images (#15). Nothing in the files says which one is
// right, so a series with a conflict doesn't open (ErrDICOMConflict); the
// listing reports it.
type Conflict struct {
	SOPInstanceUID string
	Paths          []string // the files carrying the UID, sorted
}

// dedupeResult is a folder's instances with duplicates removed.
type dedupeResult struct {
	kept       []idicom.Instance     // sorted by path
	duplicates map[string]int        // per SeriesUID: copies dropped
	conflicts  map[string][]Conflict // per SeriesUID
}

// sameImage reports whether two instances with the same SOP Instance UID
// describe the same image: everything that defines the image agrees.
// Transfer syntax, Photometric Interpretation and offset tables are storage,
// not identity: Photometric Interpretation names the color space of the
// encoded data (a JPEG 2000 copy is YBR_FULL where its HTJ2K re-encoding is
// RGB). So a lossless re-encoding of an instance, which DICOM lets keep its
// UID, is the same image.
func sameImage(a, b idicom.Instance) bool {
	return a.SeriesUID == b.SeriesUID &&
		a.TotalCols == b.TotalCols && a.TotalRows == b.TotalRows &&
		a.TileCols == b.TileCols && a.TileRows == b.TileRows &&
		a.NumFrames == b.NumFrames &&
		a.SamplesPerPixel == b.SamplesPerPixel
}

// dedupeInstances keeps one instance per SOP Instance UID (#15). insts must
// be sorted by path. Instances without a SOP Instance UID are all kept.
//
// Copies of the same image (sameImage) are duplicates: one is kept, ranked
// by copyRank, and the rest are counted in duplicates. Files sharing a UID
// but describing different images are a conflict: it is recorded for each
// series involved, and the first file by path of each series is kept so the
// listing still counts the series sensibly (opening it fails).
func dedupeInstances(insts []idicom.Instance) dedupeResult {
	res := dedupeResult{duplicates: map[string]int{}, conflicts: map[string][]Conflict{}}
	groups := map[string][]idicom.Instance{}
	for _, in := range insts {
		if in.SOPInstanceUID != "" {
			groups[in.SOPInstanceUID] = append(groups[in.SOPInstanceUID], in)
		}
	}
	keep := map[string]bool{} // by path
	for _, in := range insts {
		g := groups[in.SOPInstanceUID]
		if in.SOPInstanceUID == "" || len(g) == 1 {
			keep[in.Path] = true
		}
	}
	uids := make([]string, 0, len(groups))
	for uid, g := range groups {
		if len(g) > 1 {
			uids = append(uids, uid)
		}
	}
	sort.Strings(uids)
	for _, uid := range uids {
		g := groups[uid] // in path order
		conflict := false
		for _, in := range g[1:] {
			if !sameImage(g[0], in) {
				conflict = true
				break
			}
		}
		if !conflict {
			best := g[0]
			bestRank := copyRank(best)
			for _, in := range g[1:] {
				if r := copyRank(in); r > bestRank {
					best, bestRank = in, r
				}
			}
			keep[best.Path] = true
			res.duplicates[best.SeriesUID] += len(g) - 1
			continue
		}
		c := Conflict{SOPInstanceUID: uid}
		seen := map[string]bool{}
		for _, in := range g {
			c.Paths = append(c.Paths, in.Path)
			if !seen[in.SeriesUID] {
				seen[in.SeriesUID] = true
				keep[in.Path] = true
			}
		}
		for s := range seen {
			res.conflicts[s] = append(res.conflicts[s], c)
		}
	}
	for _, in := range insts {
		if keep[in.Path] {
			res.kept = append(res.kept, in)
		}
	}
	return res
}

// copyRank orders copies of one image; higher is preferred, ties go to the
// first by path. First a copy this build can decode (a JPEG 2000 copy over
// an HTJ2K one in a nohtj2k build), then one whose offset table the reader
// can use, so its frames are found without a scan. The Lossy Image
// Compression flag (0028,2110) isn't used: it records the image's history
// (set once it was ever lossy-compressed), so copies of one image share it.
func copyRank(in idicom.Instance) int {
	r := 0
	if wsireader.CodecAvailable(compressionForSyntax(in.TransferSyntax)) {
		r += 2
	}
	if hasUsableOffsetTable(in) {
		r++
	}
	return r
}

// hasUsableOffsetTable reports whether the instance's encapsulated Pixel
// Data has an offset table the reader uses (see newFrameIndex). It reads
// the table and two item headers.
func hasUsableOffsetTable(in idicom.Instance) bool {
	f, err := os.Open(in.Path)
	if err != nil {
		return false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	idx, err := newFrameIndex(io.NewSectionReader(f, 0, fi.Size()), fi.Size(), in.PixelData)
	return err == nil && idx.offsets != nil
}
