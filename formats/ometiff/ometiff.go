package ometiff

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/striplevel"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// Compile-time assertion: *tiler satisfies format.Reader.
var _ format.Reader = (*tiler)(nil)

func init() {
	format.Register(wsireader.FormatOMETIFF, matchOMETIFF, openOMETIFFFormat)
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
	// The top-level page of each main Image's planes: its one directory, or
	// one per (channel, focal plane) for a multi-plane Image (#42).
	planePages := make([][]planeDir, len(cls.LevelImages))
	channels := make([]int, len(cls.LevelImages))
	zs := make([]int, len(cls.LevelImages))
	spps := make([]int, len(cls.LevelImages)) // samples per pixel of each base directory
	for k, i := range cls.LevelImages {
		base := pageOf(md.Images, i)
		if base >= len(pages) {
			return nil, fmt.Errorf("ome: OME Image %d is at TIFF page %d, but there are only %d top-level pages", i, base, len(pages))
		}
		spp, ok := pages[base].SamplesPerPixel()
		if !ok {
			spp = 1 // the TIFF default
		}
		c, z, t := planeCounts(md.Images[i], int(spp))
		channels[k], zs[k], spps[k] = c, z, int(spp)
		if c*z*t == 1 {
			planePages[k] = []planeDir{{dir: base}}
			continue
		}
		planes, err := imagePlanes(md.Images[i], i, int(spp), c, z, t, md.UUID, len(pages))
		if err != nil {
			return nil, err
		}
		for _, pd := range planes {
			if pd.dir >= len(pages) {
				return nil, fmt.Errorf("ome: OME Image %d %s is at TIFF page %d, but there are only %d top-level pages", i, planeName(pd, z), pd.dir, len(pages))
			}
		}
		planePages[k] = planes
	}

	// The first main pyramid's base tile size (zero when its base isn't
	// tiled), which levels stored in strips take; see stripTileSize.
	firstTileSize, err := pageTileSize(pages[planePages[0][0].dir])
	if err != nil {
		return nil, fmt.Errorf("ome: first main pyramid base page: %w", err)
	}

	// Planes are numbered in pyramid order, then channel order: the image id
	// the (image, level) read methods take, and the index into engines.
	strips := striplevel.NewCache(striplevel.DefaultCacheBytes)
	images := make([]wsireader.Pyramid, 0, len(cls.LevelImages))
	var engines [][]omeLevel
	var planeLevels [][]wsireader.Level
	var dirSpecs []omeDirSpec
	for k, omeIdx := range cls.LevelImages {
		m := md.Images[omeIdx]
		multi := len(planePages[k]) > 1
		// A multi-plane Image holds gray planes (channels, focal planes or
		// both), each read as Gray8 or Gray16, or the focal planes of an RGB
		// Image (#122), each read as a brightfield pyramid is.
		rgbZ := multi && spps[k] != 1
		gray := multi && !rgbZ
		// PhysicalSizeX/Y are in their own units (µm when none is given);
		// Bio-Formats writes mm for a DICOM source (#122).
		baseMPP := wsireader.MPP{
			X: convertToMicrons(m.PhysicalSizeX, m.PhysicalSizeXUnit),
			Y: convertToMicrons(m.PhysicalSizeY, m.PhysicalSizeYUnit),
		}
		pyr := wsireader.Pyramid{Index: k, Name: m.Name}
		oneFrameTileSize, err := stripTileSize(pages[planePages[k][0].dir], gray, firstTileSize, cfg)
		if err != nil {
			return nil, fmt.Errorf("ome: image %d: %w", omeIdx, err)
		}
		bits := 0 // a multi-plane Image's bits per sample, from its first plane
		for _, pd := range planePages[k] {
			where := fmt.Sprintf("image %d", omeIdx)
			if multi {
				where = fmt.Sprintf("image %d (%q) %s", omeIdx, m.Name, planeName(pd, zs[k]))
			}
			basePage := pages[pd.dir]
			if !multi {
				if err := checkSingleGrayPage(basePage); err != nil {
					return nil, fmt.Errorf("ome: %s: %v: %w", where, err, wsireader.ErrUnsupportedFormat)
				}
			}
			levelPages, err := levelPagesOf(file, basePage)
			if err != nil {
				return nil, fmt.Errorf("ome: %s: %w", where, err)
			}
			if rgbZ {
				// Every level of every plane is RGB8, or none opens.
				for li, lp := range levelPages {
					if err := checkRGBPlanePage(lp); err != nil {
						return nil, fmt.Errorf("ome: %s: %v: %w", levelName(where, li), err, wsireader.ErrUnsupportedFormat)
					}
				}
			}
			if gray {
				// Every level is checked before any is built: a level the
				// engines can't read is refused, not opened.
				for li, lp := range levelPages {
					at := levelName(where, li)
					b, err := checkChannelPage(lp, file.LittleEndian())
					if err != nil {
						return nil, fmt.Errorf("ome: %s: %v: %w", at, err, wsireader.ErrUnsupportedFormat)
					}
					if bits == 0 {
						bits = b
					} else if b != bits {
						return nil, fmt.Errorf("ome: %s: %d bits per sample where the first plane has %d: planes of different bit depths aren't supported: %w", at, b, bits, wsireader.ErrUnsupportedFormat)
					}
				}
			}
			baseSize, err := pageDims(basePage)
			if err != nil {
				return nil, fmt.Errorf("ome: %s base page: %w", where, err)
			}
			valueLevels, levelEngines, err := buildLevels(file, levelPages, baseSize, baseMPP, oneFrameTileSize, strips)
			if err != nil {
				return nil, fmt.Errorf("ome: %s: %w", where, err)
			}
			id := len(engines)
			pyr.Planes = append(pyr.Planes, wsireader.Plane{C: pd.c, Z: pd.z, Levels: valueLevels})
			engines = append(engines, levelEngines)
			planeLevels = append(planeLevels, valueLevels)
			// levelPages[li] is the level's *tiff.Page (the base page for
			// li == 0, a SubIFD after), keyed by the plane's image id.
			for li, lp := range levelPages {
				dirSpecs = append(dirSpecs, omeDirSpec{page: lp, typ: wsireader.DirLevel, image: id, level: li})
			}
		}
		// A brightfield pyramid leaves Channels and FocalPlanes to the
		// Slide's defaults (one RGB channel, one focal plane); RGB focal
		// planes keep the channel default.
		if gray {
			chans, err := channelsOf(m, channels[k], bits)
			if err != nil {
				return nil, fmt.Errorf("ome: image %d (%q): %v: %w", omeIdx, m.Name, err, wsireader.ErrUnsupportedFormat)
			}
			pyr.Channels = chans
		}
		if multi {
			pyr.FocalPlanes = focalPlanes(m, zs[k])
			pyr.NominalFocalPlane = nominalFocalPlane(zs[k])
			pyr.FocalPlaneSpacingUnknown = spacingUnknown(m, zs[k])
		}
		images = append(images, pyr)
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
		a, err := newAssociatedImage(spec.imageType, pages[pi], file.ReaderAt(), file.Size())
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
		md:          md,
		cross:       cross,
		images:      images,
		levels:      engines,
		planeLevels: planeLevels,
		associated:  associated,
		icc:         icc,
		dirSpecs:    dirSpecs,
		file:        file,
		strips:      strips,
	}, nil
}

