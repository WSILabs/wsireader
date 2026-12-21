// Package ometiff implements wsireader format support for OME TIFF
// files — a TIFF dialect carrying OME-XML metadata in the first
// page's ImageDescription, with reduced-resolution pyramid levels
// stored as TIFF SubIFDs of the base page.
//
// Direct port of Python opentile 0.20.0's formats/ome/ subtree
// (Apache 2.0, Sectra AB) — note: the upstream Python package directory
// is still called "ome"; wsireader renamed to "ometiff" in v0.12
// (see docs/deferred.md §8f). One deliberate deviation: multi-image
// OME files (where several main pyramids share a single TIFF
// container — Leica-2.ome.tiff is one) expose every pyramid via the
// new format.Reader.Pyramids() API. Upstream's base Tiler loop
// silently overwrites _level_series_index on each match and surfaces
// only the last main pyramid; we treat that as an upstream oversight
// rather than intentional behavior.
package ometiff

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/fastpath"
	"github.com/wsilabs/wsireader/internal/striplevel"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// omeLevel is an internal interface for tile-read dispatch. *tiledImage,
// *oneframe.Image and *striplevel.Level satisfy it. Stored in tiler.levels
// as [image][level] for (image, level, tx, ty) dispatch.
type omeLevel interface {
	Tile(x, y int) ([]byte, error)
	TileInto(x, y int, dst []byte) (int, error)
	TileMaxSize() int
	TilePrefix() []byte
	TileBodyMaxSize() int
	TileBodyInto(x, y int, dst []byte) (int, error)
	TileReader(x, y int) (io.ReadCloser, error)
	Tiles(ctx context.Context) iter.Seq2[wsireader.Point, wsireader.TileResult]
}

// omeWarmer is optionally implemented by omeLevel types that support page
// pre-warming. warm() is unexported, so only same-package types (*tiledImage)
// can satisfy this; oneframe.Image (external package) is silently skipped.
type omeWarmer interface {
	warm() error
}

// omeDescriptionSuffix is the substring `is_ome` looks for at the end
// of the first page's ImageDescription. tifffile.py:10125-10129:
//
//	if self.index != 0 or not self.description:
//	    return False
//	return self.description[-10:].strip().endswith('OME>')
const omeDescriptionSuffix = "OME>"

const maxUnwrapHops = 16

// MetadataOf returns the OME-specific metadata if v is (or wraps) an OME
// reader, otherwise (nil, false). Accepts *wsireader.Slide, format.Reader
// implementations, and any type implementing UnwrapReader() any.
//
//	if md, ok := ometiff.MetadataOf(slide); ok {
//	    fmt.Println("OME images:", len(md.Images))
//	}
func MetadataOf(v any) (*OMEMetadata, bool) {
	for i := 0; v != nil && i <= maxUnwrapHops; i++ {
		if ot, ok := v.(*tiler); ok {
			return &ot.md, true
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			return nil, false
		}
		v = u.UnwrapReader()
	}
	return nil, false
}

// defaultOneFrameTileSize picks the tile size used for non-tiled
// (OneFrame) levels. Always uses the first main pyramid's base page
// TileWidth/TileLength — for byte parity with Python opentile, which
// hardcodes Size(self._base_page.tilewidth, self._base_page.tilelength)
// in OmeTiffTiler.get_level (ome_tiff_tiler.py:128) regardless of
// the user's tile_size argument. We deliberately ignore cfg.TileSize
// for OME; it's a no-op on this format.
func defaultOneFrameTileSize(pages []*tiff.Page, levelImageIndices []int) (wsireader.Size, error) {
	if len(levelImageIndices) == 0 {
		return wsireader.Size{}, errors.New("ome: cannot derive tile size — no main pyramids")
	}
	first := pages[levelImageIndices[0]]
	tw, ok := first.TileWidth()
	if !ok || tw == 0 {
		return wsireader.Size{}, errors.New("ome: first main pyramid base page has no TileWidth — cannot default OneFrame tile size")
	}
	tl, ok := first.TileLength()
	if !ok || tl == 0 {
		return wsireader.Size{}, errors.New("ome: first main pyramid base page has no TileLength")
	}
	return wsireader.Size{W: int(tw), H: int(tl)}, nil
}

// pageDims returns a page's ImageWidth/ImageLength as wsireader.Size.
func pageDims(p *tiff.Page) (wsireader.Size, error) {
	iw, ok := p.ImageWidth()
	if !ok {
		return wsireader.Size{}, errors.New("ImageWidth missing")
	}
	il, ok := p.ImageLength()
	if !ok {
		return wsireader.Size{}, errors.New("ImageLength missing")
	}
	return wsireader.Size{W: int(iw), H: int(il)}, nil
}

