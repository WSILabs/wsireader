// Package qptiff reads PerkinElmer (now Akoya) Vectra QPTIFF whole-slide
// scans, brightfield and multiplex fluorescence (#13).
//
// A QPTIFF file is a TIFF or BigTIFF whose directories each carry an XML
// ImageDescription naming their ImageType: N full-resolution images (one
// RGB image for brightfield, one 8-bit image per band for fluorescence),
// a thumbnail, levels of N reduced images, then an overview and a label.
// A brightfield scan opens as one RGB plane, a fluorescence scan as one
// Gray8 plane per band, named and colored from each band's description.
// inForm component exports, which share the container, are refused.
//
// Built clean-room from PerkinElmer's format note (P. Miller, 2014, revised
// 2015) and the sample files, with tifffile (BSD 3-Clause, Christoph
// Gohlke) as reference reader and pixel oracle; no code is ported from it.
// docs/formats/qptiff.md records what was measured.
package qptiff

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/fastpath"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/striplevel"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// Compile-time assertion: *tiler satisfies format.Reader.
var _ format.Reader = (*tiler)(nil)

func init() {
	format.Register(wsireader.FormatQPTIFF, matchQPTIFF, openQPTIFF)
}

// softwarePrefix starts the Software tag of every QPTIFF directory (the
// format note: "Starts with PerkinElmer-QPI").
const softwarePrefix = "PerkinElmer-QPI"

// matchQPTIFF returns nil iff the first directory's Software tag starts
// with PerkinElmer-QPI.
func matchQPTIFF(r io.ReaderAt, size int64) error {
	file, err := tiff.Open(r, size)
	if err != nil {
		return fmt.Errorf("qptiff: not a TIFF: %w", err)
	}
	pages := file.Pages()
	if len(pages) == 0 {
		return errors.New("qptiff: TIFF has no pages")
	}
	if sw, ok := pages[0].Software(); !ok || !strings.HasPrefix(sw, softwarePrefix) {
		return fmt.Errorf("qptiff: Software tag doesn't start with %q", softwarePrefix)
	}
	return nil
}

func openQPTIFF(r io.ReaderAt, size int64, cfg *format.Config) (format.Reader, error) {
	file, err := tiff.Open(r, size)
	if err != nil {
		return nil, fmt.Errorf("qptiff: %w", err)
	}
	return openFromTIFFFile(file, cfg)
}

// stripOnlyTileSize is the tile size of a scan whose level 0 is stored in
// strips when the caller sets none (WithTileSize), as OME-TIFF does for
// such pyramids.
var stripOnlyTileSize = wsireader.Size{W: 512, H: 512}

// levelEngine reads one level's tiles: *tiledLevel or *striplevel.Level.
type levelEngine interface {
	Tile(x, y int) ([]byte, error)
	TileInto(x, y int, dst []byte) (int, error)
	TileMaxSize() int
	TilePrefix() []byte
	TileBodyMaxSize() int
	TileBodyInto(x, y int, dst []byte) (int, error)
	TileReader(x, y int) (io.ReadCloser, error)
	Tiles(ctx context.Context) iter.Seq2[wsireader.Point, wsireader.TileResult]
}

// dirSpec records one directory's role for TIFFDirectories.
type dirSpec struct {
	page  *tiff.Page
	typ   wsireader.DirectoryType
	image int                      // DirLevel: the plane's image id
	level int                      // DirLevel
	assoc wsireader.AssociatedType // DirAssociated
}