// channelsOf lists a multichannel Image's n channels, one sample of bits
// (8 or 16, from the directories) each, with the name and color its
// <Channel> elements give (in C order). BitsStored is SignificantBits when
// the OME gives one that fits, else bits. A 16-bit channel claiming 8 or
// fewer significant bits is refused: its plane would read as Gray8 from
// 16-bit samples.
func channelsOf(m OMEImage, n, bits int) ([]wsireader.Channel, error) {
	stored := bits
	if sb := m.SignificantBits; sb >= 1 && sb <= bits {
		if bits == 16 && sb <= 8 {
			return nil, fmt.Errorf("SignificantBits %d in 16-bit channels: not supported until a sample needs it (#42)", sb)
		}
		stored = sb
	}
	out := make([]wsireader.Channel, n)
	for c := range out {
		ch := wsireader.Channel{Samples: 1, BitsStored: stored, Component: -1}
		if c < len(m.ChannelNames) {
			ch.Name = m.ChannelNames[c]
		}
		if c < len(m.ChannelColors) && m.ChannelColors[c] != nil {
			col := *m.ChannelColors[c]
			ch.Color = &col
		}
		out[c] = ch
	}
	return out, nil
}

// levelName names level li of a plane (where) in errors; level 0 is the
// plane itself.
func levelName(where string, li int) string {
	if li > 0 {
		return fmt.Sprintf("%s level %d", where, li)
	}
	return where
}

// planeName names a plane of a multi-plane Image in errors: its channel,
// and its focal plane when the Image has more than one.
func planeName(pd planeDir, z int) string {
	if z > 1 {
		return fmt.Sprintf("channel %d focal plane %d", pd.c, pd.z)
	}
	return fmt.Sprintf("channel %d", pd.c)
}

// stripOnlyTileSize is the tile size of a pyramid stored only in strips
// when the caller sets none (WithTileSize): NDPI's default.
var stripOnlyTileSize = wsireader.Size{W: 512, H: 512}

// stripTileSize is the tile size of a pyramid's levels stored in strips
// (striplevel.Level) or as one frame, which have none of their own:
//
//   - A gray channel or Z pyramid (grayPlanes) whose base page is stored in
//     strips takes the caller's tile size (WithTileSize), else
//     stripOnlyTileSize: retina_large stores every level of its 192 planes
//     so (#42 step 5).
//   - Otherwise the first main pyramid's base tile size (first), as upstream
//     opentile takes it, cfg ignored; failing that (the first base isn't
//     tiled), the pyramid's own base tile size.
//   - A brightfield pyramid stored only in strips gets neither and is
//     refused, the boundary pinned since opentile-go#24 (no sample). RGB
//     focal planes (#122) are brightfield here: no sample stores them in
//     strips.
func stripTileSize(base *tiff.Page, grayPlanes bool, first wsireader.Size, cfg *format.Config) (wsireader.Size, error) {
	own, err := pageTileSize(base)
	if err != nil {
		return wsireader.Size{}, fmt.Errorf("base page: %w", err)
	}
	if own == (wsireader.Size{}) && grayPlanes && base.HasTag(tiff.TagStripOffsets) {
		if cfg != nil && cfg.HasTileSize && cfg.TileSize.W > 0 && cfg.TileSize.H > 0 {
			return cfg.TileSize, nil
		}
		return stripOnlyTileSize, nil
	}
	if first != (wsireader.Size{}) {
		return first, nil
	}
	if own != (wsireader.Size{}) {
		return own, nil
	}
	return wsireader.Size{}, errors.New("base page has no TileWidth — cannot default OneFrame tile size")
}

// pageTileSize is a page's TileWidth × TileLength, the zero Size when it
// isn't tiled.
func pageTileSize(p *tiff.Page) (wsireader.Size, error) {
	tw, ok := p.TileWidth()
	if !ok || tw == 0 {
		return wsireader.Size{}, nil
	}
	tl, ok := p.TileLength()
	if !ok || tl == 0 {
		return wsireader.Size{}, errors.New("TileWidth without TileLength")
	}
	return wsireader.Size{W: int(tw), H: int(tl)}, nil
}
