package wsireader

import (
	"errors"
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
)

// regionLayout is the optional capability a reader implements when its tile
// grid is not a regular spatial partition of the level (BIF stitching, opentile-go#60).
// Discovered via the UnwrapReader chain in imageReadRegionImpl; absent → the
// regular-grid compositing path runs unchanged. Coordinates are image-grid
// (col,row) and level-resolution stitched-output pixels.
type regionLayout interface {
	TileOrigin(level, col, row int) (x, y int, ok bool)
	TilesIntersecting(level, x, y, w, h int) []struct{ Col, Row int }
	StitchedSize(level int) (w, h int, ok bool)
}

// subtileLayout is the optional extension a regionLayout implements when its
// compositing UNITS are subtiles of stored tiles — the openslide Ventana model
// for BIF reduced pyramid levels. A stored reduced tile is a downsample of a
// 2ⁱ×2ⁱ block of L0 camera frames, so it is decomposed into per-frame subtiles,
// each placed at that frame's own compacted position (`L0 origin >> i`). This
// removes the frame overlap that lives *inside* a reduced tile (which whole-tile
// placement cannot), giving an exact 2× pyramid.
//
// When a regionLayout also satisfies subtileLayout, the units returned by
// TilesIntersecting / addressed by TileOrigin are subtile units (indexed by L0
// frame col,row): TileOrigin is the unit's dest, UnitSize is the subtile size,
// and SubtileSource maps the unit to the stored tile to decode + the crop origin
// within it. For levels that are not subtile-decomposed (L0, non-overlapping),
// the implementation returns UnitSize == TileSize and SubtileSource == (col,row,
// 0,0), i.e. whole-tile behavior.
type subtileLayout interface {
	regionLayout
	UnitSize(level int) (w, h int)
	SubtileSource(level, col, row int) (srcCol, srcRow, cropX, cropY int)
}

// unitSizer is an optional extension of subtileLayout for layouts whose units
// differ in size within a level: MIRAX camera pieces, cut at rounded
// boundaries when a stored image doesn't divide evenly (340/8 = 42.5 px gives
// 42- and 43-px pieces). The compositors use UnitSizeAt instead of UnitSize
// when it is present, so a unit never reaches into its neighbor's pixels.
type unitSizer interface {
	UnitSizeAt(level, col, row int) (w, h int)
}

const regionLayoutMaxHops = 16

// regionLayoutOf walks the UnwrapReader chain looking for a regionLayout.
func regionLayoutOf(v any) (regionLayout, bool) {
	for i := 0; v != nil && i <= regionLayoutMaxHops; i++ {
		if rl, ok := v.(regionLayout); ok {
			return rl, true
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			return nil, false
		}
		v = u.UnwrapReader()
	}
	return nil, false
}

// imageReadRegion is the logic-bearing region read, backing
// (*Level).ReadRegion. All coords are at the level's own resolution.
//
// The rectangle may extend beyond the level's bounds; out-of-bounds
// pixels read as the plane's background (see fillBackground): white on an
// RGB plane, 0 on a single-sample plane. Returns ErrRegionEmpty if the
// entire rectangle is outside the level.
//
// Requires a registered decoder for the level's Compression — same
// constraint as DecodedTile.
//
// Internally spans the relevant tiles and decodes each once. On a regular
// tile grid adjacent ReadRegion calls do NOT share a decoded-tile cache; for
// high-throughput patterns use the ScaledStrips iterator (v0.26). Stitched
// (overlapping) levels decode through the per-Slide frame cache that
// StitchedTile uses, so adjacent calls there do share decoded tiles.
//
// WithScale > 1 is unsupported on every format and returns
// decoder.ErrUnsupportedScale (#16): the composite places each tile at its
// full-resolution origin and sizes its scratch at TileSize, so codec-scaled
// tiles can't be assembled here. Use ReadRegionScaled for scaled reads.
func (s *Slide) imageReadRegion(image, level int, r Region, opts ...DecodeOption) (*decoder.Image, error) {
	if r.Size.W <= 0 || r.Size.H <= 0 {
		return nil, ErrRegionEmpty
	}
	cfg := s.readConfig(image, opts)
	dst := decoder.NewImageFormat(r.Size.W, r.Size.H, cfg.format)
	if err := s.imageReadRegionImpl(image, level, r.Origin.X, r.Origin.Y, dst, opts); err != nil {
		return nil, err
	}
	return dst, nil
}

// imageReadRegionInto is the logic-bearing region-into-dst read,
// backing (*Level).ReadRegionInto. origin is at the level's resolution;
// the region size is taken from dst.Width × dst.Height.
func (s *Slide) imageReadRegionInto(image, level int, origin Point, dst *decoder.Image, opts ...DecodeOption) error {
	if dst == nil {
		return fmt.Errorf("wsireader: ReadRegionInto: dst is nil")
	}
	if dst.Width <= 0 || dst.Height <= 0 {
		return ErrRegionEmpty
	}
	return s.imageReadRegionImpl(image, level, origin.X, origin.Y, dst, opts)
}

