//go:build cgo && !nocgo && !nojxl

package jpegxl_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"text/tabwriter"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	"github.com/wsilabs/wsireader/decoder/jpegxl"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/codestream"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// The frame gate (#161): the walk in internal/codestream reads every frame
// header of a JPEG XL codestream before libjxl decodes it. On every JPEG XL
// file it can reach, it must end where the codestream ends and find the
// frames libjxl reports, and libjxl must decode the file. The test also
// measures each kind of frame's size against the image's, which the frame
// rule in walk.go was set from: at most 4 times the image's area.

// A jxlFile is one JPEG XL codestream the gate checks.
type jxlFile struct {
	source string // where it comes from: corpus, repo, crafted, or a local root
	name   string
	data   []byte
	// oom: made to exhaust memory (testdata/oom). Walked and listed by
	// libjxl, which reads only frame headers then, but not decoded.
	oom bool
	// overBudget: made to be refused by Decode's budget (testdata/budget's
	// README), which it must be, by the budget or before libjxl runs.
	overBudget bool
}

// overBudget are the testdata/budget files Decode refuses (README.md): 5
// extra channels, and layers of 4096² and 2048² on an 8×8 image.
var overBudget = map[string]bool{"ec5.jxl": true, "layer4096.jxl": true, "layer2048-ec4.jxl": true}

// needsLibjxl are committed files an older libjxl than the one named
// (JxlDecoderVersion's encoding) can't list or decode. On such a build the
// gate checks the walk alone:
//   - jxlp boxes out of order, which libjxl joins by counter from 0.12;
//   - a 4:2:0 JPEG recompressed with adaptive LF smoothing on, which libjxl
//     refuses before 0.13 (#167).
var needsLibjxl = map[string]uint32{
	"jxlp-out-of-order.jxl":     12000,
	"jxlp-out-of-order-icc.jxl": 12000,
	"philips-cjxl013-lfs1.jxl":  13000,
}

// errOlderLibjxl stands for libjxl's frame list on a file in needsLibjxl
// that this build's libjxl is too old for: not compared.
var errOlderLibjxl = errors.New("this build's libjxl is too old")

// frameKind names a frame's kind in the measurement.
func frameKind(f codestream.JXLFrame) string {
	switch {
	case f.Preview:
		return "preview"
	case f.Type == codestream.JXLFrameLF:
		return fmt.Sprintf("LF level %d", f.LFLevel)
	case f.Type == codestream.JXLFrameReferenceOnly:
		return "reference-only"
	case f.Type == codestream.JXLFrameSkipProgressive:
		return "skip-progressive"
	}
	return "regular"
}

// flagNames are the frame flags the measurement counts, in its columns.
var flagNames = []struct {
	bit  uint64
	name string
}{
	{codestream.JXLFlagNoise, "noise"},
	{codestream.JXLFlagPatches, "patches"},
	{codestream.JXLFlagSplines, "splines"},
	{codestream.JXLFlagUseLFFrame, "use-LF"},
	{codestream.JXLFlagSkipAdaptiveLFSmoothing, "skip-LF-smoothing"},
}

const knownFlags = codestream.JXLFlagNoise | codestream.JXLFlagPatches | codestream.JXLFlagSplines |
	codestream.JXLFlagUseLFFrame | codestream.JXLFlagSkipAdaptiveLFSmoothing

// kindStats is the measurement of one kind of frame.
type kindStats struct {
	frames int
	// The largest frame pixels / image pixels: the frame's size in image
	// pixels (XSize × YSize), and its coded size (CodedXSize × CodedYSize).
	maxImage, maxCoded         float64
	maxImageFile, maxCodedFile string
	flags                      map[string]int
}

// frameStats is the measurement over a set of files.
type frameStats struct {
	files  map[string]int // files checked by source
	frames int
	kinds  map[string]*kindStats
}

