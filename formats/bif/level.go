package bif

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/bifxml"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// bytesReader is a small adapter so blank-tile TileReader can return
// a bytes.Reader-backed io.Reader without allocating per-call when
// the same blank-tile cache entry is requested repeatedly.
func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

// levelImpl is the BIF Level implementation. One per pyramid IFD.
//
// v0.7 always returns the raw compressed JPEG tile bytes as stored
// in the source TIFF — no JPEGTables splice (T15 wires that), no
// decode, no pixel-space crop. The byte-passthrough hot path is
// preserved.
//
// Tile addressing: callers use image-space (col, row). TILE_OFFSETS is stored
// ROW-MAJOR, top-left origin — the order declared by the <Frame> nodes (and the
// order legacy iScan files, which carry no <Frame> nodes, use too). The reader
// honors the <Frame> nodes when they form a complete per-tile permutation of
// the grid (frameIndex), otherwise maps row-major. (Serpentine is the
// TileJointInfo stitch-graph numbering — NOT the pixel-storage order; see
// serpentine.go and opentile-go#57.)
type levelImpl struct {
	index       int            // 0-based level index in the Image's Levels slice
	pyrIndex    int            // parsed `level=N` value from ImageDescription
	size        wsireader.Size // base ImageWidth × ImageLength of this pyramid level
	tileSize    wsireader.Size // TileWidth × TileLength
	grid        wsireader.Size // tile grid dimensions (cols × rows)
	compression wsireader.Compression
	mpp         wsireader.MPP
	tileOverlap wsireader.Point // non-zero only on level 0 of overlapping spec-compliant slides
	overlapping bool            // true when the stitch layout compacted the grid (raw tiles overlap; Grid does NOT tile Size — see wsireader.Level.Overlapping, opentile-go#71)

	offsets []uint64 // TileOffsets, in row-major (TILE_OFFSETS / <Frame>) storage order
	counts  []uint64 // TileByteCounts, in row-major storage order

	// frameIndex maps (z, col, row) → storage index when the <Frame> nodes
	// describe this level's tile table as a complete permutation; nil → the
	// reader falls back to plain row-major. See indexOf and buildFrameIndex.
	frameIndex map[[3]int]int

	// jpegTables is TIFF tag 347 (JPEGTables) if present. Older
	// BIFs embed full JPEG headers in each tile (jpegTables nil);
	// newer BIFs (and OS-1) carry shared tables here that must be
	// spliced into each abbreviated tile scan via jpeg.InsertTables
	// before the bytes can decode. BIF is YCbCr — no APP14 RGB
	// colorspace-fix marker needed (unlike SVS).
	jpegTables []byte

	// scanWhitePoint is the white-fill luminance for empty (unscanned)
	// tiles per spec §"AOI Positions". 0..255. Spec-compliant slides
	// inherit this from <iScan>/@ScanWhitePoint; legacy iScan and any
	// slide where the attribute is absent fall back to 255 (true white).
	scanWhitePoint uint8

	// blanks is the slide's blank-tile cache, shared by its levels.
	blanks *blankTiles

	// imageDepth is the IMAGE_DEPTH (32997) tag value: count of
	// Z-planes stored in TileOffsets/TileByteCounts. 1 for non-
	// volumetric IFDs (every fixture in the local sample set
	// per the T1 gate). When > 1, TileOffsets is laid out
	// [Z=0 plane × M*N tiles][Z=1 plane × M*N tiles]... per BIF
	// whitepaper §"Whole slide imaging process".
	imageDepth int

	reader   io.ReaderAt // for SectionReader-based streaming
	fileSize int64       // size of the source; tiles past its end fail when read (#106)

	// maxTileSize is the cached upper bound for Tile/TileInto/tileAtZ
	// output: max(counts) + JPEGTables splice overhead (when applicable),
	// or len(blank tile) for tile-grid-empty fixtures whichever is larger.
	maxTileSize int

	// bodyMaxSize is the cached upper bound for on-disk tile bytes
	// (before any splice prefix is prepended): max(counts). For the
	// Ventana-1 per-tile-embedded case this equals maxTileSize (no
	// splice overhead). For the OS-1 shared-tables case this is strictly
	// less than maxTileSize. Populated at construction regardless of case.
	bodyMaxSize int

	// splicePrefix is the per-IFD constant payload spliced before SOS
	// on every tile when JPEGTables is shared (legacy OS-1 path). nil
	// when tiles are self-contained (Ventana-1 spec-compliant DP 200).
	// BIF is YCbCr — no APP14 marker (unlike SVS).
	splicePrefix []byte

	// layout is the stitch layout for this level: per-tile stitched origin and
	// the stitched extent. For pyramid levels ≥1 and non-DP/legacy slides it is
	// the naive regular grid. Built once in newLevelImpl. See stitch.go and opentile-go#60.
	layout *Layout

	// subtileL0 / subtileShift drive the openslide subtile model for a reduced
	// overlapping pyramid level (opentile-go#80/opentile-go#83). When subtileL0 != nil this level is
	// composited as subtiles of the L0 frame grid: the compositing units are L0
	// frames (col,row), each placed at subtileL0.TileOrigin(col,row) >> shift,
	// sized tileSize>>shift, sourced from this level's stored tile
	// (col>>shift, row>>shift) cropped to its (col,row)-quadrant. This removes
	// the frame overlap baked inside a reduced tile that whole-tile placement
	// cannot. nil for L0 and non-overlapping levels (whole-tile via layout).
	subtileL0    *Layout
	subtileShift uint
}

