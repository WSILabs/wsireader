package fuzz

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// FuzzOpen opens fuzzed bytes as a slide and makes the reads a caller
// would: metadata, TIFF tags, Validate, raw and decoded tiles, regions,
// thumbnails, composites and associated images. An input fails when a call
// panics, or allocates more than the input and the pixels it decodes
// explain (see run.do): a crafted file must not make a reader allocate far
// more than the file holds (#105, #106, #107, #110).
//
// Seeds: every file in testdata/seeds (synthetic files of each format,
// written by the format packages' TestFuzzSeeds; see testutil.FuzzSeedEnv)
// and the committed OME-TIFF and Leica SCN test files. The folders there
// hold seeds for the formats opened from a path (see path_test.go).
//
// Run it with a few workers; each is capped at 2 GiB on Windows
// (WSIREADER_FUZZ_MEMLIMIT_MB to change it):
//
//	go test ./tests/fuzz -run '^$' -fuzz '^FuzzOpen$' -fuzztime 10m -fuzzminimizetime 5s -parallel 2
//
// A failing input is written to testdata/fuzz/FuzzOpen and from then on
// runs with every `go test`; commit it with the fix. A worker that dies
// without a failing test ("fuzzing process hung or terminated
// unexpectedly") leaves what it printed in a log (see saveCrashes).
func FuzzOpen(f *testing.F) {
	// WSIREADER_FUZZ_ONLY=name keeps only the seed files whose name
	// contains name (to trace one seed).
	only := os.Getenv("WSIREADER_FUZZ_ONLY")
	seeds := 0
	for _, pattern := range []string{
		"testdata/seeds/*",
		"../../formats/ometiff/testdata/*.ome.tif",
		"../../formats/leicascn/testdata/*.scn",
	} {
		paths, err := filepath.Glob(pattern)
		if err != nil {
			f.Fatal(err)
		}
		for _, p := range paths {
			if only != "" && !strings.Contains(filepath.Base(p), only) {
				continue
			}
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				continue // a path format's seeds
			}
			b, err := os.ReadFile(p)
			if err != nil {
				f.Fatal(err)
			}
			if trace {
				f.Logf("seed#%d: %s", seeds, p)
			}
			seeds++
			f.Add(b)
		}
	}
	capWorker(f)
	saveCrashes(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		r := &run{t: t, size: len(data), data: data}
		r.slide(func() (*wsireader.Slide, error) {
			return wsireader.Open(bytes.NewReader(data), int64(len(data)))
		})
	})
}

// capWorker caps a fuzz worker's memory at 2 GiB, or
// WSIREADER_FUZZ_MEMLIMIT_MB (Windows and Linux).
func capWorker(f *testing.F) {
	if !fuzzWorker() {
		return
	}
	mb := uint64(2048)
	if s := os.Getenv("WSIREADER_FUZZ_MEMLIMIT_MB"); s != "" {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			f.Fatalf("WSIREADER_FUZZ_MEMLIMIT_MB: %v", err)
		}
		mb = v
	}
	if err := testutil.LimitMemory(mb << 20); err != nil {
		f.Logf("memory not capped: %v", err)
	}
}

// fuzzWorker reports whether this process runs fuzz inputs for a
// coordinator (go test -fuzz).
func fuzzWorker() bool {
	fl := flag.Lookup("test.fuzzworker")
	return fl != nil && fl.Value.String() == "true"
}

const (
	// opBase is what any one call may allocate whatever its input:
	// decoder handles, buffers, small tables.
	opBase = 8 << 20
	// perInputByte bounds what one input byte may become: Deflate, the
	// most a TIFF strip may expand, reaches about 1032:1.
	perInputByte = 1100
	// perPixel bounds the bytes a call may allocate per pixel it decodes
	// (the decoded tiles and the output, up to 16-bit RGBA, with copies).
	perPixel = 32
	// maxPixels is the most pixels the harness asks one call to decode, so
	// that a file declaring a huge image (which a valid file may do) is
	// opened and read raw but not decoded.
	maxPixels = 1 << 20

	maxPyramids   = 4
	maxPlanes     = 4
	maxLevels     = 12
	maxAssociated = 8
	maxIterated   = 16
)

// trace logs every call's allocation (WSIREADER_FUZZ_TRACE=1 go test -v),
// to see how far each seed gets and how close it comes to its limit.
var trace = os.Getenv("WSIREADER_FUZZ_TRACE") != ""

