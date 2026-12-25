package decoder

import "errors"

// Sentinel errors used by Decode implementations. Wrap with
// fmt.Errorf("...: %w", ErrXxx) for codec-specific context; callers
// detect via errors.Is.
var (
	// ErrCodecUnavailable is returned by the stub Decoder of a codec
	// subpackage that was excluded from this build (via -tags
	// no<codec> or -tags nocgo). The wrapping error message names the
	// codec and the build tag to remove.
	ErrCodecUnavailable = errors.New("decoder: codec not available in this build")

	// ErrUnsupportedScale is returned by Decode when DecodeOptions.Scale
	// is not a value the decoder supports. JPEG decoders accept 1, 2,
	// 4, 8; other decoders accept only 1.
	ErrUnsupportedScale = errors.New("decoder: scale factor not supported by this codec")

	// ErrUnsupportedPixelFormat is returned when a decode or read is asked
	// for a PixelFormat it can't produce (DecodeOptions.Format,
	// wsireader.WithFormat, an Into destination's Format), or when stored
	// pixels have a layout wsireader can't decode yet (e.g. >8-bit DICOM
	// native frames). Every compressed codec and every reader today
	// produces RGB8 and RGBA8 only.
	ErrUnsupportedPixelFormat = errors.New("decoder: unsupported pixel format")

	// ErrDestinationSize is returned by Decode when DecodeOptions.Dst
	// is non-nil but its dimensions don't match the decoded size.
	ErrDestinationSize = errors.New("decoder: dst Image dimensions don't match decoded size")

	// ErrCorruptInput is returned by Decode when the compressed bytes
	// can't be parsed.
	ErrCorruptInput = errors.New("decoder: corrupt input data")

	// ErrMemoryLimit is returned by Decode when decoding would take more
	// memory than the decoder allows for the image the codestream
	// declares. The codestream may be valid. Today only JPEG XL has such a
	// limit (#158).
	ErrMemoryLimit = errors.New("decoder: decoding needs more memory than allowed")
)
