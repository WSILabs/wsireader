package decoder

// DecodeOptions configures a single Decode call. The zero value is
// valid (Scale=1, Format = the native format, RGB8 for every codec today,
// Dst=nil → allocate fresh RGB8).
type DecodeOptions struct {
	// Scale is the in-codec downscale factor. Valid values: 1, 2, 4, 8;
	// other values return ErrUnsupportedScale. The zero value (0) is
	// treated as 1 (no scaling). Decode produces ceil(srcDim/Scale).
	// Supported by: jpeg (libjpeg IDCT fast-scale), jpeg2000 and htj2k
	// (DWT resolution-level decode, 1/2^log2(Scale), box-finishing any
	// residual when the codestream has too few levels). Other decoders
	// return ErrUnsupportedScale if Scale != 1.
	Scale int

	// Format is the requested output pixel format; the zero value is the
	// codestream's native format, RGB8 for every compressed codec today
	// (see ResolveFrom). Decoders return an error wrapping
	// ErrUnsupportedPixelFormat if they can't produce the requested
	// format. Today: RGB8 and RGBA8 are universal. The raw codecs (lzw,
	// none, deflate) copy the stored samples verbatim into Dst, whose
	// Format is the stored layout; they accept any Format that layout
	// converts to (CanConvert) and leave the conversion to the caller. The
	// returned Image's Format is never the zero value.
	Format PixelFormat

	// Dst is an optional caller-supplied destination Image. If nil, the
	// decoder allocates. If non-nil and its dimensions match the
	// decoded size, the decoder writes into Dst.Pix and returns Dst.
	// Mismatched dimensions return ErrDestinationSize.
	Dst *Image
}

// Decoder turns compressed tile bytes into a decoded Image. Decoders
// are NOT safe for concurrent use; callers running concurrent decodes
// on the same slide should construct one Decoder per goroutine via
// Factory.New().
type Decoder interface {
	// Decode the compressed bytes per opts. If opts.Dst is non-nil and
	// matches the decoded dimensions, writes into Dst and returns it;
	// otherwise allocates a fresh Image.
	Decode(compressed []byte, opts DecodeOptions) (*Image, error)

	// Close releases the decoder's internal state. Safe to call
	// multiple times. After Close, further Decode calls return an
	// error.
	Close() error
}
