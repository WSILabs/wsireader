package fuzz

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/wsilabs/wsireader"
	idzi "github.com/wsilabs/wsireader/internal/dzi"
)

// The formats opened from a path (a DICOM folder, a MIRAX .mrxs beside its
// data folder, a bare DZI manifest beside its tiles) are fuzzed through
// their files: each target takes three fuzzed byte strings, writes them as
// the format's files into a new folder, opens it with OpenFile and makes
// every read FuzzOpen makes, under the same allocation limit, counting
// every byte written as input. Run one target at a time:
//
//	go test ./tests/fuzz -run '^$' -fuzz '^FuzzOpenDICOM$' -fuzztime 10m -fuzzminimizetime 5s -parallel 2
//
// Seeds: testdata/seeds/<format>/<seed>/ holds a file per argument (named
// in the target's args), written by TestFuzzSeeds in internal/dicom,
// formats/mrxs and formats/dzi. TestPathSeedsOpen checks every seed opens.

// FuzzOpenDICOM writes three files into a folder and opens the folder:
// the seeds are a series of two levels and a label.
func FuzzOpenDICOM(f *testing.F) { fuzzPath(f, dicomTarget) }

// FuzzOpenMRXS writes Slidedat.ini, Index.dat and Data0000.dat into a
// slide folder and opens the .mrxs beside it.
func FuzzOpenMRXS(f *testing.F) { fuzzPath(f, mrxsTarget) }

// FuzzOpenDZI writes a manifest, the same tile at every tile path it
// names (when it names at most maxDZITiles) and a scan-properties.xml
// sidecar, and opens the manifest.
func FuzzOpenDZI(f *testing.F) { fuzzPath(f, dziTarget) }

// pathTarget describes a format opened from a path.
type pathTarget struct {
	format wsireader.Format
	seeds  string    // seeds are in testdata/seeds/<seeds>/<seed>/
	args   [3]string // the seed file holding each argument
	// write lays the arguments out as a slide in dir, returning the path
	// to open and the bytes written.
	write func(dir string, args [3][]byte) (path string, size int, err error)
}

var pathTargets = []pathTarget{dicomTarget, mrxsTarget, dziTarget}

var dicomTarget = pathTarget{
	format: wsireader.FormatDICOM,
	seeds:  "dicom",
	args:   [3]string{"0.dcm", "1.dcm", "2.dcm"},
	write: func(dir string, args [3][]byte) (string, int, error) {
		size := 0
		for i, b := range args {
			if len(b) == 0 {
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(i)+".dcm"), b, 0o644); err != nil {
				return "", 0, err
			}
			size += len(b)
		}
		return dir, size, nil
	},
}

// mrxsPreview is the .mrxs file: a preview picture, never read.
var mrxsPreview = []byte{0xFF, 0xD8, 0xFF, 0xD9}

var mrxsTarget = pathTarget{
	format: wsireader.FormatMRXS,
	seeds:  "mrxs",
	args:   [3]string{"Slidedat.ini", "Index.dat", "Data0000.dat"},
	write: func(dir string, args [3][]byte) (string, int, error) {
		folder := filepath.Join(dir, "S")
		if err := os.Mkdir(folder, 0o755); err != nil {
			return "", 0, err
		}
		path := filepath.Join(dir, "S.mrxs")
		if err := os.WriteFile(path, mrxsPreview, 0o644); err != nil {
			return "", 0, err
		}
		size := len(mrxsPreview)
		for i, name := range []string{"Slidedat.ini", "Index.dat", "Data0000.dat"} {
			if err := os.WriteFile(filepath.Join(folder, name), args[i], 0o644); err != nil {
				return "", 0, err
			}
			size += len(args[i])
		}
		return path, size, nil
	},
}

// maxDZITiles is the most tile files FuzzOpenDZI writes: a manifest naming
// more gets none, and its tiles fail to read.
const maxDZITiles = 64

