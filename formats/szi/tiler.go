package szi

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"math"
	"path"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	"github.com/wsilabs/wsireader/internal/dzi"
	"github.com/wsilabs/wsireader/internal/fastpath"
	"github.com/wsilabs/wsireader/internal/format"
)

// ErrCorruptArchive is returned when an SZI archive violates the
// spec — currently only on missing tiles in the addressable grid
// (the SZI spec forbids sparse images, so a missing tile is a
// corruption signal, not a sparse-data convention).
//
// Per Q2 of the v0.16 spec: a future additive ErrTileMissing
// sentinel + opt-in lenient mode could distinguish "spec-
// noncompliant but recoverable" from "archive structurally bad"
// once a real sparse-SZI fixture surfaces.
var ErrCorruptArchive = errors.New("szi: corrupt archive")

// Tiler is the SZI-format implementation of format.Reader.
type Tiler struct {
	r    io.ReaderAt
	size int64
	zipR *zip.Reader

	// rootDir is the single top-level directory inside the ZIP
	// (e.g., "CMU-1" or "scan_618_"). All other paths are relative
	// to it.
	rootDir string

	// manifest is the parsed DZI XML manifest from <rootDir>/<name>.dzi.
	manifest dzi.Manifest

	// filesDir is the tile-pyramid root, "<rootDir>/<rootName>_files".
	filesDir string

	// scanPropertiesXML holds the raw bytes of scan-properties.xml.
	// T4 parses these into szi.Metadata.
	scanPropertiesXML []byte

	// entries indexes ZIP central-directory entries by full path
	// for fast tile lookup.
	entries map[string]*zip.File

	// sziImage holds the single value-type wsireader.Pyramid built in
	// buildLevels. SZI spec mandates exactly one image per archive.
	sziImage wsireader.Pyramid

	// levelEngines holds the per-level tile-read engines, parallel to
	// sziImage.Planes[0].Levels. Used for (image, level, tx, ty) dispatch.
	levelEngines []*level

	// associated holds the optional associated_images/ entries
	// (label / overview / thumbnail) populated by buildAssociated.
	// nil/empty when no associated_images/ folder is present.
	associated []wsireader.AssociatedImage

	// cross is the parsed cross-format metadata (canonical fields
	// shared with all other formats). Populated from
	// scan-properties.xml at Open() time.
	cross wsireader.Metadata
	// szim is the SZI-specific metadata exposed via szi.MetadataOf.
	szim Metadata

	cfg *format.Config
}

// openSZIWithFormatConfig constructs a Tiler using the format.Config path.
// This is the shared construction path used by both openSZIFormat (new
// format.Register path) and Factory.OpenRaw (legacy FormatFactory path).
func openSZIWithFormatConfig(r io.ReaderAt, size int64, cfg *format.Config) (*Tiler, error) {
	return openSZI(r, size, cfg)
}

// openSZI is the core constructor. Called via openSZIWithFormatConfig.
func openSZI(r io.ReaderAt, size int64, cfg *format.Config) (*Tiler, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("szi: open zip: %w", err)
	}

	t := &Tiler{
		r:       r,
		size:    size,
		zipR:    zr,
		entries: make(map[string]*zip.File, len(zr.File)),
		cfg:     cfg,
	}
	for _, f := range zr.File {
		t.entries[f.Name] = f
	}

	if err := t.discoverRoot(); err != nil {
		return nil, err
	}
	if err := t.loadManifest(); err != nil {
		return nil, err
	}
	if err := t.loadScanProperties(); err != nil {
		return nil, err
	}
	cross, szim, err := parseScanProperties(t.scanPropertiesXML)
	if err != nil {
		return nil, fmt.Errorf("szi: parse scan-properties.xml: %w", err)
	}
	t.cross = cross
	t.szim = szim
	if err := t.checkTileEntriesStored(); err != nil {
		return nil, err
	}
	if err := t.buildLevels(); err != nil {
		return nil, err
	}
	t.buildAssociated()
	return t, nil
}