// newLevelImpl constructs a levelImpl from a classified IFD. The
// EncodeInfo (parsed from the level-0 IFD's XMP) supplies tile
// overlap data — non-zero only when this is the level-0 IFD AND the
// XMP carried meaningful TileJointInfo OverlapX/OverlapY values.
func newLevelImpl(
	index int,
	c classifiedIFD,
	baseMPP float64,
	scanWhitePoint uint8,
	gen Generation,
	encodeInfo *bifxml.EncodeInfo,
	reader io.ReaderAt,
	fileSize int64,
	blanks *blankTiles,
) (*levelImpl, error) {
	p := c.Page
	iw, ok := p.ImageWidth()
	if !ok {
		return nil, fmt.Errorf("bif level=%d: ImageWidth missing", c.Level)
	}
	il, ok := p.ImageLength()
	if !ok {
		return nil, fmt.Errorf("bif level=%d: ImageLength missing", c.Level)
	}
	tw, ok := p.TileWidth()
	if !ok || tw == 0 {
		return nil, fmt.Errorf("bif level=%d: TileWidth missing or zero", c.Level)
	}
	tl, ok := p.TileLength()
	if !ok || tl == 0 {
		return nil, fmt.Errorf("bif level=%d: TileLength missing or zero", c.Level)
	}
	cols, rows, err := p.TileGrid()
	if err != nil {
		return nil, fmt.Errorf("bif level=%d: TileGrid: %w", c.Level, err)
	}
	offsets, err := p.TileOffsets64()
	if err != nil {
		return nil, fmt.Errorf("bif level=%d: TileOffsets: %w", c.Level, err)
	}
	counts, err := p.TileByteCounts64()
	if err != nil {
		return nil, fmt.Errorf("bif level=%d: TileByteCounts: %w", c.Level, err)
	}
	imageDepth, _ := p.ImageDepth() // (1, false) when tag absent
	if imageDepth < 1 {
		imageDepth = 1
	}
	expectedTiles := cols * rows * imageDepth
	if len(offsets) != len(counts) || len(offsets) != expectedTiles {
		return nil, fmt.Errorf("bif level=%d: tile table length mismatch: offsets=%d counts=%d expected=%d (= depth %d × grid %dx%d)",
			c.Level, len(offsets), len(counts), expectedTiles, imageDepth, cols, rows)
	}

	comp, _ := p.Compression()
	ocomp := tiffCompressionToWSIReader(comp)

	// Tag 347 (JPEGTables): optional per spec. Newer BIFs share
	// DQT/DHT here so abbreviated per-tile scans can decode; older
	// BIFs embed everything per-tile. Both arrangements are valid
	// within the spec and both must be supported.
	var jpegTables []byte
	if ocomp == wsireader.CompressionJPEG {
		if tb, ok := p.JPEGTables(); ok {
			jpegTables = tb
		}
	}

	// Per-level MPP: base ScanRes (µm/px at level 0) doubled per pyramid step.
	levelMPPMicrons := baseMPP * float64(int(1)<<c.Level)
	mpp := wsireader.MPP{X: levelMPPMicrons, Y: levelMPPMicrons}

	// TileOverlap is the per-level tile step deficit. Only the
	// level-0 IFD's EncodeInfo carries TileJointInfo entries; we
	// collapse them into a single weighted-average value per spec
	// §8 (matches openslide). Pyramid levels 1+ are non-overlapping
	// per the whitepaper, so they always return wsireader.Point{}.
	var tileOverlap wsireader.Point
	if c.Level == 0 && encodeInfo != nil {
		tileOverlap = weightedAverageOverlap(encodeInfo)
	}

	// Only tiles inside the file count: one past its end fails when read.
	var maxCount uint64
	for i, c := range counts {
		if c > maxCount && tiff.InFile(fileSize, offsets[i], c) {
			maxCount = c
		}
	}
	bodyMaxSize := int(maxCount) // on-disk bytes only; before splice overhead
	maxTileSize := bodyMaxSize
	var splicePrefix []byte
	if ocomp == wsireader.CompressionJPEG && len(jpegTables) > 0 {
		var err error
		splicePrefix, err = jpeg.BuildSplicePrefix(jpegTables, false)
		if err != nil {
			return nil, fmt.Errorf("bif level=%d: build splice prefix: %w", c.Level, err)
		}
		maxTileSize += len(splicePrefix)
	}
	// Empty-tile path returns a small JPEG (~tileSize²/100 bytes
	// typically). It's bounded by the same per-tile envelope; no
	// adjustment needed.

	// Build the stitch layout for this level. The DP overlap-compaction path
	// only applies to level 0 — per the Roche whitepaper §"Image Pyramid",
	// pyramid levels ≥1 are pre-stitched (their tiles abut, no overlap), so
	// EncodeInfo is passed only for c.Level == 0; lower levels get the naive
	// regular grid. The layout is stored on every level for the compositor
	// (Task 7).
	var ei *bifxml.EncodeInfo
	if c.Level == 0 {
		ei = encodeInfo
	}
	layout := BuildLayout(StitchInput{
		Cols: cols, Rows: rows, TileW: int(tw), TileH: int(tl),
		EncodeInfo: ei, Generation: gen,
	})

	// Level.Size = stitched extent for level 0 ONLY (opentile-go#60): the compacted hull
	// (e.g. Ventana-1 = 23432×21504), not the padded IFD ImageWidth that
	// included the phantom 24th tile column. For pyramid levels ≥1 we keep the
	// IFD ImageWidth×ImageLength: those levels are pre-stitched and their IFD
	// extent need not be an exact tile multiple, so the naive layout's
	// cols*tileW (rounded up) would overstate their true width. The naive
	// layout is still stored on every level for the compositor.
	size := wsireader.Size{W: int(iw), H: int(il)}
	if c.Level == 0 {
		size = wsireader.Size{W: layout.Width, H: layout.Height}
	}

	// overlapping: the layout compacted the grid, so the stored tiles overlap
	// and Grid does NOT tile Size — consumers must use the region API, not
	// per-tile Grid iteration (opentile-go#71). buildNaiveLayout sets Width = cols*tileW
	// exactly, so this is false for non-compacted (lower / zero-overlap) levels.
	overlapping := layout.Width < cols*int(tw) || layout.Height < rows*int(tl)

	return &levelImpl{
		index:          index,
		pyrIndex:       c.Level,
		size:           size,
		tileSize:       wsireader.Size{W: int(tw), H: int(tl)},
		grid:           wsireader.Size{W: cols, H: rows},
		compression:    ocomp,
		mpp:            mpp,
		tileOverlap:    tileOverlap,
		overlapping:    overlapping,
		frameIndex:     buildFrameIndex(encodeInfo, cols, rows, imageDepth),
		offsets:        offsets,
		counts:         counts,
		jpegTables:     jpegTables,
		scanWhitePoint: scanWhitePoint,
		blanks:         blanks,
		imageDepth:     imageDepth,
		reader:         reader,
		fileSize:       fileSize,
		maxTileSize:    maxTileSize,
		bodyMaxSize:    bodyMaxSize,
		splicePrefix:   splicePrefix,
		layout:         layout,
	}, nil
}