func openFromTIFFFile(file *tiff.File, cfg *format.Config) (format.Reader, error) {
	pages := file.Pages()
	if len(pages) == 0 {
		return nil, errors.New("qptiff: file has no pages")
	}
	descs := make([]*node, len(pages))
	versions := make([]string, len(pages))
	for i, p := range pages {
		s, ok := p.ImageDescription()
		if !ok {
			return nil, refuse("directory %d has no ImageDescription", i)
		}
		d, err := parseDescription(s)
		if err != nil {
			return nil, refuse("directory %d: ImageDescription: %v", i, err)
		}
		descs[i] = d
		versions[i], _ = d.value("DescriptionVersion")
	}
	if err := checkComponentExport(pages, descs); err != nil {
		return nil, err
	}
	lay, err := classify(pages, descs)
	if err != nil {
		return nil, err
	}

	// Levels stored in strips are served as virtual tiles of level 0's
	// tile size (512 × 512 in every sample); a scan stored only in strips
	// takes the caller's, else stripOnlyTileSize.
	tileSize := tileSizeOf(pages[0])
	if tileSize == (wsireader.Size{}) {
		tileSize = stripOnlyTileSize
		if cfg != nil && cfg.HasTileSize && cfg.TileSize.W > 0 && cfg.TileSize.H > 0 {
			tileSize = cfg.TileSize
		}
	}
	baseSize, err := pageSize(pages[0])
	if err != nil {
		return nil, reject("directory 0", err)
	}
	mpp := baseMPP(pages[0])
	strips := striplevel.NewCache(striplevel.DefaultCacheBytes)
	r := file.ReaderAt()
	fileSize := file.Size()

	// Planes are numbered in band order: the image id the (image, level)
	// read methods take.
	pyr := wsireader.Pyramid{Index: 0}
	engines := make([][]levelEngine, lay.bands)
	planeLevels := make([][]wsireader.Level, lay.bands)
	var specs []dirSpec
	for b := 0; b < lay.bands; b++ {
		for l, lv := range lay.levels {
			p := pages[lv[b]]
			eng, value, err := buildLevel(l, p, tileSize, baseSize, mpp, r, fileSize, strips)
			if err != nil {
				return nil, reject(levelWhere(lv[b], l, b, lay.rgb), err)
			}
			engines[b] = append(engines[b], eng)
			planeLevels[b] = append(planeLevels[b], value)
			specs = append(specs, dirSpec{page: p, typ: wsireader.DirLevel, image: b, level: l})
		}
		pyr.Planes = append(pyr.Planes, wsireader.Plane{C: b, Levels: planeLevels[b]})
		if lay.rgb {
			pyr.Channels = append(pyr.Channels, wsireader.Channel{Samples: 3, BitsStored: 8, Component: -1})
		} else {
			pyr.Channels = append(pyr.Channels, channelOf(descs[lay.levels[0][b]]))
		}
	}

	var associated []wsireader.AssociatedImage
	for _, a := range []struct {
		typ wsireader.AssociatedType
		dir int
	}{
		{wsireader.AssociatedThumbnail, lay.thumbnail},
		{wsireader.AssociatedOverview, lay.overview},
		{wsireader.AssociatedLabel, lay.label},
	} {
		if a.dir < 0 {
			continue
		}
		img, err := newAssociatedImage(a.typ, pages[a.dir], r, fileSize)
		if err != nil {
			return nil, reject(fmt.Sprintf("directory %d (%s)", a.dir, a.typ), err)
		}
		associated = append(associated, img)
		specs = append(specs, dirSpec{page: pages[a.dir], typ: wsireader.DirAssociated, assoc: a.typ})
	}

	icc, _ := pages[0].ICCProfile()
	return &tiler{
		md:          buildMetadata(pages[0], descs[0], mpp),
		pyramids:    []wsireader.Pyramid{pyr},
		levels:      engines,
		planeLevels: planeLevels,
		associated:  associated,
		icc:         icc,
		specs:       specs,
		versions:    versions,
		file:        file,
		strips:      strips,
	}, nil
}

