package mrxs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"
	"path/filepath"
	"sync"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	"github.com/wsilabs/wsireader/internal/fastpath"
	"github.com/wsilabs/wsireader/internal/format"
)

func init() {
	wsireader.SetMRXSPathOpenHookBacking(openForHook)
}

// openForHook is OpenFile's MIRAX branch. A path that isn't a .mrxs file with
// its data folder returns exactly wsireader.ErrUnsupportedFormat (OpenFile
// falls through to other formats); any error for a real MIRAX slide, a refusal
// included, is final.
func openForHook(path string, b wsireader.Backing) (any, error) {
	if !IsMRXS(path) {
		return nil, wsireader.ErrUnsupportedFormat
	}
	t, err := OpenBacking(path, b)
	if err != nil {
		return nil, err // never the bare sentinel: Open's errors wrap it
	}
	return t, nil
}

var _ format.Reader = (*Tiler)(nil)

// Tiler reads a MIRAX slide. Level.Tile returns the stored images on the
// level's image grid (as BIF returns camera frames); the images overlap, so
// Level.OverlapMode is OverlapStitched and ReadRegion, ScaledStrips and
// StitchedTile composite the slide from per-camera units (regionLayout +
// subtileLayout, the unit index as the column).
type Tiler struct {
	c       *container
	base    int // level 0's downsample from full resolution (quick saves)
	pyramid wsireader.Pyramid
	levels  []*tilerLevel
	assoc   []wsireader.AssociatedImage
	md      wsireader.Metadata

	closeOnce sync.Once
	closeErr  error
}

type tilerLevel struct {
	c      *container
	n      int
	zl     *zoomLevel
	once   sync.Once
	lay    *levelLayout   // built on first use (most of the open time otherwise)
	step   int            // grid cell in full-resolution image units
	grid   map[[2]int]int // (col, row) -> index into zl.images
	comp   wsireader.Compression
	maxLen int // largest stored image, bytes
	unitW  int // largest unit
	unitH  int
}

// layout returns the level's compositing layout, building it on first use.
// A level whose layout can't be built (no images at scanned positions)
// composites as blank.
func (tl *tilerLevel) layout() *levelLayout {
	tl.once.Do(func() {
		l, err := tl.c.layoutLevel(tl.n)
		if err != nil {
			w, h := tl.c.canvas(tl.n)
			l = &levelLayout{width: w, height: h, binSize: layoutBinSize, bins: map[[2]int][]int{}}
		}
		for _, u := range l.units {
			tl.unitW, tl.unitH = max(tl.unitW, u.w), max(tl.unitH, u.h)
		}
		tl.lay = l
	})
	return tl.lay
}

// Open opens the MIRAX slide at path (the .mrxs file), memory-mapping each
// data file where it can (wsireader.BackingAuto).
func Open(path string) (*Tiler, error) { return OpenBacking(path, wsireader.BackingAuto) }

// OpenBacking opens the MIRAX slide at path, reading each data file with
// backing b, as wsireader.OpenFile does a single-file slide: BackingAuto maps
// it and falls back to ReadAt, BackingMmap fails when it can't be mapped,
// BackingPread always uses ReadAt.
func OpenBacking(path string, b wsireader.Backing) (_ *Tiler, err error) {
	c, err := openContainerBacking(path, b)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			c.close()
		}
	}()
	base, err := c.baseDownsample()
	if err != nil {
		return nil, err
	}
	t := &Tiler{c: c, base: base}
	var values []wsireader.Level
	for n := range c.levels {
		zl := &c.levels[n]
		comp := compressionOf(zl.format) // readLevel accepted it
		tl := &tilerLevel{c: c, n: n, zl: zl, step: base << n, grid: make(map[[2]int]int, len(zl.images)), comp: comp}
		w, h := c.canvas(n)
		for i, im := range zl.images {
			tl.grid[[2]int{im.x / tl.step, im.y / tl.step}] = i
			tl.maxLen = max(tl.maxLen, int(im.item.length))
		}
		t.levels = append(t.levels, tl)
		values = append(values, wsireader.Level{
			Index:       n,
			Size:        wsireader.Size{W: w, H: h},
			TileSize:    wsireader.Size{W: zl.imageW, H: zl.imageH},
			Grid:        wsireader.Size{W: ceilDiv(c.imagesX, tl.step), H: ceilDiv(c.imagesY, tl.step)},
			Compression: comp,
			MPP:         wsireader.MPP{X: zl.mppX, Y: zl.mppY},
			OverlapMode: wsireader.OverlapStitched,
			Overlapping: true,
			Downsample:  float64(t.levelsWidth0(values, w)) / float64(w),
		})
	}
	t.pyramid = wsireader.Pyramid{Index: 0, Planes: []wsireader.Plane{{Levels: values}}}
	t.assoc = t.buildAssociated()
	t.md = c.metadata()
	t.md.LabelRotation = labelRotation(t.assoc)
	return t, nil
}

