package wsireader

import (
	"context"
	"io"
	"iter"

	"github.com/wsilabs/wsireader/decoder"
)

// This file holds the receiver-method read API on *Level. Each method
// delegates to the owning Slide's image* read method (or the format
// reader's Image* method) with the coordinates (image, level) = (the
// plane's internal image id, l.Index), which the Slide sets when it builds
// its navigation. A *Level obtained via navigation (Plane.Level,
// Plane.Levels) carries its back-references; calling these on a zero-value
// Level (slide == nil) panics, by design — a metadata-only Level cannot
// read pixels.

// image is the level's internal image id: its plane's.
func (l *Level) image() int { return l.plane.id }

// Tile returns the compressed tile bytes at tile coordinates (tx, ty).
func (l *Level) Tile(tx, ty int) ([]byte, error) {
	return l.slide.r.ImageRawTile(l.image(), l.Index, tx, ty)
}

// TileInto fills dst with the compressed tile bytes at (tx, ty), the same
// bytes Tile returns, and returns the byte count written. A dst too small
// for the tile gets io.ErrShortBuffer (see TileMaxSize).
func (l *Level) TileInto(tx, ty int, dst []byte) (int, error) {
	return l.slide.r.ImageRawTileInto(l.image(), l.Index, tx, ty, dst)
}

// TileReader returns a streaming reader for the compressed tile at
// (tx, ty): the bytes Tile returns. A tile whose bytes don't lie inside
// the file fails here, as it does in Tile, instead of streaming short.
func (l *Level) TileReader(tx, ty int) (io.ReadCloser, error) {
	return l.slide.r.ImageTileReader(l.image(), l.Index, tx, ty)
}

// TileMaxSize returns the upper bound on compressed tile byte size at
// this level — for sizing buffers passed to TileInto.
//
// It bounds every stored tile (one TileLocation reports). For tiles
// wsireader builds (NDPI crops, one-frame and strip-assembled levels) and
// bare DZI tile files, which are separate files of any size, it is an
// estimate that holds for scanner output; a tile it doesn't cover makes
// TileInto return io.ErrShortBuffer, and Tile still reads it.
func (l *Level) TileMaxSize() int {
	return l.slide.r.ImageTileMaxSize(l.image(), l.Index)
}

// KnownTileMaxSize returns TileMaxSize when finding it reads nothing more
// from the file, and 0, false when it would (#213): a DICOM level whose
// instance has no offset table, until its frames are indexed by its first
// tile read or a TileMaxSize call. TileMaxSize then reads every frame's
// 8-byte item header, 0.6 s for a level of 116,000 frames. Every other
// level reports true. A caller that only lists levels uses this, and
// leaves the reading for when it reads tiles.
func (l *Level) KnownTileMaxSize() (int, bool) {
	if k, ok := knownTileMaxSizerOf(l.slide.r); ok {
		return k.ImageKnownTileMaxSize(l.image(), l.Index)
	}
	return l.TileMaxSize(), true
}

// knownTileMaxSizer is a reader whose ImageTileMaxSize may read the file
// (DICOM's frame walk): it says when it wouldn't (Level.KnownTileMaxSize).
type knownTileMaxSizer interface {
	ImageKnownTileMaxSize(image, level int) (int, bool)
}

// knownTileMaxSizerOf finds a knownTileMaxSizer through the UnwrapReader
// chain, as regionLayoutOf does.
func knownTileMaxSizerOf(v any) (knownTileMaxSizer, bool) {
	for i := 0; v != nil && i <= regionLayoutMaxHops; i++ {
		if k, ok := v.(knownTileMaxSizer); ok {
			return k, true
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			return nil, false
		}
		v = u.UnwrapReader()
	}
	return nil, false
}

// TilePrefix returns the shared codec prefix (e.g. JPEG tables) for this
// level, or nil if the codec has no prefix.
func (l *Level) TilePrefix() []byte {
	return l.slide.r.ImageTilePrefix(l.image(), l.Index)
}

// TileBodyInto fills dst with the tile body bytes (no prefix) at (tx, ty).
func (l *Level) TileBodyInto(tx, ty int, dst []byte) (int, error) {
	return l.slide.r.ImageTileBodyInto(l.image(), l.Index, tx, ty, dst)
}

// TileBodyMaxSize returns the upper bound on tile-body (no prefix) byte
// size at this level, with TileMaxSize's caveat for tiles wsireader
// builds and bare DZI tile files.
func (l *Level) TileBodyMaxSize() int {
	return l.slide.r.ImageTileBodyMaxSize(l.image(), l.Index)
}

// DecodedTile returns the decoded pixels for the tile at (tx, ty).
func (l *Level) DecodedTile(tx, ty int, opts ...DecodeOption) (*decoder.Image, error) {
	if err := l.slide.checkRead(l.image(), opts); err != nil {
		return nil, err
	}
	img, err := l.slide.imageDecodedTile(l.image(), l.Index, tx, ty, opts...)
	if err == nil {
		err = l.slide.finishSRGB(l.image(), img, opts)
	}
	return img, err
}