// weightedAverageOverlap collapses EncodeInfo's per-tile-pair
// `<TileJointInfo>` entries into a single (X, Y) wsireader.Point using
// pixel-count weighting — matches openslide's
// `tile_advance_x / tile_advance_y` computation. Returns wsireader.Point{}
// if there are no joint entries.
//
// The whitepaper says DP 200 only ever produces horizontal overlap
// (OverlapY == 0); we don't enforce that here, just report the data.
// Both local fixtures record OverlapX = OverlapY = 0, so this fold
// returns {0, 0} on real data and the non-zero path is exercised
// only by synthetic-XMP unit tests.
// floorHalveSize halves sz by 2, n times, with integer (floor) division —
// reproducing bio-formats' per-resolution sizeX/sizeY chain for DP pyramids
// (e.g. 23432 → 11716 → 5858 → 2929 → 1464 → …). n == 0 returns sz.
func floorHalveSize(sz wsireader.Size, n int) wsireader.Size {
	w, h := sz.W, sz.H
	for k := 0; k < n; k++ {
		w /= 2
		h /= 2
	}
	return wsireader.Size{W: w, H: h}
}

func weightedAverageOverlap(ei *bifxml.EncodeInfo) wsireader.Point {
	var sumX, sumY, count int
	for _, info := range ei.ImageInfos {
		for _, j := range info.Joints {
			sumX += j.OverlapX
			sumY += j.OverlapY
			count++
		}
	}
	if count == 0 {
		return wsireader.Point{}
	}
	return wsireader.Point{X: sumX / count, Y: sumY / count}
}