func newFrameStats() *frameStats {
	return &frameStats{files: map[string]int{}, kinds: map[string]*kindStats{}}
}

func (s *frameStats) add(f jxlFile, h codestream.JXLHeader) {
	s.files[f.source]++
	img := float64(h.XSize) * float64(h.YSize)
	for _, fr := range h.FrameInfo {
		k := s.kinds[frameKind(fr)]
		if k == nil {
			k = &kindStats{flags: map[string]int{}}
			s.kinds[frameKind(fr)] = k
		}
		s.frames++
		k.frames++
		name := f.source + ": " + f.name
		if r := float64(fr.XSize) * float64(fr.YSize) / img; r > k.maxImage {
			k.maxImage, k.maxImageFile = r, name
		}
		if r := float64(fr.CodedXSize) * float64(fr.CodedYSize) / img; r > k.maxCoded {
			k.maxCoded, k.maxCodedFile = r, name
		}
		for _, fl := range flagNames {
			if fr.Flags&fl.bit != 0 {
				k.flags[fl.name]++
			}
		}
		if fr.Flags&^knownFlags != 0 {
			k.flags["other"]++
		}
	}
}

func (s *frameStats) log(t *testing.T, title string) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d frames in", title, s.frames)
	sources := make([]string, 0, len(s.files))
	for src := range s.files {
		sources = append(sources, src)
	}
	sort.Strings(sources)
	for _, src := range sources {
		fmt.Fprintf(&b, " %s %d files;", src, s.files[src])
	}
	b.WriteString("\n")
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprint(tw, "kind\tframes\tmax frame/image px\tfile\tmax coded/image px\tfile")
	for _, fl := range flagNames {
		fmt.Fprintf(tw, "\t%s", fl.name)
	}
	fmt.Fprint(tw, "\tother\n")
	kinds := make([]string, 0, len(s.kinds))
	for k := range s.kinds {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, name := range kinds {
		k := s.kinds[name]
		fmt.Fprintf(tw, "%s\t%d\t%.4g\t%s\t%.4g\t%s", name, k.frames, k.maxImage, k.maxImageFile, k.maxCoded, k.maxCodedFile)
		for _, fl := range flagNames {
			fmt.Fprintf(tw, "\t%d", k.flags[fl.name])
		}
		fmt.Fprintf(tw, "\t%d\n", k.flags["other"])
	}
	tw.Flush()
	t.Log(b.String())
}

// codestreamEnds are where a file's codestream may end: its length, a
// container's codestream boxes joined; and one byte less when the data
// ends in a zero byte, DICOM's pad of an odd-length frame.
func codestreamEnds(data []byte) []int {
	n := len(data)
	if boxes, _ := codestream.JXLBoxes(data); len(boxes) > 0 {
		n = 0
		for _, b := range boxes {
			switch b.Type {
			case "jxlc":
				n += len(b.Payload)
			case "jxlp":
				n += max(len(b.Payload)-4, 0)
			}
		}
		return []int{n}
	}
	if n > 0 && data[n-1] == 0 {
		return []int{n, n - 1}
	}
	return []int{n}
}

// decodes reports what Decode makes of data: nil when libjxl decodes it.
func decodes(data []byte) error {
	fac, ok := decoder.Get("jpegxl")
	if !ok {
		return fmt.Errorf("no jpegxl decoder")
	}
	d := fac.New()
	defer d.Close()
	_, err := d.Decode(data, decoder.DecodeOptions{})
	return err
}

