package leicascn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/resample"
)

// placedRegion is where a region's content sits in a level: its offset and
// pixel extent, in level pixels.
type placedRegion struct{ x, y, w, h int }

// regionsSCN is testdata/regions.scn's layout (make_channel_scn.py),
// worked out by hand from its XML: the <view> offsets in nm over 500 nm/px
// at level 0, and at level 1 over the level's resolution (the finest of
// the regions': 75000/38 nm/px in x, 2000 in y), rounded.
var regionsSCN = []struct {
	size, grid wsireader.Size
	regions    []placedRegion
	bandRows   []int
}{
	{
		size: wsireader.Size{W: 290, H: 130}, grid: wsireader.Size{W: 5, H: 9},
		regions:  []placedRegion{{0, 0, 150, 100}, {170, 37, 120, 88}, {100, 70, 80, 60}},
		bandRows: []int{0, 4, 7},
	},
	{
		size: wsireader.Size{W: 73, H: 33}, grid: wsireader.Size{W: 2, H: 3},
		regions:  []placedRegion{{0, 0, 38, 25}, {43, 9, 30, 22}, {25, 18, 20, 15}},
		bandRows: []int{0, 1, 2},
	},
}

// openStitched opens a multi-region slide and finds its *stitchedTiler.
func openStitched(t *testing.T, path string) (*wsireader.Slide, *stitchedTiler) {
	t.Helper()
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var v any = s
	for i := 0; v != nil && i < 16; i++ {
		if st, ok := v.(*stitchedTiler); ok {
			return s, st
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			break
		}
		v = u.UnwrapReader()
	}
	t.Fatalf("%s: no *stitchedTiler behind the slide", path)
	return nil, nil
}

// expected composes a level from the regions' own stored tiles, decoded
// one by one, independently of the stacked grid and of the compositors:
// each pixel is the first region's (in region order) whose content holds
// it, or white.
type expected struct {
	t       *testing.T
	cl      *compositeLevel
	regions []placedRegion
	dec     decoder.Decoder
	tiles   map[[3]int]*decoder.Image
}

func newExpected(t *testing.T, cl *compositeLevel, regions []placedRegion) *expected {
	t.Helper()
	f, ok := decoder.Get("jpeg")
	if !ok {
		t.Skip("no JPEG decoder")
	}
	e := &expected{t: t, cl: cl, regions: regions, dec: f.New(), tiles: map[[3]int]*decoder.Image{}}
	t.Cleanup(func() { e.dec.Close() })
	return e
}

func (e *expected) pixel(px, py int) [3]byte {
	white := [3]byte{255, 255, 255}
	if px < 0 || py < 0 || px >= e.cl.size.W || py >= e.cl.size.H {
		return white // outside the level
	}
	tw, th := e.cl.tileSize.W, e.cl.tileSize.H
	for r, b := range e.regions {
		if px < b.x || py < b.y || px >= b.x+b.w || py >= b.y+b.h {
			continue
		}
		lx, ly := (px-b.x)/tw, (py-b.y)/th
		k := [3]int{r, lx, ly}
		img, ok := e.tiles[k]
		if !ok {
			raw, err := e.cl.regions[r].Tile(0, lx, ly)
			if err != nil {
				e.t.Fatalf("region %d tile (%d,%d): %v", r, lx, ly, err)
			}
			if img, err = e.dec.Decode(raw, decoder.DecodeOptions{Format: decoder.RGB8}); err != nil {
				e.t.Fatalf("region %d tile (%d,%d): decode: %v", r, lx, ly, err)
			}
			e.tiles[k] = img
		}
		o := ((py-b.y)%th)*img.Stride + ((px-b.x)%tw)*3
		return [3]byte{img.Pix[o], img.Pix[o+1], img.Pix[o+2]}
	}
	return white
}

// check compares img, the level's rectangle at (x, y), with the expected
// composite, and reports the first mismatch.
func (e *expected) check(what string, img *decoder.Image, x, y int) {
	e.t.Helper()
	for j := 0; j < img.Height; j++ {
		for i := 0; i < img.Width; i++ {
			o := j*img.Stride + i*3
			got := [3]byte{img.Pix[o], img.Pix[o+1], img.Pix[o+2]}
			if want := e.pixel(x+i, y+j); got != want {
				e.t.Errorf("%s: pixel (%d,%d) = %v, want %v", what, x+i, y+j, got, want)
				return
			}
		}
	}
}

