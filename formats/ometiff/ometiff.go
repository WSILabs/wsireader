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
	// The top-level page of each main Image's planes: its one directory, or
	// one per channel for a multichannel Image (#42).
	planePages := make([][]int, len(cls.LevelImages))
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
		if c*z*t == 1 {
			planePages[k] = []int{base}
			continue
		}
		dirs, err := channelDirs(md.Images[i], i, int(spp), c, z, t, md.UUID)
		if err != nil {
			return nil, err
		}
		for ch, d := range dirs {
			if d >= len(pages) {
				return nil, fmt.Errorf("ome: OME Image %d channel %d is at TIFF page %d, but there are only %d top-level pages", i, ch, d, len(pages))
			}
		}
		planePages[k] = dirs
	}

	// Default OneFrame tile size: derive from first main pyramid's base page.
	// cfg is ignored for OME (mirrors upstream Python opentile behavior).
	oneFrameTileSize, err := defaultOneFrameTileSizeFromFile(pages, []int{planePages[0][0]})
	if err != nil {
		return nil, err
	}

	// Planes are numbered in pyramid order, then channel order: the image id
	// the (image, level) read methods take, and the index into engines.
	images := make([]wsireader.Pyramid, 0, len(cls.LevelImages))
	var engines [][]omeLevel
	var planeLevels [][]wsireader.Level
	var dirSpecs []omeDirSpec
	for k, omeIdx := range cls.LevelImages {
		m := md.Images[omeIdx]
		multi := len(planePages[k]) > 1
		// PhysicalSizeX/Y are already in µm (converted by crossMetadata/convertToMicrons).
		baseMPP := wsireader.MPP{X: m.PhysicalSizeX, Y: m.PhysicalSizeY}
		pyr := wsireader.Pyramid{Index: k, Name: m.Name}
		bits := 0 // a multichannel Image's bits per sample, from channel 0
		for ch, pi := range planePages[k] {
			where := fmt.Sprintf("image %d", omeIdx)
			if multi {
				where = fmt.Sprintf("image %d (%q) channel %d", omeIdx, m.Name, ch)
			}
			basePage := pages[pi]
			if !multi {
				if err := checkSingleGrayPage(basePage); err != nil {
					return nil, fmt.Errorf("ome: %s: %v: %w", where, err, wsireader.ErrUnsupportedFormat)
				}
			}
			levelPages, err := levelPagesOf(file, basePage)
			if err != nil {
				return nil, fmt.Errorf("ome: %s: %w", where, err)
			}
			if multi {
				// Every level is checked before any is built: a level the
				// engines can't read is refused, not opened.
				for li, lp := range levelPages {
					at := where
					if li > 0 {
						at = fmt.Sprintf("%s level %d", where, li)
					}
					b, err := checkChannelPage(lp, file.LittleEndian())
					if err != nil {
						return nil, fmt.Errorf("ome: %s: %v: %w", at, err, wsireader.ErrUnsupportedFormat)
					}
					if bits == 0 {
						bits = b
					} else if b != bits {
						return nil, fmt.Errorf("ome: %s: %d bits per sample where channel 0 has %d: channels of different bit depths aren't supported: %w", at, b, bits, wsireader.ErrUnsupportedFormat)
					}
				}
			}
			baseSize, err := pageDims(basePage)
			if err != nil {
				return nil, fmt.Errorf("ome: %s base page: %w", where, err)
			}
			valueLevels, levelEngines, err := buildLevels(file, levelPages, baseSize, baseMPP, oneFrameTileSize)
			if err != nil {
				return nil, fmt.Errorf("ome: %s: %w", where, err)
			}
			id := len(engines)
			pyr.Planes = append(pyr.Planes, wsireader.Plane{C: ch, Levels: valueLevels})
			engines = append(engines, levelEngines)
			planeLevels = append(planeLevels, valueLevels)
			// levelPages[li] is the level's *tiff.Page (the base page for
			// li == 0, a SubIFD after), keyed by the plane's image id.
			for li, lp := range levelPages {
				dirSpecs = append(dirSpecs, omeDirSpec{page: lp, typ: wsireader.DirLevel, image: id, level: li})
			}
		}
		// A brightfield pyramid leaves Channels and FocalPlanes to the
		// Slide's defaults (one RGB channel, one focal plane).
		if multi {
			chans, err := channelsOf(m, len(planePages[k]), bits)
			if err != nil {
				return nil, fmt.Errorf("ome: image %d (%q): %v: %w", omeIdx, m.Name, err, wsireader.ErrUnsupportedFormat)
			}
			pyr.Channels = chans
			pyr.FocalPlanes = []wsireader.FocalPlane{{OffsetMicrons: 0}}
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
		md:          md,
		cross:       cross,
		images:      images,
		levels:      engines,
		planeLevels: planeLevels,
		associated:  associated,
		icc:         icc,
		dirSpecs:    dirSpecs,
		file:        file,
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
