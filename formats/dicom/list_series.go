package dicom

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"sync"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// SeriesInfo summarizes one WSM series discovered under a path.
//
// The series-level attributes (StudyUID through SeriesNumber, and
// Manufacturer / Model / Magnification) come from the series' level-0
// VOLUME instance: the one with the largest TotalPixelMatrixColumns, ties
// broken by path. A series without a VOLUME instance uses its first file by
// path.
type SeriesInfo struct {
	SeriesUID     string
	LevelCount    int    // number of pyramid levels over the series' pyramids: distinct VOLUME sizes, EDF and other instances counted apart (a concatenation's parts and a fluorescence series' optical paths count once; a concatenation missing a part doesn't count when that shows: a gap in frame offsets, fewer parts than its total, or a TILED_FULL frame count short of every tile)
	InstanceCount int    // number of WSM instances in the series (all roles)
	Manufacturer  string // from the level-0 VOLUME instance
	Model         string
	Magnification float64 // ObjectivePower

	StudyUID            string   // 0020,000D Study Instance UID
	FrameOfReferenceUID string   // 0020,0052 Frame of Reference UID
	ContainerIdentifier string   // 0040,0512 Container Identifier (the slide ID)
	SpecimenIdentifiers []string // 0040,0560 > 0040,0551, non-empty, deduplicated; nil if none
	AccessionNumber     string   // 0008,0050
	SeriesDescription   string   // 0008,103E
	// SeriesNumber is 0020,0011; HasSeriesNumber is false when it is
	// absent, empty or not an integer.
	SeriesNumber    int
	HasSeriesNumber bool

	// Roles lists the WSM image types present, in the fixed order VOLUME,
	// LABEL, OVERVIEW, THUMBNAIL.
	Roles []string
	// OpenPath is an absolute path to one of the series' files (its level-0
	// VOLUME file when it has one); OpenSeries(OpenPath) opens this series.
	OpenPath string
	// Dominant reports whether this is the series OpenSeries opens for the
	// folder: the most pyramid levels; on a tie, the first SeriesUID whose
	// JPEG label, overview and thumbnail are intact, else the first
	// SeriesUID (#89). For a single-file path the one entry is always
	// dominant.
	Dominant bool
	// DuplicateCount is the number of files dropped as copies of another
	// file in the series: same SOP Instance UID, same image (#15).
	DuplicateCount int
	// Conflicts lists SOP Instance UIDs carried by files that describe
	// different images. A series with conflicts doesn't open
	// (wsireader.ErrDICOMConflict); nil when there are none.
	Conflicts []Conflict
}

// roleOrder is the fixed order of SeriesInfo.Roles.
var roleOrder = []string{"VOLUME", "LABEL", "OVERVIEW", "THUMBNAIL"}

// seriesRep returns the instance a series' attributes come from: the
// level-0 VOLUME (largest TotalCols, ties → first by path), else the first
// instance by path. insts must be sorted by path and non-empty.
func seriesRep(insts []idicom.Instance) idicom.Instance {
	best := -1
	for i, in := range insts {
		if roleOfInstance(in) != "VOLUME" {
			continue
		}
		if best < 0 || in.TotalCols > insts[best].TotalCols {
			best = i
		}
	}
	if best < 0 {
		best = 0
	}
	return insts[best]
}

// seriesInfosFromInstances groups WSM instances by SeriesUID and summarizes
// each; dominant names the series to flag Dominant. insts must be sorted by
// path (scanWSMInstances does this) so the summary is deterministic.
func seriesInfosFromInstances(insts []idicom.Instance, dominant string) []SeriesInfo {
	groups := groupBySeriesUID(insts)
	out := make([]SeriesInfo, 0, len(groups))
	for _, g := range groups {
		rep := seriesRep(g.insts)
		si := SeriesInfo{
			SeriesUID:           g.uid,
			InstanceCount:       len(g.insts),
			Manufacturer:        rep.Manufacturer,
			Model:               rep.Model,
			Magnification:       rep.ObjectivePower,
			StudyUID:            rep.StudyUID,
			FrameOfReferenceUID: rep.FrameOfReferenceUID,
			ContainerIdentifier: rep.ContainerIdentifier,
			SpecimenIdentifiers: append([]string(nil), rep.SpecimenIdentifiers...),
			AccessionNumber:     rep.AccessionNumber,
			SeriesDescription:   rep.SeriesDescription,
			OpenPath:            rep.Path,
			Dominant:            g.uid == dominant,
		}
		if n, err := strconv.Atoi(rep.SeriesNumber); err == nil {
			si.SeriesNumber, si.HasSeriesNumber = n, true
		}
		if abs, err := filepath.Abs(rep.Path); err == nil {
			si.OpenPath = abs
		}
		present := map[string]bool{}
		for _, in := range g.insts {
			present[roleOfInstance(in)] = true
		}
		si.LevelCount = levelCount(g.insts)
		for _, r := range roleOrder {
			if present[r] {
				si.Roles = append(si.Roles, r)
			}
		}
		out = append(out, si)
	}
	return out
}

