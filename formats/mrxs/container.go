package mrxs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/wsilabs/wsireader"
)

// Layer and record names, as written by 3DHISTECH software in every sample.
const (
	zoomLayerName        = "Slide zoom level"
	scanDataLayerName    = "Scan data layer"
	positionLayerName    = "VIMSLIDE_POSITION_BUFFER" // raw positions
	stitchIntensityLayer = "StitchingIntensityLayer"  // DEFLATE positions (>= 2.2)
	brightfieldType      = "SLIDE_TYPE_BRIGHTFIELD"
)

// storedImage is one image of a zoom level: its place in the image grid
// (full-resolution image units) and where its bytes are.
type storedImage struct {
	x, y int
	item indexItem
}

// zoomLevel is one HIER value of the "Slide zoom level" layer.
type zoomLevel struct {
	section        string
	imageW, imageH int     // DIGITIZER_WIDTH/HEIGHT: stored image size
	mppX, mppY     float64 // MICROMETER_PER_PIXEL_X/Y
	overlapX       float64 // OVERLAP_X/Y: camera overlap in this level's pixels
	overlapY       float64
	concat         int    // IMAGE_CONCAT_FACTOR; 0 when absent
	format         string // IMAGE_FORMAT: JPEG, PNG, or BMP24 (BMP also accepted)
	fillBGR        uint32 // IMAGE_FILL_COLOR_BGR
	images         []storedImage
}

// assocRecord is an associated image stored as a non-hierarchical record.
type assocRecord struct {
	typ    wsireader.AssociatedType
	name   string // the record's value name, e.g. ScanDataLayer_SlideBarcode
	w, h   int    // declared in its section
	format string // declared in its section
	item   indexItem
}

// container is a parsed MIRAX slide: everything but pixel placement.
type container struct {
	dir          string // the slide's data folder
	ini          *iniFile
	slideID      string
	slideVersion string // GENERAL.CURRENT_SLIDE_VERSION
	imagesX      int    // GENERAL.IMAGENUMBER_X/Y
	imagesY      int
	divisions    int // GENERAL.CameraImageDivisionsPerSide; 1 for a grid slide
	// grid is a slide with no camera layout: no CameraImageDivisionsPerSide,
	// no position record and zero overlap, its images tiling the canvas
	// edge to edge (CMU-1-Exported, slide version 2.3: SlideMaster's MRXS
	// export that eliminates overlaps). Each image sits at its grid cell.
	grid       bool
	levels     []zoomLevel
	associated []assocRecord
	positions  []cameraPos // camera grid, row-major
	// otherLayers counts, per hierarchical layer besides zoom, the items
	// that aren't a level-0 image listed again (same image index and
	// bytes): 0 on every sample. CMU-1-Exported's "Microscope focus level"
	// repeats all 40,244 level-0 entries and so counts 0.
	otherLayers map[string]int
	filesMu     sync.RWMutex
	files       map[int]*dataFile // opened on first use; guarded by filesMu
	backing     wsireader.Backing // how data files are read (#39)
	base        int               // level 0's downsample from full resolution (computeBase)
}

// associatedRecords maps the Scan data layer's image records to wsireader
// types and the key prefix of their size/type in the record's section.
// OpenSlide calls SlideThumbnail "macro"; it is the slide overview.
var associatedRecords = map[string]struct {
	typ    wsireader.AssociatedType
	prefix string
}{
	"ScanDataLayer_SlideBarcode":   {wsireader.AssociatedLabel, "BARCODE"},
	"ScanDataLayer_SlideThumbnail": {wsireader.AssociatedOverview, "THUMBNAIL"},
	"ScanDataLayer_SlidePreview":   {wsireader.AssociatedThumbnail, "PREVIEW"},
}

// slideFolder returns the data folder of a .mrxs path: the path without its
// extension, which must hold Slidedat.ini. The .mrxs file itself is only a
// JPEG preview, so its contents are never inspected.
func slideFolder(path string) (string, error) {
	if !strings.EqualFold(filepath.Ext(path), ".mrxs") {
		return "", fmt.Errorf("mrxs: %s: not a .mrxs file: %w", path, wsireader.ErrUnsupportedFormat)
	}
	dir := strings.TrimSuffix(path, filepath.Ext(path))
	if fi, err := os.Stat(filepath.Join(dir, "Slidedat.ini")); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("mrxs: %s: no %s alongside it: %w", path, filepath.Join(filepath.Base(dir), "Slidedat.ini"), wsireader.ErrUnsupportedFormat)
	}
	return dir, nil
}

// IsMRXS reports whether path is a MIRAX slide: a .mrxs file with a sibling
// folder of the same name holding Slidedat.ini.
func IsMRXS(path string) bool {
	_, err := slideFolder(path)
	return err == nil
}