// checkRegion reads the level's rectangle and compares it.
func (e *expected) checkRegion(lvl *wsireader.Level, r wsireader.Region) {
	e.t.Helper()
	img, err := lvl.ReadRegion(r)
	if err != nil {
		e.t.Fatalf("L%d ReadRegion %v: %v", lvl.Index, r, err)
	}
	e.check(fmt.Sprintf("L%d ReadRegion %v", lvl.Index, r), img, r.Origin.X, r.Origin.Y)
}

// TestStitchedSynthetic: testdata/regions.scn stores three brightfield
// regions whose offsets aren't multiples of the tile size (#152). Every
// level is stitched: the grid stacks the regions' tiles, served byte for
// byte; each region is drawn at its exact offset without its tiles'
// padding, the first region wins where two overlap, and the gaps read
// white. The old composite snapped each offset down to the tile grid.
func TestStitchedSynthetic(t *testing.T) {
	s, st := openStitched(t, "testdata/regions.scn")
	levels := s.Default().Levels
	if len(levels) != len(regionsSCN) {
		t.Fatalf("%d levels, want %d", len(levels), len(regionsSCN))
	}
	decodes := jpegDecodes(&levels[0])
	for li, want := range regionsSCN {
		lvl := &levels[li]
		cl := st.levelImpls[0][li]
		if lvl.Size != want.size || lvl.Grid != want.grid || lvl.TileSize != (wsireader.Size{W: 32, H: 32}) {
			t.Errorf("L%d size %v grid %v tile %v, want %v %v 32x32", li, lvl.Size, lvl.Grid, lvl.TileSize, want.size, want.grid)
		}
		if lvl.OverlapMode != wsireader.OverlapStitched || !lvl.Overlapping || lvl.TileOverlap != (wsireader.Point{}) {
			t.Errorf("L%d mode %v overlapping %v overlap %v, want stitched, true, 0", li, lvl.OverlapMode, lvl.Overlapping, lvl.TileOverlap)
		}
		for r, b := range want.regions {
			if got := cl.regionBounds[r]; got != (regionBound{b.x, b.y, b.w, b.h}) {
				t.Errorf("L%d region %d at %+v, want %+v", li, r, got, b)
			}
		}

		// Raw tiles: band r holds region r's tiles, byte for byte; the rest
		// of a band holds none.
		maxLen := 0
		stored := 0
		for r := range want.regions {
			rg := cl.regions[r].grid
			for y := 0; y < want.grid.H; y++ {
				if y < want.bandRows[r] || (r+1 < len(want.bandRows) && y >= want.bandRows[r+1]) {
					continue
				}
				for x := 0; x < want.grid.W; x++ {
					if x >= rg.W {
						checkSparseCell(t, lvl, x, y)
						continue
					}
					wantTile, err := cl.regions[r].Tile(0, x, y-want.bandRows[r])
					if err != nil {
						t.Fatal(err)
					}
					testutil.CheckRawReads(t, cl, x, y, nil)
					got, err := lvl.Tile(x, y)
					if err != nil || !bytes.Equal(got, wantTile) {
						t.Errorf("L%d Tile(%d,%d): %d bytes, %v; want region %d's tile (%d,%d)", li, x, y, len(got), err, r, x, y-want.bandRows[r])
					}
					loc, err := lvl.TileLocation(x, y)
					if err != nil {
						t.Errorf("L%d TileLocation(%d,%d): %v", li, x, y, err)
					} else if body := readFileRange(t, "testdata/regions.scn", loc.Offset, loc.Length); !bytes.Equal(body, wantTile) {
						t.Errorf("L%d TileLocation(%d,%d) %+v doesn't hold the tile", li, x, y, loc)
					}
					maxLen = max(maxLen, len(wantTile))
					stored++
				}
			}
		}
		for _, c := range [][2]int{{-1, 0}, {0, -1}, {want.grid.W, 0}, {0, want.grid.H}} {
			if _, err := lvl.Tile(c[0], c[1]); !errors.Is(err, wsireader.ErrTileOutOfBounds) {
				t.Errorf("L%d Tile%v: %v, want ErrTileOutOfBounds", li, c, err)
			}
		}
		// No blank tile: the largest tile is a stored one (no JPEGTables).
		if lvl.TileMaxSize() != maxLen || lvl.TileBodyMaxSize() != maxLen {
			t.Errorf("L%d TileMaxSize %d, TileBodyMaxSize %d; want the largest stored tile, %d", li, lvl.TileMaxSize(), lvl.TileBodyMaxSize(), maxLen)
		}
		if cells, ok := st.ImageStoredCells(0, li); !ok || len(cells) != stored {
			t.Errorf("L%d ImageStoredCells: %d, %v; want %d", li, len(cells), ok, stored)
		}
		if order, err := lvl.TilesInFileOrder(context.Background()); err != nil || len(order) != stored {
			t.Errorf("L%d TilesInFileOrder: %d tiles, %v; want %d", li, len(order), err, stored)
		}

		// Pixels: the whole level, and display tiles.
		if !decodes {
			continue
		}
		e := newExpected(t, cl, want.regions)
		e.checkRegion(lvl, wsireader.Region{Size: lvl.Size})
		e.checkRegion(lvl, wsireader.Region{Origin: wsireader.Point{X: -5, Y: -3}, Size: wsireader.Size{W: lvl.Size.W + 9, H: lvl.Size.H + 7}})
		sg := lvl.StitchedGrid()
		for ty := 0; ty < sg.H; ty++ {
			for tx := 0; tx < sg.W; tx++ {
				img, err := lvl.StitchedTile(tx, ty)
				if err != nil {
					t.Fatalf("L%d StitchedTile(%d,%d): %v", li, tx, ty, err)
				}
				// The part inside the level; past it is background too.
				e.check(fmt.Sprintf("L%d StitchedTile(%d,%d)", li, tx, ty), img, tx*32, ty*32)
			}
		}
	}

	rep := s.Validate()
	for _, f := range rep.Findings {
		if f.Code == wsireader.CheckTileGridMismatch || f.Severity == wsireader.Error {
			t.Errorf("Validate: %+v", f)
		}
	}
	if md, ok := MetadataOf(s); !ok || len(md.Regions) != 3 {
		t.Errorf("MetadataOf: %v, %v; want 3 regions", md, ok)
	}
	if dirs, ok := s.TIFFDirectories(); !ok || len(dirs) != 7 {
		t.Errorf("TIFFDirectories: %d, %v; want 7", len(dirs), ok)
	}
	if !decodes {
		t.Skip("this build can't decode JPEG (cgo off): pixel checks skipped")
	}

	// The first region wins where two overlap: A over C.
	e := newExpected(t, st.levelImpls[0][0], regionsSCN[0].regions)
	img, err := levels[0].ReadRegion(wsireader.Region{Origin: wsireader.Point{X: 100, Y: 70}, Size: wsireader.Size{W: 50, H: 30}})
	if err != nil {
		t.Fatal(err)
	}
	e.check("A over C", img, 100, 70)
	if e.pixel(120, 80) == e.pixelOf(2, 120, 80) {
		t.Error("A and C have the same pixel where they overlap: the test can't tell them apart")
	}

	// ScaledStrips at scale 1 reads level 0 exactly.
	l0 := &levels[0]
	it := s.Default().ScaledStrips(wsireader.Region{Size: l0.Size}, l0.Size, 48)
	defer it.Close()
	for y := 0; ; {
		strip, err := it.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		e.check(fmt.Sprintf("ScaledStrips row %d", y), strip, 0, y)
		y += strip.Height
	}

	// Scaled reads (level 0 with codec scaling, level 1) place the regions
	// too: the gaps are white and the regions' insides aren't. A box
	// filter keeps each output pixel to its own source pixels.
	box := wsireader.WithResampleKernel(resample.Box)
	for _, f := range []int{2, 4} {
		out := wsireader.Size{W: l0.Size.W / f, H: l0.Size.H / f}
		img, err := s.Default().ReadRegionScaled(wsireader.Region{Size: l0.Size}, out, box)
		if err != nil {
			t.Fatal(err)
		}
		checkScaled(t, fmt.Sprintf("ReadRegionScaled 1/%d", f), img, f)
	}
	thumb, err := s.Default().RenderThumbnail(wsireader.Size{W: 145, H: 145}, box)
	if err != nil {
		t.Fatal(err)
	}
	checkScaled(t, "RenderThumbnail", thumb, 2)
}