// buildLevels populates t.sziImage and t.levelEngines with one entry
// per DZI pyramid level. wsireader's index 0 = highest resolution;
// DZI's MaxLevel = highest resolution; so wsireader L_i = DZI (MaxLevel - i).
func (t *Tiler) buildLevels() error {
	maxLevel := dzi.MaxLevel(t.manifest.Width, t.manifest.Height)

	var comp wsireader.Compression
	switch strings.ToLower(t.manifest.Format) {
	case "jpeg", "jpg":
		comp = wsireader.CompressionJPEG
	case "png":
		comp = wsireader.CompressionPNG
	default:
		comp = wsireader.CompressionUnknown
	}

	valueLevels := make([]wsireader.Level, maxLevel+1)
	engines := make([]*level, maxLevel+1)
	// L0 (i==0) maps to DZI MaxLevel; compute its width up front for Downsample.
	l0W, _ := dzi.LevelDims(t.manifest.Width, t.manifest.Height, maxLevel)
	// Compute mode/tov once — loop-invariant (same manifest Overlap for every level).
	mode := wsireader.OverlapNone
	tov := wsireader.Point{}
	if t.manifest.Overlap > 0 {
		mode = wsireader.OverlapBordered
		tov = wsireader.Point{X: t.manifest.Overlap, Y: t.manifest.Overlap}
	}
	for i := 0; i <= maxLevel; i++ {
		dziL := maxLevel - i
		w, h := dzi.LevelDims(t.manifest.Width, t.manifest.Height, dziL)
		cols, rows := dzi.GridDims(w, h, t.manifest.TileSize)
		eng := &level{
			t:            t,
			dziLevel:     dziL,
			wsireaderIdx: i,
			pyrIndex:     i,
			width:        w,
			height:       h,
			cols:         cols,
			rows:         rows,
			tileSize:     t.manifest.TileSize,
			overlap:      t.manifest.Overlap,
			compression:  comp,
		}
		engines[i] = eng
		valueLevels[i] = wsireader.Level{
			Index:       i,
			Size:        wsireader.Size{W: w, H: h},
			TileSize:    wsireader.Size{W: t.manifest.TileSize, H: t.manifest.TileSize},
			Grid:        wsireader.Size{W: cols, H: rows},
			Compression: comp,
			Downsample:  float64(l0W) / float64(w),
			OverlapMode: mode,
			Overlapping: t.manifest.Overlap > 0,
			TileOverlap: tov,
		}
	}
	t.sziImage = wsireader.Pyramid{
		Name:   "",
		Index:  0,
		Planes: []wsireader.Plane{{Levels: valueLevels}},
	}
	t.levelEngines = engines
	return nil
}

// discoverRoot identifies the single top-level directory inside the
// ZIP archive. SZI spec mandates exactly one root folder named
// after the image.
func (t *Tiler) discoverRoot() error {
	roots := make(map[string]struct{})
	for _, f := range t.zipR.File {
		// Take the first path component.
		name := f.Name
		if i := strings.IndexByte(name, '/'); i >= 0 {
			roots[name[:i]] = struct{}{}
		}
	}
	if len(roots) != 1 {
		return fmt.Errorf("szi: expected exactly 1 root folder, got %d", len(roots))
	}
	for name := range roots {
		t.rootDir = name
	}
	return nil
}