// levelPagesOf returns an OME main pyramid's level pages: the top-level
// page (L0), then each of its SubIFDs (L1..Ln). The TIFF-tag provider
// captures them as dirSpecs at Open time.
func levelPagesOf(file *tiff.File, basePage *tiff.Page) ([]*tiff.Page, error) {
	pages := []*tiff.Page{basePage}
	if subOffsets, ok := basePage.SubIFDOffsets(); ok {
		for _, off := range subOffsets {
			sub, err := file.PageAtOffset(off)
			if err != nil {
				return nil, fmt.Errorf("read SubIFD at %d: %w", off, err)
			}
			pages = append(pages, sub)
		}
	}
	return pages, nil
}

// buildLevels builds an OME main pyramid's levels from its level pages
// (levelPagesOf): the value-type level metadata slice and the internal
// tile-read engine slice, both in page order.
// Dispatches per-page on TileWidth: tiled pages → tiledImage,
// non-tiled JPEG pages in several strips (#60) and LZW / Deflate /
// uncompressed strips (#42) → striplevel.Level, other non-tiled pages →
// oneframe.Image.
func buildLevels(
	file *tiff.File,
	pages []*tiff.Page,
	baseSize wsireader.Size,
	baseMPP wsireader.MPP,
	oneFrameTileSize wsireader.Size,
	strips *striplevel.Cache,
) ([]wsireader.Level, []omeLevel, error) {
	valueLevels := make([]wsireader.Level, 0, len(pages))
	engines := make([]omeLevel, 0, len(pages))
	for li, p := range pages {
		tw, _ := p.TileWidth()
		if tw > 0 {
			ti, err := newTiledImage(li, p, baseSize, baseMPP, file.ReaderAt(), file.Size())
			if err != nil {
				return nil, nil, fmt.Errorf("level %d (tiled): %w", li, err)
			}
			valueLevels = append(valueLevels, wsireader.Level{
				Index:       ti.index,
				Size:        ti.size,
				TileSize:    ti.tileSize,
				Grid:        ti.grid,
				Compression: ti.compression,
				Predictor:   ti.predictor,
				MPP:         ti.mpp,
				Downsample:  float64(baseSize.W) / float64(ti.size.W),
			})
			engines = append(engines, ti)
		} else if striplevel.IsMultiStripJPEG(p) || striplevel.IsRawStrips(p, checkIntensityPalette) {
			si, err := striplevel.New(li, p, oneFrameTileSize, baseSize, baseMPP, file.ReaderAt(), file.Size(), strips)
			if err != nil {
				return nil, nil, fmt.Errorf("level %d (strips): %w", li, err)
			}
			valueLevels = append(valueLevels, wsireader.Level{
				Index:       si.Index(),
				Size:        si.Size(),
				TileSize:    si.TileSize(),
				Grid:        si.Grid(),
				Compression: si.Compression(),
				MPP:         si.MPP(),
				Downsample:  float64(baseSize.W) / float64(si.Size().W),
			})
			engines = append(engines, si)
		} else {
			of, err := newOneFrameImage(li, p, oneFrameTileSize, baseSize, baseMPP, file.ReaderAt(), file.Size())
			if err != nil {
				return nil, nil, fmt.Errorf("level %d (oneframe): %w", li, err)
			}
			sz := of.Size()
			valueLevels = append(valueLevels, wsireader.Level{
				Index:       of.Index(),
				Size:        sz,
				TileSize:    of.TileSize(),
				Grid:        of.Grid(),
				Compression: of.Compression(),
				MPP:         of.MPP(),
				Downsample:  float64(baseSize.W) / float64(sz.W),
			})
			engines = append(engines, of)
		}
	}
	return valueLevels, engines, nil
}

// omeDirSpec captures the *tiff.Page pointer and semantic role of one IFD,
// recorded at Open time so TIFFDirectories() can build the public view lazily.
// OME levels are base page + SubIFD pages returned by buildLevels; image is the
// plane's image id (pyramid order, then channel order) — NOT always 0.
type omeDirSpec struct {
	page  *tiff.Page
	typ   wsireader.DirectoryType
	image int                      // valid when typ==DirLevel; the plane's image id
	level int                      // valid when typ==DirLevel
	assoc wsireader.AssociatedType // valid when typ==DirAssociated; matches AssociatedImage.Type()
}