// checkJXL runs the gate on one file and adds it to the measurement. It
// returns the walk's header, or false when the gate failed.
func checkJXL(t *testing.T, f jxlFile, stats *frameStats) (codestream.JXLHeader, bool) {
	t.Helper()
	name := f.source + ": " + f.name
	h, walkErr := codestream.ReadJXLHeader(f.data)
	lib, libErr := jpegxl.LibjxlFrames(f.data)
	var decErr error
	if !f.oom {
		decErr = decodes(f.data)
	}
	if f.overBudget {
		if !errors.Is(decErr, decoder.ErrMemoryLimit) && !errors.Is(decErr, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("%s: Decode: %v, want the budget's refusal", name, decErr)
		}
		decErr = nil
	}
	if walkErr != nil {
		if libErr == nil && decErr == nil {
			t.Errorf("%s: DISAGREEMENT: the walk refuses it (%v), libjxl lists and decodes it", name, walkErr)
		} else {
			t.Errorf("%s: the walk refuses it (%v); libjxl: list %v, decode %v", name, walkErr, libErr, decErr)
		}
		return h, false
	}
	ok := true
	fail := func(format string, args ...any) {
		t.Errorf("%s: "+format, append([]any{name}, args...)...)
		ok = false
	}
	if need := needsLibjxl[filepath.Base(f.name)]; need > jpegxl.LinkedVersion() {
		t.Logf("%s: needs libjxl %d.%d, newer than this build's; libjxl: list %v, decode %v", name, need/1000000, need/1000%1000, libErr, decErr)
		libErr, decErr = errOlderLibjxl, nil
	} else {
		if libErr != nil {
			fail("the walk reads it, libjxl doesn't list its frames: %v", libErr)
		}
		if decErr != nil {
			fail("the walk reads it, libjxl doesn't decode it: %v", decErr)
		}
	}
	if ends := codestreamEnds(f.data); !slices.Contains(ends, h.End) {
		fail("the walk ends at %d, the codestream at %v", h.End, ends)
	}
	if len(h.FrameInfo) != h.Frames {
		fail("%d frames, %d described", h.Frames, len(h.FrameInfo))
	}
	if libErr == nil {
		if uint64(lib.XSize) != h.XSize || uint64(lib.YSize) != h.YSize {
			fail("the walk reads a %d×%d image, libjxl %d×%d", h.XSize, h.YSize, lib.XSize, lib.YSize)
		}
		if uint32(h.ExtraChannels) != lib.ExtraChannels {
			fail("the walk reads %d extra channels, libjxl %d", h.ExtraChannels, lib.ExtraChannels)
		}
		checkFrames(fail, h, lib)
	}
	if ok {
		stats.add(f, h)
	}
	return h, ok
}

// checkFrames compares the walk's frames with libjxl's JXL_DEC_FRAME
// events: with coalescing off, libjxl reports each regular frame, and a
// skip-progressive one when it is last or has a duration (decode.cc,
// is_last_of_still), which the walk doesn't record; no encoder writes
// skip-progressive frames, so one that isn't last fails the gate. The
// preview is libjxl's preview image.
func checkFrames(fail func(string, ...any), h codestream.JXLHeader, lib jpegxl.LibjxlFrameList) {
	var shown []codestream.JXLFrame
	preview := false
	for _, f := range h.FrameInfo {
		switch {
		case f.Preview:
			preview = true
			if !lib.Preview || uint64(lib.PreviewX) != f.XSize || uint64(lib.PreviewY) != f.YSize || !lib.PreviewDecoded {
				fail("the walk reads a %d×%d preview; libjxl: preview %v, %d×%d, decoded %v",
					f.XSize, f.YSize, lib.Preview, lib.PreviewX, lib.PreviewY, lib.PreviewDecoded)
			}
		case f.Type == codestream.JXLFrameRegular:
			shown = append(shown, f)
		case f.Type == codestream.JXLFrameSkipProgressive:
			if !f.IsLast {
				fail("a skip-progressive frame that isn't last: libjxl reports it only with a duration, which the walk doesn't record")
			}
			shown = append(shown, f)
		}
	}
	if lib.Preview && !preview {
		fail("libjxl reads a preview, the walk doesn't")
	}
	if len(shown) != lib.Events {
		fail("the walk finds %d frames libjxl reports, libjxl %d", len(shown), lib.Events)
		return
	}
	for i, f := range shown {
		l := lib.Frames[i]
		if uint64(l.XSize) != f.XSize || uint64(l.YSize) != f.YSize || l.Cropped != f.Cropped ||
			l.X0 != f.X0 || l.Y0 != f.Y0 || l.IsLast != f.IsLast {
			fail("frame %d: the walk reads %+v, libjxl %+v", i, f, l)
		}
	}
}