// imageReadRegionImpl is the shared core. dst is pre-allocated; this
// function fills it (background-fills, then blits decoded tile bytes over
// the in-bounds intersection).
func (s *Slide) imageReadRegionImpl(image, level, x, y int, dst *decoder.Image, opts []DecodeOption) error {
	// Both the regular grid and the stitched composite place tiles at their
	// full-resolution origins, so a tile decoded at a reduced codec scale
	// would land in the wrong place (or fail the TileSize scratch). Match
	// StitchedTile: scale > 1 is unsupported for every format (opentile-go#146, #16).
	if applyDecodeOptions(opts).scale > 1 {
		return decoder.ErrUnsupportedScale
	}
	lvl, err := s.r.Level(image, level)
	if err != nil {
		return err
	}
	native := s.planeFormat(image)

	w, h := dst.Width, dst.Height

	// Clip the requested rectangle to the level's bounds.
	x0 := x
	y0 := y
	x1 := x + w
	y1 := y + h
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > lvl.Size.W {
		x1 = lvl.Size.W
	}
	if y1 > lvl.Size.H {
		y1 = lvl.Size.H
	}
	if x0 >= x1 || y0 >= y1 {
		return ErrRegionEmpty
	}

	// Layout-aware compositing branch (opentile-go#60): readers whose tile grid is not
	// a regular spatial partition of the level (BIF stitching) implement the
	// regionLayout capability, discovered via the UnwrapReader chain. When
	// present, composite by per-tile origin/intersection rather than the
	// regular txMin..txMax grid. Absent → the naive grid path below runs
	// UNCHANGED (the 10 non-BIF formats are bit-identical).
	if rl, ok := regionLayoutOf(s.r); ok {
		if sw, sh, ok := rl.StitchedSize(level); ok {
			if x1 > sw {
				x1 = sw
			}
			if y1 > sh {
				y1 = sh
			}
		}
		if x0 >= x1 || y0 >= y1 {
			return ErrRegionEmpty
		}
		fillBackground(dst, native) // stitched output always background-initialized (overlaps/gaps)
		// Fetch through the per-Slide decoded-frame cache, as StitchedTile does
		// (opentile-go#140). A subtile level (BIF reduced levels) composites one unit per L0
		// frame, so a stored tile feeds up to 2ⁱ×2ⁱ units, often non-consecutively;
		// a single-tile cache re-decoded it for nearly every unit (OS-1 L9: ~1700
		// decodes, 51 s vs 10 ms).
		return compositeStitchedLoop(rl, level, x, y, x0, y0, x1, y1,
			lvl.TileSize.W, lvl.TileSize.H, dst, s.cachedFrameFetch(image, level, dst.Format, opts))
	}

	// v0.29 Layer 1: skip the background fill when the requested region
	// is fully in-bounds AND no edge tile contributes. Edge tiles return
	// less than nominal TileSize, and the blit only writes the actual
	// decoded extent — pre-existing dst contents would leak in without a
	// fill prelude.
	fullyInBounds := x0 == x && y0 == y && x1 == x+w && y1 == y+h
	edgeTileX := x1 == lvl.Size.W && lvl.Size.W%lvl.TileSize.W != 0
	edgeTileY := y1 == lvl.Size.H && lvl.Size.H%lvl.TileSize.H != 0
	if !fullyInBounds || edgeTileX || edgeTileY {
		fillBackground(dst, native)
	}

	// Tile grid covering the clipped rectangle.
	txMin := x0 / lvl.TileSize.W
	tyMin := y0 / lvl.TileSize.H
	txMax := (x1 - 1) / lvl.TileSize.W
	tyMax := (y1 - 1) / lvl.TileSize.H

	// v0.29 Layer 2: borrow a scratch *decoder.Image once per call,
	// reuse across every tile in the loop. Returned on defer.
	// Format follows dst's so the decoder writes into the right
	// pixel layout.
	scratch := borrowTileScratch(lvl.TileSize.W, lvl.TileSize.H, dst.Format)
	defer returnTileScratch(scratch)

	for ty := tyMin; ty <= tyMax; ty++ {
		for tx := txMin; tx <= txMax; tx++ {
			tileX := tx * lvl.TileSize.W
			tileY := ty * lvl.TileSize.H
			// Actual (edge-clipped) decoded extent from level geometry.
			// Most formats store every tile at full TileSize (edge tiles
			// zero-padded), so the reusable TileSize scratch matches the
			// decoded size. Bare DZI/SZI store edge tiles UNPADDED at
			// their actual size; the strict decoder rejects decoding such
			// a sub-TileSize tile into the larger scratch (dst WxH !=
			// decoded WxH). For edge tiles, decode into a freshly-allocated
			// natural-size image instead. Padded-tile formats are
			// byte-identical: their edge tiles still decode to TileSize;
			// only the buffer source changes for the small number of edge
			// tiles in those formats.
			actualW := lvl.Size.W - tileX
			if actualW > lvl.TileSize.W {
				actualW = lvl.TileSize.W
			}
			actualH := lvl.Size.H - tileY
			if actualH > lvl.TileSize.H {
				actualH = lvl.TileSize.H
			}
			// Intersect tile bounds with the clipped output region.
			ix0 := maxInt(tileX, x0)
			iy0 := maxInt(tileY, y0)
			ix1 := minInt(tileX+actualW, x1)
			iy1 := minInt(tileY+actualH, y1)
			if ix0 >= ix1 || iy0 >= iy1 {
				continue
			}
			src := scratch
			var err error
			if actualW < lvl.TileSize.W || actualH < lvl.TileSize.H {
				src, err = s.imageDecodedTile(image, level, tx, ty, opts...)
			} else {
				err = s.imageDecodedTileInto(image, level, tx, ty, scratch, opts...)
			}
			if errors.Is(err, ErrSparseTile) {
				// An empty cell (DICOM TILED_SPARSE, IFE null tile) has no
				// pixels: it is background, like the area outside the level.
				// dst may not have been filled above, so fill the cell.
				fillBackgroundRect(dst, native, ix0-x, iy0-y, ix1-ix0, iy1-iy0)
				continue
			}
			if err != nil {
				return fmt.Errorf("wsireader: decode tile (%d,%d) at level %d: %w", tx, ty, level, err)
			}
			srcX := ix0 - tileX
			srcY := iy0 - tileY
			srcW := ix1 - ix0
			srcH := iy1 - iy0
			dstX := ix0 - x
			dstY := iy0 - y
			if err := blitInto(src, srcX, srcY, srcW, srcH, dst, dstX, dstY); err != nil {
				return fmt.Errorf("wsireader: tile (%d,%d) at level %d: %w", tx, ty, level, err)
			}
		}
	}
	return nil
}