func (l *levelImpl) Index() int                         { return l.index }
func (l *levelImpl) Size() wsireader.Size               { return l.size }
func (l *levelImpl) TileSize() wsireader.Size           { return l.tileSize }
func (l *levelImpl) Grid() wsireader.Size               { return l.grid }
func (l *levelImpl) Compression() wsireader.Compression { return l.compression }
func (l *levelImpl) MPP() wsireader.MPP                 { return l.mpp }
func (l *levelImpl) TileOverlap() wsireader.Point       { return l.tileOverlap }

// TileOrigin returns the stitched-space top-left of the compositing unit
// (col,row). For a subtile level (col,row) is an L0 frame and the origin is its
// compacted L0 position scaled down to this level; otherwise it's a stored tile.
func (l *levelImpl) TileOrigin(col, row int) (x, y int, ok bool) {
	if l.subtileL0 != nil {
		fx, fy, fok := l.subtileL0.TileOrigin(col, row)
		if !fok {
			return 0, 0, false
		}
		return fx >> l.subtileShift, fy >> l.subtileShift, true
	}
	if l.layout == nil {
		return col * l.tileSize.W, row * l.tileSize.H, col >= 0 && col < l.grid.W && row >= 0 && row < l.grid.H
	}
	return l.layout.TileOrigin(col, row)
}

// unitSize is the compositing-unit size: the subtile size for a subtile level,
// else the full stored tile size.
//
// The subtile size is ceil(tileSize/2^shift), not the floor. Unit origins are
// floor(L0 origin/2^shift), so neighboring frames can land up to
// ceil(L0 pitch/2^shift) apart; with L0 pitch <= TileH (frames overlap) only a
// ceil-sized unit is guaranteed to reach the next frame. A floored unit left
// 1-px white rows between frame rows wherever TileH isn't a multiple of 2^shift
// (opentile-go#137: legacy iScan TileH=1360 at L9 is 2.66 px, floored to 2, while frame
// rows are up to 2.52 px apart). The compositors clip the extra row to the
// decoded tile's bounds. TileW=1024 and DP's 1024x1024 tiles divide exactly, so
// they're unchanged.
func (l *levelImpl) unitSize() (w, h int) {
	if l.subtileL0 != nil {
		return ceilShift(l.tileSize.W, l.subtileShift), ceilShift(l.tileSize.H, l.subtileShift)
	}
	return l.tileSize.W, l.tileSize.H
}

// ceilShift is ceil(v / 2^sh) for v >= 0.
func ceilShift(v int, sh uint) int {
	return (v + (1 << sh) - 1) >> sh
}

