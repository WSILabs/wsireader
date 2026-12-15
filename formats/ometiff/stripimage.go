package ometiff

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"iter"
	"math"
	"sync"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/boxhalve"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// stripImage is a non-tiled OME level stored as several JPEG strips: each
// strip a standalone JPEG of RowsPerStrip rows, of all samples (chunky) or
// of one sample plane (PlanarConfiguration 2). Bio-Formats writes the small
// levels of Leica-1/-2.ome.tiff this way: planar, one row per strip, one
// 1-component JPEG per row per plane (Leica-1 level 3: 3 × 600 = 1,800
// strips). wsireader used to read only strip 0, as upstream opentile does,
// which gave one real row over gray (#60); this reads every strip.
//
// The level is decoded and assembled once, on first use. Decoded reads
// (DecodedTile, ReadRegion, …) crop the assembled pixels exactly, through
// tiler.ImageDecodedTile. Tile returns a crop re-encoded as a JPEG of quality
// stripTileQuality, since the stored strips can't be cut into tiles
// losslessly; TileLocation reports ErrTileNotStored.
type stripImage struct {
	index, pyrIndex int
	size, tileSize  wsireader.Size
	grid            wsireader.Size
	mpp             wsireader.MPP

	page   *tiff.Page
	reader io.ReaderAt

	once   sync.Once
	pixels *decoder.Image // RGB, size.W × size.H
	err    error
}

// stripTileQuality is the JPEG quality Tile re-encodes at (as the BIF blank
// tile and other synthesized tiles).
const stripTileQuality = 95

// maxStripLevelBytes bounds an assembled level (RGB bytes), so a hostile or
// corrupt file can't make a reader allocate without limit. The levels stored
// this way are a pyramid's small ones (Leica-1 level 2: 16.6 MB).
const maxStripLevelBytes = 512 << 20

// isMultiStripJPEG reports whether a non-tiled page is a JPEG stored in more
// than one strip, which stripImage reads (a single strip goes to oneframe).
func isMultiStripJPEG(p *tiff.Page) bool {
	comp, _ := p.Compression()
	if comp != 7 {
		return false
	}
	offs, err := p.ScalarArrayU64(tiff.TagStripOffsets)
	return err == nil && len(offs) > 1
}

func newStripImage(index int, p *tiff.Page, tileSize, baseSize wsireader.Size, baseMPP wsireader.MPP, r io.ReaderAt) (*stripImage, error) {
	iw, _ := p.ImageWidth()
	il, _ := p.ImageLength()
	size := wsireader.Size{W: int(iw), H: int(il)}
	if size.W <= 0 || size.H <= 0 {
		return nil, fmt.Errorf("strip level: size %v", size)
	}
	if int64(size.W)*int64(size.H)*3 > maxStripLevelBytes {
		return nil, fmt.Errorf("strip level %v: %d bytes decoded exceeds the %d-byte limit", size, int64(size.W)*int64(size.H)*3, maxStripLevelBytes)
	}
	pyr := 0
	if baseSize.W > 0 {
		pyr = max(int(math.Round(math.Log2(float64(baseSize.W)/float64(size.W)))), 0)
	}
	return &stripImage{
		index: index, pyrIndex: pyr,
		size: size, tileSize: tileSize,
		grid: wsireader.Size{W: (size.W + tileSize.W - 1) / tileSize.W, H: (size.H + tileSize.H - 1) / tileSize.H},
		mpp:  scaleMPP(baseMPP, baseSize, size),
		page: p, reader: r,
	}, nil
}

// assembled decodes every strip into the level's RGB pixels, once.
func (l *stripImage) assembled() (*decoder.Image, error) {
	l.once.Do(func() { l.pixels, l.err = l.assemble() })
	return l.pixels, l.err
}

func (l *stripImage) assemble() (*decoder.Image, error) {
	p := l.page
	offs, err := p.ScalarArrayU64(tiff.TagStripOffsets)
	if err != nil {
		return nil, err
	}
	counts, err := p.ScalarArrayU64(tiff.TagStripByteCounts)
	if err != nil {
		return nil, err
	}
	spp, ok := p.SamplesPerPixel()
	if !ok {
		spp = 1
	}
	planar, _ := p.ScalarU32(284) // PlanarConfiguration
	rps, ok := p.ScalarU32(tiff.TagRowsPerStrip)
	if !ok || rps == 0 || int(rps) > l.size.H {
		rps = uint32(l.size.H)
	}
	if spp != 1 && spp != 3 {
		return nil, fmt.Errorf("strip level: %d samples per pixel (want 1 or 3)", spp)
	}
	planes := 1
	if planar == 2 && spp > 1 {
		planes = int(spp)
	}
	perPlane := (l.size.H + int(rps) - 1) / int(rps)
	if len(offs) != planes*perPlane || len(counts) != len(offs) {
		return nil, fmt.Errorf("strip level: %d strips (%d counts), want %d planes × %d", len(offs), len(counts), planes, perPlane)
	}
	if p.HasTag(tiff.TagJPEGTables) {
		return nil, fmt.Errorf("strip level: shared JPEGTables aren't supported")
	}

	fac, ok := decoder.GetByCompressionTag(7)
	if !ok {
		return nil, fmt.Errorf("strip level: no JPEG decoder registered: %w", decoder.ErrCodecUnavailable)
	}
	dec := fac.New()
	defer dec.Close()

	out := decoder.NewImageFormat(l.size.W, l.size.H, decoder.RGB8)
	var buf []byte
	for s := range offs {
		plane, row0 := s/perPlane, (s%perPlane)*int(rps)
		rows := min(int(rps), l.size.H-row0)
		if uint64(cap(buf)) < counts[s] {
			buf = make([]byte, counts[s])
		}
		b := buf[:counts[s]]
		if err := tiff.ReadAtFull(l.reader, b, int64(offs[s])); err != nil {
			return nil, fmt.Errorf("strip level: strip %d: %w", s, err)
		}
		img, err := dec.Decode(b, decoder.DecodeOptions{Format: decoder.RGB8})
		if err != nil {
			return nil, fmt.Errorf("strip level: strip %d: %w", s, err)
		}
		if img.Width < l.size.W || img.Height < rows {
			return nil, fmt.Errorf("strip level: strip %d decodes to %dx%d, need %dx%d", s, img.Width, img.Height, l.size.W, rows)
		}
		for y := 0; y < rows; y++ {
			src := img.Pix[y*img.Stride:]
			dst := out.Pix[(row0+y)*out.Stride:]
			if planes == 1 {
				copy(dst[:3*l.size.W], src[:3*l.size.W])
				continue
			}
			// One plane: a 1-component JPEG decodes to gray in R=G=B.
			for x := 0; x < l.size.W; x++ {
				dst[3*x+plane] = src[3*x]
			}
		}
	}
	return out, nil
}