type run struct {
	t *testing.T
	// size is the input's bytes: the bytes given to Open, or every file
	// written for a path format.
	size int
	// data is the input given to Open; nil for a path format, whose
	// Sources are relative to base.
	data []byte
	base string
	// sources is the slide's Sources, which tile locations index.
	sources []string
}

// do runs op and fails the input when op allocates more than opBase, the
// input's size times perInputByte and pixels times perPixel.
func (r *run) do(name string, pixels int, op func()) {
	start := time.Now()
	got := testutil.AllocatedBytes(op)
	limit := uint64(opBase) + perInputByte*uint64(r.size) + perPixel*uint64(pixels)
	if trace {
		r.t.Logf("%-24s %10d bytes, limit %10d (%d pixels), %v", name, got, limit, pixels, time.Since(start))
	}
	if got > limit {
		r.t.Fatalf("%s allocated %d bytes for a %d-byte input, decoding %d pixels (limit %d)",
			name, got, r.size, pixels, limit)
	}
}

// mul is a*b, or -1 when either is negative or the product overflows.
func mul(a, b int) int {
	if a < 0 || b < 0 || (a > 0 && b > math.MaxInt/a) {
		return -1
	}
	return a * b
}

// add is a+b for counts from mul: -1 when either is -1 or the sum
// overflows.
func add(a, b int) int {
	if a < 0 || b < 0 || a > math.MaxInt-b {
		return -1
	}
	return a + b
}

// decodable reports whether a call decoding pixels may run.
func decodable(pixels int) bool { return pixels >= 0 && pixels <= maxPixels }

// stored is the pixels a read of a level may touch: its grid times its
// tile size, or its Size when that's larger. A stitched level's grid is an
// index of its stored tiles, not a partition of Size (a multi-region Leica
// SCN stacks its regions' grids, #152), and a region read draws Size,
// which the file's XML declares, so a level declared far larger than its
// tiles is skipped as it is for other formats.
func stored(l *wsireader.Level) int {
	g := mul(mul(l.Grid.W, l.TileSize.W), mul(l.Grid.H, l.TileSize.H))
	s := mul(l.Size.W, l.Size.H)
	if g < 0 || s < 0 {
		return -1
	}
	return max(g, s)
}

// planePixels is the pixels of every level of p: an upper bound on what a
// plane-wide read (scaled region, thumbnail, composite) decodes.
func planePixels(p *wsireader.Plane) int {
	n := 0
	for i := range p.Levels {
		n = add(n, stored(&p.Levels[i]))
	}
	return n
}

// slide opens a slide with open and makes every read.
func (r *run) slide(open func() (*wsireader.Slide, error)) {
	var s *wsireader.Slide
	r.do("Open", 0, func() {
		var err error
		s, err = open()
		if err != nil {
			s = nil
		}
	})
	if s == nil {
		return
	}
	defer s.Close()
	if trace {
		r.t.Logf("opened as %s", s.Format())
	}

	r.do("Metadata", 0, func() {
		_ = s.Format()
		_ = s.Metadata()
		_ = s.ICCProfile()
		_ = s.CheckSRGB()
	})
	// A slide opened from a path names its files relative to that path:
	// none may be outside its folder.
	var sources []string
	r.do("Sources", 0, func() { sources = s.Sources() })
	r.sources = sources
	for _, src := range sources {
		if src != "" && !filepath.IsLocal(filepath.FromSlash(src)) {
			r.t.Fatalf("source %q is outside the slide's folder", src)
		}
	}
	r.do("TIFFDirectories", 0, func() {
		dirs, _ := s.TIFFDirectories()
		for _, d := range dirs {
			touchTags(d.Tags)
		}
	})
	r.do("Validate", 0, func() { _ = s.Validate() })

	pyrs := s.Pyramids()
	slidePixels := 0
	for i, pyr := range pyrs {
		if i == maxPyramids {
			break
		}
		r.pyramid(pyr)
		for j := range pyr.Planes {
			slidePixels = add(slidePixels, planePixels(&pyr.Planes[j]))
		}
	}

	assoc := s.AssociatedImages()
	for i, a := range assoc {
		if i == maxAssociated {
			break
		}
		r.associated(s, a)
		slidePixels = add(slidePixels, mul(a.Size().W, a.Size().H))
	}

	// Slide-wide renders read the default plane and the associated
	// images.
	bounds := wsireader.Size{W: 64, H: 64}
	r.do("ThumbnailSize", 0, func() { _, _ = s.ThumbnailSize(bounds) })
	r.do("MacroSize", 0, func() { _, _ = s.MacroSize(bounds) })
	if decodable(slidePixels) {
		r.do("RenderThumbnail", slidePixels, func() { r.e("RenderThumbnail", errOf(s.RenderThumbnail(bounds))) })
		r.do("RenderMacro", slidePixels, func() { r.e("RenderMacro", errOf(s.RenderMacro(bounds))) })
	}
}