// subtileSource maps a compositing unit (col,row) to the stored tile to decode
// and the crop origin within it. For a subtile level, L0 frame (col,row) sources
// stored tile (col>>shift, row>>shift) at quadrant (col%2^shift, row%2^shift);
// otherwise the unit is the whole tile (itself, no crop).
//
// The quadrant origin uses the PRECISE fractional subtile size, round(q·Dim/n)
// with n=2^shift, not q·(Dim>>shift). The stored tile packs n subtiles per axis
// across its full TileW/TileH, so flooring the per-subtile size leaves a residual
// of up to (n−1)·frac px that the crop origin accumulates — a vertical
// cross-level drift when TileH is not a multiple of n (legacy iScan TileH=1360:
// exact through L4 since 1360=16·85, but 1360/32=42.5 drifts ~15 px at L5+).
// TileW=1024 is a power of two, so its term is exact at every level (matching the
// observed clean-X / drifting-Y signature).
func (l *levelImpl) subtileSource(col, row int) (srcCol, srcRow, cropX, cropY int) {
	if l.subtileL0 == nil {
		return col, row, 0, 0
	}
	sh := l.subtileShift
	mask := (1 << sh) - 1
	n := int64(1) << sh
	qx, qy := int64(col&mask), int64(row&mask)
	cropX = int((qx*int64(l.tileSize.W) + n/2) / n)
	cropY = int((qy*int64(l.tileSize.H) + n/2) / n)
	return col >> sh, row >> sh, cropX, cropY
}

// StitchedSize returns this level's stitched content extent (== Size()). It is
// the single source of truth for the compositor's clip bounds; for DP reduced
// levels this is the hull-derived content extent (opentile-go#78). The stored-grid extent
// (cols*tileW from the naive layout) is recoverable as Grid*TileSize.
func (l *levelImpl) StitchedSize() (w, h int, ok bool) {
	return l.size.W, l.size.H, true
}

// TilesIntersecting returns the compositing units whose stitched extent touches
// the output rectangle [x,y,x+w,y+h). For a subtile level these are L0 frames
// (placed at scaled compacted positions); otherwise stored tiles.
func (l *levelImpl) TilesIntersecting(x, y, w, h int) []TilePlacement {
	if l.subtileL0 != nil {
		return l.subtileL0.SubtilesIntersecting(l.subtileShift, x, y, w, h)
	}
	if l.layout == nil {
		return nil
	}
	return l.layout.TilesIntersecting(x, y, w, h)
}

// indexOf validates (z, col, row) and returns the storage index
// into offsets/counts. For non-volumetric IFDs (imageDepth == 1)
// only z=0 is valid; for volumetric IFDs the layout per spec
// §"Whole slide imaging process" is [Z=0 plane × M*N][Z=1 plane × M*N]...
// — so the Z-stride is `cols*rows`.
//
// A z outside [0, imageDepth) (any z but 0 on a single-plane level) and
// a (col, row) outside the grid both yield ErrTileOutOfBounds.
func (l *levelImpl) indexOf(z, col, row int) (int, error) {
	if z < 0 || z >= l.imageDepth {
		return 0, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: wsireader.ErrTileOutOfBounds}
	}
	if col < 0 || row < 0 || col >= l.grid.W || row >= l.grid.H {
		return 0, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: wsireader.ErrTileOutOfBounds}
	}
	// TILE_OFFSETS is ROW-MAJOR (top-left). Honor the <Frame> nodes when they
	// describe this level's tiles as a complete permutation; otherwise map
	// row-major. (Applying serpentine here — the TileJointInfo stitch-graph
	// numbering — scrambled multi-tile levels; see opentile-go#57.)
	var idx int
	if l.frameIndex != nil {
		s, ok := l.frameIndex[[3]int{z, col, row}]
		if !ok {
			return 0, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: wsireader.ErrTileOutOfBounds}
		}
		idx = s
	} else {
		idx = z*(l.grid.W*l.grid.H) + row*l.grid.W + col
	}
	if idx < 0 || idx >= len(l.offsets) {
		return 0, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: wsireader.ErrTileOutOfBounds}
	}
	return idx, nil
}