// loadManifest finds and parses <rootDir>/<rootDir>.dzi (case-
// insensitive on the .dzi extension per spec).
func (t *Tiler) loadManifest() error {
	// Try canonical name first: <root>/<root>.dzi (lowercase) and
	// <root>/<root>.DZI (uppercase, per spec page 5).
	candidates := []string{
		t.rootDir + "/" + t.rootDir + ".dzi",
		t.rootDir + "/" + t.rootDir + ".DZI",
	}
	var manifestEntry *zip.File
	for _, p := range candidates {
		if e, ok := t.entries[p]; ok {
			manifestEntry = e
			break
		}
	}
	// Fallback: any file ending in .dzi/.DZI directly under rootDir.
	if manifestEntry == nil {
		for _, f := range t.zipR.File {
			lower := strings.ToLower(f.Name)
			if !strings.HasSuffix(lower, ".dzi") {
				continue
			}
			if path.Dir(f.Name) != t.rootDir {
				continue
			}
			manifestEntry = f
			break
		}
	}
	if manifestEntry == nil {
		return errors.New("szi: no .dzi manifest found in archive")
	}

	data, err := readZipEntry(manifestEntry, t.size, maxMetadataBytes)
	if err != nil {
		return fmt.Errorf("szi: read manifest %s: %w", manifestEntry.Name, err)
	}
	m, err := dzi.ParseManifest(data)
	if err != nil {
		return fmt.Errorf("szi: parse manifest %s: %w", manifestEntry.Name, err)
	}
	t.manifest = m

	// _files folder: same name as the .dzi without the extension,
	// plus "_files".
	base := strings.TrimSuffix(path.Base(manifestEntry.Name), path.Ext(manifestEntry.Name))
	t.filesDir = t.rootDir + "/" + base + "_files"
	return nil
}

// loadScanProperties locates and reads <rootDir>/scan-properties.xml.
// The spec marks this file mandatory; T4 parses it into Metadata.
func (t *Tiler) loadScanProperties() error {
	p := t.rootDir + "/scan-properties.xml"
	entry, ok := t.entries[p]
	if !ok {
		return fmt.Errorf("szi: missing %s", p)
	}
	data, err := readZipEntry(entry, t.size, maxMetadataBytes)
	if err != nil {
		return fmt.Errorf("szi: read %s: %w", p, err)
	}
	t.scanPropertiesXML = data
	return nil
}

// checkTileEntriesStored enforces the SZI spec requirement that
// tile-pyramid entries under <filesDir>/ use compression method 0
// (zip.Store / uncompressed). The spec mandates this so that tile
// fetches can be a zero-copy SectionReader on the underlying file
// (no zlib inflate on the hot path). Manifest, scan-properties,
// and associated_images entries are unconstrained.
func (t *Tiler) checkTileEntriesStored() error {
	prefix := t.filesDir + "/"
	for _, f := range t.zipR.File {
		if !strings.HasPrefix(f.Name, prefix) {
			continue
		}
		if f.Method != zip.Store {
			return fmt.Errorf("szi: tile entry %s uses compression method %d, want 0 (Store) per spec", f.Name, f.Method)
		}
	}
	return nil
}

// maxMetadataBytes bounds the manifest and scan-properties.xml, which Open
// reads in full (190 bytes and about 1 KB in the Grundium sample) (#107).
const maxMetadataBytes = 16 << 20

// maxDeflateRatio is about the most one byte of Deflate data can decode
// to (zlib's limit is 1032:1).
const maxDeflateRatio = 1032

// entrySize is the number of bytes reading entry f yields, as its header
// declares it, once that is possible in a file of size bytes: a stored
// entry holds exactly its stored bytes, which lie in the file, and Deflate
// data can't decode to more than about 1032 times its size. A ZIP's sizes
// come from the file, so without this an impossible one would be
// allocated as declared (#107).
func entrySize(f *zip.File, size int64) (int, error) {
	n, c := f.UncompressedSize64, f.CompressedSize64
	if c > uint64(max(size, 0)) {
		return 0, fmt.Errorf("szi: entry %s: %d compressed bytes in a %d-byte file", f.Name, c, size)
	}
	switch f.Method {
	case zip.Store:
		if n != c {
			return 0, fmt.Errorf("szi: stored entry %s declares %d bytes but stores %d", f.Name, n, c)
		}
	case zip.Deflate:
		// c ≤ size < 2^63, so c*maxDeflateRatio can't wrap for any file
		// under 8 PiB; the extra 258 covers a short stream's last match.
		if c > (math.MaxUint64-258)/maxDeflateRatio || n > c*maxDeflateRatio+258 {
			return 0, fmt.Errorf("szi: entry %s declares %d bytes from %d deflated", f.Name, n, c)
		}
	default:
		return 0, fmt.Errorf("szi: entry %s: compression method %d not supported", f.Name, f.Method)
	}
	if n > math.MaxInt {
		return 0, fmt.Errorf("szi: entry %s: %d bytes exceeds the platform's int range", f.Name, n)
	}
	return int(n), nil
}