// jpegDecodes reports whether this build decodes JPEG: not under nocgo or
// CGO_ENABLED=0, where every decode returns decoder.ErrCodecUnavailable.
// The raw-tile checks run either way; the pixel checks need it.
func jpegDecodes(lvl *wsireader.Level) bool {
	_, err := lvl.DecodedTile(0, 0)
	return !errors.Is(err, decoder.ErrCodecUnavailable)
}

// pixelOf is region r's own pixel at level pixel (px, py).
func (e *expected) pixelOf(r, px, py int) [3]byte {
	cl := &compositeLevel{size: e.cl.size, tileSize: e.cl.tileSize, regions: []*tiledRegion{e.cl.regions[r]}}
	sub := &expected{t: e.t, cl: cl, regions: []placedRegion{e.regions[r]}, dec: e.dec, tiles: map[[3]int]*decoder.Image{}}
	return sub.pixel(px, py)
}

// checkScaled checks a regions.scn level 0 read at 1/f: the gap right of
// A and above B (where A's last tiles hold padding), and the gap below A,
// are white; A's and B's insides aren't. Each area is checked 2f + 2
// level 0 pixels clear of its edges.
func checkScaled(t *testing.T, what string, img *decoder.Image, f int) {
	t.Helper()
	if img.Width != 290/f || img.Height != 130/f {
		t.Fatalf("%s: %dx%d, want %dx%d", what, img.Width, img.Height, 290/f, 130/f)
	}
	at := func(x, y int) [3]byte {
		o := (y/f)*img.Stride + (x/f)*3
		return [3]byte{img.Pix[o], img.Pix[o+1], img.Pix[o+2]}
	}
	white := [3]byte{255, 255, 255}
	m := 2*f + 2
	for _, a := range []struct {
		x0, y0, x1, y1 int
		white          bool
	}{
		{150, 0, 290, 37, true},    // right of A, above B
		{0, 100, 100, 130, true},   // below A, left of C
		{0, 0, 150, 100, false},    // A
		{180, 37, 290, 125, false}, // B, right of C
	} {
		for y := a.y0 + m; y < a.y1-m; y++ {
			for x := a.x0 + m; x < a.x1-m; x++ {
				if (at(x, y) == white) != a.white {
					t.Errorf("%s: level 0 pixel (%d,%d) is %v, want white %v", what, x, y, at(x, y), a.white)
					return
				}
			}
		}
	}
}