// buildFrameIndex derives a (z, col, row) → storage-index map from the
// EncodeInfo <Frame> nodes when they describe this level's tile table exactly:
// one frame per tile, every grid position covered exactly once. The k-th frame
// names the image position of TILE_OFFSETS[k]. Returns nil when the frames are
// absent or don't form a complete permutation of the grid — callers then fall
// back to plain row-major (legacy iScan carries no <Frame> nodes; some DP 200
// levels have a padded grid the frames don't cover — see opentile-go#60).
func buildFrameIndex(ei *bifxml.EncodeInfo, cols, rows, depth int) map[[3]int]int {
	if ei == nil {
		return nil
	}
	var frames []bifxml.Frame
	for _, ii := range ei.ImageInfos {
		frames = append(frames, ii.Frames...)
	}
	want := cols * rows * depth
	if want == 0 || len(frames) != want {
		return nil
	}
	m := make(map[[3]int]int, len(frames))
	for k, f := range frames {
		if f.Col < 0 || f.Col >= cols || f.Row < 0 || f.Row >= rows || f.Z < 0 || f.Z >= depth {
			return nil // outside the grid — distrust the frames, fall back
		}
		key := [3]int{f.Z, f.Col, f.Row}
		if _, dup := m[key]; dup {
			return nil // not a permutation
		}
		m[key] = k
	}
	if len(m) != want {
		return nil
	}
	return m
}

// readTileAtIdx is the canonical tile read: empty-tile blank fill,
// JPEGTables splice, or raw passthrough. Shared between Tile() and
// tileAtZ() so both paths are byte-identical.
func (l *levelImpl) readTileAtIdx(idx, col, row int) ([]byte, error) {
	if l.isEmpty(idx) {
		b, err := l.blankTile()
		if err != nil {
			return nil, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: err}
		}
		return b, nil
	}
	buf, err := tiff.ReadRange(l.reader, l.fileSize, l.offsets[idx], l.counts[idx])
	if err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: err}
	}
	if l.compression == wsireader.CompressionJPEG && len(l.jpegTables) > 0 {
		out, err := jpeg.InsertTables(buf, l.jpegTables)
		if err != nil {
			return nil, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: err}
		}
		return out, nil
	}
	return buf, nil
}

// tileAtZ reads the tile at (col, row) of focal plane z of a volumetric
// (IMAGE_DEPTH > 1) level. (col, row) is in image-space row-major; mapped
// to row-major TILE_OFFSETS storage internally (see indexOf). z is the
// storage-order index 0..imageDepth-1; z=0 is always the nominal focus
// plane per BIF whitepaper §"Whole slide imaging process". Tile reads
// z=0. Not yet reachable through the public API (planes beyond the
// nominal one are a later step of #42).
func (l *levelImpl) tileAtZ(z, col, row int) ([]byte, error) {
	idx, err := l.indexOf(z, col, row)
	if err != nil {
		return nil, err
	}
	return l.readTileAtIdx(idx, col, row)
}

// TileMaxSize is the cached upper bound for Tile / TileInto / tileAtZ
// output bytes on this level (since v0.9).
func (l *levelImpl) TileMaxSize() int { return l.maxTileSize }

// TilePrefix returns the cached splice prefix when this level uses
// shared JPEGTables (OS-1 case), or nil when JPEGTables are
// per-tile-embedded (Ventana-1 case).
//
// Returns a defensive copy — caller may mutate the returned slice.
//
// Specialized in v0.13.
func (l *levelImpl) TilePrefix() []byte {
	if len(l.splicePrefix) == 0 {
		return nil // Ventana-1 case: per-tile embedded JPEGTables
	}
	out := make([]byte, len(l.splicePrefix))
	copy(out, l.splicePrefix)
	return out
}

