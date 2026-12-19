package qptiff

import (
	"errors"
	"fmt"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// ImageType values (the format note, Table 3).
const (
	typeFull      = "FullResolution"
	typeReduced   = "ReducedResolution"
	typeThumbnail = "Thumbnail"
	typeOverview  = "Overview"
	typeLabel     = "Label"
)

// TIFF tags read here that internal/tiff has no constant for.
const (
	tagPlanarConfiguration uint16 = 284
	tagSampleFormat        uint16 = 339
)

// layout is a scan's directories by role: levels[l][b] is the directory of
// band b at level l (one band for brightfield), the associated images'
// directories -1 when absent.
type layout struct {
	bands     int
	rgb       bool // brightfield: one RGB band
	levels    [][]int
	thumbnail int
	overview  int
	label     int
}

// Open errors take one of two sentinels. A file whose TIFF structure is
// broken (a missing required tag, a data table that doesn't match its
// image or runs past the end of the file) wraps wsireader.ErrInvalidTIFF;
// a well-formed file laid out or stored in a way the reader doesn't read
// wraps wsireader.ErrUnsupportedFormat.

// refuse is an open error for a file the reader won't read: it wraps
// wsireader.ErrUnsupportedFormat.
func refuse(format string, args ...any) error {
	return fmt.Errorf("qptiff: "+format+": %w", append(args, wsireader.ErrUnsupportedFormat)...)
}

// invalid is the cause of an open error for broken TIFF structure: it wraps
// wsireader.ErrInvalidTIFF. reject adds the reader's prefix and where.
func invalid(format string, args ...any) error {
	return fmt.Errorf(format+": %w", append(args, wsireader.ErrInvalidTIFF)...)
}

// reject is the open error for directory where's cause err: err as it is
// when it is broken structure (invalid), else a refusal.
func reject(where string, err error) error {
	if errors.Is(err, wsireader.ErrInvalidTIFF) {
		return fmt.Errorf("qptiff: %s: %w", where, err)
	}
	return refuse("%s: %v", where, err)
}

// levelWhere names a pyramid directory in errors: its level, and its band
// when the scan has bands.
func levelWhere(dir, level, band int, rgb bool) string {
	if rgb {
		return fmt.Sprintf("directory %d (level %d)", dir, level)
	}
	return fmt.Sprintf("directory %d (level %d, band %d)", dir, level, band)
}

// describeType names a directory's ImageType in errors.
func describeType(t string) string {
	if t == "" {
		return "no ImageType"
	}
	return fmt.Sprintf("ImageType %q", t)
}

// checkComponentExport refuses inForm component exports: unmixed stain or
// dye components in float32, analysis output rather than a slide (plan §7).
// They say so in IsUnmixedComponent; float samples in a pyramid image are
// refused the same way, since only an export has them.
func checkComponentExport(pages []*tiff.Page, descs []*node) error {
	for i, d := range descs {
		if v, _ := d.value("IsUnmixedComponent"); strings.EqualFold(v, "True") {
			return refuse("an inForm component export (unmixed components: IsUnmixedComponent is True in directory %d) isn't supported; only whole-slide scans are", i)
		}
	}
	for i, d := range descs {
		t, _ := d.value("ImageType")
		if t != typeFull && t != typeReduced {
			continue
		}
		if sf, ok := pages[i].ScalarU32(tagSampleFormat); ok && sf == 3 {
			return refuse("an inForm component export (unmixed components: directory %d holds floating-point samples) isn't supported; only whole-slide scans are", i)
		}
	}
	return nil
}

// classify assigns every directory its role from its ImageType, checking the
// order the format note gives and every sample follows: N full-resolution
// images (one RGB image for brightfield, one per band for fluorescence),
// the thumbnail, levels of N reduced images each, then an overview and a label
// in either order. Anything else is refused: the reader would be guessing.
func classify(pages []*tiff.Page, descs []*node) (*layout, error) {
	types := make([]string, len(descs))
	for i, d := range descs {
		types[i], _ = d.value("ImageType")
	}
	i := 0
	for i < len(types) && types[i] == typeFull {
		i++
	}
	n := i
	if n == 0 {
		return nil, refuse("directory 0 has %s, want %q", describeType(types[0]), typeFull)
	}
	// The full-resolution images are bands (one sample each) or, when
	// there is one image of more samples, a brightfield RGB image. A
	// single band is a one-band fluorescence scan.
	spp, ok := pages[0].SamplesPerPixel()
	if !ok {
		spp = 1 // the TIFF default
	}
	lay := &layout{bands: n, rgb: n == 1 && spp != 1, overview: -1, label: -1}
	level0 := make([]int, n)
	for b := range level0 {
		level0[b] = b
	}
	lay.levels = [][]int{level0}

	if i == len(types) {
		return nil, refuse("no %s directory after the %d full-resolution image(s)", typeThumbnail, n)
	}
	if types[i] != typeThumbnail {
		return nil, refuse("directory %d has %s, want %q after the %d full-resolution image(s)", i, describeType(types[i]), typeThumbnail, n)
	}
	lay.thumbnail = i
	i++

	for i < len(types) && types[i] == typeReduced {
		var lv []int
		for len(lv) < n && i < len(types) && types[i] == typeReduced {
			lv = append(lv, i)
			i++
		}
		if len(lv) < n {
			return nil, refuse("level %d has %d %s directories (from directory %d), want one per band (%d)", len(lay.levels), len(lv), typeReduced, lv[0], n)
		}
		lay.levels = append(lay.levels, lv)
	}

	for ; i < len(types); i++ {
		switch types[i] {
		case typeOverview:
			if lay.overview >= 0 {
				return nil, refuse("two %s directories (%d and %d)", typeOverview, lay.overview, i)
			}
			lay.overview = i
		case typeLabel:
			if lay.label >= 0 {
				return nil, refuse("two %s directories (%d and %d)", typeLabel, lay.label, i)
			}
			lay.label = i
		default:
			return nil, refuse("directory %d has %s after the pyramid, where only an %s and a %s may follow", i, describeType(types[i]), typeOverview, typeLabel)
		}
	}
	if err := checkPyramid(pages, descs, lay); err != nil {
		return nil, err
	}
	return lay, nil
}

// checkPyramid checks the pyramid directories: what each band holds, how it
// is stored, that the bands of a level share size and storage, that each
// level halves the one above, and that the bands keep level 0's names in
// order. Name is optional (the format note) and the bands are positional,
// so names are compared only where both directories give one.
func checkPyramid(pages []*tiff.Page, descs []*node, lay *layout) error {
	var prev wsireader.Size
	for l, lv := range lay.levels {
		var size wsireader.Size
		var tile wsireader.Size
		for b, di := range lv {
			p := pages[di]
			where := levelWhere(di, l, b, lay.rgb)
			if err := checkSamples(p, lay.rgb); err != nil {
				return reject(where, err)
			}
			if err := checkStorage(p, lay.rgb); err != nil {
				return reject(where, err)
			}
			sz, err := pageSize(p)
			if err != nil {
				return reject(where, err)
			}
			ts := tileSizeOf(p)
			if b == 0 {
				size, tile = sz, ts
			} else if sz != size {
				return refuse("%s is %dx%d where directory %d of the same level is %dx%d", where, sz.W, sz.H, lv[0], size.W, size.H)
			} else if ts != tile {
				return refuse("%s is stored in %s where directory %d of the same level is stored in %s", where, storageName(ts), lv[0], storageName(tile))
			}
			if l > 0 {
				name, _ := descs[di].value("Name")
				want, _ := descs[lay.levels[0][b]].value("Name")
				if name != "" && want != "" && name != want {
					return refuse("%s is named %q where level 0's band %d is %q", where, name, b, want)
				}
			}
		}
		if l > 0 && (!halved(prev.W, size.W) || !halved(prev.H, size.H)) {
			return refuse("level %d (directory %d) is %dx%d, want half of level %d's %dx%d", l, lv[0], size.W, size.H, l-1, prev.W, prev.H)
		}
		prev = size
	}
	return nil
}

// halved reports whether cur is prev halved, rounded either way.
func halved(prev, cur int) bool { return cur == prev/2 || cur == (prev+1)/2 }

// checkSamples checks a pyramid directory holds what its plane reads:
// three chunky 8-bit RGB samples for brightfield, one 8-bit BlackIsZero
// sample for a band.
func checkSamples(p *tiff.Page, rgb bool) error {
	if sf, ok := p.ScalarU32(tagSampleFormat); ok && sf != 1 {
		return fmt.Errorf("SampleFormat %d, want 1 (unsigned integer)", sf)
	}
	spp, ok := p.SamplesPerPixel()
	if !ok {
		spp = 1 // the TIFF default
	}
	bps := []uint32{1} // the TIFF default
	if v, err := p.ScalarArrayU32(tiff.TagBitsPerSample); err == nil && len(v) > 0 {
		bps = v
	}
	for _, b := range bps {
		if b != 8 {
			return fmt.Errorf("%d bits per sample, want 8", b)
		}
	}
	ph, hasPh := p.Photometric()
	if rgb {
		if spp != 3 {
			return fmt.Errorf("%d samples per pixel, want 3 (RGB)", spp)
		}
		if !hasPh || ph != 2 {
			return fmt.Errorf("PhotometricInterpretation %s, want 2 (RGB)", describeU32(ph, hasPh))
		}
		if pc, ok := p.ScalarU32(tagPlanarConfiguration); ok && pc != 1 {
			return fmt.Errorf("PlanarConfiguration %d, want 1 (chunky)", pc)
		}
		return nil
	}
	if spp != 1 {
		return fmt.Errorf("%d samples per pixel, want 1 (one band per image)", spp)
	}
	if !hasPh || ph != 1 {
		return fmt.Errorf("PhotometricInterpretation %s, want 1 (BlackIsZero)", describeU32(ph, hasPh))
	}
	return nil
}

// describeU32 names an optional tag value in errors.
func describeU32(v uint32, ok bool) string {
	if !ok {
		return "missing"
	}
	return fmt.Sprint(v)
}

// TIFF Compression (259) values the reader reads levels in.
const (
	compNone = 1
	compLZW  = 5
	compJPEG = 7
)

// maxTileEdge bounds a pyramid directory's TileWidth and TileLength (512 in
// every sample). Level 0's tile size is also the virtual tile size of the
// strip level, whose tiles are allocated whole, so a hostile tile size
// mustn't reach it.
const maxTileEdge = 4096

// checkStorage checks a pyramid directory is stored in a way the reader
// reads: tiles or strips of JPEG, LZW or uncompressed data, no Predictor,
// self-contained JPEGs. JPEG strips are read for RGB only (internal/
// striplevel assembles them as RGB) and in more than one strip, as every
// sample stores them.
func checkStorage(p *tiff.Page, rgb bool) error {
	comp, ok := p.Compression()
	if !ok {
		comp = compNone // the TIFF default
	}
	switch comp {
	case compNone, compLZW, compJPEG:
	default:
		return fmt.Errorf("compression %d: pyramid images are read in JPEG, LZW or uncompressed only", comp)
	}
	if pred, _ := p.Predictor(); pred > 1 {
		return fmt.Errorf("Predictor %d: not supported until a sample needs it", pred)
	}
	if comp == compJPEG && p.HasTag(tiff.TagJPEGTables) {
		return errors.New("JPEG with shared JPEGTables: not supported until a sample needs it")
	}
	if tw, ok := p.TileWidth(); ok && tw > 0 {
		tl, ok := p.TileLength()
		if !ok || tl == 0 {
			return invalid("TileWidth without TileLength")
		}
		if tw > maxTileEdge || tl > maxTileEdge {
			return fmt.Errorf("%dx%d tiles: tiles over %dx%d aren't supported", tw, tl, maxTileEdge, maxTileEdge)
		}
		return nil
	}
	offs, err := p.ScalarArrayU64(tiff.TagStripOffsets)
	if err != nil || len(offs) == 0 {
		return invalid("neither tiles nor strips")
	}
	if comp == compJPEG {
		if !rgb {
			return errors.New("JPEG strips of a 1-sample band: not supported until a sample needs them")
		}
		if len(offs) < 2 {
			return errors.New("a JPEG image in one strip: not supported until a sample needs it")
		}
	}
	return nil
}

// tileSizeOf is a directory's TileWidth × TileLength, the zero Size when it
// is stored in strips.
func tileSizeOf(p *tiff.Page) wsireader.Size {
	tw, ok := p.TileWidth()
	if !ok || tw == 0 {
		return wsireader.Size{}
	}
	tl, _ := p.TileLength()
	return wsireader.Size{W: int(tw), H: int(tl)}
}

// storageName names a tile size from tileSizeOf in errors.
func storageName(ts wsireader.Size) string {
	if ts == (wsireader.Size{}) {
		return "strips"
	}
	return fmt.Sprintf("%dx%d tiles", ts.W, ts.H)
}

// pageSize is a directory's ImageWidth × ImageLength, both positive.
func pageSize(p *tiff.Page) (wsireader.Size, error) {
	w, okW := p.ImageWidth()
	h, okH := p.ImageLength()
	if !okW || !okH || w == 0 || h == 0 {
		return wsireader.Size{}, invalid("image size %s x %s", describeU32(w, okW), describeU32(h, okH))
	}
	return wsireader.Size{W: int(w), H: int(h)}, nil
}
