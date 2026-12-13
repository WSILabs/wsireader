package leicascn

import (
	"errors"
	"fmt"
	"io"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// errUnsupportedAuxiliary is returned by [newAssociatedImage] when
// the auxiliary's lowest-resolution IFD doesn't fit our v0.11
// reader path. Currently only one shape is unsupported:
//
//   - Auxiliary lowest-res IFD spans more than one tile
//     (multi-tile concat would require a JPEG decode+re-encode pass
//     which we don't implement on the auxiliary path).
//
// Tiler.Open() filters these out silently — the IFD is recognized
// but the auxiliary is not exposed via Associated().
var errUnsupportedAuxiliary = errors.New("leicascn: auxiliary image shape unsupported")

// associatedImage is the Leica SCN AssociatedImage. Bytes are read
// eagerly at construction time (typical < 50 KB for a 101×291 JPEG
// tile, well under the 5 MB cap). All SCN auxiliaries get
// Type() == "overview" (v0.15: aligned with DICOM ImageType +
// Python opentile + 5 sibling format readers; was "macro" pre-v0.15
// per Q8). Format-specific metadata (illumination source, objective
// magnification) is exposed via leicascn.MetadataOf when consumers
// need to disambiguate brightfield-macro vs fluorescence-macro.
type associatedImage struct {
	size        wsireader.Size
	compression wsireader.Compression
	bytes       []byte
}

func (a *associatedImage) Type() wsireader.AssociatedType     { return wsireader.AssociatedOverview }
func (a *associatedImage) Size() wsireader.Size               { return a.size }
func (a *associatedImage) Compression() wsireader.Compression { return a.compression }

// Encoding is not supported for Leica SCN (tiled, eagerly decoded; no source strip form).
func (a *associatedImage) Encoding() (wsireader.AssociatedEncoding, bool) {
	return wsireader.AssociatedEncoding{}, false
}

// TIFFTags returns nil, false — Leica SCN associated images don't retain a tiff.Page reference.
func (a *associatedImage) TIFFTags() (wsireader.TIFFTags, bool) { return nil, false }

// IFDOffset returns 0, false — Leica SCN doesn't record per-associated IFD offsets.
func (a *associatedImage) IFDOffset() (int64, bool) { return 0, false }

// Decode returns the decoded associated-image pixels via the registered
// codec decoder (opentile-go#20).
func (a *associatedImage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	data, err := a.Bytes()
	if err != nil {
		return nil, err
	}
	img, err := assocdecode.ViaCodec(a.Compression(), data, opts)
	if err != nil {
		return nil, err
	}
	// The stored tile is padded to the tile size (512×512 for a 101×291
	// image on every sample); return only the image, as Size reports.
	s := max(opts.Scale, 1)
	return cropTopLeft(img, ceilDiv(a.size.W, s), ceilDiv(a.size.H, s)), nil
}

// cropTopLeft returns img cut to w×h at its origin (img itself when it is
// no larger).
func cropTopLeft(img *decoder.Image, w, h int) *decoder.Image {
	if img.Width <= w && img.Height <= h {
		return img
	}
	w, h = min(w, img.Width), min(h, img.Height)
	bpp := 3
	if img.Format == decoder.PixelFormatRGBA {
		bpp = 4
	}
	out := decoder.NewImageFormat(w, h, img.Format)
	for y := 0; y < h; y++ {
		copy(out.Pix[y*out.Stride:y*out.Stride+w*bpp], img.Pix[y*img.Stride:])
	}
	return out
}
func (a *associatedImage) Bytes() ([]byte, error) {
	out := make([]byte, len(a.bytes))
	copy(out, a.bytes)
	return out, nil
}

// newAssociatedImage builds an associatedImage from an auxiliary
// <image> element by selecting its lowest-resolution Dimension
// (smallest area, equivalently highest R), reading the (single) tile
// from that IFD, and splicing the IFD's JPEGTables for a self-
// contained JPEG. Returns errUnsupportedAuxiliary if the lowest-res
// IFD is multi-tile (no fixture exhibits this; preserved for safety).
func newAssociatedImage(img Image, file *tiff.File, r io.ReaderAt) (*associatedImage, error) {
	if len(img.Dimensions) == 0 {
		return nil, fmt.Errorf("leicascn: auxiliary %q has no dimensions", img.Name)
	}

	// Pick the lowest-resolution dimension (smallest area). For our
	// 3 fixtures this is always r=2 at 101×291. Equivalent to
	// max(R), but selecting by area is safer if non-monotonic R
	// sequences ever appear.
	lo := img.Dimensions[0]
	for _, d := range img.Dimensions[1:] {
		if int64(d.SizeX)*int64(d.SizeY) < int64(lo.SizeX)*int64(lo.SizeY) {
			lo = d
		}
	}

	pages := file.Pages()
	if lo.IFD < 0 || lo.IFD >= len(pages) {
		return nil, fmt.Errorf("leicascn: auxiliary %q dimension IFD %d out of range",
			img.Name, lo.IFD)
	}
	page := pages[lo.IFD]

	tw, _ := page.TileWidth()
	tl, _ := page.TileLength()
	if tw == 0 || tl == 0 {
		return nil, fmt.Errorf("leicascn: auxiliary %q IFD %d not tiled",
			img.Name, lo.IFD)
	}
	gx, gy, err := page.TileGrid()
	if err != nil {
		return nil, fmt.Errorf("leicascn: auxiliary %q IFD %d TileGrid: %w",
			img.Name, lo.IFD, err)
	}
	if gx*gy != 1 {
		// Multi-tile auxiliary: out of scope for v0.11; silently
		// dropped by the Tiler builder (caller filters this error).
		return nil, fmt.Errorf("%w: auxiliary %q lowest-res IFD %d is %dx%d tiles",
			errUnsupportedAuxiliary, img.Name, lo.IFD, gx, gy)
	}

	offsets, err := page.TileOffsets64()
	if err != nil {
		return nil, fmt.Errorf("leicascn: auxiliary %q IFD %d TileOffsets: %w",
			img.Name, lo.IFD, err)
	}
	counts, err := page.TileByteCounts64()
	if err != nil {
		return nil, fmt.Errorf("leicascn: auxiliary %q IFD %d TileByteCounts: %w",
			img.Name, lo.IFD, err)
	}
	if len(offsets) != 1 || len(counts) != 1 {
		return nil, fmt.Errorf("leicascn: auxiliary %q IFD %d expected 1 tile, got %d offsets / %d counts",
			img.Name, lo.IFD, len(offsets), len(counts))
	}

	// Read the single tile.
	tileBytes := make([]byte, counts[0])
	if err := tiff.ReadAtFull(r, tileBytes, int64(offsets[0])); err != nil {
		return nil, fmt.Errorf("leicascn: auxiliary %q IFD %d ReadAt: %w",
			img.Name, lo.IFD, err)
	}

	// Splice JPEGTables for a self-contained JPEG. SCN tiles are
	// standard YCbCr JPEG (no Adobe APP14 marker); use InsertTables
	// (no APP14) — same path generictiff uses.
	out := tileBytes
	if tables, ok := page.JPEGTables(); ok && len(tables) > 0 {
		spliced, err := jpeg.InsertTables(tileBytes, tables)
		if err != nil {
			return nil, fmt.Errorf("leicascn: auxiliary %q IFD %d JPEG splice: %w",
				img.Name, lo.IFD, err)
		}
		out = spliced
	}

	return &associatedImage{
		size:        wsireader.Size{W: int(lo.SizeX), H: int(lo.SizeY)},
		compression: wsireader.CompressionJPEG, // SCN auxiliaries are always JPEG (verified across all 3 fixtures)
		bytes:       out,
	}, nil
}