// checkSparseCell: a stitched cell past its region's width holds no tile,
// in every raw read and in TileLocation.
func checkSparseCell(t *testing.T, lvl *wsireader.Level, x, y int) {
	t.Helper()
	buf := make([]byte, lvl.TileMaxSize()+1)
	_, e1 := lvl.Tile(x, y)
	_, e2 := lvl.TileInto(x, y, buf)
	_, e3 := lvl.TileBodyInto(x, y, buf)
	_, e4 := lvl.TileLocation(x, y)
	var te *wsireader.TileError
	for i, err := range []error{e1, e2, e3, e4} {
		if !errors.Is(err, wsireader.ErrSparseTile) || !errors.As(err, &te) {
			t.Errorf("L%d cell (%d,%d) read %d: %v, want a TileError wrapping ErrSparseTile", lvl.Index, x, y, i, err)
		}
	}
}

func readFileRange(t *testing.T, path string, off, n int64) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if off < 0 || off+n > int64(len(b)) {
		t.Fatalf("range %d+%d past %d bytes", off, n, len(b))
	}
	return b[off : off+n]
}

// The layout's units are the stacked cells holding a region tile: placed at
// the region's offset, sized to its content, drawn last region first.
func TestStitchedLayout(t *testing.T) {
	_, st := openStitched(t, "testdata/regions.scn")
	for _, c := range []struct {
		col, row   int
		x, y, w, h int
		ok         bool
	}{
		{0, 0, 0, 0, 32, 32, true},
		{4, 3, 128, 96, 22, 4, true},   // A's last tile: 150 - 128, 100 - 96
		{0, 4, 170, 37, 32, 32, true},  // B's first
		{3, 6, 266, 101, 24, 24, true}, // B's last: 120 - 96, 88 - 64
		{2, 8, 164, 102, 16, 28, true}, // C's last: 80 - 64, 60 - 32
		{4, 4, 0, 0, 0, 0, false},      // past B's width
		{3, 7, 0, 0, 0, 0, false},      // past C's width
		{0, 9, 0, 0, 0, 0, false},      // past the grid
	} {
		x, y, ok := st.TileOrigin(0, c.col, c.row)
		w, h := st.UnitSizeAt(0, c.col, c.row)
		if x != c.x || y != c.y || w != c.w || h != c.h || ok != c.ok {
			t.Errorf("cell (%d,%d): origin (%d,%d) %v, size %dx%d; want (%d,%d) %v, %dx%d", c.col, c.row, x, y, ok, w, h, c.x, c.y, c.ok, c.w, c.h)
		}
		if sc, sr, cx, cy := st.SubtileSource(0, c.col, c.row); sc != c.col || sr != c.row || cx != 0 || cy != 0 {
			t.Errorf("SubtileSource(%d,%d) = %d,%d,%d,%d", c.col, c.row, sc, sr, cx, cy)
		}
	}
	if w, h, ok := st.StitchedSize(1); w != 73 || h != 33 || !ok {
		t.Errorf("StitchedSize(1) = %d, %d, %v", w, h, ok)
	}
	if w, h := st.UnitSize(1); w != 32 || h != 32 {
		t.Errorf("UnitSize(1) = %dx%d", w, h)
	}
	if _, _, ok := st.StitchedSize(2); ok {
		t.Error("StitchedSize(2) ok past the last level")
	}
	if got := st.TilesIntersecting(2, 0, 0, 10, 10); got != nil {
		t.Errorf("TilesIntersecting past the last level = %v", got)
	}

	// Last region first; per region, row-major over the tiles the rectangle
	// meets: [140, 175) × [60, 75) meets C's tiles (1..2, 0), B's (0, 0..1)
	// and A's (4, 1..2).
	got := st.TilesIntersecting(0, 140, 60, 35, 15)
	want := []struct{ Col, Row int }{{1, 7}, {2, 7}, {0, 4}, {0, 5}, {4, 1}, {4, 2}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("TilesIntersecting = %v, want %v", got, want)
	}
	// Padding isn't content: x 150..160 is A's last tile, but past A.
	if got := st.TilesIntersecting(0, 150, 0, 20, 37); len(got) != 0 {
		t.Errorf("TilesIntersecting right of A = %v, want none", got)
	}
}