// openContainer opens and parses the MIRAX slide at path (the .mrxs file).
// It refuses fluorescence slides (out of scope, #6) with an error wrapping
// wsireader.ErrUnsupportedFormat.
func openContainer(path string) (*container, error) {
	return openContainerBacking(path, wsireader.BackingAuto)
}

// openContainerBacking is openContainer reading data files with backing.
func openContainerBacking(path string, backing wsireader.Backing) (_ *container, err error) {
	dir, err := slideFolder(path)
	if err != nil {
		return nil, err
	}
	iniBytes, err := os.ReadFile(filepath.Join(dir, "Slidedat.ini"))
	if err != nil {
		return nil, fmt.Errorf("mrxs: %w", err)
	}
	c := &container{dir: dir, ini: parseINI(iniBytes), files: map[int]*dataFile{}, otherLayers: map[string]int{}, backing: backing}
	defer func() {
		if err != nil {
			c.close()
		}
	}()
	g := "GENERAL"
	if c.slideID = c.ini.str(g, "SLIDE_ID"); c.slideID == "" {
		return nil, errors.New("mrxs: Slidedat.ini: missing [GENERAL] SLIDE_ID")
	}
	if t := c.ini.str(g, "SLIDE_TYPE"); t != "" && t != brightfieldType {
		return nil, fmt.Errorf("mrxs: %s: SLIDE_TYPE %s; only brightfield slides are supported: %w", path, t, wsireader.ErrUnsupportedFormat)
	}
	c.slideVersion = c.ini.str(g, "CURRENT_SLIDE_VERSION")
	if c.imagesX, err = c.ini.integer(g, "IMAGENUMBER_X"); err != nil {
		return nil, err
	}
	if c.imagesY, err = c.ini.integer(g, "IMAGENUMBER_Y"); err != nil {
		return nil, err
	}
	if _, ok := c.ini.get(g, "CameraImageDivisionsPerSide"); ok {
		if c.divisions, err = c.ini.integer(g, "CameraImageDivisionsPerSide"); err != nil {
			return nil, err
		}
	} else {
		c.grid, c.divisions = true, 1
	}
	if c.imagesX <= 0 || c.imagesY <= 0 || c.divisions <= 0 || c.imagesX%c.divisions != 0 || c.imagesY%c.divisions != 0 {
		return nil, fmt.Errorf("mrxs: Slidedat.ini: image grid %d×%d doesn't divide into %d×%d camera frames", c.imagesX, c.imagesY, c.divisions, c.divisions)
	}

	// Layers and the index.
	h := "HIERARCHICAL"
	indexName := c.ini.str(h, "INDEXFILE")
	if !localName(indexName) {
		return nil, fmt.Errorf("mrxs: Slidedat.ini: bad [HIERARCHICAL] INDEXFILE %q: not a file name in the slide folder", indexName)
	}
	// Data files open when first read, and Sources lists them all: check
	// every name now.
	for n := 0; ; n++ {
		name := c.ini.str("DATAFILE", fmt.Sprintf("FILE_%d", n))
		if name == "" {
			break
		}
		if !localName(name) {
			return nil, fmt.Errorf("mrxs: Slidedat.ini: bad [DATAFILE] FILE_%d %q: not a file name in the slide folder", n, name)
		}
	}
	indexBytes, err := os.ReadFile(filepath.Join(dir, indexName))
	if err != nil {
		return nil, fmt.Errorf("mrxs: %w", err)
	}
	// Each value of a layer is a record of the index, which parseIndex
	// reads through the 4-byte pointer to it in the index's root table: a
	// count is never negative (a negative one shrank the total, and a later
	// value's record was out of range), and the values can't outnumber the
	// pointers the index file could hold.
	maxRecords := len(indexBytes) / 4
	type layer struct {
		name   string
		values []string // value names
		secs   []string // value sections
		first  int      // record number of the first value
	}
	readLayers := func(kind string) ([]layer, int, error) {
		n, err := c.ini.integer(h, kind+"_COUNT")
		if err != nil {
			return nil, 0, err
		}
		if n < 0 {
			return nil, 0, fmt.Errorf("mrxs: Slidedat.ini: [%s] %s_COUNT = %d is negative", h, kind, n)
		}
		var ls []layer
		rec := 0
		for i := 0; i < n; i++ {
			p := fmt.Sprintf("%s_%d", kind, i)
			cnt, err := c.ini.integer(h, p+"_COUNT")
			if err != nil {
				return nil, 0, err
			}
			if cnt < 0 {
				return nil, 0, fmt.Errorf("mrxs: Slidedat.ini: [%s] %s_COUNT = %d is negative", h, p, cnt)
			}
			if cnt > maxRecords-rec {
				return nil, 0, fmt.Errorf("mrxs: Slidedat.ini: [%s] %s_COUNT = %d: more %s values than the %d-byte index file can list",
					h, p, cnt, kind, len(indexBytes))
			}
			l := layer{name: c.ini.str(h, p+"_NAME"), first: rec}
			for v := 0; v < cnt; v++ {
				l.values = append(l.values, c.ini.str(h, fmt.Sprintf("%s_VAL_%d", p, v)))
				l.secs = append(l.secs, c.ini.str(h, fmt.Sprintf("%s_VAL_%d_SECTION", p, v)))
			}
			rec += cnt
			ls = append(ls, l)
		}
		return ls, rec, nil
	}
	hier, nHier, err := readLayers("HIER")
	if err != nil {
		return nil, err
	}
	nonhier, nNonhier, err := readLayers("NONHIER")
	if err != nil {
		return nil, err
	}
	ix, err := parseIndex(indexBytes, c.slideID, nHier, nNonhier)
	if err != nil {
		return nil, err
	}

	// Zoom levels.
	zoom := -1
	for i, l := range hier {
		if l.name == zoomLayerName {
			zoom = i
		}
	}
	if zoom < 0 {
		return nil, fmt.Errorf("mrxs: Slidedat.ini: no %q layer", zoomLayerName)
	}
	for v, sec := range hier[zoom].secs {
		lv, err := c.readLevel(sec, ix.hier[hier[zoom].first+v])
		if err != nil {
			return nil, fmt.Errorf("mrxs: zoom level %d: %w", v, err)
		}
		c.levels = append(c.levels, lv)
	}
	if len(c.levels) == 0 || len(c.levels[0].images) == 0 {
		return nil, errors.New("mrxs: no images at zoom level 0")
	}
	level0 := make(map[indexItem]bool, len(c.levels[0].images))
	for _, im := range c.levels[0].images {
		level0[im.item] = true
	}
	for i, l := range hier {
		if i == zoom {
			continue
		}
		items := 0
		for v := range l.values {
			for _, it := range ix.hier[l.first+v] {
				if !level0[it] {
					items++
				}
			}
		}
		c.otherLayers[l.name] = items
	}

	// Associated images and camera positions (non-hierarchical records).
	var posItems []indexItem
	posCompressed := false
	for _, l := range nonhier {
		for v, name := range l.values {
			items := ix.nonhier[l.first+v]
			switch {
			case l.name == scanDataLayerName:
				a, ok := associatedRecords[name]
				if !ok || len(items) == 0 {
					continue
				}
				sec := l.secs[v]
				c.associated = append(c.associated, assocRecord{
					typ: a.typ, name: name, item: items[0],
					w:      c.ini.intOr(sec, a.prefix+"_IMAGE_WIDTH", 0),
					h:      c.ini.intOr(sec, a.prefix+"_IMAGE_HEIGHT", 0),
					format: c.ini.str(sec, a.prefix+"_IMAGE_TYPE"),
				})
			case l.name == positionLayerName && len(items) > 0 && posItems == nil:
				posItems = items
			case l.name == stitchIntensityLayer && len(items) > 0 && posItems == nil:
				posItems, posCompressed = items, true
			}
		}
	}
	if c.grid {
		// Only the layout measured on CMU-1-Exported: images edge to edge.
		if posItems != nil {
			return nil, errors.New("mrxs: camera positions without [GENERAL] CameraImageDivisionsPerSide")
		}
		for n, lv := range c.levels {
			if lv.overlapX != 0 || lv.overlapY != 0 {
				return nil, fmt.Errorf("mrxs: zoom level %d: overlap %g×%g without camera divisions or positions", n, lv.overlapX, lv.overlapY)
			}
		}
		c.base = c.computeBase()
		return c, nil
	}
	if posItems == nil {
		return nil, errors.New("mrxs: no camera positions (no " + positionLayerName + " or " + stitchIntensityLayer + " record)")
	}
	b, err := c.read(posItems[0])
	if err != nil {
		return nil, fmt.Errorf("mrxs: camera positions: %w", err)
	}
	cols, rows := c.imagesX/c.divisions, c.imagesY/c.divisions
	if c.positions, err = decodePositions(b, posCompressed, cols*rows); err != nil {
		return nil, err
	}
	c.base = c.computeBase()
	return c, nil
}