// readZipEntry reads a whole ZIP entry from a file of size bytes: the
// manifest, scan-properties.xml or an associated image, never a tile
// (those use a SectionReader fast path). A positive limit caps its size.
// It reads one byte past the declared size, so archive/zip reaches the end
// of the entry and checks its CRC-32, as io.ReadAll did.
func readZipEntry(f *zip.File, size int64, limit int) ([]byte, error) {
	n, err := entrySize(f, size)
	if err != nil {
		return nil, err
	}
	if limit > 0 && n > limit {
		return nil, fmt.Errorf("szi: entry %s: %d bytes, over the %d-byte limit", f.Name, n, limit)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	buf := make([]byte, n+1)
	got, err := io.ReadFull(rc, buf)
	if got == n && (err == io.ErrUnexpectedEOF || err == io.EOF) {
		return buf[:n:n], nil
	}
	if err == nil {
		err = fmt.Errorf("more than its %d declared bytes", n)
	}
	return nil, fmt.Errorf("szi: read %s: %w", f.Name, err)
}

// Format returns wsireader.FormatSZI.
func (t *Tiler) Format() wsireader.Format { return wsireader.FormatSZI }

// Close releases resources held by the Tiler. The underlying
// ReaderAt remains the caller's responsibility.
func (t *Tiler) Close() error {
	t.r = nil
	t.zipR = nil
	t.entries = nil
	return nil
}

// Pyramids returns the single Pyramid carried by the SZI file. The
// returned slice has exactly one element per the SZI spec (no
// DZC collections in SZI).
func (t *Tiler) Pyramids() []wsireader.Pyramid {
	if t.levelEngines == nil {
		return nil
	}
	return []wsireader.Pyramid{t.sziImage}
}

// Level returns the value-type Level for the given (image, level) pair.
func (t *Tiler) Level(image, level int) (wsireader.Level, error) {
	if image != 0 {
		return wsireader.Level{}, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levelEngines) {
		return wsireader.Level{}, wsireader.ErrLevelOutOfRange
	}
	return t.sziImage.Planes[0].Levels[level], nil
}

// AssociatedImages returns the optional associated_images/ entries
// (macro.jpg → "overview", label.jpg → "label", thumbnail.jpg →
// "thumbnail" per the v0.15 alignment). Returns a fresh slice;
// callers may mutate the slice header without affecting the
// Tiler's internal state.
func (t *Tiler) AssociatedImages() []wsireader.AssociatedImage {
	return append([]wsireader.AssociatedImage(nil), t.associated...)
}

// Metadata returns the cross-format metadata populated from
// scan-properties.xml. SZI-specific fields (per-axis MPP, scan-area
// dimensions, vendor-prefixed properties, etc.) are accessible via
// szi.MetadataOf.
func (t *Tiler) Metadata() wsireader.Metadata { return t.cross }

// ICCProfile returns nil — SZI does not surface ICC profiles in v0.16.
func (t *Tiler) ICCProfile() []byte { return nil }

// WarmLevel pre-warms the page cache for the given (image, level).
//
// SZI tile lookup is via stored ZIP entries (no inflate); this is
// a no-op hint that validates bounds. Warming is a hint, not a
// correctness requirement (per Q-decisions in the v0.16 spec).
func (t *Tiler) WarmLevel(image, level int) error {
	if image != 0 {
		return wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levelEngines) {
		return wsireader.ErrLevelOutOfRange
	}
	return nil
}

// engine returns the *level engine for (image, level), validating bounds.
func (t *Tiler) engine(image, level int) (*level, error) {
	if image != 0 {
		return nil, wsireader.ErrImageIndexOutOfRange
	}
	if level < 0 || level >= len(t.levelEngines) {
		return nil, wsireader.ErrLevelOutOfRange
	}
	return t.levelEngines[level], nil
}

// ImageRawTile returns the raw tile bytes at (image, level, tx, ty).
func (t *Tiler) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return nil, err
	}
	return eng.Tile(tx, ty)
}

