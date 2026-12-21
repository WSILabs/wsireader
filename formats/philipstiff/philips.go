package philipstiff

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// Compile-time assertion: *tiler satisfies format.Reader.
var _ format.Reader = (*tiler)(nil)

func init() {
	format.Register(wsireader.FormatPhilipsTIFF, matchPhilips, openPhilips)
}

// philipsSoftwarePrefix is the literal prefix on the Software tag (305)
// that identifies a Philips IntelliSite Pathology Solution scan.
// Upstream tifffile keys detection off this:
//
//	software[:10] == 'Philips DP' AND description[-16:].strip().endswith('</DataObject>')
const philipsSoftwarePrefix = "Philips DP"

// philipsDescriptionSuffix is the closing tag of the DICOM-XML blob
// Philips writes into the ImageDescription tag (270). Upstream pins
// detection on the suffix to avoid false positives from generic
// </DataObject>-bearing XML in non-Philips TIFFs.
const philipsDescriptionSuffix = "</DataObject>"

// matchPhilips returns nil iff r is a Philips TIFF file.
func matchPhilips(r io.ReaderAt, size int64) error {
	file, err := tiff.Open(r, size)
	if err != nil {
		return fmt.Errorf("philips: not a TIFF: %w", err)
	}
	pages := file.Pages()
	if len(pages) == 0 {
		return errors.New("philips: TIFF has no pages")
	}
	sw, ok := pages[0].Software()
	if !ok || !strings.HasPrefix(sw, philipsSoftwarePrefix) {
		return errors.New("philips: Software tag does not start with Philips DP")
	}
	desc, ok := pages[0].ImageDescription()
	if !ok {
		return errors.New("philips: ImageDescription missing")
	}
	if !strings.HasSuffix(strings.TrimSpace(desc), philipsDescriptionSuffix) {
		return errors.New("philips: ImageDescription does not end with </DataObject>")
	}
	return nil
}

// openPhilips constructs a format.Reader from a raw reader. It re-parses
// the TIFF (matchPhilips already parsed it; header-only reads are cheap).
func openPhilips(r io.ReaderAt, size int64, cfg *format.Config) (format.Reader, error) {
	file, err := tiff.Open(r, size)
	if err != nil {
		return nil, fmt.Errorf("philips: %w", err)
	}
	return openFromTIFFFile(file, cfg)
}