// crop returns tile (x, y) as RGB pixels of tileSize, outside the level
// white.
func (l *stripImage) crop(x, y int) (*decoder.Image, error) {
	px, err := l.assembled()
	if err != nil {
		return nil, err
	}
	t := decoder.NewImageFormat(l.tileSize.W, l.tileSize.H, decoder.RGB8)
	for i := range t.Pix {
		t.Pix[i] = 0xFF
	}
	x0, y0 := x*l.tileSize.W, y*l.tileSize.H
	w, h := min(l.tileSize.W, l.size.W-x0), min(l.tileSize.H, l.size.H-y0)
	for r := 0; r < h; r++ {
		copy(t.Pix[r*t.Stride:r*t.Stride+3*w], px.Pix[(y0+r)*px.Stride+3*x0:])
	}
	return t, nil
}

func (l *stripImage) inGrid(x, y int) bool {
	return x >= 0 && y >= 0 && x < l.grid.W && y < l.grid.H
}

// decodedTile is tile (x, y) in opts.Format, downscaled by opts.Scale (1,
// 2, 4 or 8, box-filtered like the PNG path).
func (l *stripImage) decodedTile(x, y int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	if !l.inGrid(x, y) {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	format, err := decoder.ResolveRGB8(opts.Format)
	if err != nil {
		return nil, fmt.Errorf("ome: strip level: %w", err)
	}
	t, err := l.crop(x, y)
	if err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	switch opts.Scale {
	case 0, 1:
	case 2:
		t = boxhalve.Halve(t, 1)
	case 4:
		t = boxhalve.Halve(t, 2)
	case 8:
		t = boxhalve.Halve(t, 3)
	default:
		return nil, decoder.ErrUnsupportedScale
	}
	if format != decoder.RGBA8 {
		return t, nil
	}
	o := decoder.NewImageFormat(t.Width, t.Height, decoder.RGBA8)
	for r := 0; r < t.Height; r++ {
		s, d := t.Pix[r*t.Stride:], o.Pix[r*o.Stride:]
		for c := 0; c < t.Width; c++ {
			d[4*c], d[4*c+1], d[4*c+2], d[4*c+3] = s[3*c], s[3*c+1], s[3*c+2], 0xFF
		}
	}
	return o, nil
}

// Tile returns tile (x, y) re-encoded as a JPEG.
func (l *stripImage) Tile(x, y int) ([]byte, error) {
	t, err := l.decodedTile(x, y, decoder.DecodeOptions{})
	if err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rect(0, 0, t.Width, t.Height))
	for r := 0; r < t.Height; r++ {
		s, d := t.Pix[r*t.Stride:], img.Pix[r*img.Stride:]
		for c := 0; c < t.Width; c++ {
			d[4*c], d[4*c+1], d[4*c+2], d[4*c+3] = s[3*c], s[3*c+1], s[3*c+2], 0xFF
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: stripTileQuality}); err != nil {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: err}
	}
	return buf.Bytes(), nil
}

func (l *stripImage) TileInto(x, y int, dst []byte) (int, error) {
	b, err := l.Tile(x, y)
	if err != nil {
		return 0, err
	}
	if len(dst) < len(b) {
		return 0, io.ErrShortBuffer
	}
	return copy(dst, b), nil
}

// TileMaxSize bounds a re-encoded tile: a baseline JPEG of q95 stays well
// under 3 bytes per pixel plus headers.
func (l *stripImage) TileMaxSize() int                               { return 3*l.tileSize.W*l.tileSize.H + 4096 }
func (l *stripImage) TilePrefix() []byte                             { return nil }
func (l *stripImage) TileBodyMaxSize() int                           { return l.TileMaxSize() }
func (l *stripImage) TileBodyInto(x, y int, dst []byte) (int, error) { return l.TileInto(x, y, dst) }

func (l *stripImage) TileReader(x, y int) (io.ReadCloser, error) {
	b, err := l.Tile(x, y)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (l *stripImage) Tiles(ctx context.Context) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	return func(yield func(wsireader.Point, wsireader.TileResult) bool) {
		for y := 0; y < l.grid.H; y++ {
			for x := 0; x < l.grid.W; x++ {
				if err := ctx.Err(); err != nil {
					yield(wsireader.Point{X: x, Y: y}, wsireader.TileResult{Err: err})
					return
				}
				b, err := l.Tile(x, y)
				if !yield(wsireader.Point{X: x, Y: y}, wsireader.TileResult{Bytes: b, Err: err}) {
					return
				}
			}
		}
	}
}