// buildLevel builds level index of a plane from its directory, in a file of
// fileSize bytes: tiled directories read their stored tiles, strip
// directories are assembled by internal/striplevel.
func buildLevel(index int, p *tiff.Page, tileSize, baseSize wsireader.Size, mpp wsireader.MPP, r io.ReaderAt, fileSize int64, strips *striplevel.Cache) (levelEngine, wsireader.Level, error) {
	pred, _ := p.Predictor()
	if ts := tileSizeOf(p); ts != (wsireader.Size{}) {
		tl, err := newTiledLevel(index, p, r, fileSize)
		if err != nil {
			return nil, wsireader.Level{}, err
		}
		return tl, wsireader.Level{
			Index:       index,
			Size:        tl.size,
			TileSize:    tl.tileSize,
			Grid:        tl.grid,
			Compression: tl.compression,
			Predictor:   int(pred),
			MPP:         scaleMPP(mpp, baseSize, tl.size),
			Downsample:  float64(baseSize.W) / float64(tl.size.W),
		}, nil
	}
	if !striplevel.IsMultiStripJPEG(p) && !striplevel.IsRawStrips(p, nil) {
		// classify accepts only strips that striplevel reads.
		return nil, wsireader.Level{}, errors.New("strips internal/striplevel doesn't read")
	}
	// striplevel reads the strip table when it assembles the level; check it
	// now, so a broken one fails the open rather than every read.
	if _, _, err := stripTable(p, fileSize); err != nil {
		return nil, wsireader.Level{}, err
	}
	sl, err := striplevel.New(index, p, tileSize, baseSize, mpp, r, fileSize, strips)
	if err != nil {
		return nil, wsireader.Level{}, err
	}
	return sl, wsireader.Level{
		Index:       index,
		Size:        sl.Size(),
		TileSize:    sl.TileSize(),
		Grid:        sl.Grid(),
		Compression: sl.Compression(),
		MPP:         sl.MPP(),
		Downsample:  float64(baseSize.W) / float64(sl.Size().W),
	}, nil
}

// scaleMPP scales level 0's MPP to a level's size, per axis.
func scaleMPP(base wsireader.MPP, baseSize, size wsireader.Size) wsireader.MPP {
	return wsireader.MPP{
		X: base.X * float64(baseSize.W) / float64(size.W),
		Y: base.Y * float64(baseSize.H) / float64(size.H),
	}
}

// tiler is the QPTIFF format.Reader: one pyramid whose planes are the
// bands (one for brightfield). levels and planeLevels are indexed
// [image id][level], the image id being the band.
type tiler struct {
	md          wsireader.Metadata
	pyramids    []wsireader.Pyramid
	levels      [][]levelEngine
	planeLevels [][]wsireader.Level
	associated  []wsireader.AssociatedImage
	icc         []byte

	// specs is every directory's role, for TIFFDirectories.
	specs []dirSpec
	// versions is each directory's DescriptionVersion, for Validate.
	versions []string

	file   *tiff.File
	strips *striplevel.Cache
}

// SetReadBudget sizes the cache of assembled strip levels to
// 1/striplevel.CacheShare of the Slide's read memory budget
// (wsireader.WithMemoryBudget). The Slide calls it once at open.
func (t *tiler) SetReadBudget(bytes int64) {
	if t.strips != nil && bytes > 0 {
		t.strips.SetMaxBytes(bytes / striplevel.CacheShare)
	}
}

func (t *tiler) Format() wsireader.Format                      { return wsireader.FormatQPTIFF }
func (t *tiler) Pyramids() []wsireader.Pyramid                 { return t.pyramids }
func (t *tiler) AssociatedImages() []wsireader.AssociatedImage { return t.associated }
func (t *tiler) Metadata() wsireader.Metadata                  { return t.md }
func (t *tiler) ICCProfile() []byte                            { return t.icc }
func (t *tiler) Close() error                                  { return nil }

// TIFFDirectories exposes every directory's raw TIFF tags: levels by
// plane image id and level index, associated images by type.
func (t *tiler) TIFFDirectories() []wsireader.TIFFDirectory {
	out := make([]wsireader.TIFFDirectory, 0, len(t.specs))
	for _, s := range t.specs {
		out = append(out, wsireader.TIFFDirectory{
			Type:           s.typ,
			Image:          s.image,
			Level:          s.level,
			AssociatedType: s.assoc,
			Tags:           wsireader.TIFFTagsFromPage(s.page),
		})
	}
	return out
}

