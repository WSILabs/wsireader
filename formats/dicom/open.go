package dicom

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wsilabs/wsireader"
)

// IsDICOM reports whether path is openable as a DICOM WSM series: either a
// directory containing at least one file with the DICM magic preamble, or a
// single such file. File names don't matter: DICOM files often have no
// extension (3DHISTECH SlideMaster writes 4_1, 4_2, ...; #28).
func IsDICOM(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	if fi.IsDir() {
		for _, p := range folderFiles(path) {
			if hasDICMMagic(p) {
				return true
			}
		}
		return false
	}
	return hasDICMMagic(path)
}

// openForHook is the entry point called by the root's dicomPathOpenHook.
// It returns the bare wsireader.ErrUnsupportedFormat when the path is not a
// DICOM WSM path (no DICOM file, or a file that isn't a WSM instance), so
// the root's OpenFile can fall through to normal single-file dispatch. Any
// other error, including a refusal that wraps ErrUnsupportedFormat, is a
// series this reader recognizes and can't open, and is returned as is.
func openForHook(path string) (any, error) {
	if !IsDICOM(path) {
		return nil, wsireader.ErrUnsupportedFormat
	}
	t, err := OpenSeries(path)
	if err != nil {
		var nw *notWSMError
		if errors.As(err, &nw) {
			return nil, wsireader.ErrUnsupportedFormat
		}
		return nil, err
	}
	return t, nil
}

// openSeriesForHook is the entry point called by the root's
// dicomSeriesOpenHook (OpenFile with WithDICOMSeriesUID). A missing path
// returns its stat error; any other non-DICOM path an error wrapping
// wsireader.ErrUnsupportedFormat, which OpenFile reports rather than falling
// through.
func openSeriesForHook(path, seriesUID string) (any, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("dicom: stat %s: %w", path, err)
	}
	if !IsDICOM(path) {
		return nil, fmt.Errorf("dicom: %s is not a DICOM file or a folder of them: %w", path, wsireader.ErrUnsupportedFormat)
	}
	return OpenSeriesUID(path, seriesUID)
}

// folderFiles lists the regular files directly in dir, sorted. Callers keep
// those with the DICM magic (hasDICMMagic); names and extensions are not
// checked.
func folderFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// hasDICMMagic reads the 4-byte "DICM" preamble at offset 128 of the file.
func hasDICMMagic(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [132]byte
	if _, err := f.ReadAt(buf[:], 0); err != nil {
		return false
	}
	return string(buf[128:132]) == "DICM"
}

// OpenSeries opens a WSM series given a directory or a single instance path.
// The sibling-scan contract is bounded: same directory only, same SeriesUID
// only, WSM-filtered. When a directory is given, all WSM DICOM files in that
// directory are parsed and the dominant series (most pyramid levels) is
// opened. When a single instance is given, the series is expanded to all
// sibling instances sharing the same SeriesUID.
//
// The directory is scanned like ListWSMSeries (DICM pre-filter, WSM
// instances with a total pixel matrix, parsed in parallel, ordered by path),
// so the series OpenSeries(dir) opens is always the one ListWSMSeries flags
// Dominant. A single file that isn't a DICOM WSM instance fails with an error
// wrapping wsireader.ErrUnsupportedFormat.
func OpenSeries(path string) (*Tiler, error) {
	return openSeries(path, "")
}

// OpenSeriesUID opens the WSM series with Series Instance UID seriesUID.
// For a directory it opens that series of the directory, or fails with
// wsireader.ErrDICOMSeriesNotFound when there is none. For a single file the
// file decides the series: a file of another series fails with
// wsireader.ErrDICOMSeriesNotFound. An empty seriesUID behaves like
// OpenSeries.
func OpenSeriesUID(path, seriesUID string) (*Tiler, error) {
	return openSeries(path, seriesUID)
}

func openSeries(path, uid string) (*Tiler, error) {
	dir, anchor, scan, err := scanPath(path)
	if err != nil {
		return nil, err
	}
	insts := scan.kept
	seriesCount := countSeries(insts)
	switch {
	case anchor != "":
		if uid != "" && uid != anchor {
			return nil, fmt.Errorf("dicom: %s belongs to series %s, not %s: %w", path, anchor, uid, wsireader.ErrDICOMSeriesNotFound)
		}
		uid = anchor
	case uid != "":
		// Chosen by the caller; checked below.
	default:
		uid = dominantSeriesUID(insts, fileOpener)
	}
	sel := filterSeries(insts, uid)
	if len(sel) == 0 {
		if uid != "" && anchor == "" {
			return nil, fmt.Errorf("dicom: no WSM series %s under %s: %w", uid, dir, wsireader.ErrDICOMSeriesNotFound)
		}
		return nil, fmt.Errorf("dicom: no WSM instances under %s", dir)
	}
	if cs := scan.conflicts[uid]; len(cs) > 0 {
		c := cs[0]
		return nil, fmt.Errorf("dicom: series %s: %d SOP Instance UID(s) carried by files that describe different images, e.g. %s in %s; remove the wrong copies: %w",
			uid, len(cs), c.SOPInstanceUID, strings.Join(c.Paths, ", "), wsireader.ErrDICOMConflict)
	}
	t, err := openSeriesFromInstances(sel, fileOpener)
	if err != nil {
		return nil, err
	}
	t.setSeriesCount(seriesCount)
	t.setDuplicateCount(scan.duplicates[uid])
	return t, nil
}

// fileOpener opens an instance file for random-access reads (pread). The
// file is read on demand, never copied into memory or mapped: memory use
// doesn't grow with the file, and a truncated file or a dropped network
// drive returns an I/O error instead of faulting the process (wsireader#21).
func fileOpener(path string) (*io.SectionReader, func() error, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("dicom: open %s: %w", path, err)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, fmt.Errorf("dicom: stat %s: %w", path, err)
	}
	return io.NewSectionReader(f, 0, fi.Size()), f.Close, nil
}