// Single-region slides keep the plain tiler: no layout, the regular grid.
func TestSingleRegionNotStitched(t *testing.T) {
	s, err := wsireader.OpenFile("testdata/channels.scn")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v any = s
	for v != nil {
		if _, ok := v.(*stitchedTiler); ok {
			t.Fatal("a single-region slide opened as a *stitchedTiler")
		}
		if _, ok := v.(interface {
			TilesIntersecting(int, int, int, int, int) []struct{ Col, Row int }
		}); ok {
			t.Fatal("a single-region slide exposes a compositing layout")
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			break
		}
		v = u.UnwrapReader()
	}
	for _, l := range s.Default().Levels {
		if l.OverlapMode != wsireader.OverlapNone || l.Overlapping {
			t.Errorf("L%d mode %v overlapping %v, want none", l.Index, l.OverlapMode, l.Overlapping)
		}
	}
}

// TestStitchedLeica2Placement: on Leica-2 (four regions, 512 × 512 tiles)
// every level places each region at its offset from the <view> (#152).
// The old composite snapped offsets down to the tile grid, and at levels 4
// and 5 all four regions landed at (0, 0). Levels up to 32 Mpx are
// compared whole; on larger ones, 384-px squares at each region's corners
// and center, half inside, half outside where they can be.
func TestStitchedLeica2Placement(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR unset")
	}
	path := filepath.Join(dir, "scn", "Leica-2.scn")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("%s not present", path)
	}
	s, st := openStitched(t, path)
	c, err := ParseDescription(st.md.ImageDescription)
	if err != nil {
		t.Fatal(err)
	}
	var mains []Image
	for _, img := range c.Images {
		if !IsAuxiliary(img, c) {
			mains = append(mains, img)
		}
	}
	composite, err := ComposePyramid(mains, c)
	if err != nil {
		t.Fatal(err)
	}
	// Region 0's y offset per level, worked out by hand from the XML: its
	// <view offsetY> is 6106804 nm below region 1's (the top one), over
	// the level's resolution, the finest of the regions' (250, 1000, 4000,
	// 16000, 5840000/91 and 6512000/25 nm/px), rounded. #152's table gave
	// 1504, 376, 94 and 24 at levels 2 to 5: the snapped level 0 offset
	// (24064) over the downsample, not this.
	region0Y := []int{24427, 6107, 1527, 382, 95, 23}
	levels := s.Default().Levels
	if len(levels) != len(composite) {
		t.Fatalf("%d levels, ComposePyramid %d", len(levels), len(composite))
	}
	for li := range levels {
		lvl := &levels[li]
		cl := st.levelImpls[0][li]
		var regions []placedRegion
		for _, rl := range composite[li].Regions {
			regions = append(regions, placedRegion{rl.OffsetX, rl.OffsetY, rl.PixelSizeX, rl.PixelSizeY})
		}
		if len(regions) != 4 || regions[0].y != region0Y[li] {
			t.Errorf("L%d: %d regions, region 0 at y %d; want 4, %d", li, len(regions), regions[0].y, region0Y[li])
		}
		for r, b := range regions {
			if got := cl.regionBounds[r]; got != (regionBound{b.x, b.y, b.w, b.h}) {
				t.Errorf("L%d region %d at %+v, ComposePyramid %+v", li, r, got, b)
			}
		}
		if lvl.OverlapMode != wsireader.OverlapStitched {
			t.Errorf("L%d mode %v, want stitched", li, lvl.OverlapMode)
		}
		if !jpegDecodes(lvl) {
			continue // cgo off: the placement checks above still ran
		}
		e := newExpected(t, cl, regions)
		if lvl.Size.W*lvl.Size.H <= 32<<20 {
			e.checkRegion(lvl, wsireader.Region{Size: lvl.Size})
			continue
		}
		const q = 384
		for _, b := range regions {
			for _, p := range [][2]int{{b.x, b.y}, {b.x + b.w, b.y}, {b.x, b.y + b.h}, {b.x + b.w, b.y + b.h}, {b.x + b.w/2, b.y + b.h/2}} {
				e.checkRegion(lvl, wsireader.Region{Origin: wsireader.Point{X: p[0] - q/2, Y: p[1] - q/2}, Size: wsireader.Size{W: q, H: q}})
			}
		}
	}
}

