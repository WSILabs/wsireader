package leicascn

import (
	"errors"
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
	format.Register(wsireader.FormatLeicaSCN, matchLeicaSCN, openLeicaSCNFormat)
}

// matchLeicaSCN returns nil iff r is a Leica SCN BigTIFF (IFD 0's
// ImageDescription contains the SCN schema URN).
func matchLeicaSCN(r io.ReaderAt, size int64) error {
	file, err := tiff.Open(r, size)
	if err != nil {
		return fmt.Errorf("leicascn: not a TIFF: %w", err)
	}
	pages := file.Pages()
	if len(pages) == 0 {
		return errors.New("leicascn: TIFF has no pages")
	}
	desc, ok := pages[0].ImageDescription()
	if !ok || !strings.Contains(desc, SchemaURN) {
		return errors.New("leicascn: ImageDescription does not contain SCN schema URN")
	}
	return nil
}

// openLeicaSCNFormat constructs a format.Reader from a raw reader.
func openLeicaSCNFormat(r io.ReaderAt, size int64, cfg *format.Config) (format.Reader, error) {
	file, err := tiff.Open(r, size)
	if err != nil {
		return nil, fmt.Errorf("leicascn: %w", err)
	}
	return openFromTIFFFile(file, cfg)
}

// openFromTIFFFile is the shared construction path used by both
// openLeicaSCNFormat and Factory.Open.
func openFromTIFFFile(file *tiff.File, cfg *format.Config) (format.Reader, error) {
	pages := file.Pages()
	if len(pages) == 0 {
		return nil, errors.New("leicascn: file has no pages")
	}
	desc, ok := pages[0].ImageDescription()
	if !ok {
		return nil, errors.New("leicascn: missing IFD 0 ImageDescription")
	}
	c, err := ParseDescription(desc)
	if err != nil {
		return nil, err // names the reader already
	}

	// Partition <image> elements: view==collection → auxiliary, else → main.
	var auxs, mains []Image
	for _, img := range c.Images {
		if IsAuxiliary(img, c) {
			auxs = append(auxs, img)
		} else {
			mains = append(mains, img)
		}
	}
	if len(mains) == 0 {
		return nil, fmt.Errorf("leicascn: no main scan <image> elements (file has only %d auxiliaries)",
			len(auxs))
	}

	// Build AssociatedImages from auxiliaries.
	r := file.ReaderAt()
	seenIFDs := make(map[int]bool)
	var dirSpecs []scnDirSpec

	var associated []wsireader.AssociatedImage
	for _, aux := range auxs {
		a, err := newAssociatedImage(aux, file, r)
		if err != nil {
			if errors.Is(err, errUnsupportedAuxiliary) {
				// All dimension IFDs for this skipped auxiliary become DirOther.
				for _, d := range aux.Dimensions {
					if d.IFD >= 0 && d.IFD < len(pages) && !seenIFDs[d.IFD] {
						dirSpecs = append(dirSpecs, scnDirSpec{page: pages[d.IFD], typ: wsireader.DirOther})
						seenIFDs[d.IFD] = true
					}
				}
				continue
			}
			return nil, fmt.Errorf("leicascn: auxiliary %q: %w", aux.Name, err)
		}
		associated = append(associated, a)
		// Identify the representative IFD: lowest-resolution dimension
		// (smallest pixel area), mirroring newAssociatedImage's lo selection.
		lo := aux.Dimensions[0]
		for _, d := range aux.Dimensions[1:] {
			if int64(d.SizeX)*int64(d.SizeY) < int64(lo.SizeX)*int64(lo.SizeY) {
				lo = d
			}
		}
		if lo.IFD >= 0 && lo.IFD < len(pages) && !seenIFDs[lo.IFD] {
			dirSpecs = append(dirSpecs, scnDirSpec{page: pages[lo.IFD], typ: wsireader.DirAssociated, assoc: wsireader.AssociatedOverview})
			seenIFDs[lo.IFD] = true
		}
		// Remaining aux dimension IFDs become DirOther.
		for _, d := range aux.Dimensions {
			if d.IFD == lo.IFD {
				continue
			}
			if d.IFD >= 0 && d.IFD < len(pages) && !seenIFDs[d.IFD] {
				dirSpecs = append(dirSpecs, scnDirSpec{page: pages[d.IFD], typ: wsireader.DirOther})
				seenIFDs[d.IFD] = true
			}
		}
	}

	// The printed label: the bottom of the first brightfield collection
	// photo (#8). A fluorescence collection photo doesn't show the label.
	for _, aux := range auxs {
		if aux.IlluminationSource != "brightfield" {
			continue
		}
		l, err := newLabelImage(aux, file, r)
		if err != nil {
			return nil, err
		}
		if l != nil {
			associated = append(associated, l)
		}
		break
	}

	// Focal planes: no SCN sample has a <dimension z>, so one is refused
	// rather than read as another level or channel (#42).
	for _, m := range mains {
		for _, d := range m.Dimensions {
			if d.Z != 0 {
				return nil, fmt.Errorf("leicascn: image %q: focal plane z=%d: SCN focal planes aren't supported until a sample needs them (#42): %w",
					m.Name, d.Z, wsireader.ErrUnsupportedFormat)
			}
		}
	}

	// Compose the multi-region pyramid.
	composite, err := ComposePyramid(mains, c)
	if err != nil {
		return nil, err // ErrUnsupportedSCN names the reader
	}
	if err := checkDistinctIFDs(composite); err != nil {
		return nil, err
	}
	sizeC := 1
	if len(composite) > 0 {
		sizeC = composite[0].SizeC
	}
	// A fluorescence main scan with several channels (#42 step 3) opens
	// as one plane per channel, each a Gray8 pyramid of its own IFDs.
	channelPlanes := sizeC > 1
	if channelPlanes {
		if err := checkChannelScan(mains, composite, pages); err != nil {
			return nil, fmt.Errorf("leicascn: %w", err)
		}
	}

	// Build per-level compositeLevels (one per channel plane) and
	// value-type Level metadata. While doing so, capture dirSpecs: a
	// brightfield level's canonical IFD (region 0 / channel 0) becomes
	// DirLevel and every other region IFD at that level DirOther; a
	// channel plane's IFD becomes DirLevel of that plane.
	nPlanes := 1
	if channelPlanes {
		nPlanes = sizeC
	}
	blanks := &blankTiles{} // one per slide, shared by its levels
	levelImpls := make([][]*compositeLevel, nPlanes)
	planeLevels := make([][]wsireader.Level, nPlanes)
	var l0Width int
	for li, cl := range composite {
		regions := make([]*tiledRegion, len(cl.Regions))
		for ri, rl := range cl.Regions {
			tr, err := newTiledRegion(rl, file, r)
			if err != nil {
				return nil, fmt.Errorf("leicascn: L%d region %d: %w", li, ri, err)
			}
			regions[ri] = tr
			// Capture dirSpecs for this region's IFDs.
			for chi, ifdIdx := range rl.IFDPerChannel {
				if ifdIdx < 0 || ifdIdx >= len(pages) || seenIFDs[ifdIdx] {
					continue
				}
				switch {
				case channelPlanes && ri == 0:
					dirSpecs = append(dirSpecs, scnDirSpec{page: pages[ifdIdx], typ: wsireader.DirLevel, image: chi, level: li})
				case !channelPlanes && ri == 0 && chi == 0:
					// Canonical page for this composite level.
					dirSpecs = append(dirSpecs, scnDirSpec{page: pages[ifdIdx], typ: wsireader.DirLevel, level: li})
				default:
					dirSpecs = append(dirSpecs, scnDirSpec{page: pages[ifdIdx], typ: wsireader.DirOther})
				}
				seenIFDs[ifdIdx] = true
			}
		}
		for pi := 0; pi < nPlanes; pi++ {
			cmpl, err := newCompositeLevel(li, li, pi, cl, regions, blanks)
			if err != nil {
				return nil, fmt.Errorf("leicascn: L%d composite: %w", li, err)
			}
			if li == 0 && pi == 0 {
				l0Width = cmpl.size.W
			}
			levelImpls[pi] = append(levelImpls[pi], cmpl)
			lvl := wsireader.Level{
				Index:       li,
				Size:        cmpl.size,
				TileSize:    cmpl.tileSize,
				Grid:        cmpl.grid,
				Compression: cmpl.compression,
				Downsample:  float64(l0Width) / float64(cmpl.size.W),
			}
			if cmpl.stitched {
				// Several regions (#152): the grid stacks their tiles, and
				// region reads place them through stitchedTiler.
				lvl.OverlapMode = wsireader.OverlapStitched
				lvl.Overlapping = true
			}
			planeLevels[pi] = append(planeLevels[pi], lvl)
		}
	}

	// Capture any remaining IFDs (not surfaced as a level or associated image)
	// as DirOther.
	for i, pg := range pages {
		if !seenIFDs[i] {
			dirSpecs = append(dirSpecs, scnDirSpec{page: pg, typ: wsireader.DirOther})
		}
	}

	icc, _ := pages[0].ICCProfile()
	md := buildMetadata(c, auxs, mains, desc)

	pyr := wsireader.Pyramid{Name: "", Index: 0}
	if len(composite) > 0 && len(planeLevels) > 0 && len(planeLevels[0]) > 0 {
		pyr.Regions = regionsOf(composite[0], planeLevels[0][0].Size)
	}
	for pi := range planeLevels {
		pyr.Planes = append(pyr.Planes, wsireader.Plane{C: pi, Levels: planeLevels[pi]})
	}
	// A brightfield pyramid leaves Channels and FocalPlanes to the Slide's
	// defaults (one RGB channel, one focal plane).
	if channelPlanes {
		pyr.Channels = channelsOf(md.Channels, sizeC)
		pyr.FocalPlanes = []wsireader.FocalPlane{{OffsetMicrons: 0}}
	}
	images := []wsireader.Pyramid{pyr}

	t := &tiler{
		md:         md,
		levelImpls: levelImpls,
		images:     images,
		associated: associated,
		icc:        icc,
		sizeC:      sizeC,
		channels:   md.Channels,
		dirSpecs:   dirSpecs,
		file:       file,
	}
	// A slide of several regions gets the compositing layout; one of a
	// single region keeps the regular tile grid in region reads.
	if len(composite) > 0 && len(composite[0].Regions) > 1 {
		return &stitchedTiler{t}, nil
	}
	return t, nil
}

// regionsOf returns the main scans of composite level 0 (cl) as the
// pyramid's regions (#145), in document order: where the level draws each
// one, so clipped to the level's size. ComposePyramid rounds a region's
// offset and the level's size separately, so a region at a half-pixel
// offset can end a pixel past the level, which draws only what fits. A
// region with nothing inside the level is left out.
func regionsOf(cl CompositeLevel, size wsireader.Size) []wsireader.Region {
	var out []wsireader.Region
	for _, r := range cl.Regions {
		x0, y0 := max(r.OffsetX, 0), max(r.OffsetY, 0)
		x1, y1 := min(r.OffsetX+r.PixelSizeX, size.W), min(r.OffsetY+r.PixelSizeY, size.H)
		if x1 <= x0 || y1 <= y0 {
			continue
		}
		out = append(out, wsireader.Region{
			Origin: wsireader.Point{X: x0, Y: y0},
			Size:   wsireader.Size{W: x1 - x0, H: y1 - y0},
		})
	}
	return out
}