// TileBodyInto reads the on-disk tile bytes into dst. For levels with
// shared JPEGTables (TilePrefix() != nil, OS-1 case), this skips the
// splice step — caller combines TilePrefix() + TileBodyInto() output
// via wsireader.SpliceJPEGTile to reconstitute the full JPEG. For
// levels with per-tile-embedded JPEGTables (TilePrefix() == nil,
// Ventana-1 case), the on-disk bytes ARE the full self-contained
// JPEG, so this delegates to TileInto.
//
// For empty (AOI-absent) tiles in the shared-tables case, the body
// returned is the synthesized blank-tile JPEG — a complete self-
// contained tile that consumers can use as-is or splice with
// TilePrefix() (wasteful but valid).
//
// Respects the row-major index mapping and AOI blank-fill handling
// of TileInto; only the JPEG-splice step is omitted.
//
// Specialized in v0.13.
func (l *levelImpl) TileBodyInto(x, y int, dst []byte) (int, error) {
	if len(l.splicePrefix) == 0 {
		// Per-tile embedded case (Ventana-1): body IS the full tile.
		return l.TileInto(x, y, dst)
	}
	// Shared-tables case (OS-1): read on-disk body bytes without splice.
	idx, err := l.indexOf(0, x, y)
	if err != nil {
		return 0, err
	}
	if l.isEmpty(idx) {
		// Synthesized blank tile: a complete self-contained JPEG.
		b, err := l.blankTile()
		if err != nil {
			return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
		}
		if len(dst) < len(b) {
			return 0, io.ErrShortBuffer
		}
		return copy(dst, b), nil
	}
	if err := tiff.CheckRange(l.fileSize, l.offsets[idx], l.counts[idx]); err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	length := int(l.counts[idx])
	off := int64(l.offsets[idx])
	if len(dst) < length {
		return 0, io.ErrShortBuffer
	}
	if err := tiff.ReadAtFull(l.reader, dst[:length], off); err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return length, nil
}

// TileBodyMaxSize returns max(counts) for the shared-tables case
// (body bytes only, strictly less than TileMaxSize) or TileMaxSize()
// for the per-tile-embedded case (body == full tile).
//
// Specialized in v0.13.
func (l *levelImpl) TileBodyMaxSize() int {
	if len(l.splicePrefix) == 0 {
		return l.TileMaxSize()
	}
	return l.bodyMaxSize
}

// warm pre-faults the page-cache pages backing every tile on this
// level. For volumetric IFDs (imageDepth > 1) the offsets array
// already contains all Z-plane entries flat; one pass covers them.
func (l *levelImpl) warm() error {
	for i, off := range l.offsets {
		if err := tiff.TouchPages(l.reader, int64(off), int64(l.counts[i])); err != nil {
			return err
		}
	}
	return nil
}

// Tile returns the compressed tile bytes at (col, row) in
// image-space at the nominal focal plane (Z=0). Allocates the
// returned slice; high-RPS callers should switch to TileInto with
// a pooled buffer.
//
// See readTileAtIdx for the empty-tile / JPEGTables-splice / raw
// passthrough behavior shared with tileAtZ.
func (l *levelImpl) Tile(col, row int) ([]byte, error) {
	idx, err := l.indexOf(0, col, row)
	if err != nil {
		return nil, err
	}
	return l.readTileAtIdx(idx, col, row)
}

// TileInto writes the tile at (col, row) into dst (since v0.9).
// Returns io.ErrShortBuffer if len(dst) < TileMaxSize().
func (l *levelImpl) TileInto(col, row int, dst []byte) (int, error) {
	idx, err := l.indexOf(0, col, row)
	if err != nil {
		return 0, err
	}
	return l.readTileAtIdxInto(idx, col, row, dst)
}

// readTileAtIdxInto is the TileInto-shaped variant of readTileAtIdx.
// Writes output bytes into dst; returns io.ErrShortBuffer when dst
// is undersized. Caller has already validated (z, col, row) → idx.
// Splice path uses the in-place jpeg.InsertPrefixInPlace —
// zero internal allocations.
func (l *levelImpl) readTileAtIdxInto(idx, col, row int, dst []byte) (int, error) {
	if l.isEmpty(idx) {
		b, err := l.blankTile()
		if err != nil {
			return 0, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: err}
		}
		if len(dst) < len(b) {
			return 0, io.ErrShortBuffer
		}
		return copy(dst, b), nil
	}
	if err := tiff.CheckRange(l.fileSize, l.offsets[idx], l.counts[idx]); err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: err}
	}
	length := int(l.counts[idx])
	off := int64(l.offsets[idx])
	if l.splicePrefix == nil {
		if len(dst) < length {
			return 0, io.ErrShortBuffer
		}
		if err := tiff.ReadAtFull(l.reader, dst[:length], off); err != nil {
			return 0, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: err}
		}
		return length, nil
	}
	prefixLen := len(l.splicePrefix)
	if len(dst) < length+prefixLen {
		return 0, io.ErrShortBuffer
	}
	if err := tiff.ReadAtFull(l.reader, dst[prefixLen:prefixLen+length], off); err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: err}
	}
	n, err := jpeg.InsertPrefixInPlace(dst, length, l.splicePrefix)
	if err != nil {
		return 0, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: err}
	}
	return n, nil
}

