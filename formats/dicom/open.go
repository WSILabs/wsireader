package dicom

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/wsilabs/wsireader"
	"golang.org/x/exp/mmap"
)

// IsDICOM reports whether path is openable as a DICOM WSM series: either a
// directory containing at least one WSM instance with DICM magic, or a
// single .dcm file with the DICM magic preamble.
func IsDICOM(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	if fi.IsDir() {
		entries, _ := filepath.Glob(filepath.Join(path, "*.dcm"))
		for _, p := range entries {
			if hasDICMMagic(p) {
				return true
			}
		}
		return false
	}
	return hasDICMMagic(path)
}

// openForHook is the entry point called by the root's dicomPathOpenHook.
// It returns wsireader.ErrUnsupportedFormat when the path is not DICOM, so
// the root's OpenFile can fall through to normal single-file dispatch.
func openForHook(path string) (any, error) {
	if !IsDICOM(path) {
		return nil, wsireader.ErrUnsupportedFormat
	}
	return OpenSeries(path)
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
// only, WSM-filtered. When a directory is given, all WSM .dcm files in that
// directory are parsed and the dominant series (most VOLUME instances) is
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
// wsireader.ErrDICOMSeriesNotFound when there is none. For a single .dcm the
// file decides the series: a file of another series fails with
// wsireader.ErrDICOMSeriesNotFound. An empty seriesUID behaves like
// OpenSeries.
func OpenSeriesUID(path, seriesUID string) (*Tiler, error) {
	return openSeries(path, seriesUID)
}

func openSeries(path, uid string) (*Tiler, error) {
	dir, anchor, insts, err := scanPath(path)
	if err != nil {
		return nil, err
	}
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
		uid = dominantSeriesUID(insts)
	}
	sel := filterSeries(insts, uid)
	if len(sel) == 0 {
		if uid != "" && anchor == "" {
			return nil, fmt.Errorf("dicom: no WSM series %s under %s: %w", uid, dir, wsireader.ErrDICOMSeriesNotFound)
		}
		return nil, fmt.Errorf("dicom: no WSM instances under %s", dir)
	}
	t, err := openSeriesFromInstances(sel, mmapOpener)
	if err != nil {
		return nil, err
	}
	t.setSeriesCount(seriesCount)
	return t, nil
}

// mmapOpener maps an instance file and returns its bytes + a closer.
// v1 copies the file into a []byte via golang.org/x/exp/mmap.ReaderAt
// rather than a true syscall.Mmap []byte view. This keeps the dependency
// surface to x/exp/mmap (already used elsewhere). Converting to a true
// zero-copy mmap is a drop-in future optimization.
func mmapOpener(path string) ([]byte, func() error, error) {
	r, err := mmap.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("dicom: mmap %s: %w", path, err)
	}
	b := make([]byte, r.Len())
	if _, err := r.ReadAt(b, 0); err != nil {
		r.Close()
		return nil, nil, fmt.Errorf("dicom: read %s: %w", path, err)
	}
	r.Close() // bytes copied to heap; mmap released immediately (mirrors associated.go)
	return b, func() error { return nil }, nil
}
