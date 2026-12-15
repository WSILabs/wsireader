package ometiff

import (
	"fmt"
	"io"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// Compile-time assertion: *tiler satisfies format.Reader.
var _ format.Reader = (*tiler)(nil)

func init() {
	format.Register("ometiff", matchOMETIFF, openOMETIFFFormat)
}

// matchOMETIFF returns nil iff r is an OME TIFF (first page's
// ImageDescription ends with "OME>" after trimming whitespace from
// the last 10 bytes). Direct port of tifffile's is_ome predicate.
func matchOMETIFF(r io.ReaderAt, size int64) error {
	file, err := tiff.Open(r, size)
	if err != nil {
		return fmt.Errorf("ometiff: not a TIFF: %w", err)
	}
	pages := file.Pages()
	if len(pages) == 0 {
		return fmt.Errorf("ometiff: TIFF has no pages")
	}
	desc, ok := pages[0].ImageDescription()
	if !ok || desc == "" {
		return fmt.Errorf("ometiff: page 0 missing or empty ImageDescription")
	}
	tail := desc
	if len(tail) > 10 {
		tail = tail[len(tail)-10:]
	}
	if !strings.HasSuffix(strings.TrimSpace(tail), omeDescriptionSuffix) {
		return fmt.Errorf("ometiff: ImageDescription does not end with %q", omeDescriptionSuffix)
	}
	return nil
}

// openOMETIFFFormat constructs a format.Reader from a raw reader.
func openOMETIFFFormat(r io.ReaderAt, size int64, cfg *format.Config) (format.Reader, error) {
	file, err := tiff.Open(r, size)
	if err != nil {
		return nil, fmt.Errorf("ometiff: %w", err)
	}
	return openFromTIFFFile(file, cfg)
}

// openFromTIFFFile is the shared construction path used by both
// openOMETIFFFormat and Factory.Open.
func openFromTIFFFile(file *tiff.File, cfg *format.Config) (format.Reader, error) {
	pages := file.Pages()
	if len(pages) == 0 {
		return nil, fmt.Errorf("ome: file has no pages")
	}
	desc, ok := pages[0].ImageDescription()
	if !ok {
		return nil, fmt.Errorf("ome: page 0 missing ImageDescription")
	}
	md, err := parseOMEMetadata(desc)
	if err != nil {
		return nil, err
	}
	cls, err := classifyImages(md.Images)
	if err != nil {
		return nil, err
	}
	levelPages := make([]int, len(cls.LevelImages))
	for k, i := range cls.LevelImages {
		levelPages[k] = pageOf(md.Images, i)
		if levelPages[k] >= len(pages) {
			return nil, fmt.Errorf("ome: OME Image %d is at TIFF page %d, but there are only %d top-level pages", i, levelPages[k], len(pages))
		}
		spp, ok := pages[levelPages[k]].SamplesPerPixel()
		if !ok {
			spp = 1 // the TIFF default
		}
		if err := checkSinglePlane(md.Images[i], i, int(spp)); err != nil {
			return nil, err
		}
	}

	// Default OneFrame tile size: derive from first main pyramid's base page.
	// cfg is ignored for OME (mirrors upstream Python opentile behavior).
	oneFrameTileSize, err := defaultOneFrameTileSizeFromFile(pages, levelPages)
	if err != nil {
		return nil, err
	}

	images := make([]wsireader.Pyramid, 0, len(cls.LevelImages))
	allEngines := make([][]omeLevel, 0, len(cls.LevelImages))
	var dirSpecs []omeDirSpec
	for k, omeIdx := range cls.LevelImages {
		if levelPages[k] >= len(pages) {
			return nil, fmt.Errorf("ome: OME Image %d is at TIFF page %d, but there are only %d top-level pages", omeIdx, levelPages[k], len(pages))
		}
		basePage := pages[levelPages[k]]
		baseSize, err := pageDims(basePage)
		if err != nil {
			return nil, fmt.Errorf("ome: image %d base page: %w", omeIdx, err)
		}
		// PhysicalSizeX/Y are already in µm (converted by crossMetadata/convertToMicrons).
		baseMPP := wsireader.MPP{
			X: md.Images[omeIdx].PhysicalSizeX,
			Y: md.Images[omeIdx].PhysicalSizeY,
		}
		valueLevels, engines, levelPages, err := buildLevels(file, basePage, baseSize, baseMPP, oneFrameTileSize)
		if err != nil {
			return nil, fmt.Errorf("ome: image %d: %w", omeIdx, err)
		}
		images = append(images, wsireader.Pyramid{
			Index:  k,
			Name:   md.Images[omeIdx].Name,
			Planes: []wsireader.Plane{{Levels: valueLevels}},
		})
		allEngines = append(allEngines, engines)
		// Capture per-(image k, level li) dirSpecs. k is the pyramid index
		// (matches ImageRawTile's image parameter); levelPages[li] is the
		// actual *tiff.Page (base page for li==0, SubIFD page for li>0).
		for li, lp := range levelPages {
			dirSpecs = append(dirSpecs, omeDirSpec{page: lp, typ: wsireader.DirLevel, image: k, level: li})
		}
	}

	var associated []wsireader.AssociatedImage
	for _, spec := range []struct {
		imageType wsireader.AssociatedType
		omeIdx    int
	}{
		{wsireader.AssociatedThumbnail, cls.Thumbnail},
		{wsireader.AssociatedLabel, cls.Label},
		{wsireader.AssociatedOverview, cls.Macro},
	} {
		if spec.omeIdx < 0 {
			continue
		}
		pi := pageOf(md.Images, spec.omeIdx)
		if pi >= len(pages) {
			return nil, fmt.Errorf("ome: associated %s OME Image %d is at TIFF page %d, but there are only %d top-level pages", spec.imageType, spec.omeIdx, pi, len(pages))
		}
		a, err := newAssociatedImage(spec.imageType, pages[pi], file.ReaderAt())
		if err != nil {
			return nil, fmt.Errorf("ome: associated %s: %w", spec.imageType, err)
		}
		associated = append(associated, a)
		// Capture associated dirSpec; spec.imageType matches AssociatedImage.Type().
		dirSpecs = append(dirSpecs, omeDirSpec{page: pages[pi], typ: wsireader.DirAssociated, assoc: spec.imageType})
	}

	icc, _ := pages[0].ICCProfile()
	cross := crossMetadata(md, cls)
	return &tiler{
		md:         md,
		cross:      cross,
		images:     images,
		levels:     allEngines,
		associated: associated,
		icc:        icc,
		dirSpecs:   dirSpecs,
		file:       file,
	}, nil
}

// defaultOneFrameTileSizeFromFile picks the tile size for non-tiled
// (OneFrame) levels from the first main pyramid's base page. Mirrors
// defaultOneFrameTileSize but takes a plain pages slice + page indices.
func defaultOneFrameTileSizeFromFile(pages []*tiff.Page, levelPages []int) (wsireader.Size, error) {
	if len(levelPages) == 0 {
		return wsireader.Size{}, fmt.Errorf("ome: cannot derive tile size — no main pyramids")
	}
	if levelPages[0] >= len(pages) {
		return wsireader.Size{}, fmt.Errorf("ome: first main pyramid is at TIFF page %d, but there are only %d top-level pages", levelPages[0], len(pages))
	}
	first := pages[levelPages[0]]
	tw, ok := first.TileWidth()
	if !ok || tw == 0 {
		return wsireader.Size{}, fmt.Errorf("ome: first main pyramid base page has no TileWidth — cannot default OneFrame tile size")
	}
	tl, ok := first.TileLength()
	if !ok || tl == 0 {
		return wsireader.Size{}, fmt.Errorf("ome: first main pyramid base page has no TileLength")
	}
	return wsireader.Size{W: int(tw), H: int(tl)}, nil
}