// repoFiles are the committed JPEG XL files: the corpus in testdata/frames,
// the other testdata folders (testdata/oom's and testdata/budget's as
// crafted), internal/codestream's, and the DICOM samples' frames and JPEG
// XL associated images, read through wsireader.
func repoFiles(t *testing.T, visit func(jxlFile)) {
	t.Helper()
	globs := []struct{ source, pattern string }{
		{"corpus", filepath.Join("testdata", "frames", "*.jxl")},
		{"repo", filepath.Join("testdata", "*.jxl")},
		{"repo", filepath.Join("testdata", "*", "*.jxl")},
		{"repo", filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", "*.jxl")},
	}
	n := 0
	for _, g := range globs {
		m, err := filepath.Glob(g.pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range m {
			if g.source == "repo" && filepath.Base(filepath.Dir(p)) == "frames" {
				continue // the corpus, above
			}
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			n++
			f := jxlFile{source: g.source, name: filepath.ToSlash(p), data: data}
			switch filepath.Base(filepath.Dir(p)) {
			case "oom":
				f.source, f.oom = "crafted", true
			case "budget":
				f.source, f.overBudget = "crafted", overBudget[filepath.Base(p)]
			}
			visit(f)
		}
	}
	if n < 100 {
		t.Fatalf("found %d JPEG XL files", n)
	}
	dirs, err := filepath.Glob(filepath.Join("..", "..", "formats", "dicom", "testdata", "jxl", "*"))
	if err != nil {
		t.Fatal(err)
	}
	frames := 0
	for _, d := range dirs {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			continue
		}
		got, err := slideJXL(d, 0, func(name string, data []byte) {
			visit(jxlFile{source: "repo DICOM", name: name, data: data})
		})
		if err != nil {
			t.Fatalf("%s: %v", d, err)
		}
		frames += got.tiles + got.associated
	}
	if frames < 40 {
		t.Fatalf("read %d JPEG XL DICOM frames", frames)
	}
}

// slideRead counts what slideJXL read.
type slideRead struct {
	levels, tiles, stored, associated int
}

// slideJXL opens path with wsireader and reads each JPEG XL tile of every
// level whose compression is JPEG XL, every tile, or at most perLevel of
// them evenly spaced when perLevel > 0 (stored counts them all), and every
// JPEG XL associated image.
func slideJXL(path string, perLevel int, visit func(name string, data []byte)) (slideRead, error) {
	var r slideRead
	s, err := wsireader.OpenFile(path)
	if err != nil {
		return r, err
	}
	defer s.Close()
	for pi, p := range s.Pyramids() {
		for ci := range p.Planes {
			pl := &p.Planes[ci]
			for li := range pl.Levels {
				l := &pl.Levels[li]
				if l.Compression != wsireader.CompressionJPEGXL {
					continue
				}
				r.levels++
				cells := l.Grid.W * l.Grid.H
				r.stored += cells
				step := 1
				if perLevel > 0 && cells > perLevel {
					step = (cells + perLevel - 1) / perLevel
				}
				for i := 0; i < cells; i += step {
					tx, ty := i%l.Grid.W, i/l.Grid.W
					data, err := l.Tile(tx, ty)
					if err != nil || len(data) == 0 {
						continue // a sparse or missing tile
					}
					r.tiles++
					visit(fmt.Sprintf("%s pyramid %d plane %d level %d tile (%d, %d)", filepath.ToSlash(path), pi, ci, li, tx, ty), data)
				}
			}
		}
	}
	for _, a := range s.AssociatedImages() {
		if a.Compression() != wsireader.CompressionJPEGXL {
			continue
		}
		data, err := a.Bytes()
		if err != nil {
			return r, fmt.Errorf("%s: %v", a.Type(), err)
		}
		r.associated++
		visit(fmt.Sprintf("%s %s", filepath.ToSlash(path), a.Type()), data)
	}
	return r, nil
}

// tiffJXL reads every tile and strip of every TIFF directory, SubIFDs
// included, whose compression is JPEG XL (50002), at most perPage evenly
// spaced of each when perPage > 0: for TIFF files whose JPEG XL levels
// wsireader doesn't report, such as wsitools' SVS and OME-TIFF archives
// before #195. It returns how many it read and how many the directories
// store.
func tiffJXL(path string, perPage int, visit func(name string, data []byte)) (read, stored int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, 0, err
	}
	tf, err := tiff.Open(f, st.Size())
	if err != nil {
		return 0, 0, err
	}
	page := func(p *tiff.Page, label string) {
		if c, ok := p.Compression(); !ok || c != 50002 {
			return
		}
		offTag, lenTag := tiff.TagTileOffsets, tiff.TagTileByteCounts
		if !p.HasTag(offTag) {
			offTag, lenTag = tiff.TagStripOffsets, tiff.TagStripByteCounts
		}
		offs, err1 := p.ScalarArrayU64(offTag)
		lens, err2 := p.ScalarArrayU64(lenTag)
		if err1 != nil || err2 != nil || len(offs) != len(lens) {
			return
		}
		stored += len(offs)
		step := 1
		if perPage > 0 && len(offs) > perPage {
			step = (len(offs) + perPage - 1) / perPage
		}
		for i := 0; i < len(offs); i += step {
			if lens[i] == 0 || offs[i] > uint64(st.Size()) || lens[i] > uint64(st.Size())-offs[i] {
				continue
			}
			data := make([]byte, lens[i])
			if _, err := f.ReadAt(data, int64(offs[i])); err != nil {
				continue
			}
			read++
			visit(fmt.Sprintf("%s %s tile %d", filepath.ToSlash(path), label, i), data)
		}
	}
	for i, p := range tf.Pages() {
		page(p, fmt.Sprintf("IFD %d", i))
		subs, _ := p.SubIFDOffsets()
		for j, off := range subs {
			if sp, err := tf.PageAtOffset(off); err == nil {
				page(sp, fmt.Sprintf("IFD %d SubIFD %d", i, j))
			}
		}
	}
	return read, stored, nil
}