// levelsWidth0 is level 0's width (w itself while building level 0).
func (t *Tiler) levelsWidth0(values []wsireader.Level, w int) int {
	if len(values) == 0 {
		return w
	}
	return values[0].Size.W
}

func ceilDiv(a, b int) int { return (a + b - 1) / b }

// Format returns wsireader.FormatMRXS.
func (t *Tiler) Format() wsireader.Format { return wsireader.FormatMRXS }

// Pyramids returns the slide's single pyramid.
func (t *Tiler) Pyramids() []wsireader.Pyramid { return []wsireader.Pyramid{t.pyramid} }

// Level returns the value-type Level for (image, level).
func (t *Tiler) Level(image, level int) (wsireader.Level, error) {
	if _, err := t.level(image, level); err != nil {
		return wsireader.Level{}, err
	}
	return t.pyramid.Planes[0].Levels[level], nil
}

func (t *Tiler) level(image, level int) (*tilerLevel, error) {
	if image != 0 {
		return nil, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levels) {
		return nil, wsireader.ErrLevelOutOfRange
	}
	return t.levels[level], nil
}

// AssociatedImages returns the label, overview and thumbnail present.
func (t *Tiler) AssociatedImages() []wsireader.AssociatedImage { return t.assoc }

// Metadata returns the slide's metadata.
func (t *Tiler) Metadata() wsireader.Metadata { return t.md }

// ICCProfile returns nil: MIRAX slides carry no ICC profile.
func (t *Tiler) ICCProfile() []byte { return nil }

// WarmLevel validates bounds; stored images are read per call.
func (t *Tiler) WarmLevel(image, level int) error {
	_, err := t.level(image, level)
	return err
}

// Close closes the slide's data files.
func (t *Tiler) Close() error {
	t.closeOnce.Do(func() { t.closeErr = t.c.close() })
	return t.closeErr
}

// item returns the stored image at grid (tx, ty).
func (t *Tiler) item(image, level, tx, ty int) (indexItem, error) {
	tl, err := t.level(image, level)
	if err != nil {
		return indexItem{}, err
	}
	g := t.pyramid.Planes[0].Levels[level].Grid
	if tx < 0 || ty < 0 || tx >= g.W || ty >= g.H {
		return indexItem{}, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: wsireader.ErrTileOutOfBounds}
	}
	i, ok := tl.grid[[2]int{tx, ty}]
	if !ok {
		return indexItem{}, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: wsireader.ErrSparseTile}
	}
	return tl.zl.images[i].item, nil
}

// ImageRawTile returns the stored image at grid (tx, ty): a standalone JPEG
// or PNG. Cells without an image return a TileError wrapping ErrSparseTile.
func (t *Tiler) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	it, err := t.item(image, level, tx, ty)
	if err != nil {
		return nil, err
	}
	b, err := t.c.read(it)
	if err != nil {
		return nil, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: err}
	}
	return b, nil
}

// ImageRawTileInto copies the stored image into dst.
func (t *Tiler) ImageRawTileInto(image, level, tx, ty int, dst []byte) (int, error) {
	b, err := t.ImageRawTile(image, level, tx, ty)
	if err != nil {
		return 0, err
	}
	if len(dst) < len(b) {
		return 0, io.ErrShortBuffer
	}
	return copy(dst, b), nil
}

// ImageTileMaxSize returns the largest stored image at the level, in bytes.
func (t *Tiler) ImageTileMaxSize(image, level int) int {
	tl, err := t.level(image, level)
	if err != nil {
		return 0
	}
	return tl.maxLen
}

// ImageTilePrefix returns nil: stored images share no prefix.
func (t *Tiler) ImageTilePrefix(image, level int) []byte { return nil }

// ImageTileBodyMaxSize equals ImageTileMaxSize (no prefix).
func (t *Tiler) ImageTileBodyMaxSize(image, level int) int { return t.ImageTileMaxSize(image, level) }

// ImageTileBodyInto equals ImageRawTileInto (no prefix).
func (t *Tiler) ImageTileBodyInto(image, level, tx, ty int, dst []byte) (int, error) {
	return t.ImageRawTileInto(image, level, tx, ty, dst)
}

// ImageTileReader returns the stored image as a reader.
func (t *Tiler) ImageTileReader(image, level, tx, ty int) (io.ReadCloser, error) {
	b, err := t.ImageRawTile(image, level, tx, ty)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// ImageRangeTiles iterates the level's grid row-major; cells without a
// stored image yield ErrSparseTile.
func (t *Tiler) ImageRangeTiles(ctx context.Context, image, level int) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	return func(yield func(wsireader.Point, wsireader.TileResult) bool) {
		lv, err := t.Level(image, level)
		if err != nil {
			yield(wsireader.Point{}, wsireader.TileResult{Err: err})
			return
		}
		for y := 0; y < lv.Grid.H; y++ {
			for x := 0; x < lv.Grid.W; x++ {
				if err := ctx.Err(); err != nil {
					yield(wsireader.Point{X: x, Y: y}, wsireader.TileResult{Err: err})
					return
				}
				b, err := t.ImageRawTile(image, level, x, y)
				if !yield(wsireader.Point{X: x, Y: y}, wsireader.TileResult{Bytes: b, Err: err}) {
					return
				}
			}
		}
	}
}