func (t *tiler) Level(image, level int) (wsireader.Level, error) {
	if image < 0 || image >= len(t.planeLevels) {
		return wsireader.Level{}, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.planeLevels[image]) {
		return wsireader.Level{}, wsireader.ErrLevelOutOfRange
	}
	return t.planeLevels[image][level], nil
}

// engine returns (image, level)'s tile reader.
func (t *tiler) engine(image, level int) (levelEngine, error) {
	if image < 0 || image >= len(t.levels) {
		return nil, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levels[image]) {
		return nil, wsireader.ErrLevelOutOfRange
	}
	return t.levels[image][level], nil
}

func (t *tiler) WarmLevel(image, level int) error {
	eng, err := t.engine(image, level)
	if err != nil {
		return err
	}
	if tl, ok := eng.(*tiledLevel); ok {
		return tl.warm()
	}
	return nil
}

func (t *tiler) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return nil, err
	}
	return eng.Tile(tx, ty)
}

func (t *tiler) ImageRawTileInto(image, level, tx, ty int, dst []byte) (int, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return 0, err
	}
	return eng.TileInto(tx, ty, dst)
}

func (t *tiler) ImageTileMaxSize(image, level int) int {
	eng, err := t.engine(image, level)
	if err != nil {
		return 0
	}
	return eng.TileMaxSize()
}

func (t *tiler) ImageTilePrefix(image, level int) []byte {
	eng, err := t.engine(image, level)
	if err != nil {
		return nil
	}
	return eng.TilePrefix()
}

func (t *tiler) ImageTileBodyMaxSize(image, level int) int {
	eng, err := t.engine(image, level)
	if err != nil {
		return 0
	}
	return eng.TileBodyMaxSize()
}

func (t *tiler) ImageTileBodyInto(image, level, tx, ty int, dst []byte) (int, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return 0, err
	}
	return eng.TileBodyInto(tx, ty, dst)
}

func (t *tiler) ImageTileReader(image, level, tx, ty int) (io.ReadCloser, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return nil, err
	}
	return eng.TileReader(tx, ty)
}

func (t *tiler) ImageRangeTiles(ctx context.Context, image, level int) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	eng, err := t.engine(image, level)
	if err != nil {
		return func(yield func(wsireader.Point, wsireader.TileResult) bool) {}
	}
	return eng.Tiles(ctx)
}

// ImageTileLocation reports where a tile's stored bytes live in the file
// (#24): tiled levels only, since strip levels are cropped by wsireader.
func (t *tiler) ImageTileLocation(image, level, tx, ty int) (int, int64, int64, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return 0, 0, 0, err
	}
	tl, ok := eng.(*tiledLevel)
	if !ok {
		lv := t.planeLevels[image][level]
		if tx < 0 || ty < 0 || tx >= lv.Grid.W || ty >= lv.Grid.H {
			return 0, 0, 0, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: wsireader.ErrTileOutOfBounds}
		}
		return 0, 0, 0, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: wsireader.ErrTileNotStored}
	}
	off, n, err := tl.locate(tx, ty)
	return 0, off, int64(n), err
}

// ImageDecodedTile decodes strip levels from their assembled pixels,
// exactly; tiled levels decline (fastpath.ErrUnsupported) and take the
// raw-tile path.
func (t *tiler) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return nil, err
	}
	sl, ok := eng.(*striplevel.Level)
	if !ok {
		return nil, fastpath.ErrUnsupported
	}
	img, err := sl.DecodedTile(tx, ty, opts)
	if _, ok := err.(*striplevel.PixelFormatError); ok {
		return nil, fmt.Errorf("qptiff: %w", err)
	}
	return img, err
}

// ImageStoredCells reports the strip-assembled level as storing no tile, so
// the core's TilesInFileOrder doesn't visit every cell of its declared
// grid; a tiled level's grid is its tile table, walked as usual.
func (t *tiler) ImageStoredCells(image, level int) ([]wsireader.Point, bool) {
	eng, err := t.engine(image, level)
	if err != nil {
		return nil, false
	}
	if _, ok := eng.(*tiledLevel); ok {
		return nil, false
	}
	return nil, true
}