// openFromTIFFFile is the shared construction path used by both openPhilips
// and Factory.Open.
func openFromTIFFFile(file *tiff.File, cfg *format.Config) (format.Reader, error) {
	pages := file.Pages()
	if len(pages) == 0 {
		return nil, fmt.Errorf("philips: file has no pages")
	}

	desc, ok := pages[0].ImageDescription()
	if !ok {
		return nil, fmt.Errorf("philips: base page missing ImageDescription")
	}

	md, err := parseMetadata(desc)
	if err != nil {
		return nil, err
	}

	// Raw on-disk page-0 dims drive computeCorrectedSizes. The corrected
	// sizes apply to tiled pages in document order.
	baseRawW, ok := pages[0].ImageWidth()
	if !ok {
		return nil, fmt.Errorf("philips: base page missing ImageWidth")
	}
	baseRawH, ok := pages[0].ImageLength()
	if !ok {
		return nil, fmt.Errorf("philips: base page missing ImageLength")
	}
	correctedSizes, err := computeCorrectedSizes(desc, int(baseRawW), int(baseRawH))
	if err != nil {
		return nil, err
	}

	// Classify pages into Levels / Macro / Label / Thumbnail.
	metas := make([]philipsPageMeta, len(pages))
	for i, p := range pages {
		_, tiled := p.TileWidth()
		d, _ := p.ImageDescription()
		metas[i] = philipsPageMeta{Tiled: tiled, Description: d}
	}
	class, err := classifyPages(metas)
	if err != nil {
		return nil, err
	}

	// baseSize and baseMPP for the pyramid: corrected page-0 dims and
	// the DICOM_PIXEL_SPACING-derived microns/pixel.
	if len(correctedSizes) == 0 {
		return nil, fmt.Errorf("philips: no corrected pyramid sizes (need ≥2 DICOM_PIXEL_SPACING entries)")
	}
	baseSize := wsireader.Size{
		W: correctedSizes[0][0],
		H: correctedSizes[0][1],
	}
	// PixelSpacing is in mm; convert to µm for Level.MPP.
	baseMPP := wsireader.MPP{
		X: md.PixelSpacing[0] * 1000.0, // mm → µm
		Y: md.PixelSpacing[1] * 1000.0,
	}

	tiledLevels := make([]*tiledImage, 0, len(class.Levels))
	valueLevels := make([]wsireader.Level, 0, len(class.Levels))
	var dirSpecs []philipsDirSpec
	seenPages := make(map[int]bool)
	for k, pageIdx := range class.Levels {
		var levelSize wsireader.Size
		if k < len(correctedSizes) {
			levelSize = wsireader.Size{W: correctedSizes[k][0], H: correctedSizes[k][1]}
		} else {
			// More tiled pages than PS entries → fall back to on-disk dims.
			iw, _ := pages[pageIdx].ImageWidth()
			il, _ := pages[pageIdx].ImageLength()
			levelSize = wsireader.Size{W: int(iw), H: int(il)}
		}
		lvl, err := newTiledImage(k, pages[pageIdx], levelSize, baseSize, baseMPP, file.ReaderAt(), file.Size(), cfg)
		if err != nil {
			return nil, fmt.Errorf("philips: page %d (level %d): %w", pageIdx, k, err)
		}
		tiledLevels = append(tiledLevels, lvl)
		valueLevels = append(valueLevels, wsireader.Level{
			Index:       lvl.index,
			Size:        lvl.size,
			TileSize:    lvl.tileSize,
			Grid:        lvl.grid,
			Compression: lvl.compression,
			Predictor:   lvl.predictor,
			MPP:         lvl.mpp,
			Downsample:  float64(baseSize.W) / float64(lvl.size.W),
		})
		dirSpecs = append(dirSpecs, philipsDirSpec{pageIdx: pageIdx, typ: wsireader.DirLevel, level: k})
		seenPages[pageIdx] = true
	}

	// Associated images: emit in upstream's accessor order — thumbnail,
	// label, overview (Philips's "Macro"). Any of the three may be
	// absent; absent types are simply not emitted.
	var associated []wsireader.AssociatedImage
	for _, spec := range []struct {
		imageType wsireader.AssociatedType
		pageIdx   int
	}{
		{wsireader.AssociatedThumbnail, class.Thumbnail},
		{wsireader.AssociatedLabel, class.Label},
		{wsireader.AssociatedOverview, class.Macro},
	} {
		if spec.pageIdx < 0 {
			continue
		}
		a, err := newAssociatedImage(spec.imageType, pages[spec.pageIdx], file.ReaderAt(), file.Size())
		if err != nil {
			return nil, fmt.Errorf("philips: associated %s (page %d): %w", spec.imageType, spec.pageIdx, err)
		}
		associated = append(associated, a)
		dirSpecs = append(dirSpecs, philipsDirSpec{pageIdx: spec.pageIdx, typ: wsireader.DirAssociated, assoc: spec.imageType})
		seenPages[spec.pageIdx] = true
	}
	// Capture orphan pages (IFDs not surfaced as a level or associated image).
	for i := range pages {
		if !seenPages[i] {
			dirSpecs = append(dirSpecs, philipsDirSpec{pageIdx: i, typ: wsireader.DirOther})
		}
	}

	icc, _ := pages[0].ICCProfile()
	images := []wsireader.Pyramid{{
		Name:   "",
		Index:  0,
		Planes: []wsireader.Plane{{Levels: valueLevels}},
	}}
	return &tiler{
		md:          md,
		tiledLevels: tiledLevels,
		images:      images,
		associated:  associated,
		icc:         icc,
		baseSize:    baseSize,
		baseMPP:     baseMPP,
		file:        file,
		dirSpecs:    dirSpecs,
	}, nil
}

// philipsDirSpec captures the physical page index and semantic role of one IFD,
// recorded at Open time so TIFFDirectories() can build the public view lazily.
type philipsDirSpec struct {
	pageIdx int
	typ     wsireader.DirectoryType
	level   int                      // valid when typ==DirLevel
	assoc   wsireader.AssociatedType // valid when typ==DirAssociated; matches AssociatedImage.Type()
}

// tiler is the Philips implementation of format.Reader.
type tiler struct {
	md          Metadata
	tiledLevels []*tiledImage
	images      []wsireader.Pyramid
	associated  []wsireader.AssociatedImage
	icc         []byte
	baseSize    wsireader.Size
	baseMPP     wsireader.MPP
	file        *tiff.File       // retained for lazy TIFF-tag exposure
	dirSpecs    []philipsDirSpec // page→role mapping captured at Open
}

func (t *tiler) Format() wsireader.Format                      { return wsireader.FormatPhilipsTIFF }
func (t *tiler) Pyramids() []wsireader.Pyramid                 { return t.images }
func (t *tiler) AssociatedImages() []wsireader.AssociatedImage { return t.associated }
func (t *tiler) Metadata() wsireader.Metadata                  { return t.md.Metadata }
func (t *tiler) ICCProfile() []byte                            { return t.icc }
func (t *tiler) Close() error                                  { return nil }