// TileReader returns a streaming reader over the tile at (col, row).
//
//   - Empty entries: a bytes.Reader over the cached blank tile.
//   - JPEG entries with shared tables: the splice produces a buffer
//     that doesn't correspond to a contiguous file region, so we
//     return a bytes.Reader over the spliced output. Streaming
//     buys nothing here.
//   - Other JPEG entries: a zero-copy io.SectionReader over the
//     source TIFF.
func (l *levelImpl) TileReader(col, row int) (io.ReadCloser, error) {
	idx, err := l.indexOf(0, col, row)
	if err != nil {
		return nil, err
	}
	if l.isEmpty(idx) {
		b, err := l.blankTile()
		if err != nil {
			return nil, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: err}
		}
		return io.NopCloser(bytesReader(b)), nil
	}
	if l.compression == wsireader.CompressionJPEG && len(l.jpegTables) > 0 {
		b, err := l.Tile(col, row)
		if err != nil {
			return nil, err
		}
		return io.NopCloser(bytesReader(b)), nil
	}
	sr, err := tiff.SectionReader(l.reader, l.fileSize, l.offsets[idx], l.counts[idx])
	if err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: err}
	}
	return io.NopCloser(sr), nil
}

// isEmpty reports whether the tile at TileOffsets index idx is the
// spec-defined empty marker (offset == 0 AND bytecount == 0).
// blankTile is the tile returned for an empty (unscanned) entry: the
// level's tile size, filled with its scan white point.
func (l *levelImpl) blankTile() ([]byte, error) {
	return l.blanks.get(l.tileSize.W, l.tileSize.H, l.scanWhitePoint)
}

func (l *levelImpl) isEmpty(idx int) bool {
	return l.offsets[idx] == 0 && l.counts[idx] == 0
}

// Tiles iterates every tile position in image-space row-major order.
// Serial — callers parallelize on top of Tile(c, r) if needed.
func (l *levelImpl) Tiles(ctx context.Context) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	return func(yield func(wsireader.Point, wsireader.TileResult) bool) {
		for r := 0; r < l.grid.H; r++ {
			for c := 0; c < l.grid.W; c++ {
				if ctx.Err() != nil {
					return
				}
				b, err := l.Tile(c, r)
				if !yield(wsireader.Point{X: c, Y: r}, wsireader.TileResult{Bytes: b, Err: err}) {
					return
				}
			}
		}
	}
}

// tiffCompressionToWSIReader maps the TIFF Compression tag value to
// wsireader's Compression enum. Mirrors `formats/svs/tiled.go::tiffCompressionToWSIReader`
// (BIF only ever uses JPEG=7 on pyramid IFDs per the whitepaper, but
// we include the small switch for completeness and consistency with
// other format packages).
func tiffCompressionToWSIReader(c uint32) wsireader.Compression {
	switch c {
	case 7:
		return wsireader.CompressionJPEG
	case 1:
		return wsireader.CompressionNone
	case 5:
		return wsireader.CompressionLZW
	default:
		return wsireader.CompressionUnknown
	}
}

// levelImplInspector is a compile-time check that levelImpl has all
// the metadata accessor methods used by the tiler to build value-type
// wsireader.Level slices at Open time.
var _ = (*levelImpl)(nil)

// tileLocation reports where tile (col, row)'s stored body lives: the
// byte range TileBodyInto reads, through the same serpentine index (#24).
// An empty (AOI-absent) tile is a blank wsireader builds: no location.
func (l *levelImpl) tileLocation(col, row int) (int64, int64, error) {
	idx, err := l.indexOf(0, col, row)
	if err != nil {
		return 0, 0, err
	}
	if l.isEmpty(idx) {
		return 0, 0, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: wsireader.ErrTileNotStored}
	}
	off, n, err := tiff.Location(l.fileSize, l.offsets[idx], l.counts[idx])
	if err != nil {
		return 0, 0, &wsireader.TileError{Level: l.index, X: col, Y: row, Err: err}
	}
	return off, n, nil
}