func (r *run) pyramid(pyr *wsireader.Pyramid) {
	r.do("Pyramid", 0, func() {
		_ = pyr.Size()
		_ = pyr.LevelCount()
		_ = pyr.RendersComposite()
		_ = pyr.ThumbnailCombine()
		_, _ = pyr.ThumbnailSize(wsireader.Size{W: 64, H: 64})
	})
	all := 0
	for i := range pyr.Planes {
		p := &pyr.Planes[i]
		all = add(all, planePixels(p))
		if i < maxPlanes {
			r.plane(p)
		}
	}
	if !pyr.RendersComposite() || !decodable(all) || len(pyr.Planes) == 0 {
		return
	}
	src := wsireader.Region{Size: pyr.Size()}
	out := wsireader.Size{W: 32, H: 32}
	r.do("Composite", all, func() {
		d, err := pyr.DisplayDefaults(0)
		if err != nil {
			return
		}
		if pyr.CheckComposite(0, src, out, d, wsireader.CombineAdd) == nil {
			r.e("RenderComposite", errOf(pyr.RenderComposite(0, src, out, d, wsireader.CombineAdd)))
		}
		r.e("RenderThumbnail", errOf(pyr.RenderThumbnail(wsireader.Size{W: 32, H: 32})))
	})
}

func (r *run) plane(p *wsireader.Plane) {
	for i := range p.Levels {
		if i == maxLevels {
			break
		}
		r.level(&p.Levels[i])
	}
	if len(p.Levels) == 0 {
		return
	}
	px := planePixels(p)
	if !decodable(px) {
		return
	}
	src := wsireader.Region{Size: p.Levels[0].Size}
	out := wsireader.Size{W: 32, H: 32}
	r.do("ReadRegionScaled", px, func() { r.e("ReadRegionScaled", errOf(p.ReadRegionScaled(src, out))) })
	r.do("Plane.RenderThumbnail", px, func() { r.e("RenderThumbnail", errOf(p.RenderThumbnail(out))) })
	r.do("ScaledStrips", px, func() {
		it := p.ScaledStrips(src, out, 8)
		defer it.Close()
		for i := 0; i < maxIterated; i++ {
			if _, err := it.Next(); err != nil {
				return
			}
		}
	})
}

func (r *run) level(l *wsireader.Level) {
	gw, gh := l.Grid.W, l.Grid.H
	tiles := [][2]int{{0, 0}, {gw - 1, gh - 1}, {gw / 2, gh / 2}, {gw, 0}, {0, gh}, {-1, 0}}

	r.do("raw tiles", 0, func() {
		_ = l.TilePrefix()
		_ = l.StitchedGrid()
		for _, c := range tiles {
			r.e("Tile", errOf(l.Tile(c[0], c[1])))
			_, _ = l.TileLocation(c[0], c[1])
			_, _ = l.TileContentRect(c[0], c[1])
			if rc, err := l.TileReader(c[0], c[1]); err == nil {
				_, _ = io.Copy(io.Discard, rc)
				_ = rc.Close()
			}
		}
		// A buffer of TileMaxSize, which reports stored tiles: bounded by
		// the file.
		if n := l.TileMaxSize(); n > 0 && n <= r.size {
			buf := make([]byte, n)
			r.e("TileInto", errOf(l.TileInto(0, 0, buf)))
		}
		if n := l.TileBodyMaxSize(); n > 0 && n <= r.size {
			buf := make([]byte, n)
			_, _ = l.TileBodyInto(0, 0, buf)
		}
	})
	for _, c := range tiles {
		r.rawReads(l, c[0], c[1])
	}
	r.do("tile iterators", 0, func() {
		ctx := context.Background()
		i := 0
		for range l.Tiles(ctx) {
			if i++; i == maxIterated {
				break
			}
		}
		i = 0
		for range l.TileLocations(ctx) {
			if i++; i == maxIterated {
				break
			}
		}
		r.e("TilesInFileOrder", errOf(l.TilesInFileOrder(ctx)))
		r.e("TileOrder", errOf(l.TileOrder(ctx)))
	})
	r.do("Level.TIFFTags", 0, func() {
		if tags, ok := l.TIFFTags(); ok {
			touchTags(tags)
		}
	})

	px := stored(l)
	if !decodable(px) {
		return
	}
	tile := mul(l.TileSize.W, l.TileSize.H)
	r.do("DecodedTile", 2*tile, func() {
		r.e("DecodedTile", errOf(l.DecodedTile(0, 0)))
		r.e("DecodedTile", errOf(l.DecodedTile(gw-1, gh-1)))
	})
	r.do("DecodedTile sRGB", tile, func() {
		r.e("DecodedTile", errOf(l.DecodedTile(0, 0, wsireader.WithSRGB())))
	})
	r.do("StitchedTile", 2*tile, func() {
		r.e("StitchedTile", errOf(l.StitchedTile(0, 0)))
		r.e("StitchedTile", errOf(l.StitchedTile(gw-1, gh-1)))
	})
	w, h := min(l.Size.W, 300), min(l.Size.H, 300)
	r.do("ReadRegion", 2*px, func() {
		r.e("ReadRegion", errOf(l.ReadRegion(wsireader.Region{Size: wsireader.Size{W: w, H: h}})))
		r.e("ReadRegion", errOf(l.ReadRegion(wsireader.Region{
			Origin: wsireader.Point{X: l.Size.W - w, Y: l.Size.H - h},
			Size:   wsireader.Size{W: w, H: h},
		})))
	})
}

