package dicom

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
	"github.com/wsilabs/wsireader/internal/tiffstrip"
)

// associatedImage serves a single-frame WSM instance (label/overview/
// thumbnail) as raw compressed bytes.
type associatedImage struct {
	typ         wsireader.AssociatedType
	path        string // the instance's file, named by Validate's messages
	size        wsireader.Size
	compression wsireader.Compression
	syntax      string // Transfer Syntax UID (0002,0010)
	data        []byte // the single frame's bytes (already extracted at open time)
	samples     int    // SamplesPerPixel (0028,0002); authoritative for native decode
	photometric string // PhotometricInterpretation (0028,0004)
	planar      int    // PlanarConfiguration (0028,0006): 1 = color-by-plane (native color only)
	icc         []byte // the instance's own ICC Profile (0028,2000); nil if none
	mismatch    string // the Total Pixel Matrix, when it doesn't fit in the frame; reported by Validate
	edfMissing  string // what an EDF instance lacks that says how it was made (missingEDF); reported by Validate
	provisional string // a Photometric Interpretation not in the WSM list yet (provisionalPhotometric); reported by Validate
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
// authoritative SamplesPerPixel / PhotometricInterpretation / Planar
// Configuration. DICOM PixelData is padded to even length (PS3.5 §7.1.1), so
// the buffer can be one byte longer than w*h*samples — that pad byte is
// tolerated and trimmed (opentile-go#21).
func (a *associatedImage) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	if a.compression != wsireader.CompressionNone {
		return assocdecode.ViaCodec(a.compression, a.data, a.Size(), opts)
	}
	w, h := a.size.W, a.size.H
	// Before any arithmetic on the size (w*h*samples below): a Total Pixel
	// Matrix past an int would wrap it. Non-positive sizes fail in tiffstrip.
	if w > 0 && h > 0 && !tiffstrip.FitsInt(w, h, 4) {
		return nil, fmt.Errorf("dicom: associated %s %dx%d: size out of range", a.typ, w, h)
	}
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
	strips, planar := [][]byte{data}, tiffstrip.PlanarChunky
	if a.planar == 1 && samples > 1 {
		// Color-by-plane: all R, then all G, then all B. tiffstrip takes that
		// as one strip per plane; a frame too short to split fails there.
		planar = tiffstrip.PlanarSeparate
		if n := w * h; n > 0 && len(data) >= n*samples {
			strips = make([][]byte, samples)
			for s := range strips {
				strips[s] = data[s*n : (s+1)*n]
			}
		}
	}
	return tiffstrip.Decode(tiffstrip.Params{
		Width:       w,
		Height:      h,
		Samples:     samples,
		Photometric: photo,
		Compression: tiffstrip.CompNone,
		Planar:      planar,
		Strips:      strips,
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
// thumbnail) from the series. Only each instance's first frame (encapsulated
// or native) is read, then the file is closed. Instances that cannot be read
// or have no frames are silently skipped.
func buildAssociated(s series, open instanceOpener) []wsireader.AssociatedImage {
	var out []wsireader.AssociatedImage
	for _, a := range s.associated {
		src, closeFn, err := open(a.inst.Path)
		if err != nil {
			continue
		}
		frame, _, err := readFirstFrame(src, src.Size(), a.inst.PixelData, a.inst.NumFrames)
		closeFn()
		if err != nil {
			continue
		}
		typ := dicomTypeToWSIReader(a.role)
		size, mismatch := associatedSize(a.inst)
		if mismatch != "" {
			mismatch = fmt.Sprintf("%s (%s): %s", typ, a.inst.Path, mismatch)
		}
		edf := missingEDF(a.inst)
		if edf != "" {
			edf = fmt.Sprintf("%s (%s): %s", typ, a.inst.Path, edf)
		}
		prov := provisionalPhotometric(a.inst)
		if prov != "" {
			prov = fmt.Sprintf("%s (%s): %s", typ, a.inst.Path, prov)
		}
		out = append(out, &associatedImage{
			typ:         typ,
			path:        a.inst.Path,
			size:        size,
			compression: compressionForSyntax(a.inst.TransferSyntax),
			syntax:      a.inst.TransferSyntax,
			data:        frame,
			samples:     a.inst.SamplesPerPixel,
			photometric: a.inst.Photometric,
			planar:      a.inst.PlanarConfig,
			icc:         a.inst.ICCProfile,
			mismatch:    mismatch,
			edfMissing:  edf,
			provisional: prov,
		})
	}
	return out
}

// associatedSize is the size of an associated instance's image, and a
// description of its Total Pixel Matrix when that can't be right (else "").
//
// The size is the Total Pixel Matrix (0048,0006/0007). A single-frame
// instance's one frame (Columns × Rows) must hold it: it may be larger, a
// tile padded past the image (legal under TILED_FULL), but not smaller in
// either direction. 3DHISTECH writes a thumbnail's Total Pixel Matrix
// swapped, 2024 × 896 for an 896 × 2024 frame (#87); when it doesn't fit,
// the frame's size is used, which is what the frame decodes to. A
// multi-frame instance (no sample has one), or one without Columns or
// Rows, keeps its Total Pixel Matrix; one without a Total Pixel Matrix
// takes the frame's size.
func associatedSize(in idicom.Instance) (wsireader.Size, string) {
	tpm := wsireader.Size{W: in.TotalCols, H: in.TotalRows}
	if in.NumFrames > 1 || in.TileCols <= 0 || in.TileRows <= 0 {
		return tpm, ""
	}
	frame := wsireader.Size{W: in.TileCols, H: in.TileRows}
	if tpm.W <= 0 || tpm.H <= 0 {
		return frame, ""
	}
	if tpm.W <= frame.W && tpm.H <= frame.H {
		return tpm, ""
	}
	return frame, fmt.Sprintf("Total Pixel Matrix %d × %d, but its one frame is %d × %d (Columns × Rows); the frame's size is used",
		tpm.W, tpm.H, frame.W, frame.H)
}

// compressionForSyntax maps a DICOM Transfer Syntax UID to the
// wsireader.Compression of a level's or associated image's frames:
// CompressionUnknown for a syntax wsireader doesn't decode (RLE, JPEG 2000
// Part 2, ...). Such frames still read raw, but decoding them fails, and
// Validate's JPEG marker walk (#88) skips them. Levels used to guess JPEG
// for any unknown syntax, which misread JPEG XL (#155). (A syntax the
// WSILabs/dicom parser doesn't know at all, such as Deflated Image Frame,
// never gets here: ParseInstance can't read the file and skips it.)
func compressionForSyntax(ts string) wsireader.Compression {
	switch ts {
	case "1.2.840.10008.1.2.1", "1.2.840.10008.1.2": // Explicit/Implicit VR Little Endian (uncompressed)
		return wsireader.CompressionNone
	case "1.2.840.10008.1.2.4.90", // JPEG 2000 Image Compression (Lossless Only)
		"1.2.840.10008.1.2.4.91": // JPEG 2000 Image Compression
		return wsireader.CompressionJP2K
	case "1.2.840.10008.1.2.4.201", // HTJ2K (Lossless Only)
		"1.2.840.10008.1.2.4.202", // HTJ2K with RPCL Options (Lossless Only)
		"1.2.840.10008.1.2.4.203": // HTJ2K
		return wsireader.CompressionHTJ2K
	case "1.2.840.10008.1.2.4.110", // JPEG XL Lossless
		"1.2.840.10008.1.2.4.111", // JPEG XL JPEG Recompression
		"1.2.840.10008.1.2.4.112": // JPEG XL
		// One frame per fragment (PS3.5 A.4.12), a bare codestream or a
		// container: the decoder takes either. A .111 frame carries the
		// JPEG reconstruction data and decodes to pixels like any other.
		return wsireader.CompressionJPEGXL
	}
	if jpegSyntax(ts) {
		return wsireader.CompressionJPEG
	}
	return wsireader.CompressionUnknown
}

// jpegSyntax reports whether ts is one of the JPEG transfer syntaxes: the
// ITU-T T.81 processes (1.2.840.10008.1.2.4.50 Baseline through .66, the
// retired ones included, and .70, lossless first-order prediction).
// JPEG-LS (.80, .81) is a different codec (ITU-T T.87) that libjpeg-turbo
// doesn't decode, so it isn't one, though it shares the marker structure:
// it used to be reported as JPEG (#155).
func jpegSyntax(ts string) bool {
	n, err := strconv.Atoi(strings.TrimPrefix(ts, "1.2.840.10008.1.2.4."))
	if err != nil || !strings.HasPrefix(ts, "1.2.840.10008.1.2.4.") {
		return false
	}
	return n >= 50 && n <= 66 || n == 70
}
