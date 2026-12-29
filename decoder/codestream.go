package decoder

// CodestreamInspector is implemented by codec Factories that can return codec-domain
// metadata about an encoded codestream from its header alone — without fully
// decoding the frame (opentile-go#41). Not every Factory implements it; consumers
// type-assert:
//
//	f, _ := decoder.GetByCompressionTag(tag)
//	if p, ok := f.(decoder.CodestreamInspector); ok {
//		info, err := p.Inspect(compressed)
//	}
//
// Implemented by jpeg, jpeg2000, htj2k, and jpegxl. Codecs without a meaningful
// codestream header (none / lzw / deflate / webp / avif) do not implement it,
// so the type assertion reports ok == false.
type CodestreamInspector interface {
	// Inspect parses src's codestream header and returns codec-domain metadata
	// without decoding the pixels. Returns ErrCorruptInput if the header can't
	// be parsed. Header-only is the contract: it must not decode the full frame.
	// JPEG XL needs the complete codestream all the same: its frame headers
	// are found by skipping each frame's data, so from a prefix a stream that
	// isn't XYB reports ColorUnknown (CodestreamInfo.ColorEncoding).
	Inspect(src []byte) (CodestreamInfo, error)
}

// CodestreamInfo is header-only metadata about an encoded tile/frame, obtained
// without a full decode (opentile-go#41). It carries the codec-domain facts a consumer
// needs to frame-copy a tile verbatim into a target container (e.g. a DICOM
// TransferSyntax + PhotometricInterpretation) without re-decoding.
//
// Mapping the codec-domain fields to a target container's vocabulary (e.g.
// DICOM PhotometricInterpretation) is the consumer's job; this struct is
// codec-domain only.
type CodestreamInfo struct {
	// Components is the sample/channel count (1 = grayscale, 3 = color,
	// 4 = e.g. CMYK or color+alpha).
	Components int

	// BitDepth is the bits per component (typically 8; J2K/JXL may be higher).
	BitDepth int

	// Lossless reports whether the codestream is reversible/lossless. It is a
	// tri-state because not every codec exposes a header-only reversibility
	// signal: JPEG 2000 / HTJ2K report it from the COD transform and JPEG
	// baseline is always lossy. JPEG XL reports LosslessNo for an XYB
	// codestream or a single VarDCT frame (lossless JPEG XL is Modular
	// without XYB), and otherwise LosslessUnknown: a Modular frame's header
	// doesn't say whether it was quantized (#181).
	Lossless Lossless

	// ColorEncoding is the codec-domain color encoding of the samples: how
	// the stored components are coded, which a frame-copy preserves. JPEG XL
	// reports ColorXYB for an XYB codestream, grayscale included (it stores
	// three channels and decodes to one); else ColorGrayscale, or ColorYCbCr
	// or ColorRGB from its frame headers (do_YCbCr: libjxl recompresses a
	// JPEG that isn't RGB as YCbCr). It reports ColorUnknown where the frame
	// headers can't be read (a truncated or invalid codestream), where frames
	// differ, for CMYK, and, without XYB coding, for a color space of XYB
	// and for one only an embedded ICC profile names, such as Lab or XYZ
	// (JPEG XL's unknown color space) (#181, #161).
	ColorEncoding ColorEncoding

	// DecodedColorSpace is the colorspace of the component planes the codec's
	// decode library hands back — before any reader-side YCbCr→RGB conversion
	// wsireader itself performs. Unlike ColorEncoding (the stored codestream
	// colorspace, what a frame-copy preserves), this is what the pixels are in
	// once decoded: JPEG 2000 MCT codestreams report RGB (the library inverts
	// the MCT); an sYCC or unsignaled Aperio-33003 raw codestream reports
	// YCbCr (wsireader converts it); JPEG and JPEG XL color tiles, and htj2k,
	// report RGB (their libraries convert / wsireader applies no chroma
	// conversion); single-component tiles report Grayscale. A JPEG XL image
	// without XYB coding whose color space only an embedded ICC profile
	// names (Lab or XYZ, say) reports ColorUnknown: libjxl hands back its
	// samples as stored.
	//
	// It only ever takes the decoded-pixel subset — ColorGrayscale, ColorRGB,
	// ColorYCbCr, ColorUnknown — never the ColorYBRICT / ColorYBRRCT stored
	// transforms or ColorXYB.
	DecodedColorSpace ColorEncoding

	// ChromaSubsampling is the chroma subsampling of the samples. It matters to
	// frame-copy consumers that must distinguish, e.g., DICOM YBR_FULL_422
	// (4:2:2) from YBR_FULL (4:4:4) — a conformance distinction. JPEG reports it
	// from the SOF component sampling factors; JPEG 2000 / HTJ2K from the SIZ
	// per-component XRsiz/YRsiz; JPEG XL from its YCbCr frames' headers (RGB
	// and XYB frames are never subsampled, so XYB reports 4:4:4, grayscale
	// included). Grayscale codestreams report SubsamplingNone; codecs that
	// don't expose it report SubsamplingUnknown, as does JPEG XL wherever its
	// ColorEncoding is ColorUnknown.
	ChromaSubsampling ChromaSubsampling

	// Boxed reports whether src is a boxed container (JP2 / JPH / JXL container)
	// rather than a raw codestream (J2K / raw JXL). Targets such as DICOM
	// require a specific encapsulated form (e.g. HTJ2K wants the raw .j2c
	// codestream, not the .jph box), so consumers need this before frame-copy.
	Boxed bool

	// JPEGReconstruction reports whether a JPEG XL container carries the
	// JPEG reconstruction data libjxl looks for (jpegxl.HasJPEGReconstruction:
	// one jbrd box, before the codestream ends), from which
	// jpegxl.ReconstructJPEG rebuilds the JPEG it was recompressed from
	// (#156). False for a bare codestream and for other codecs.
	JPEGReconstruction bool
}