// maxCheckBuffer is the largest TileMaxSize buffer rawReads allocates.
const maxCheckBuffer = 64 << 20

// rawReads checks the raw reads of tile (x, y) against the tile Tile
// returns. TileReader streams Tile's bytes, or fails where Tile fails (when
// called or while streaming), and so does TileInto. A tile's location lies
// inside its source and holds Tile's bytes, spliced with TilePrefix. The
// hash gates hash Tile only, so APIs that disagreed with it went unseen
// (#129, #143).
//
// A buffer one byte short gets io.ErrShortBuffer. A stored tile (one with
// a TileLocation) fits TileMaxSize, and TileInto into a buffer of that size
// gives Tile's bytes. A tile wsireader builds, or a bare DZI tile file, may
// outgrow an estimate; TileInto then reports io.ErrShortBuffer, which the
// one-short check covers.
func (r *run) rawReads(l *wsireader.Level, x, y int) {
	tile, tileErr := l.Tile(x, y)
	r.streamed(l, x, y, tile, tileErr)
	r.located(l, x, y, tile, tileErr)
	if tileErr != nil {
		buf := make([]byte, max(min(l.TileMaxSize(), maxCheckBuffer), 1))
		if k, err := l.TileInto(x, y, buf); err == nil {
			r.t.Fatalf("TileInto(%d, %d) gave %d bytes where Tile failed: %v", x, y, k, tileErr)
		}
		return
	}
	if len(tile) == 0 {
		return
	}
	if _, err := l.TileInto(x, y, make([]byte, len(tile)-1)); !errors.Is(err, io.ErrShortBuffer) {
		r.t.Fatalf("TileInto(%d, %d) into %d bytes for a %d-byte tile: %v, want io.ErrShortBuffer",
			x, y, len(tile)-1, len(tile), err)
	}
	n := l.TileMaxSize()
	if len(tile) > n {
		if _, err := l.TileLocation(x, y); err == nil {
			r.t.Fatalf("stored tile (%d, %d) is %d bytes, over TileMaxSize %d", x, y, len(tile), n)
		}
		return
	}
	if n > maxCheckBuffer {
		return
	}
	buf := make([]byte, n)
	k, err := l.TileInto(x, y, buf)
	if err != nil || !bytes.Equal(buf[:k], tile) {
		r.t.Fatalf("TileInto(%d, %d) into TileMaxSize (%d) bytes: %d bytes, %v; Tile gave %d bytes",
			x, y, n, k, err, len(tile))
	}
}

// streamed checks that TileReader streams the tile Tile returned, or fails
// where Tile failed.
func (r *run) streamed(l *wsireader.Level, x, y int, tile []byte, tileErr error) {
	rc, err := l.TileReader(x, y)
	if err != nil {
		if tileErr == nil {
			r.t.Fatalf("TileReader(%d, %d): %v; Tile gave %d bytes", x, y, err, len(tile))
		}
		return
	}
	defer rc.Close()
	w := &matchWriter{want: tile}
	_, err = io.Copy(w, rc)
	switch {
	case tileErr != nil && err == nil:
		r.t.Fatalf("TileReader(%d, %d) streamed %d bytes where Tile failed: %v", x, y, w.n, tileErr)
	case tileErr == nil && err != nil:
		r.t.Fatalf("TileReader(%d, %d) failed after %d bytes: %v; Tile gave %d bytes", x, y, w.n, err, len(tile))
	case tileErr == nil && (w.differ || w.n != len(tile)):
		r.t.Fatalf("TileReader(%d, %d) streamed %d bytes that aren't the %d Tile gave", x, y, w.n, len(tile))
	}
}