// corpusFeatures are what each corpus file was made to have, as the walk
// reports it: the corpus must hold what its README says it does.
var corpusFeatures = map[string]func(h codestream.JXLHeader) bool{
	"progressive-dc1-wide.jxl":   hasLF(1),
	"progressive-dc2-ac.jxl":     func(h codestream.JXLHeader) bool { return hasLF(1)(h) && hasLF(2)(h) },
	"icc-progressive-center.jxl": hasLF(1),
	"alpha-res4-ecres8.jxl":      hasUpsampling(4),
	"resampling4.jxl":            hasUpsampling(4),
	"resampling8.jxl":            hasUpsampling(8),
	"resampling2-modular.jxl":    hasUpsampling(2),
	"noise-iso3200.jxl":          hasFlag(codestream.JXLFlagNoise),
	"patches-vardct.jxl":         hasPatches,
	"patches-lossless.jxl":       hasPatches,
	"patches-lossless-gray.jxl":  hasPatches,
	"patches-narrow.jxl":         hasPatches,
	"patches-small.jxl":          hasPatches,
	"preview.jxl": func(h codestream.JXLHeader) bool {
		return len(h.FrameInfo) == 2 && h.FrameInfo[0].Preview && h.FrameInfo[0].XSize == 64 && h.FrameInfo[0].YSize == 48
	},
	"animation-crops.jxl": func(h codestream.JXLHeader) bool {
		return len(h.FrameInfo) == 4 && h.FrameInfo[3].Cropped && h.FrameInfo[3].X0 == -4 && h.FrameInfo[3].Y0 == -3
	},
	"layers-past-canvas.jxl": func(h codestream.JXLHeader) bool {
		f := h.FrameInfo[len(h.FrameInfo)-1]
		return f.Cropped && f.X0 == -16 && f.Y0 == -8 && f.XSize == h.XSize+32 && f.YSize == h.YSize+32
	},
}