// DecodedTileInto decodes the tile at (tx, ty) into the caller-provided
// dst.
func (l *Level) DecodedTileInto(tx, ty int, dst *decoder.Image, opts ...DecodeOption) error {
	opts, err := prepareInto(dst, l.plane.Format(), opts)
	if err != nil {
		return err
	}
	if err := l.slide.checkRead(l.image(), opts); err != nil {
		return err
	}
	err = l.slide.imageDecodedTileInto(l.image(), l.Index, tx, ty, dst, opts...)
	if err == nil {
		err = l.slide.finishSRGB(l.image(), dst, opts)
	}
	return err
}

// ReadRegion returns the decoded pixels for rectangle r at this level's
// own resolution. WithScale > 1 is unsupported and returns
// decoder.ErrUnsupportedScale, as with StitchedTile; use the Plane's
// ReadRegionScaled for scaled reads.
func (l *Level) ReadRegion(r Region, opts ...DecodeOption) (*decoder.Image, error) {
	if err := l.slide.checkRead(l.image(), opts); err != nil {
		return nil, err
	}
	img, err := l.slide.imageReadRegion(l.image(), l.Index, r, opts...)
	if err == nil {
		err = l.slide.finishSRGB(l.image(), img, opts)
	}
	return img, err
}

// ReadRegionInto decodes a region into the caller-provided dst. origin is
// at this level's resolution; the region size is taken from dst. Scale
// handling is as for ReadRegion.
func (l *Level) ReadRegionInto(origin Point, dst *decoder.Image, opts ...DecodeOption) error {
	opts, err := prepareInto(dst, l.plane.Format(), opts)
	if err != nil {
		return err
	}
	if err := l.slide.checkRead(l.image(), opts); err != nil {
		return err
	}
	err = l.slide.imageReadRegionInto(l.image(), l.Index, origin, dst, opts...)
	if err == nil {
		err = l.slide.finishSRGB(l.image(), dst, opts)
	}
	return err
}

// Tiles returns a row-major range-over-function iterator over all tiles
// at this level.
func (l *Level) Tiles(ctx context.Context) iter.Seq2[Point, TileResult] {
	return l.slide.r.ImageRangeTiles(ctx, l.image(), l.Index)
}

// Warm pre-warms the page cache for this level, a hint, and indexes a
// DICOM level that needs it (IndexState), reading every frame's item
// header.
func (l *Level) Warm() error {
	return l.slide.r.WarmLevel(l.image(), l.Index)
}

// WarmContext is Warm, stopped when ctx is done (#220). A DICOM level's
// index walk (see IndexState) checks ctx as it reads; stopped partway, it
// returns ctx's error and leaves the level IndexNeeded, and the next read
// or Warm starts over. Other formats' Warm isn't stopped once begun; a ctx
// already done returns its error before any reading.
func (l *Level) WarmContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w, ok := contextWarmerOf(l.slide.r); ok {
		return w.WarmLevelContext(ctx, l.image(), l.Index)
	}
	return l.Warm()
}

// contextWarmer is a reader whose WarmLevel can be stopped partway
// (DICOM's frame walk).
type contextWarmer interface {
	WarmLevelContext(ctx context.Context, image, level int) error
}

// contextWarmerOf finds a contextWarmer through the UnwrapReader chain,
// as knownTileMaxSizerOf does.
func contextWarmerOf(v any) (contextWarmer, bool) {
	for i := 0; v != nil && i <= regionLayoutMaxHops; i++ {
		if w, ok := v.(contextWarmer); ok {
			return w, true
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			return nil, false
		}
		v = u.UnwrapReader()
	}
	return nil, false
}

// TIFFTags returns the parsed TIFF tags of this level's backing IFD.
// ok=false for non-TIFF formats.
func (l *Level) TIFFTags() (TIFFTags, bool) {
	return l.slide.imageLevelTIFFTags(l.image(), l.Index)
}

// StitchedTile returns a clean, non-overlapping display tile from the canonical
// grid StitchedGrid() (== ceil(Size/TileSize)). For overlapping levels
// (Overlapping == true: stitched BIF, MRXS and multi-region Leica SCN) it
// composites the stitched image so the returned tile is a true partition of
// Size; for every other format it is exactly DecodedTile. Pixels match
// ReadRegion over the tile's rectangle.
//
// Use this (with StitchedGrid) for display/rendering. Use Tile / DecodedTile +
// Grid only when you want the raw stored (possibly overlapping) tiles, e.g. for
// faithful transcoding. Scale > 1 is unsupported on overlapping levels (use the
// Plane's ReadRegionScaled / ScaledStrips); it returns ErrUnsupportedScale.
func (l *Level) StitchedTile(tx, ty int, opts ...DecodeOption) (*decoder.Image, error) {
	if err := l.slide.checkRead(l.image(), opts); err != nil {
		return nil, err
	}
	img, err := l.slide.imageStitchedTile(l.image(), l.Index, tx, ty, opts...)
	if err == nil {
		err = l.slide.finishSRGB(l.image(), img, opts)
	}
	return img, err
}