// ImageRawTileInto fills dst with raw tile bytes.
func (t *Tiler) ImageRawTileInto(image, level, tx, ty int, dst []byte) (int, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return 0, err
	}
	return eng.TileInto(tx, ty, dst)
}

// ImageTileMaxSize returns the upper bound on tile byte size.
func (t *Tiler) ImageTileMaxSize(image, level int) int {
	eng, err := t.engine(image, level)
	if err != nil {
		return 0
	}
	return eng.TileMaxSize()
}

// ImageTilePrefix returns nil — SZI tiles carry no shared prefix.
func (t *Tiler) ImageTilePrefix(image, level int) []byte {
	_, err := t.engine(image, level)
	if err != nil {
		return nil
	}
	return nil
}

// ImageTileBodyMaxSize returns the upper bound on tile body bytes.
func (t *Tiler) ImageTileBodyMaxSize(image, level int) int {
	return t.ImageTileMaxSize(image, level)
}

// ImageTileBodyInto fills dst with tile body bytes (identical to
// ImageRawTileInto for SZI since TilePrefix is nil).
func (t *Tiler) ImageTileBodyInto(image, level, tx, ty int, dst []byte) (int, error) {
	return t.ImageRawTileInto(image, level, tx, ty, dst)
}

// ImageTileReader returns a streaming reader for the tile at (image, level, tx, ty).
func (t *Tiler) ImageTileReader(image, level, tx, ty int) (io.ReadCloser, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return nil, err
	}
	return eng.TileReader(tx, ty)
}

// ImageDecodedTile implements the decodedTiler fast-path ONLY for PNG tiles.
// PNG (wsireader.CompressionPNG) maps to TIFF tag 0, which has no codec-registry
// entry, so the generic pooled decode path cannot handle it; route PNG through
// internal/assocdecode.ViaCodec (stdlib image/png, pure Go, nocgo-safe). For
// every other compression (notably JPEG) it returns fastpath.ErrUnsupported so
// the caller falls through to the generic POOLED decoder path — keeping JPEG
// decode byte-identical and pooled.
func (t *Tiler) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	lvl, err := t.Level(image, level)
	if err != nil {
		return nil, err
	}
	if lvl.Compression != wsireader.CompressionPNG {
		return nil, fmt.Errorf("szi: ImageDecodedTile: %w", fastpath.ErrUnsupported)
	}
	raw, err := t.ImageRawTile(image, level, tx, ty)
	if err != nil {
		return nil, err
	}
	return assocdecode.ViaCodec(lvl.Compression, raw, tileExtent(lvl), opts)
}

// TileOrigin returns the content cell's top-left in level pixels for (level, col, row).
// This implements the regionLayout interface for Overlap>0 composite reads.
func (t *Tiler) TileOrigin(level, col, row int) (x, y int, ok bool) {
	eng, err := t.engine(0, level)
	if err != nil {
		return 0, 0, false
	}
	return eng.tileOrigin(col, row)
}