// readLevel builds a zoom level from its section and index record.
func (c *container) readLevel(sec string, items []indexItem) (zoomLevel, error) {
	lv := zoomLevel{section: sec, concat: c.ini.intOr(sec, "IMAGE_CONCAT_FACTOR", 0), format: strings.ToUpper(c.ini.str(sec, "IMAGE_FORMAT"))}
	var err error
	if lv.imageW, err = c.ini.integer(sec, "DIGITIZER_WIDTH"); err != nil {
		return lv, err
	}
	if lv.imageH, err = c.ini.integer(sec, "DIGITIZER_HEIGHT"); err != nil {
		return lv, err
	}
	if lv.imageW <= 0 || lv.imageH <= 0 {
		return lv, fmt.Errorf("image size %d×%d", lv.imageW, lv.imageH)
	}
	for _, f := range []struct {
		key string
		dst *float64
	}{{"MICROMETER_PER_PIXEL_X", &lv.mppX}, {"MICROMETER_PER_PIXEL_Y", &lv.mppY}, {"OVERLAP_X", &lv.overlapX}, {"OVERLAP_Y", &lv.overlapY}} {
		if *f.dst, err = c.ini.float(sec, f.key); err != nil {
			return lv, err
		}
	}
	if compressionOf(lv.format) == wsireader.CompressionUnknown {
		return lv, fmt.Errorf("[%s] IMAGE_FORMAT %q (want JPEG, PNG or BMP24)", sec, lv.format)
	}
	if v, ok := c.ini.get(sec, "IMAGE_FILL_COLOR_BGR"); ok {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			lv.fillBGR = uint32(n)
		}
	} else {
		lv.fillBGR = 0xFFFFFF
	}
	seen := make(map[int]bool, len(items))
	for _, it := range items {
		if it.image < 0 || it.image >= c.imagesX*c.imagesY {
			return lv, fmt.Errorf("image index %d outside the %d×%d grid", it.image, c.imagesX, c.imagesY)
		}
		if seen[it.image] {
			return lv, fmt.Errorf("image index %d stored twice", it.image)
		}
		seen[it.image] = true
		lv.images = append(lv.images, storedImage{x: it.image % c.imagesX, y: it.image / c.imagesX, item: it})
	}
	sort.Slice(lv.images, func(i, j int) bool { return lv.images[i].item.image < lv.images[j].item.image })
	return lv, nil
}