// TIFFDirectories exposes the raw TIFF tags per IFD, lazily decoded.
// Implements wsireader's (unexported) tiffTagProvider.
func (t *tiler) TIFFDirectories() []wsireader.TIFFDirectory {
	if t.file == nil {
		return nil
	}
	pages := t.file.Pages()
	out := make([]wsireader.TIFFDirectory, 0, len(t.dirSpecs))
	for _, ds := range t.dirSpecs {
		if ds.pageIdx < 0 || ds.pageIdx >= len(pages) {
			continue
		}
		out = append(out, wsireader.TIFFDirectory{
			Type:           ds.typ,
			Image:          0, // Philips TIFF is single-image
			Level:          ds.level,
			AssociatedType: ds.assoc,
			Tags:           wsireader.TIFFTagsFromPage(pages[ds.pageIdx]),
		})
	}
	return out
}

func (t *tiler) Level(image, level int) (wsireader.Level, error) {
	if image != 0 || image >= len(t.images) {
		return wsireader.Level{}, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.tiledLevels) {
		return wsireader.Level{}, wsireader.ErrLevelOutOfRange
	}
	return t.images[image].Planes[0].Levels[level], nil
}

func (t *tiler) WarmLevel(image, level int) error {
	if image != 0 {
		return wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.tiledLevels) {
		return wsireader.ErrLevelOutOfRange
	}
	return t.tiledLevels[level].warm()
}

func (t *tiler) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	if image != 0 {
		return nil, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.tiledLevels) {
		return nil, wsireader.ErrLevelOutOfRange
	}
	return t.tiledLevels[level].Tile(tx, ty)
}

func (t *tiler) ImageRawTileInto(image, level, tx, ty int, dst []byte) (int, error) {
	if image != 0 {
		return 0, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.tiledLevels) {
		return 0, wsireader.ErrLevelOutOfRange
	}
	return t.tiledLevels[level].TileInto(tx, ty, dst)
}

func (t *tiler) ImageTileMaxSize(image, level int) int {
	if image != 0 || level < 0 || level >= len(t.tiledLevels) {
		return 0
	}
	return t.tiledLevels[level].TileMaxSize()
}

func (t *tiler) ImageTilePrefix(image, level int) []byte {
	if image != 0 || level < 0 || level >= len(t.tiledLevels) {
		return nil
	}
	return t.tiledLevels[level].TilePrefix()
}

func (t *tiler) ImageTileBodyMaxSize(image, level int) int {
	if image != 0 || level < 0 || level >= len(t.tiledLevels) {
		return 0
	}
	return t.tiledLevels[level].TileBodyMaxSize()
}

func (t *tiler) ImageTileBodyInto(image, level, tx, ty int, dst []byte) (int, error) {
	if image != 0 {
		return 0, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.tiledLevels) {
		return 0, wsireader.ErrLevelOutOfRange
	}
	return t.tiledLevels[level].TileBodyInto(tx, ty, dst)
}

func (t *tiler) ImageTileReader(image, level, tx, ty int) (io.ReadCloser, error) {
	if image != 0 {
		return nil, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.tiledLevels) {
		return nil, wsireader.ErrLevelOutOfRange
	}
	return t.tiledLevels[level].TileReader(tx, ty)
}

func (t *tiler) ImageRangeTiles(ctx context.Context, image, level int) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	if image != 0 || level < 0 || level >= len(t.tiledLevels) {
		return func(yield func(wsireader.Point, wsireader.TileResult) bool) {}
	}
	return t.tiledLevels[level].Tiles(ctx)
}

const maxUnwrapHops = 16

// MetadataOf returns the Philips-specific metadata if v is (or wraps) a Philips
// reader, otherwise (nil, false). Accepts *wsireader.Slide, format.Reader
// implementations, and any type implementing UnwrapReader() any.
//
//	if md, ok := philipstiff.MetadataOf(slide); ok {
//	    fmt.Println(md.PixelSpacing, md.BitsAllocated)
//	}
func MetadataOf(v any) (*Metadata, bool) {
	for i := 0; v != nil && i <= maxUnwrapHops; i++ {
		if pt, ok := v.(*tiler); ok {
			return &pt.md, true
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			return nil, false
		}
		v = u.UnwrapReader()
	}
	return nil, false
}

// ImageTileLocation reports where a tile's stored bytes live in the slide
// file (#24); see wsireader.Level.TileLocation.
func (t *tiler) ImageTileLocation(image, level, tx, ty int) (int, int64, int64, error) {
	if image != 0 {
		return 0, 0, 0, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.tiledLevels) {
		return 0, 0, 0, wsireader.ErrLevelOutOfRange
	}
	off, n, err := t.tiledLevels[level].tileLocation(tx, ty)
	return 0, off, n, err
}