// TilesIntersecting returns the content cells overlapping [x,y,x+w,y+h) at the given level.
// This implements the regionLayout interface for Overlap>0 composite reads.
func (t *Tiler) TilesIntersecting(level, x, y, w, h int) []struct{ Col, Row int } {
	eng, err := t.engine(0, level)
	if err != nil {
		return nil
	}
	return eng.tilesIntersecting(x, y, w, h)
}

// StitchedSize returns the level's content dimensions and ok=true only when
// Overlap>0. ok=false keeps Overlap=0 levels on the clean-grid fast path.
// This implements the regionLayout interface.
func (t *Tiler) StitchedSize(level int) (w, h int, ok bool) {
	eng, err := t.engine(0, level)
	if err != nil {
		return 0, 0, false
	}
	return eng.stitchedSize()
}

// UnitSize returns the content cell size (TileSize × TileSize) for the given level.
// This implements the subtileLayout interface.
func (t *Tiler) UnitSize(level int) (w, h int) {
	eng, err := t.engine(0, level)
	if err != nil {
		return 0, 0
	}
	return eng.unitSize()
}

// SubtileSource maps a content cell (col, row) to the same stored tile plus
// its crop origin. This implements the subtileLayout interface.
func (t *Tiler) SubtileSource(level, col, row int) (srcCol, srcRow, cropX, cropY int) {
	eng, err := t.engine(0, level)
	if err != nil {
		return col, row, 0, 0
	}
	return eng.subtileSource(col, row)
}

// ImageRangeTiles returns a range-over-function iterator for all tiles
// at (image, level) in raster order.
func (t *Tiler) ImageRangeTiles(ctx context.Context, image, level int) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	eng, err := t.engine(image, level)
	if err != nil {
		return func(yield func(wsireader.Point, wsireader.TileResult) bool) {}
	}
	return eng.Tiles(ctx)
}

// ImageTileLocation reports where a tile's bytes live in the archive: its
// ZIP entry's data. Tile entries are stored uncompressed (checked at open),
// so the entry's data is the tile (#24). Its range is checked as Tile
// checks it; its CRC-32 is not, since that needs the bytes a location
// lets a caller skip reading (Tile and TileReader check it). See
// wsireader.Level.TileLocation.
func (t *Tiler) ImageTileLocation(image, level, tx, ty int) (int, int64, int64, error) {
	eng, err := t.engine(image, level)
	if err != nil {
		return 0, 0, 0, err
	}
	entry, err := eng.tileEntry(tx, ty)
	if err != nil {
		return 0, 0, 0, err
	}
	off, err := entry.DataOffset()
	if err == nil && entry.Method != zip.Store {
		err = fmt.Errorf("szi: tile entry %s is compressed", entry.Name)
	}
	if err == nil {
		// The check Tile makes (#107): an entry declaring more than it
		// stores, or storing more than the file holds, has no location.
		_, err = entrySize(entry, t.size)
	}
	if err == nil && off > t.size-int64(entry.CompressedSize64) {
		// Nor has one whose data runs past the end of the file, which
		// Tile reads short: the local header's name and extra-field
		// lengths place the data, and DataOffset reads only that header.
		// entrySize checked CompressedSize64 ≤ t.size, so this can't wrap.
		err = fmt.Errorf("szi: tile entry %s: %d bytes at %d run past the end of the %d-byte file: %w",
			entry.Name, entry.CompressedSize64, off, t.size, io.ErrUnexpectedEOF)
	}
	if err != nil {
		return 0, 0, 0, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: err}
	}
	return 0, off, int64(entry.CompressedSize64), nil
}

// tileExtent is the most pixels a tile of lvl holds: its tile size plus the
// overlap on both sides. A tile's codestream may not declare much more
// (assocdecode.ViaCodec).
func tileExtent(lvl wsireader.Level) wsireader.Size {
	return wsireader.Size{W: lvl.TileSize.W + 2*lvl.TileOverlap.X, H: lvl.TileSize.H + 2*lvl.TileOverlap.Y}
}