func hasLF(level uint8) func(codestream.JXLHeader) bool {
	return func(h codestream.JXLHeader) bool {
		return slices.ContainsFunc(h.FrameInfo, func(f codestream.JXLFrame) bool {
			return f.Type == codestream.JXLFrameLF && f.LFLevel == level
		})
	}
}

func hasUpsampling(u uint8) func(codestream.JXLHeader) bool {
	return func(h codestream.JXLHeader) bool {
		return slices.ContainsFunc(h.FrameInfo, func(f codestream.JXLFrame) bool { return f.Upsampling == u })
	}
}

func hasFlag(bit uint64) func(codestream.JXLHeader) bool {
	return func(h codestream.JXLHeader) bool {
		return slices.ContainsFunc(h.FrameInfo, func(f codestream.JXLFrame) bool { return f.Flags&bit != 0 })
	}
}

// hasPatches: a frame draws patches from a reference-only frame.
func hasPatches(h codestream.JXLHeader) bool {
	return hasFlag(codestream.JXLFlagPatches)(h) && slices.ContainsFunc(h.FrameInfo, func(f codestream.JXLFrame) bool {
		return f.Type == codestream.JXLFrameReferenceOnly
	})
}

// TestJXLFrameGate runs the gate on every committed JPEG XL file, and logs
// the measurement (go test -v).
func TestJXLFrameGate(t *testing.T) {
	stats, crafted := newFrameStats(), newFrameStats()
	corpus := newFrameStats()
	seen := map[string]bool{}
	repoFiles(t, func(f jxlFile) {
		in := stats
		if f.source == "crafted" {
			in = crafted
		}
		h, ok := checkJXL(t, f, in)
		if f.source != "corpus" || !ok {
			return
		}
		corpus.add(f, h)
		name := filepath.Base(f.name)
		seen[name] = true
		if want := corpusFeatures[name]; want != nil && !want(h) {
			t.Errorf("%s: frames %+v lack what the file was made with", f.name, h.FrameInfo)
		}
	})
	for name := range corpusFeatures {
		if !seen[name] {
			t.Errorf("%s: not in the corpus, or not read", name)
		}
	}
	corpus.log(t, "corpus")
	stats.log(t, "corpus and repository, crafted files aside")
	crafted.log(t, "crafted files (testdata/oom, testdata/budget)")
}