// TestStitchedEmptyTile: a region tile whose table entry has offset and
// byte count 0 is empty (#138). On a stitched level its cell is
// ErrSparseTile, and region reads draw background where it would be: every
// other pixel reads as before. The compositor used to fail the whole read
// on it, which BIF and MRXS never met (they list no empty unit).
func TestStitchedEmptyTile(t *testing.T) {
	orig, err := os.ReadFile("testdata/regions.scn")
	if err != nil {
		t.Fatal(err)
	}
	base, _ := openStitched(t, "testdata/regions.scn")
	lv0 := base.Default().Levels[0]
	// Region 1's tile (0, 0): band row 4, at (170, 37) in the level, clear
	// of regions 0 and 2.
	const cx, cy, ux, uy = 0, 4, 170, 37
	loc, err := lv0.TileLocation(cx, cy)
	if err != nil {
		t.Fatal(err)
	}
	file := bytes.Clone(orig)
	tab, i, err := testutil.FindTile(file, uint64(loc.Offset))
	if err != nil {
		t.Fatal(err)
	}
	tab.Set(file, i, 0, 0)
	path := filepath.Join(t.TempDir(), "empty.scn")
	if err := os.WriteFile(path, file, 0o644); err != nil {
		t.Fatal(err)
	}
	s, _ := openStitched(t, path)
	lv := s.Default().Levels[0]
	testutil.CheckRawReads(t, &lv, cx, cy, wsireader.ErrSparseTile)

	all := wsireader.Region{Size: lv.Size}
	want, err := lv0.ReadRegion(all)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	got, err := lv.ReadRegion(all)
	if err != nil {
		t.Fatalf("ReadRegion: %v", err)
	}
	tw, th := lv.TileSize.W, lv.TileSize.H
	for py := 0; py < lv.Size.H; py++ {
		for px := 0; px < lv.Size.W; px++ {
			o := py*got.Stride + px*3
			have, was := got.Pix[o:o+3], want.Pix[o:o+3]
			if px >= ux && px < ux+tw && py >= uy && py < uy+th {
				was = []byte{0xFF, 0xFF, 0xFF}
			}
			if !bytes.Equal(have, was) {
				t.Fatalf("ReadRegion pixel (%d, %d) = %v, want %v", px, py, have, was)
			}
		}
	}
	for ty := 0; ty < (lv.Size.H+th-1)/th; ty++ {
		for tx := 0; tx < (lv.Size.W+tw-1)/tw; tx++ {
			if _, err := lv.StitchedTile(tx, ty); err != nil {
				t.Errorf("StitchedTile(%d, %d): %v", tx, ty, err)
			}
		}
	}
	if _, err := s.Default().ReadRegionScaled(all, lv.Size); err != nil {
		t.Errorf("ReadRegionScaled at 1:1: %v", err)
	}
}