var dziTarget = pathTarget{
	format: wsireader.FormatDZI,
	seeds:  "dzi",
	args:   [3]string{"img.dzi", "tile", "scan-properties.xml"},
	write: func(dir string, args [3][]byte) (string, int, error) {
		manifest, tile, props := args[0], args[1], args[2]
		path := filepath.Join(dir, "img.dzi")
		if err := os.WriteFile(path, manifest, 0o644); err != nil {
			return "", 0, err
		}
		size := len(manifest)
		if len(props) > 0 {
			if err := os.WriteFile(filepath.Join(dir, idzi.ScanPropertiesFile), props, 0o644); err != nil {
				return "", 0, err
			}
			size += len(props)
		}
		m, err := idzi.ParseManifest(manifest)
		if err != nil || !plainExtension(m.Format) {
			return path, size, nil // the reader refuses it, or the tile paths could leave dir
		}
		paths, ok := dziTilePaths(filepath.Join(dir, "img_files"), m)
		if !ok {
			return path, size, nil
		}
		for _, p := range paths {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return "", 0, err
			}
			if err := os.WriteFile(p, tile, 0o644); err != nil {
				return "", 0, err
			}
			size += len(tile)
		}
		return path, size, nil
	},
}

// dziTilePaths lists the tile files of every level of m under filesDir,
// or reports false when there are more than maxDZITiles.
func dziTilePaths(filesDir string, m idzi.Manifest) ([]string, bool) {
	var out []string
	for lv := 0; lv <= idzi.MaxLevel(m.Width, m.Height); lv++ {
		w, h := idzi.LevelDims(m.Width, m.Height, lv)
		cols, rows := idzi.GridDims(w, h, m.TileSize)
		if cols <= 0 || rows <= 0 || cols > maxDZITiles || rows > maxDZITiles || len(out)+cols*rows > maxDZITiles {
			return nil, false
		}
		for r := 0; r < rows; r++ {
			for c := 0; c < cols; c++ {
				out = append(out, filepath.Join(filesDir, strconv.Itoa(lv), fmt.Sprintf("%d_%d.%s", c, r, m.Format)))
			}
		}
	}
	return out, true
}

// plainExtension reports whether s is ASCII letters and digits only.
func plainExtension(s string) bool {
	for _, c := range []byte(s) {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9') {
			return false
		}
	}
	return s != ""
}

// pathSeed is one seed of a path target: its name and arguments.
type pathSeed struct {
	name string
	args [3][]byte
}

// loadSeeds reads the target's seeds; a missing file is an empty argument.
func (pt pathTarget) loadSeeds(tb testing.TB) []pathSeed {
	dirs, err := filepath.Glob(filepath.Join("testdata", "seeds", pt.seeds, "*"))
	if err != nil {
		tb.Fatal(err)
	}
	var out []pathSeed
	for _, d := range dirs {
		s := pathSeed{name: filepath.Base(d)}
		for i, name := range pt.args {
			b, err := os.ReadFile(filepath.Join(d, name))
			if err != nil && !os.IsNotExist(err) {
				tb.Fatal(err)
			}
			s.args[i] = b
		}
		out = append(out, s)
	}
	return out
}

func fuzzPath(f *testing.F, pt pathTarget) {
	for _, s := range pt.loadSeeds(f) {
		f.Add(s.args[0], s.args[1], s.args[2])
	}
	capWorker(f)
	saveCrashes(f)
	f.Fuzz(func(t *testing.T, a, b, c []byte) {
		path, size, err := pt.write(t.TempDir(), [3][]byte{a, b, c})
		if err != nil {
			t.Skipf("writing the files: %v", err)
		}
		// Sources are relative to the opened path, or to its folder.
		base := path
		if st, err := os.Stat(path); err != nil || !st.IsDir() {
			base = filepath.Dir(path)
		}
		r := &run{t: t, size: size, base: base}
		r.slide(func() (*wsireader.Slide, error) { return wsireader.OpenFile(path) })
	})
}

// TestPathSeedsOpen checks that every path format has seeds and that each
// opens as its format, so the fuzz targets start from slides that read.
func TestPathSeedsOpen(t *testing.T) {
	for _, pt := range pathTargets {
		seeds := pt.loadSeeds(t)
		if len(seeds) == 0 {
			t.Errorf("%s: no seeds in testdata/seeds/%s", pt.format, pt.seeds)
		}
		for _, s := range seeds {
			path, _, err := pt.write(t.TempDir(), s.args)
			if err != nil {
				t.Fatal(err)
			}
			sl, err := wsireader.OpenFile(path)
			if err != nil {
				t.Errorf("%s/%s: %v", pt.seeds, s.name, err)
				continue
			}
			if sl.Format() != pt.format || len(sl.Default().Levels) == 0 {
				t.Errorf("%s/%s: opened as %s with %d levels, want %s with levels",
					pt.seeds, s.name, sl.Format(), len(sl.Default().Levels), pt.format)
			}
			sl.Close()
		}
	}
}