// located checks that a tile's location lies inside its source and, when
// Tile gave the tile, holds its bytes, spliced with TilePrefix as
// Level.TileLocation documents.
func (r *run) located(l *wsireader.Level, x, y int, tile []byte, tileErr error) {
	loc, err := l.TileLocation(x, y)
	if err != nil {
		return
	}
	body, err := r.source(loc)
	if err != nil {
		r.t.Fatalf("TileLocation(%d, %d) = %+v: %v", x, y, loc, err)
	}
	if tileErr != nil {
		return
	}
	want := body
	if p := l.TilePrefix(); p != nil {
		if want, err = wsireader.SpliceJPEGTile(p, body); err != nil {
			r.t.Fatalf("TileLocation(%d, %d) = %+v: splicing its %d bytes: %v; Tile gave %d bytes",
				x, y, loc, len(body), err, len(tile))
		}
	}
	if !bytes.Equal(want, tile) {
		r.t.Fatalf("TileLocation(%d, %d) = %+v holds %d bytes (spliced) that aren't the %d Tile gave",
			x, y, loc, len(want), len(tile))
	}
}

// source reads a location's bytes from the slide's sources: the input
// given to Open, or a file the path formats wrote.
func (r *run) source(loc wsireader.TileLocation) ([]byte, error) {
	if loc.Source < 0 || loc.Source >= len(r.sources) {
		return nil, fmt.Errorf("source %d of %d", loc.Source, len(r.sources))
	}
	if loc.Offset < 0 || loc.Length < 0 {
		return nil, errors.New("negative offset or length")
	}
	if r.data != nil {
		if loc.Length > int64(len(r.data))-loc.Offset {
			return nil, fmt.Errorf("past the end of the %d-byte input", len(r.data))
		}
		return r.data[loc.Offset : loc.Offset+loc.Length], nil
	}
	f, err := os.Open(filepath.Join(r.base, filepath.FromSlash(r.sources[loc.Source])))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if loc.Length > st.Size()-loc.Offset {
		return nil, fmt.Errorf("past the end of the %d-byte %s", st.Size(), r.sources[loc.Source])
	}
	b := make([]byte, loc.Length)
	if _, err := f.ReadAt(b, loc.Offset); err != nil && !(errors.Is(err, io.EOF) && loc.Offset+loc.Length == st.Size()) {
		return nil, err
	}
	return b, nil
}

// matchWriter compares what is written to it with want, without keeping
// it.
type matchWriter struct {
	want   []byte
	n      int
	differ bool
}

func (w *matchWriter) Write(p []byte) (int, error) {
	if !w.differ && (len(p) > len(w.want)-w.n || !bytes.Equal(p, w.want[w.n:w.n+len(p)])) {
		w.differ = true
	}
	w.n += len(p)
	return len(p), nil
}

func (r *run) associated(s *wsireader.Slide, a wsireader.AssociatedImage) {
	r.do(fmt.Sprintf("associated %s", a.Type()), 0, func() {
		_ = a.Size()
		_ = a.Compression()
		r.e("Bytes", errOf(a.Bytes()))
		_, _ = a.Encoding()
		_, _ = a.IFDOffset()
		if tags, ok := a.TIFFTags(); ok {
			touchTags(tags)
		}
		_, _ = s.AssociatedColor(a)
		_ = s.CheckAssociatedSRGB(a)
	})
	px := mul(a.Size().W, a.Size().H)
	if !decodable(px) {
		return
	}
	r.do(fmt.Sprintf("DecodeAssociated %s", a.Type()), 2*px, func() {
		r.e("DecodeAssociated", errOf(s.DecodeAssociated(a)))
		r.e("DecodeAssociated", errOf(s.DecodeAssociated(a, wsireader.WithSRGB())))
	})
}

// e logs a call's error when tracing.
func (r *run) e(name string, err error) {
	if trace && err != nil {
		r.t.Logf("  %s: %v", name, err)
	}
}

// errOf is the error of a call returning a value and an error.
func errOf[T any](_ T, err error) error { return err }

// touchTags decodes every tag's values.
func touchTags(tags wsireader.TIFFTags) {
	for _, tg := range tags {
		_, _ = tg.ASCII()
		_, _ = tg.Uints()
		_, _ = tg.Rationals()
	}
}