// scanWSMInstances parses all valid WSM instances in dir, sorted by path.
// It fast-rejects non-DICOM files with the DICM magic pre-filter and parses
// the survivors with a bounded worker pool. The parse reads only each file's
// header, up to Pixel Data (ParseInstance), so per-file cost is small.
// Instances that fail to parse, aren't WSM, or have no total pixel matrix
// are skipped. OpenSeries and ListWSMSeries both scan through here.
func scanWSMInstances(dir string) []idicom.Instance {
	var candidates []string
	for _, p := range folderFiles(dir) {
		if hasDICMMagic(p) {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}
	jobs := make(chan string)
	var mu sync.Mutex
	var out []idicom.Instance
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				in, err := idicom.ParseInstance(p)
				if err != nil || in.SOPClassUID != idicom.WSMStorageUID ||
					in.TotalCols <= 0 || in.TotalRows <= 0 {
					continue
				}
				mu.Lock()
				out = append(out, in)
				mu.Unlock()
			}
		}()
	}
	for _, p := range candidates {
		jobs <- p
	}
	close(jobs)
	wg.Wait()
	// Workers finish in any order; sort so every consumer sees one order.
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// scanPath resolves path — a folder or one DICOM file — to its folder and
// scans every WSM instance there. For a file, anchorUID is that file's
// SeriesUID; a file that isn't a DICOM WSM instance fails with an error
// wrapping wsireader.ErrUnsupportedFormat. A stat failure is returned as is
// (an *fs.PathError).
func scanPath(path string) (dir, anchorUID string, scan dedupeResult, err error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", "", dedupeResult{}, fmt.Errorf("dicom: stat %s: %w", path, err)
	}
	dir = path
	if !fi.IsDir() {
		dir = filepath.Dir(path)
		if !hasDICMMagic(path) {
			return "", "", dedupeResult{}, notWSM("dicom: %s is not a DICOM file", path)
		}
		in, err := idicom.ParseInstance(path)
		if err != nil {
			return "", "", dedupeResult{}, notWSM("dicom: parse %s: %v", path, err)
		}
		if in.SOPClassUID != idicom.WSMStorageUID {
			return "", "", dedupeResult{}, notWSM("dicom: %s is not a WSM instance (SOP class %s)", path, in.SOPClassUID)
		}
		anchorUID = in.SeriesUID
	}
	return dir, anchorUID, dedupeInstances(scanWSMInstances(dir)), nil
}

// notWSMError is scanPath's failure for a file that isn't a DICOM WSM
// instance. It wraps wsireader.ErrUnsupportedFormat; OpenFile's hook turns
// it into the bare sentinel so the other formats get to try the file.
type notWSMError struct{ msg string }

func (e *notWSMError) Error() string { return e.msg + ": " + wsireader.ErrUnsupportedFormat.Error() }
func (e *notWSMError) Unwrap() error { return wsireader.ErrUnsupportedFormat }

func notWSM(format string, a ...any) error {
	return &notWSMError{msg: fmt.Sprintf(format, a...)}
}

// filterSeries returns the instances of insts whose SeriesUID is uid.
func filterSeries(insts []idicom.Instance, uid string) []idicom.Instance {
	var kept []idicom.Instance
	for _, in := range insts {
		if in.SeriesUID == uid {
			kept = append(kept, in)
		}
	}
	return kept
}

// countSeries returns the number of distinct SeriesUIDs in insts.
func countSeries(insts []idicom.Instance) int {
	seen := map[string]bool{}
	for _, in := range insts {
		seen[in.SeriesUID] = true
	}
	return len(seen)
}

// ListWSMSeries enumerates the WSM series under a path without opening a
// slide. For a directory it returns one SeriesInfo per distinct WSM
// SeriesUID, sorted by SeriesUID, with Dominant set on the series
// OpenSeries(dir) opens. For a single file it returns exactly one entry,
// anchored to that file's SeriesUID (same-series siblings only), flagged
// Dominant. A valid directory with no WSM instances returns an empty slice
// and nil error; a stat error returns an error (an *fs.PathError), and a
// single file that isn't a DICOM WSM instance an error wrapping
// wsireader.ErrUnsupportedFormat.
//
// It scans exactly like OpenSeries (same DICM pre-filter, same WSM filter,
// same dominant rule), and its output is deterministic: the same folder
// always lists the same entries with the same values. It reads headers,
// plus, for a folder whose series tie on levels, the tied series' JPEG
// label, overview and thumbnail frames (#89).
func ListWSMSeries(path string) ([]SeriesInfo, error) {
	_, anchor, scan, err := scanPath(path)
	if err != nil {
		return nil, err
	}
	insts := scan.kept
	var dominant string
	if anchor != "" {
		insts = filterSeries(insts, anchor)
		dominant = anchor
	} else {
		dominant = dominantSeriesUID(insts, fileOpener)
	}
	out := seriesInfosFromInstances(insts, dominant)
	for i := range out {
		out[i].DuplicateCount = scan.duplicates[out[i].SeriesUID]
		out[i].Conflicts = scan.conflicts[out[i].SeriesUID]
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SeriesUID < out[j].SeriesUID })
	return out, nil
}