// read returns the bytes an index item locates, opening its data file on
// first use.
func (c *container) read(it indexItem) ([]byte, error) {
	f, err := c.file(it.file)
	if err != nil {
		return nil, err
	}
	return f.read(it.offset, it.length)
}

// file returns data file n, opening it on first use. Safe for concurrent
// use: reads come from many goroutines (ScaledStrips workers, parallel
// ReadRegion calls).
func (c *container) file(n int) (*dataFile, error) {
	c.filesMu.RLock()
	f, ok := c.files[n]
	c.filesMu.RUnlock()
	if ok {
		return f, nil
	}
	c.filesMu.Lock()
	defer c.filesMu.Unlock()
	if f, ok := c.files[n]; ok { // opened meanwhile
		return f, nil
	}
	name := c.ini.str("DATAFILE", fmt.Sprintf("FILE_%d", n))
	if !localName(name) {
		return nil, fmt.Errorf("mrxs: no [DATAFILE] FILE_%d", n)
	}
	f, err := openDataFile(filepath.Join(c.dir, name), c.slideID, n, c.backing)
	if err != nil {
		return nil, err
	}
	c.files[n] = f
	return f, nil
}

// localName reports whether name, read from Slidedat.ini, names a file in
// the slide folder: one path element, not "." or "..", and on Windows not a
// device name such as CON or NUL, which opens the device in any folder.
func localName(name string) bool {
	return name != "" && name != "." && filepath.Base(name) == name && filepath.IsLocal(name)
}

// close closes every opened data file.
func (c *container) close() error {
	c.filesMu.Lock()
	defer c.filesMu.Unlock()
	var first error
	for _, f := range c.files {
		if err := f.close(); err != nil && first == nil {
			first = err
		}
	}
	c.files = map[int]*dataFile{}
	return first
}

// compressionOf maps an IMAGE_FORMAT (or an associated record's
// _IMAGE_TYPE) to its compression, CompressionUnknown for anything else.
// BMP24 is what Mirax2.2-4-BMP declares; its images are uncompressed 24-bit
// bitmaps. Plain BMP is accepted too: the decoder checks the header.
func compressionOf(format string) wsireader.Compression {
	switch strings.ToUpper(format) {
	case "JPEG":
		return wsireader.CompressionJPEG
	case "PNG":
		return wsireader.CompressionPNG
	case "BMP24", "BMP":
		return wsireader.CompressionBMP
	}
	return wsireader.CompressionUnknown
}
