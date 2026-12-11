package dicom

import (
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	"github.com/wsilabs/wsireader/internal/tiffstrip"
)

// associatedImage serves a single-frame WSM instance (label/overview/
// thumbnail) as raw compressed bytes.
type associatedImage struct {
	typ         wsireader.AssociatedType
	size        wsireader.Size
	compression wsireader.Compression
	data        []byte // the single frame's bytes (already extracted at open time)
	samples     int    // SamplesPerPixel (0028,0002); authoritative for native decode
	photometric string // PhotometricInterpretation (0028,0004)
	icc         []byte // the instance's own ICC Profile (0028,2000); nil if none
}

func (a *associatedImage) Type() wsireader.AssociatedType     { return a.typ }
func (a *associatedImage) Size() wsireader.Size               { return a.size }
func (a *associatedImage) Compression() wsireader.Compression { return a.compression }
func (a *associatedImage) Bytes() ([]byte, error) {
	out := make([]byte, len(a.data))
	copy(out, a.data)
	return out, nil
}

// ICCProfile returns the instance's own ICC Profile (0028,2000), or nil.
// Each DICOM instance carries its own optional profile in its Optical Path,
// so a label or overview is described by its own profile, not the
// pyramid's. It implements wsireader.ICCProfiler (opentile-go#147).
func (a *associatedImage) ICCProfile() []byte { return a.icc }

// Encoding is not supported for DICOM (encapsulated frames; no TIFF strip form).
func (a *associatedImage) Encoding() (wsireader.AssociatedEncoding, bool) {
	return wsireader.AssociatedEncoding{}, false
}

// TIFFTags returns nil, false — DICOM is not a TIFF format.
func (a *associatedImage) TIFFTags() (wsireader.TIFFTags, bool) { return nil, false }

// IFDOffset returns 0, false — DICOM is not a TIFF format.
func (a *associatedImage) IFDOffset() (int64, bool) { return 0, false }

// Decode returns the decoded associated-image pixels (opentile-go#20). Encapsulated
// frames (JPEG / JPEG 2000 / HTJ2K) decode via the registry; native/
// uncompressed frames decode via the strip path using the instance's
// authoritative SamplesPerPixel / PhotometricInterpretation. DICOM PixelData
// is padded to even length (PS3.5 §7.1.1), so the buffer can be one byte
// longer than w*h*samples — that pad byte is tolerated and trimmed (opentile-go#21).
func (a *associatedImage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	if a.compression != wsireader.CompressionNone {
		return assocdecode.ViaCodec(a.compression, a.data, opts)
	}
	w, h := a.size.W, a.size.H
	samples := a.samples
	if samples != 1 && samples != 3 && samples != 4 {
		// No usable SamplesPerPixel — infer from length, tolerating the ≤1-byte
		// even-length pad (len == w*h*s or w*h*s+1).
		samples = 0
		if w > 0 && h > 0 {
			for _, s := range []int{3, 4, 1} {
				if len(a.data) == w*h*s || len(a.data) == w*h*s+1 {
					samples = s
					break
				}
			}
		}
		if samples == 0 {
			samples = 1
		}
	}
	photo := 1 // BlackIsZero
	switch a.photometric {
	case "MONOCHROME1":
		photo = 0 // WhiteIsZero
	case "MONOCHROME2":
		photo = 1
	default:
		if samples >= 3 {
			photo = 2 // RGB
		}
	}
	data := a.data
	if need := w * h * samples; need > 0 && len(data) > need {
		data = data[:need] // drop the even-length pad byte
	}
	return tiffstrip.Decode(tiffstrip.Params{
		Width:       w,
		Height:      h,
		Samples:     samples,
		Photometric: photo,
		Compression: tiffstrip.CompNone,
		Strips:      [][]byte{data},
	}, opts)
}

// dicomTypeToWSIReader maps a WSM ImageType token to an wsireader AssociatedType.
func dicomTypeToWSIReader(role string) wsireader.AssociatedType {
	switch role {
	case "LABEL":
		return wsireader.AssociatedLabel
	case "OVERVIEW":
		return wsireader.AssociatedOverview
	case "THUMBNAIL":
		return wsireader.AssociatedThumbnail
	}
	return wsireader.AssociatedGeneric
}

// buildAssociated extracts single-frame associated images (label/overview/
// thumbnail) from the series. Each instance's bytes are read, the first
// frame is extracted (encapsulated or native) into a heap []byte, then
// the mmap is closed. Instances that cannot be read or have no frames are
// silently skipped.
func buildAssociated(s series, open instanceBytes) []wsireader.AssociatedImage {
	var out []wsireader.AssociatedImage
	for _, a := range s.associated {
		data, closeFn, err := open(a.inst.Path)
		if err != nil {
			continue
		}
		frameData, _, err := extractFirstFrame(data)
		if err != nil {
			closeFn()
			continue
		}
		frame := make([]byte, len(frameData))
		copy(frame, frameData)
		closeFn() // associated bytes are copied out; the mmap is no longer needed
		out = append(out, &associatedImage{
			typ:         dicomTypeToWSIReader(a.role),
			size:        wsireader.Size{W: a.inst.TotalCols, H: a.inst.TotalRows},
			compression: compressionForSyntax(a.inst.TransferSyntax),
			data:        frame,
			samples:     a.inst.SamplesPerPixel,
			photometric: a.inst.Photometric,
			icc:         a.inst.ICCProfile,
		})
	}
	return out
}

// compressionForSyntax maps a DICOM Transfer Syntax UID to wsireader.Compression.
func compressionForSyntax(ts string) wsireader.Compression {
	switch ts {
	case "1.2.840.10008.1.2.4.50": // JPEG Baseline (Process 1)
		return wsireader.CompressionJPEG
	case "1.2.840.10008.1.2.1", "1.2.840.10008.1.2": // Explicit/Implicit VR Little Endian (uncompressed)
		return wsireader.CompressionNone
	case "1.2.840.10008.1.2.4.90", // JPEG 2000 Image Compression (Lossless Only)
		"1.2.840.10008.1.2.4.91": // JPEG 2000 Image Compression
		return wsireader.CompressionJP2K
	case "1.2.840.10008.1.2.4.201", // HTJ2K (Lossless Only)
		"1.2.840.10008.1.2.4.202", // HTJ2K with RPCL Options (Lossless Only)
		"1.2.840.10008.1.2.4.203": // HTJ2K
		return wsireader.CompressionHTJ2K
	default:
		return wsireader.CompressionJPEG // best-effort; all v1 fixture associated images are JPEG
	}
}