// fillWhite sets every pixel of img to opaque white: all sample bytes 0xFF
// (alpha too). Bytes past each row's pixels (Stride padding) are left
// alone. It fills with doubling copies (memmove speed): the per-byte loop
// it replaces took ~0.2 s per 40 MB strip (#14).
func fillWhite(img *decoder.Image) {
	fillPixels(img, whitePixel(img.Format))
}

// fillBackground fills img with the background of a plane whose native
// format is native: what an area outside the image, or an empty sparse
// cell, reads as. See backgroundPixel.
func fillBackground(img *decoder.Image, native decoder.PixelFormat) {
	fillPixels(img, backgroundPixel(native, img.Format))
}

// fillBackgroundRect fills the w×h rectangle of img at (x, y) with the
// background of a plane whose native format is native.
func fillBackgroundRect(img *decoder.Image, native decoder.PixelFormat, x, y, w, h int) {
	px := backgroundPixel(native, img.Format)
	bpp := len(px)
	rowBytes := w * bpp
	if rowBytes <= 0 || h <= 0 {
		return
	}
	first := y*img.Stride + x*bpp
	fillPattern(img.Pix[first:first+rowBytes], px)
	for r := 1; r < h; r++ {
		o := (y+r)*img.Stride + x*bpp
		copy(img.Pix[o:o+rowBytes], img.Pix[first:first+rowBytes])
	}
}

// backgroundPixel is one background pixel, in format f, of a plane whose
// native format is native. An RGB plane's background is white (every byte
// 0xFF, alpha included), the glass of a brightfield slide. A single-sample
// plane (a fluorescence channel) has 0 there, no signal, widened to f as
// decoder.ConvertInto widens it: an RGBA8 read is opaque black, the same
// as a Gray8 read converted afterwards.
func backgroundPixel(native, f decoder.PixelFormat) []byte {
	if native.Samples != 1 {
		return whitePixel(f)
	}
	px := make([]byte, f.BytesPerPixel())
	if f.Samples == 4 {
		// The alpha sample is the last one; opaque is all ones.
		for i := len(px) - int(f.Bits)/8; i < len(px); i++ {
			px[i] = 0xFF
		}
	}
	return px
}

// whitePixel is one opaque white pixel in format f: every byte 0xFF.
func whitePixel(f decoder.PixelFormat) []byte {
	px := make([]byte, f.BytesPerPixel())
	for i := range px {
		px[i] = 0xFF
	}
	return px
}

// fillPixels sets every pixel of img to px (one pixel in img's format).
// Bytes past each row's pixels (Stride padding) are left alone.
func fillPixels(img *decoder.Image, px []byte) {
	rowBytes := img.Width * len(px)
	if rowBytes <= 0 || img.Height <= 0 {
		return
	}
	if img.Stride == rowBytes {
		fillPattern(img.Pix[:rowBytes*img.Height], px)
		return
	}
	fillPattern(img.Pix[:rowBytes], px)
	for y := 1; y < img.Height; y++ {
		copy(img.Pix[y*img.Stride:y*img.Stride+rowBytes], img.Pix[:rowBytes])
	}
}

// fillPattern repeats px over b, whose length is a multiple of len(px),
// with doubling copies.
func fillPattern(b, px []byte) {
	if len(px) == 0 {
		return
	}
	n := copy(b, px)
	for n < len(b) {
		n += copy(b[n:], b[:n])
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