// TestDistinctIFDs: two slots of a composite (region, level, channel) may
// not name one IFD; a crafted file repeating a region would multiply the
// work of every region read.
func TestDistinctIFDs(t *testing.T) {
	level := func(ifds ...[]int) CompositeLevel {
		var cl CompositeLevel
		for _, ch := range ifds {
			cl.Regions = append(cl.Regions, RegionLevel{IFDPerChannel: ch})
		}
		return cl
	}
	if err := checkDistinctIFDs([]CompositeLevel{level([]int{1}, []int{3}), level([]int{2}, []int{4})}); err != nil {
		t.Errorf("distinct IFDs: %v", err)
	}
	for _, c := range [][]CompositeLevel{
		{level([]int{1}, []int{1})},                            // two regions, one IFD
		{level([]int{1}, []int{3}), level([]int{2}, []int{3})}, // across levels
		{level([]int{1, 1})},                                   // two channels
	} {
		if err := checkDistinctIFDs(c); !errors.Is(err, ErrUnsupportedSCN) {
			t.Errorf("%+v: %v, want ErrUnsupportedSCN", c, err)
		}
	}

	// End to end: region B's level 0 names region A's IFD (ifd="3" →
	// ifd="1" in the XML, the same length, so nothing else moves).
	orig, err := os.ReadFile("testdata/regions.scn")
	if err != nil {
		t.Fatal(err)
	}
	file := bytes.Replace(orig, []byte(`ifd="3"`), []byte(`ifd="1"`), 1)
	if bytes.Equal(file, orig) {
		t.Fatal(`regions.scn has no ifd="3"`)
	}
	path := filepath.Join(t.TempDir(), "repeat.scn")
	if err := os.WriteFile(path, file, 0o644); err != nil {
		t.Fatal(err)
	}
	if s, err := wsireader.OpenFile(path); !errors.Is(err, ErrUnsupportedSCN) {
		if s != nil {
			s.Close()
		}
		t.Errorf("OpenFile with a repeated IFD: %v, want ErrUnsupportedSCN", err)
	}
}
