package szi

import (
	"archive/zip"
	stdimage "image"
	_ "image/jpeg" // register JPEG decoder for stdimage.DecodeConfig

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
)

// associatedImage is the SZI-format wsireader.AssociatedImage
// implementation. Backed by a single ZIP entry (a JPEG file under
// associated_images/).
//
// The SZI spec mandates JPEG for entries in associated_images/;
// dimensions are decoded from the JPEG header at Open() time via
// image.DecodeConfig. Bytes() reads the entire entry on demand.
type associatedImage struct {
	imgType wsireader.AssociatedType // v0.15 Type() value: "label" / "overview" / "thumbnail"
	entry   *zip.File
	width   int
	height  int
	size    int64 // the SZI file's size, bounding what the entry may declare
}

// Type returns the v0.15-aligned associated-image type. Per the
// v0.16 spec mapping, macro.jpg surfaces as "overview" (the DICOM-
// canonical wide-field-slide-image term used by SVS / Philips /
// OME / BIF / leicascn / generictiff); label.jpg as "label"; and
// thumbnail.jpg as "thumbnail".
func (a *associatedImage) Type() wsireader.AssociatedType { return a.imgType }

// Size returns the JPEG image dimensions decoded from the header.
func (a *associatedImage) Size() wsireader.Size {
	return wsireader.Size{W: a.width, H: a.height}
}

// Compression always returns CompressionJPEG. The SZI spec mandates
// JPEG for associated_images/ entries.
func (a *associatedImage) Compression() wsireader.Compression {
	return wsireader.CompressionJPEG
}

// Encoding is not supported for SZI (ZIP-backed JPEG; no TIFF strip form).
func (a *associatedImage) Encoding() (wsireader.AssociatedEncoding, bool) {
	return wsireader.AssociatedEncoding{}, false
}

// TIFFTags returns nil, false — SZI is not a TIFF format.
func (a *associatedImage) TIFFTags() (wsireader.TIFFTags, bool) { return nil, false }

// IFDOffset returns 0, false — SZI is not a TIFF format.
func (a *associatedImage) IFDOffset() (int64, bool) { return 0, false }

// Decode returns the decoded associated-image pixels via the registered
// JPEG decoder (opentile-go#20).
func (a *associatedImage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	data, err := a.Bytes()
	if err != nil {
		return nil, err
	}
	return assocdecode.ViaCodec(a.Compression(), data, a.Size(), opts)
}

// Bytes returns the raw JPEG bytes of the associated image.
func (a *associatedImage) Bytes() ([]byte, error) {
	return readZipEntry(a.entry, a.size, 0)
}

// decodeJPEGDims reads the JPEG header to extract dimensions. Returns
// (width, height, nil) on success. Used at Open() time only; failures
// cause the image to be silently skipped (don't fail the file load).
func decodeJPEGDims(entry *zip.File) (int, int, error) {
	rc, err := entry.Open()
	if err != nil {
		return 0, 0, err
	}
	defer rc.Close()
	cfg, _, err := stdimage.DecodeConfig(rc)
	if err != nil {
		return 0, 0, err
	}
	return cfg.Width, cfg.Height, nil
}

// buildAssociated discovers the optional associated_images/ folder
// and populates t.associated. Filenames per spec page 5:
//
//	macro.jpg     → Type() == "overview"  (per v0.15 alignment)
//	label.jpg     → Type() == "label"
//	thumbnail.jpg → Type() == "thumbnail"
//
// Missing files are skipped (the entire folder is optional). JPEG
// decode failures also skip silently — the rest of the file load
// proceeds. Image dimensions are decoded from JPEG headers eagerly
// at Open() time; subsequent Size() calls return cached values.
func (t *Tiler) buildAssociated() {
	mapping := []struct {
		filename string
		typ      wsireader.AssociatedType
	}{
		{"macro.jpg", wsireader.AssociatedOverview},
		{"label.jpg", wsireader.AssociatedLabel},
		{"thumbnail.jpg", wsireader.AssociatedThumbnail},
	}
	for _, m := range mapping {
		p := t.rootDir + "/associated_images/" + m.filename
		entry, ok := t.entries[p]
		if !ok {
			continue
		}
		w, h, err := decodeJPEGDims(entry)
		if err != nil {
			// Malformed JPEG: skip but don't fail the file load.
			continue
		}
		t.associated = append(t.associated, &associatedImage{
			imgType: m.typ,
			entry:   entry,
			width:   w,
			height:  h,
			size:    t.size,
		})
	}
}