// ImageDecodedTile decodes PNG and BMP stored images (neither has a TIFF
// compression tag, so the pooled codec path can't); JPEG falls through to it.
func (t *Tiler) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	tl, err := t.level(image, level)
	if err != nil {
		return nil, err
	}
	if tl.comp != wsireader.CompressionPNG && tl.comp != wsireader.CompressionBMP {
		return nil, fmt.Errorf("mrxs: ImageDecodedTile: %w", fastpath.ErrUnsupported)
	}
	b, err := t.ImageRawTile(image, level, tx, ty)
	if err != nil {
		return nil, err
	}
	return assocdecode.ViaCodec(tl.comp, b, wsireader.Size{W: tl.zl.imageW, H: tl.zl.imageH}, opts)
}

// The compositing layout: one unit per camera piece, addressed as
// (unit index, 0). Units are returned in draw order.

// TileOrigin returns where unit col lands at the level.
func (t *Tiler) TileOrigin(level, col, row int) (x, y int, ok bool) {
	u, ok := t.unit(level, col, row)
	return u.x, u.y, ok
}

func (t *Tiler) unit(level, col, row int) (unit, bool) {
	if level < 0 || level >= len(t.levels) || row != 0 {
		return unit{}, false
	}
	units := t.levels[level].layout().units
	if col < 0 || col >= len(units) {
		return unit{}, false
	}
	return units[col], true
}

// TilesIntersecting returns the units overlapping [x,y,x+w,y+h), in draw order.
func (t *Tiler) TilesIntersecting(level, x, y, w, h int) []struct{ Col, Row int } {
	if level < 0 || level >= len(t.levels) {
		return nil
	}
	idx := t.levels[level].layout().intersecting(x, y, w, h)
	out := make([]struct{ Col, Row int }, len(idx))
	for i, u := range idx {
		out[i].Col = u
	}
	return out
}

// StitchedSize returns the level's canvas.
func (t *Tiler) StitchedSize(level int) (w, h int, ok bool) {
	if level < 0 || level >= len(t.levels) {
		return 0, 0, false
	}
	l := t.pyramid.Planes[0].Levels[level].Size
	return l.W, l.H, true
}

// UnitSize returns the level's largest unit (pieces may differ by a pixel).
func (t *Tiler) UnitSize(level int) (w, h int) {
	if level < 0 || level >= len(t.levels) {
		return 0, 0
	}
	tl := t.levels[level]
	tl.layout()
	return tl.unitW, tl.unitH
}

// UnitSizeAt returns unit col's own size.
func (t *Tiler) UnitSizeAt(level, col, row int) (w, h int) {
	u, _ := t.unit(level, col, row)
	return u.w, u.h
}

// SubtileSource returns the stored image (grid cell) unit col comes from and
// its crop origin there.
func (t *Tiler) SubtileSource(level, col, row int) (srcCol, srcRow, cropX, cropY int) {
	u, ok := t.unit(level, col, row)
	if !ok {
		return col, row, 0, 0
	}
	tl := t.levels[level]
	im := tl.zl.images[u.img]
	return im.x / tl.step, im.y / tl.step, u.srcX, u.srcY
}

// TileSources lists the data files ([DATAFILE] FILE_0, FILE_1, …) as paths
// beside the slide; ImageTileLocation's source is the file number (#24).
func (t *Tiler) TileSources() []string {
	var out []string
	for n := 0; ; n++ {
		name := t.c.ini.str("DATAFILE", fmt.Sprintf("FILE_%d", n))
		if name == "" {
			return out
		}
		out = append(out, filepath.Join(t.c.dir, name))
	}
}

// ImageTileLocation reports where a stored image lives: its data file and
// byte range, checked as a read would check them (#24). See
// wsireader.Level.TileLocation.
func (t *Tiler) ImageTileLocation(image, level, tx, ty int) (int, int64, int64, error) {
	it, err := t.item(image, level, tx, ty)
	if err != nil {
		return 0, 0, 0, err
	}
	f, err := t.c.file(it.file)
	if err == nil {
		err = f.check(it.offset, it.length)
	}
	if err != nil {
		return 0, 0, 0, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: err}
	}
	return it.file, int64(it.offset), int64(it.length), nil
}

// ImageStoredCells lists the cells holding a stored image. The grid is
// declared by Slidedat.ini, and the core's TilesInFileOrder would otherwise
// visit every cell of it.
func (t *Tiler) ImageStoredCells(image, level int) ([]wsireader.Point, bool) {
	tl, err := t.level(image, level)
	if err != nil {
		return nil, false
	}
	out := make([]wsireader.Point, 0, len(tl.grid))
	for k := range tl.grid {
		out = append(out, wsireader.Point{X: k[0], Y: k[1]})
	}
	return out, true
}