// TestJXLFrameGateLocal runs the gate on local files as well, when
// WSIREADER_JXL_LOCAL lists folders to search (separated as PATH is): each
// *.jxl file, the JPEG XL tiles and associated images of each slide
// wsireader opens with a JPEG XL level (generic TIFF and COG-WSI, DICOM;
// SVS and OME-TIFF since #195; other readers have no JPEG XL), and the
// JPEG XL directories of TIFF files wsireader doesn't read as JPEG XL. A
// level or directory of more than WSIREADER_JXL_LOCAL_MAX tiles (default
// 4000) is sampled. Nothing found is copied anywhere.
func TestJXLFrameGateLocal(t *testing.T) {
	env := os.Getenv("WSIREADER_JXL_LOCAL")
	if env == "" {
		t.Skip("WSIREADER_JXL_LOCAL not set")
	}
	perLevel := 4000
	if v := os.Getenv("WSIREADER_JXL_LOCAL_MAX"); v != "" {
		if _, err := fmt.Sscan(v, &perLevel); err != nil {
			t.Fatalf("WSIREADER_JXL_LOCAL_MAX: %v", err)
		}
	}
	all, local, crafted := newFrameStats(), newFrameStats(), newFrameStats()
	repoFiles(t, func(f jxlFile) {
		if f.source == "crafted" {
			checkJXL(t, f, crafted)
		} else {
			checkJXL(t, f, all)
		}
	})
	for _, root := range filepath.SplitList(env) {
		if _, err := os.Stat(root); err != nil {
			t.Logf("%s: absent, skipped", root)
			continue
		}
		source := "local " + filepath.ToSlash(root)
		visit := func(name string, data []byte) {
			f := jxlFile{source: source, name: name, data: data}
			if h, ok := checkJXL(t, f, all); ok {
				local.add(f, h)
			}
		}
		walkLocal(t, root, perLevel, visit)
	}
	local.log(t, "local files")
	all.log(t, "corpus, repository and local files, crafted files aside")
}

// walkLocal finds the JPEG XL codestreams under root.
func walkLocal(t *testing.T, root string, perLevel int, visit func(string, []byte)) {
	var jxls, slides, tiffs int
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable: skipped
		}
		if d.IsDir() {
			if path != root && (isDZITiles(path) || d.Name() == ".git") {
				return filepath.SkipDir
			}
			if isDICOMDir(path) {
				if r, err := slideJXL(path, perLevel, visit); err == nil && r.levels+r.associated > 0 {
					slides++
					t.Logf("%s: DICOM, %d JPEG XL levels, %d of %d tiles read, %d associated", path, r.levels, r.tiles, r.stored, r.associated)
				}
			}
			return nil
		}
		lower := strings.ToLower(d.Name())
		switch {
		case strings.HasSuffix(lower, ".jxl"):
			data, err := os.ReadFile(path)
			if err != nil {
				t.Errorf("%s: %v", path, err)
				return nil
			}
			jxls++
			visit(filepath.ToSlash(path), data)
		case strings.HasSuffix(lower, ".svs"), strings.HasSuffix(lower, ".tif"), strings.HasSuffix(lower, ".tiff"):
			r, err := slideJXL(path, perLevel, visit)
			if err == nil && r.levels+r.associated > 0 {
				slides++
				t.Logf("%s: %d JPEG XL levels, %d of %d tiles read, %d associated", path, r.levels, r.tiles, r.stored, r.associated)
				return nil
			}
			if read, stored, err := tiffJXL(path, perLevel, visit); err == nil && stored > 0 {
				tiffs++
				t.Logf("%s: TIFF directories of JPEG XL, %d of %d tiles read", path, read, stored)
			}
		}
		return nil
	})
	t.Logf("%s: %d .jxl files, %d slides with JPEG XL levels, %d TIFF files read by directory", root, jxls, slides, tiffs)
}

// isDZITiles reports a Deep Zoom image's tile folder, name_files beside
// name.dzi: JPEG or PNG tiles.
func isDZITiles(dir string) bool {
	base, ok := strings.CutSuffix(dir, "_files")
	if !ok {
		return false
	}
	_, err := os.Stat(base + ".dzi")
	return err == nil
}

// isDICOMDir reports a folder holding DICOM files: a *.dcm file, or a file
// with the DICM preamble among its first few.
func isDICOMDir(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	checked := 0
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if strings.HasSuffix(strings.ToLower(e.Name()), ".dcm") {
			return true
		}
		if filepath.Ext(e.Name()) != "" || checked == 3 {
			continue
		}
		checked++
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var b [132]byte
		_, err = f.ReadAt(b[:], 0)
		f.Close()
		if err == nil && bytes.Equal(b[128:], []byte("DICM")) {
			return true
		}
	}
	return false
}
