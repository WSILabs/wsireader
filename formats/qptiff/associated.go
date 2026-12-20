package qptiff

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/tiff"
	"github.com/wsilabs/wsireader/internal/tifflzw"
	"github.com/wsilabs/wsireader/internal/tiffstrip"
)

// associatedImage is a QPTIFF thumbnail, overview or label: an RGB image in
// LZW (every sample) or uncompressed strips, decoded through
// internal/tiffstrip. No sample carries an ICC profile, so these carry no
// color profile of their own.
type associatedImage struct {
	imageType    wsireader.AssociatedType
	size         wsireader.Size
	compression  wsireader.Compression
	comp         uint32 // TIFF Compression
	stripOffsets []uint64
	stripCounts  []uint64
	rowsPerStrip int
	page         *tiff.Page
	reader       io.ReaderAt
}

// checkAssociated checks an associated directory is what the reader decodes:
// three chunky 8-bit RGB samples in LZW or uncompressed strips, no
// Predictor.
func checkAssociated(p *tiff.Page) error {
	if err := checkSamples(p, true); err != nil {
		return err
	}
	if tw, ok := p.TileWidth(); ok && tw > 0 {
		return errors.New("stored in tiles: not supported until a sample needs it")
	}
	comp, ok := p.Compression()
	if !ok {
		comp = compNone
	}
	if comp != compNone && comp != compLZW {
		return fmt.Errorf("compression %d: associated images are read in LZW or uncompressed only", comp)
	}
	if pred, _ := p.Predictor(); pred > 1 {
		return fmt.Errorf("Predictor %d: not supported until a sample needs it", pred)
	}
	return nil
}

// maxAssociatedBytes bounds an associated image, decoded (RGB) and its
// strips together, as internal/striplevel bounds an assembled level: a
// hostile size or byte count mustn't make a read allocate without limit.
// The samples' largest, the overview, is 25 MB decoded.
const maxAssociatedBytes = 512 << 20

// newAssociatedImage builds the associated image of directory p of a file
// of fileSize bytes.
func newAssociatedImage(imageType wsireader.AssociatedType, p *tiff.Page, r io.ReaderAt, fileSize int64) (*associatedImage, error) {
	if err := checkAssociated(p); err != nil {
		return nil, err
	}
	size, err := pageSize(p)
	if err != nil {
		return nil, err
	}
	if n := int64(size.W) * int64(size.H) * 3; n > maxAssociatedBytes {
		return nil, fmt.Errorf("%dx%d is %d bytes decoded, over the %d-byte limit", size.W, size.H, n, maxAssociatedBytes)
	}
	offs, counts, err := stripTable(p, fileSize)
	if err != nil {
		return nil, err
	}
	// The image's strips don't share bytes: more than the file means
	// overlapping ranges, which would let a small file cost up to the cap
	// on every read (#106).
	if _, err := tiff.CheckStrips(fileSize, offs, counts); err != nil {
		return nil, invalid("%d strips total more than the file (%d bytes): overlapping ranges", len(counts), fileSize)
	}
	var total uint64
	for _, n := range counts {
		// Each count is at most the file size, so the sum stops short of
		// overflow.
		if total += n; total > maxAssociatedBytes {
			return nil, fmt.Errorf("strips totaling more than the %d-byte limit", maxAssociatedBytes)
		}
	}
	comp, ok := p.Compression()
	if !ok {
		comp = compNone
	}
	rps, _ := p.ScalarU32(tiff.TagRowsPerStrip)
	return &associatedImage{
		imageType:    imageType,
		size:         size,
		compression:  compressionOf(comp),
		comp:         comp,
		stripOffsets: offs,
		stripCounts:  counts,
		rowsPerStrip: int(rps),
		page:         p,
		reader:       r,
	}, nil
}

func (a *associatedImage) Type() wsireader.AssociatedType     { return a.imageType }
func (a *associatedImage) Size() wsireader.Size               { return a.size }
func (a *associatedImage) Compression() wsireader.Compression { return a.compression }

// readStrips reads every strip of the image.
func (a *associatedImage) readStrips() ([][]byte, error) {
	strips := make([][]byte, len(a.stripOffsets))
	for i, off := range a.stripOffsets {
		buf := make([]byte, a.stripCounts[i])
		if err := tiff.ReadAtFull(a.reader, buf, int64(off)); err != nil {
			return nil, fmt.Errorf("qptiff: read %s strip %d: %w", a.imageType, i, err)
		}
		strips[i] = buf
	}
	return strips, nil
}

// Decode decodes every strip into RGB8 or RGBA8 (opts.Format) pixels.
func (a *associatedImage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	strips, err := a.readStrips()
	if err != nil {
		return nil, err
	}
	return tiffstrip.Decode(tiffstrip.Params{
		Width:        a.size.W,
		Height:       a.size.H,
		Samples:      3,
		Photometric:  2,
		Compression:  int(a.comp),
		RowsPerStrip: a.rowsPerStrip,
		Strips:       strips,
	}, opts)
}

// Bytes returns the whole image in its Compression: the RGB samples row by
// row, LZW-encoded as one stream for LZW (the strips can't be joined as
// they are, as SVS and generic-TIFF labels).
func (a *associatedImage) Bytes() ([]byte, error) {
	img, err := a.Decode(decoder.DecodeOptions{Format: decoder.RGB8})
	if err != nil {
		return nil, err
	}
	raster := img.Pix
	if img.Stride != 3*img.Width {
		raster = make([]byte, 0, 3*img.Width*img.Height)
		for y := 0; y < img.Height; y++ {
			raster = append(raster, img.Pix[y*img.Stride:y*img.Stride+3*img.Width]...)
		}
	}
	if a.comp == compNone {
		return raster, nil
	}
	var buf bytes.Buffer
	w := tifflzw.NewWriter(&buf, tifflzw.MSB, 8)
	if _, err := w.Write(raster); err != nil {
		return nil, fmt.Errorf("qptiff: encode %s: %w", a.imageType, err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("qptiff: encode %s: %w", a.imageType, err)
	}
	return buf.Bytes(), nil
}

// Encoding returns the stored strips and the tags to re-emit them as they
// are.
func (a *associatedImage) Encoding() (wsireader.AssociatedEncoding, bool) {
	strips, err := a.readStrips()
	if err != nil {
		return wsireader.AssociatedEncoding{}, false
	}
	return wsireader.AssociatedEncoding{
		Strips:       strips,
		Compression:  a.compression,
		Predictor:    1,
		RowsPerStrip: a.rowsPerStrip,
		Samples:      3,
		Photometric:  2,
	}, true
}

// TIFFTags returns the parsed TIFF tags of the image's directory.
func (a *associatedImage) TIFFTags() (wsireader.TIFFTags, bool) {
	return wsireader.TIFFTagsFromPage(a.page), true
}

// IFDOffset returns the byte offset of the image's directory.
func (a *associatedImage) IFDOffset() (int64, bool) {
	if off := a.page.IFDOffset(); off > 0 {
		return off, true
	}
	return 0, false
}