// StitchedTileInto is the allocation-free form of StitchedTile: it composites
// the display tile (tx, ty) into the caller-provided dst. The composite is done
// in dst's own pixel format, and dst is filled with the plane's background
// (white on an RGB plane, 0 on a single-sample plane) before compositing. Reuse
// one dst across a display-grid traversal to avoid a per-tile allocation.
//
// The DISPLAY TILE SIZE is dst's own dimensions: for an OVERLAPPING level
// (stitched BIF) the composite is region-based, so dst may be any size — a
// viewer can render uniform/square display tiles (e.g. 512×512) even though the
// level stores non-square tiles (legacy BIF is 1024×1360). Pair it with
// StitchedGridFor(dstSize) for the matching iteration grid; the result is
// pixel-identical to ReadRegion over [tx*dst.W, ty*dst.H, dst.W, dst.H]. For a
// NON-overlapping level it behaves like DecodedTileInto, so dst must be the
// level's TileSize (retiling other formats to a custom size is not in scope —
// they store square tiles; use ReadRegion for an arbitrary rectangle).
func (l *Level) StitchedTileInto(tx, ty int, dst *decoder.Image, opts ...DecodeOption) error {
	opts, err := prepareInto(dst, l.plane.Format(), opts)
	if err != nil {
		return err
	}
	if err := l.slide.checkRead(l.image(), opts); err != nil {
		return err
	}
	err = l.slide.imageStitchedTileInto(l.image(), l.Index, tx, ty, dst, opts...)
	if err == nil {
		err = l.slide.finishSRGB(l.image(), dst, opts)
	}
	return err
}

// StitchedGrid is the canonical display grid, ceil(Size/TileSize) per axis — a
// clean partition of Size. Equals Grid for non-overlapping levels; for an
// overlapping level it is the grid that tiles Size (whereas Grid stays the raw
// overlapping grid). Iterate StitchedGrid with StitchedTile to render.
func (l *Level) StitchedGrid() Size {
	return Size{
		W: ceilDiv(l.Size.W, l.TileSize.W),
		H: ceilDiv(l.Size.H, l.TileSize.H),
	}
}

// StitchedGridFor is StitchedGrid for a caller-chosen display tile size:
// ceil(Size/tile) per axis. Iterate it with StitchedTileInto using a tile-sized
// dst to render display tiles at a uniform/square size independent of the stored
// (possibly non-square) TileSize — e.g. legacy BIF stores 1024×1360 but a viewer
// can render 512×512. The caller-chosen size is honored on overlapping levels;
// on non-overlapping levels StitchedTileInto still requires dst == TileSize, so
// use StitchedGrid there. Returns the zero Size for a non-positive tile.
func (l *Level) StitchedGridFor(tile Size) Size {
	if tile.W <= 0 || tile.H <= 0 {
		return Size{}
	}
	return Size{
		W: ceilDiv(l.Size.W, tile.W),
		H: ceilDiv(l.Size.H, tile.H),
	}
}

// TileContentRect returns the content sub-rectangle within the decoded tile
// (col,row) — its in-tile origin and size. For OverlapBordered levels the
// origin is the overlap border to skip ((col>0?ov:0, row>0?ov:0)) and the size
// is the content cell clipped at the level's right/bottom edge; a consumer
// crops a decoded tile to this rect to drop the redundant overlap. For
// OverlapNone it is the full clipped cell at origin (0,0) — a universal "where
// is the real content" answer. ok is false for OverlapStitched (Grid does not
// tile Size — use the region API) and for an out-of-grid (col,row).
func (l *Level) TileContentRect(col, row int) (Region, bool) {
	if l.OverlapMode == OverlapStitched {
		return Region{}, false
	}
	if col < 0 || row < 0 || col >= l.Grid.W || row >= l.Grid.H {
		return Region{}, false
	}
	var ox, oy int
	if l.OverlapMode == OverlapBordered {
		if col > 0 {
			ox = l.TileOverlap.X
		}
		if row > 0 {
			oy = l.TileOverlap.Y
		}
	}
	w := l.TileSize.W
	if rem := l.Size.W - col*l.TileSize.W; rem < w {
		w = rem
	}
	h := l.TileSize.H
	if rem := l.Size.H - row*l.TileSize.H; rem < h {
		h = rem
	}
	return Region{Origin: Point{X: ox, Y: oy}, Size: Size{W: w, H: h}}, true
}
