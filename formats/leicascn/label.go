package leicascn

import (
	"fmt"
	"io"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// labelHeightDenom: the synthesized label is the bottom 1/labelHeightDenom of
// the collection photo. Measured on all four Leica SCN samples (openslide
// testdata Leica-1, -2, -3, -Fluorescence-1): the 1616×4668 collection photo
// shows the whole slide with the label at the bottom, covering 26–30% of the
// height (Leica-1's label starts at ~70%, so a 30% crop would clip it). A
// third leaves a little glass above the label, the same fraction BIF uses for
// its top-of-slide label. The SCN XML has no label region (#8).
const labelHeightDenom = 3

// labelImage is the printed label, synthesized as the bottom third of the
// brightfield collection photo at its largest stored size (#8). The photo is
// tiled, so the crop decodes the tiles it covers and assembles them. It has
// no backing IFD of its own, so Encoding / TIFFTags / IFDOffset report false,
// and Compression() is None (Bytes is the cropped RGB raster).
type labelImage struct {
	r        io.ReaderAt
	fileSize int64          // size of the source; tiles past its end fail when read (#106)
	full     wsireader.Size // the collection photo at this IFD
	tile     wsireader.Size
	offsets  []uint64
	counts   []uint64
	tables   []byte
	size     wsireader.Size // the label crop at full resolution
}

// newLabelImage builds the label from the largest stored dimension of a
// brightfield collection image. Returns nil, nil when img has nothing usable
// (no dimensions, or an untiled IFD).
func newLabelImage(img Image, file *tiff.File, r io.ReaderAt) (*labelImage, error) {
	if len(img.Dimensions) == 0 {
		return nil, nil
	}
	hi := img.Dimensions[0]
	for _, d := range img.Dimensions[1:] {
		if int64(d.SizeX)*int64(d.SizeY) > int64(hi.SizeX)*int64(hi.SizeY) {
			hi = d
		}
	}
	pages := file.Pages()
	if hi.IFD < 0 || hi.IFD >= len(pages) {
		return nil, fmt.Errorf("leicascn: collection image %q dimension IFD %d out of range", img.Name, hi.IFD)
	}
	page := pages[hi.IFD]
	tw, _ := page.TileWidth()
	tl, _ := page.TileLength()
	if comp, _ := page.Compression(); tw == 0 || tl == 0 || comp != 7 {
		return nil, nil // untiled or not JPEG: no SCN sample has this shape
	}
	offsets, err := page.TileOffsets64()
	if err != nil {
		return nil, fmt.Errorf("leicascn: collection image %q IFD %d TileOffsets: %w", img.Name, hi.IFD, err)
	}
	counts, err := page.TileByteCounts64()
	if err != nil {
		return nil, fmt.Errorf("leicascn: collection image %q IFD %d TileByteCounts: %w", img.Name, hi.IFD, err)
	}
	full := wsireader.Size{W: int(hi.SizeX), H: int(hi.SizeY)}
	tile := wsireader.Size{W: int(tw), H: int(tl)}
	across, down := ceilDiv(full.W, tile.W), ceilDiv(full.H, tile.H)
	if len(offsets) != across*down || len(counts) != across*down {
		return nil, fmt.Errorf("leicascn: collection image %q IFD %d has %d tiles, want %d×%d",
			img.Name, hi.IFD, len(offsets), across, down)
	}
	h := full.H / labelHeightDenom
	if h < 1 {
		return nil, nil
	}
	tables, _ := page.JPEGTables()
	return &labelImage{
		r: r, fileSize: file.Size(), full: full, tile: tile,
		offsets: offsets, counts: counts, tables: tables,
		size: wsireader.Size{W: full.W, H: h},
	}, nil
}

func (l *labelImage) Type() wsireader.AssociatedType     { return wsireader.AssociatedLabel }
func (l *labelImage) Size() wsireader.Size               { return l.size }
func (l *labelImage) Compression() wsireader.Compression { return wsireader.CompressionNone }

// Encoding is unsupported: the label is synthesized, with no stored form.
func (l *labelImage) Encoding() (wsireader.AssociatedEncoding, bool) {
	return wsireader.AssociatedEncoding{}, false
}

// TIFFTags / IFDOffset report false: synthesized, no IFD of its own.
func (l *labelImage) TIFFTags() (wsireader.TIFFTags, bool) { return nil, false }
func (l *labelImage) IFDOffset() (int64, bool)             { return 0, false }

// Bytes returns the label as tightly packed RGB (Compression() == None).
func (l *labelImage) Bytes() ([]byte, error) {
	img, err := l.Decode(decoder.DecodeOptions{Format: decoder.RGB8})
	if err != nil {
		return nil, err
	}
	return img.Pix, nil
}

// Decode decodes the tiles under the bottom third of the collection photo
// and assembles the crop. opts.Scale decodes each tile at that scale; the
// crop is the bottom third of the scaled photo.
func (l *labelImage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	scale := max(opts.Scale, 1)
	format, err := decoder.ResolveRGB8(opts.Format)
	if err != nil {
		return nil, fmt.Errorf("leicascn: label: %w", err)
	}
	fullW, fullH := ceilDiv(l.full.W, scale), ceilDiv(l.full.H, scale)
	h := max(fullH/labelHeightDenom, 1)
	y0 := fullH - h
	out := decoder.NewImageFormat(fullW, h, format)
	bpp := format.BytesPerPixel()
	across := ceilDiv(l.full.W, l.tile.W)
	stw, sth := l.tile.W/scale, l.tile.H/scale // tile sizes divide by 2, 4, 8
	for ty := y0 / sth; ty*sth < fullH; ty++ {
		for tx := 0; tx < across; tx++ {
			tileImg, err := l.decodeTile(tx+ty*across, decoder.DecodeOptions{Scale: opts.Scale, Format: format})
			if err != nil {
				return nil, fmt.Errorf("leicascn: label tile (%d,%d): %w", tx, ty, err)
			}
			// Copy the part of the tile inside the crop.
			for y := max(ty*sth, y0); y < min((ty+1)*sth, fullH); y++ {
				sx0 := tx * stw
				n := min(stw, tileImg.Width, fullW-sx0) * bpp
				src := tileImg.Pix[(y-ty*sth)*tileImg.Stride:]
				copy(out.Pix[(y-y0)*out.Stride+sx0*bpp:], src[:n])
			}
		}
	}
	return out, nil
}

func (l *labelImage) decodeTile(i int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	b, err := tiff.ReadRange(l.r, l.fileSize, l.offsets[i], l.counts[i])
	if err != nil {
		return nil, err
	}
	if len(l.tables) > 0 {
		spliced, err := jpeg.InsertTables(b, l.tables)
		if err != nil {
			return nil, err
		}
		b = spliced
	}
	return assocdecode.ViaCodec(wsireader.CompressionJPEG, b, l.tile, opts)
}