// Lossless is the tri-state reversibility of a codestream.
type Lossless uint8

const (
	// LosslessUnknown means the codec exposes no header-only reversibility
	// signal (JPEG XL).
	LosslessUnknown Lossless = iota
	// LosslessYes means the codestream is reversible/lossless (J2K 5/3,
	// HTJ2K reversible).
	LosslessYes
	// LosslessNo means the codestream is lossy (J2K 9/7, JPEG baseline).
	LosslessNo
)

func (l Lossless) String() string {
	switch l {
	case LosslessYes:
		return "lossless"
	case LosslessNo:
		return "lossy"
	default:
		return "unknown"
	}
}

// ColorEncoding is the codec-domain color encoding of a codestream. The
// YBR_ICT / YBR_RCT values are the JPEG 2000 multiple-component transforms
// (irreversible / reversible); the String() forms match the DICOM
// PhotometricInterpretation spelling for convenience.
type ColorEncoding uint8

const (
	ColorUnknown   ColorEncoding = iota
	ColorGrayscale               // single luminance channel
	ColorRGB                     // RGB components, no decorrelating transform
	ColorYCbCr                   // JPEG (JFIF) luma/chroma; also JPEG XL's do_YCbCr
	ColorYBRICT                  // JPEG 2000 irreversible MCT (lossy)
	ColorYBRRCT                  // JPEG 2000 reversible MCT (lossless)
	ColorXYB                     // JPEG XL's XYB (lossy); DICOM PS3.5 calls it XYB
)

func (c ColorEncoding) String() string {
	switch c {
	case ColorGrayscale:
		return "grayscale"
	case ColorRGB:
		return "RGB"
	case ColorYCbCr:
		return "YCbCr"
	case ColorYBRICT:
		return "YBR_ICT"
	case ColorYBRRCT:
		return "YBR_RCT"
	case ColorXYB:
		return "XYB"
	default:
		return "unknown"
	}
}

// ChromaSubsampling is the chroma subsampling of a codestream's samples,
// expressed in the conventional J:a:b notation. SubsamplingNone is a
// single-channel (grayscale) codestream with no chroma to subsample.
type ChromaSubsampling uint8

const (
	SubsamplingUnknown ChromaSubsampling = iota
	SubsamplingNone                      // grayscale / no chroma channels
	Subsampling444                       // no chroma subsampling
	Subsampling422                       // 2:1 horizontal
	Subsampling420                       // 2:1 horizontal + vertical
	Subsampling440                       // 2:1 vertical
	Subsampling411                       // 4:1 horizontal
)

func (s ChromaSubsampling) String() string {
	switch s {
	case SubsamplingNone:
		return "none"
	case Subsampling444:
		return "4:4:4"
	case Subsampling422:
		return "4:2:2"
	case Subsampling420:
		return "4:2:0"
	case Subsampling440:
		return "4:4:0"
	case Subsampling411:
		return "4:1:1"
	default:
		return "unknown"
	}
}