// tiler is the OME implementation of format.Reader.
//
// images holds the value-type wsireader.Pyramid slice (public surface).
// levels holds the per-(image, level) tile-read engines (private
// dispatch table), image being a plane's image id: its position in the
// flattened plane list (pyramid order, then channel and focal-plane
// order), which is the pyramid index for brightfield. planeLevels holds each plane's levels in
// the same order.
type tiler struct {
	md          OMEMetadata
	cross       wsireader.Metadata // v0.17 cross-format view; populated from md at Open time
	images      []wsireader.Pyramid
	levels      [][]omeLevel        // [imageID][levelIdx]
	planeLevels [][]wsireader.Level // [imageID][levelIdx]
	associated  []wsireader.AssociatedImage
	icc         []byte

	// dirSpecs captures the page→role mapping for every IFD, recorded
	// at Open time so TIFFDirectories() can build the public view lazily.
	dirSpecs []omeDirSpec

	// file is retained for Validate; may be nil for unit-test tilers.
	file *tiff.File

	// strips is the cache of assembled strip levels the striplevel.Level
	// levels share; nil for unit-test tilers.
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

func (t *tiler) Format() wsireader.Format                      { return wsireader.FormatOMETIFF }
func (t *tiler) Pyramids() []wsireader.Pyramid                 { return t.images }
func (t *tiler) AssociatedImages() []wsireader.AssociatedImage { return t.associated }
func (t *tiler) Metadata() wsireader.Metadata                  { return t.cross }
func (t *tiler) ICCProfile() []byte                            { return t.icc }
func (t *tiler) Close() error                                  { return nil }

// TIFFDirectories exposes the raw TIFF tags per IFD, lazily decoded.
// Implements wsireader's (unexported) tiffTagProvider.
//
// OME is multi-image and multichannel: each plane has its own image id
// (pyramid order, then channel order; not always 0). Level 0 is the
// base page; L1..Ln are SubIFD pages read by buildLevels. Associated
// images (macro/label/thumbnail) are stored at their OME page with the
// type string ("overview", "label", "thumbnail") that matches Type().
func (t *tiler) TIFFDirectories() []wsireader.TIFFDirectory {
	out := make([]wsireader.TIFFDirectory, 0, len(t.dirSpecs))
	for _, ds := range t.dirSpecs {
		if ds.page == nil {
			continue
		}
		out = append(out, wsireader.TIFFDirectory{
			Type:           ds.typ,
			Image:          ds.image,
			Level:          ds.level,
			AssociatedType: ds.assoc,
			Tags:           wsireader.TIFFTagsFromPage(ds.page),
		})
	}
	return out
}

func (t *tiler) Level(image, level int) (wsireader.Level, error) {
	if image < 0 || image >= len(t.planeLevels) {
		return wsireader.Level{}, wsireader.ErrImageIndexOutOfRange
	}
	lvls := t.planeLevels[image]
	if level < 0 || level >= len(lvls) {
		return wsireader.Level{}, wsireader.ErrLevelOutOfRange
	}
	return lvls[level], nil
}

func (t *tiler) WarmLevel(image, level int) error {
	eng, err := t.engine(image, level)
	if err != nil {
		return err
	}
	if w, ok := eng.(omeWarmer); ok {
		return w.warm()
	}
	return nil
}

// engine returns the tile-read engine for (image, level), validating
// bounds and returning ErrImageIndexOutOfRange / ErrLevelOutOfRange.
func (t *tiler) engine(image, level int) (omeLevel, error) {
	if image < 0 || image >= len(t.levels) {
		return nil, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levels[image]) {
		return nil, wsireader.ErrLevelOutOfRange
	}
	return t.levels[image][level], nil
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

// ImageTileLocation reports where a tile's stored bytes live in the slide
// file (#24); see wsireader.Level.TileLocation. One-frame and strip levels
// are cropped by wsireader, so only tiled levels have locations.
func (t *tiler) ImageTileLocation(image, level, tx, ty int) (int, int64, int64, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return 0, 0, 0, err
	}
	tl, ok := eng.(*tiledImage)
	if !ok {
		lv := t.planeLevels[image][level]
		if tx < 0 || ty < 0 || tx >= lv.Grid.W || ty >= lv.Grid.H {
			return 0, 0, 0, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: wsireader.ErrTileOutOfBounds}
		}
		return 0, 0, 0, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: wsireader.ErrTileNotStored}
	}
	off, n, err := tl.tileLocation(tx, ty)
	return 0, off, n, err
}

// ImageDecodedTile decodes strip levels (striplevel.Level) from their
// assembled pixels, exactly; other levels decline (fastpath.ErrUnsupported)
// and take the raw-tile path. A pixel-format error reads "ome: strip level:
// …", as it did before the strip levels moved to internal/striplevel.
func (t *tiler) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return nil, err
	}
	si, ok := eng.(*striplevel.Level)
	if !ok {
		return nil, fastpath.ErrUnsupported
	}
	img, err := si.DecodedTile(tx, ty, opts)
	if _, ok := err.(*striplevel.PixelFormatError); ok {
		return nil, fmt.Errorf("ome: %w", err)
	}
	return img, err
}

// ImageStoredCells reports a level wsireader builds (one-frame and
// strip-assembled levels) as storing no tile, so the core's
// TilesInFileOrder doesn't visit every cell of its declared grid; a tiled
// level's grid is its tile table, walked as usual.
func (t *tiler) ImageStoredCells(image, level int) ([]wsireader.Point, bool) {
	eng, err := t.engine(image, level)
	if err != nil {
		return nil, false
	}
	if _, ok := eng.(*tiledImage); ok {
		return nil, false
	}
	return nil, true
}
