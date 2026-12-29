package codestream

import (
	"bytes"
	"fmt"
	"math"
	mathbits "math/bits"
)

// JXLHeader is what a JPEG XL codestream's headers say about how its color
// channels are coded (#181). ReadJXLHeader reads it.
//
// The image header says whether the image is coded in XYB (xyb_encoded,
// which libjxl reports negated as JxlBasicInfo.uses_original_profile).
// Without XYB, each frame's header says whether that frame is coded in
// YCbCr (do_YCbCr) or as the color space's own channels, and how its chroma
// is subsampled. libjxl's encoder uses YCbCr when it recompresses a JPEG that
// isn't RGB, and otherwise no transform; its API reports neither.
type JXLHeader struct {
	// XYB reports the image header's xyb_encoded: every frame is in XYB.
	XYB bool
	// ColorSpace is the color encoding's color space, recorded with or
	// without an embedded ICC profile: gray has one color channel, the
	// others three. Without xyb_encoded the channels are stored in it.
	ColorSpace JXLColorSpace
	// Black reports an extra channel of type Black: the K of CMYK.
	Black bool

	// Frames counts the frames, a preview included, and YCbCrFrames the
	// ones coded in YCbCr.
	Frames, YCbCrFrames int
	// ChromaShift is how the YCbCr frames subsample each channel, in JPEG
	// XL's channel order (Cb, Y, Cr): the horizontal and vertical shift
	// against the full-resolution channel, so 4:2:0 is {{1, 1}, {0, 0},
	// {1, 1}}. ChromaMixed reports YCbCr frames that differ.
	ChromaShift [3][2]uint8
	ChromaMixed bool
	// SingleVarDCT reports one frame besides any preview, coded with
	// VarDCT (always lossy: lossless JPEG XL is Modular).
	SingleVarDCT bool

	// End is where the last frame ends in the codestream (after the
	// container's boxes are joined): its length, for an encoder's output.
	End int

	// XSize and YSize are the image's size, as its SizeHeader declares it
	// (before any orientation is applied).
	XSize, YSize uint64
	// ExtraChannels is how many extra channels the image header declares
	// (num_extra_channels), up to 4096.
	ExtraChannels int
	// FrameInfo describes the first MaxJXLFrameInfo frames, in codestream
	// order, the preview first; Frames counts them all. A caller that must
	// see every frame checks that len(FrameInfo) == Frames.
	FrameInfo []JXLFrame

	// What follows is over every frame, however many FrameInfo describes.
	// A frame's index counts frames in codestream order from 0, the
	// preview first.

	// FrameFlags is the union of the frames' Flags.
	FrameFlags uint64
	// SplinesFrame is the first frame that draws splines (JXLFlagSplines),
	// and SplinesFrameIndex its index; both are zero when none does.
	SplinesFrame      JXLFrame
	SplinesFrameIndex int
	// LargestFrame is the first frame of the largest area in image pixels,
	// LargestFrameIndex its index, and LargestFrameArea that area, XSize ×
	// YSize, below 2^62; all are zero without a frame.
	LargestFrame      JXLFrame
	LargestFrameIndex int
	LargestFrameArea  uint64
}

// JXLColorSpace is a color encoding's color space (ColorSpace in
// lib/jxl/cms/color_encoding_cms.h).
type JXLColorSpace uint8

const (
	// JXLColorSpaceRGB is RGB, and CMYK's CMY: libjxl's encoder records a
	// CMYK ICC profile as RGB, with a Black extra channel (jxl_cms.cc's
	// ColorSpaceFromProfile).
	JXLColorSpaceRGB JXLColorSpace = 0
	// JXLColorSpaceGray is grayscale.
	JXLColorSpaceGray JXLColorSpace = 1
	// JXLColorSpaceXYB is XYB. Without xyb_encoded the channels are then
	// XYB values stored as they are (image_metadata.h), a layout no known
	// writer makes.
	JXLColorSpaceXYB JXLColorSpace = 2
	// JXLColorSpaceUnknown is a color space the embedded ICC profile
	// describes and JPEG XL has no name for: libjxl's encoder records every
	// profile whose data color space isn't RGB, CMYK or gray this way (Lab
	// and XYZ among them), and libjxl's decoder hands out no ICC profile
	// for it (JxlDecoderGetICCProfileSize).
	JXLColorSpaceUnknown JXLColorSpace = 3
)

// String names the color space.
func (c JXLColorSpace) String() string {
	switch c {
	case JXLColorSpaceRGB:
		return "RGB"
	case JXLColorSpaceGray:
		return "gray"
	case JXLColorSpaceXYB:
		return "XYB"
	case JXLColorSpaceUnknown:
		return "unknown"
	}
	return fmt.Sprintf("JXLColorSpace(%d)", uint8(c))
}

// MaxJXLFrameInfo is how many frames JXLHeader.FrameInfo describes at
// most. A frame can take a few bytes, so a list of every frame would grow
// with the input; 256 frames take 14 KiB.
const MaxJXLFrameInfo = 256

// JXLFrameType is a frame's type (FrameType in frame_header.h).
type JXLFrameType uint8

const (
	// JXLFrameRegular is a frame that is shown, alone or blended onto the
	// frames before it.
	JXLFrameRegular JXLFrameType = 0
	// JXLFrameLF is an LF frame (kDCFrame in libjxl): the image downsampled
	// 8^level times on each side, which the frames after it take their LF
	// coefficients from (JXLFlagUseLFFrame).
	JXLFrameLF JXLFrameType = 1
	// JXLFrameReferenceOnly is a frame kept for later frames, as their
	// patches or to blend onto, and never shown.
	JXLFrameReferenceOnly JXLFrameType = 2
	// JXLFrameSkipProgressive is a regular frame that a progressive
	// decoder doesn't show before it is complete.
	JXLFrameSkipProgressive JXLFrameType = 3
)

// Frame header flags (FrameHeader::Flags in frame_header.h).
const (
	JXLFlagNoise   = 1  // photon noise is added
	JXLFlagPatches = 2  // patches are drawn from reference frames
	JXLFlagSplines = 16 // splines are drawn
	// JXLFlagUseLFFrame (kUseDcFrame): the LF coefficients come from an LF
	// frame. It implies JXLFlagSkipAdaptiveLFSmoothing.
	JXLFlagUseLFFrame = 32
	// JXLFlagSkipAdaptiveLFSmoothing (kSkipAdaptiveDCSmoothing).
	JXLFlagSkipAdaptiveLFSmoothing = 128
)

// JXLFrame is what one frame's header says about its type and size
// (FrameHeader in frame_header.h, sized by FrameHeader::ToFrameDimensions
// and FrameDimensions::Set).
type JXLFrame struct {
	Type JXLFrameType
	// LFLevel is an LF frame's level, 1 to 4, and 0 for other frames.
	LFLevel uint8
	// Upsampling is how many image pixels a coded pixel covers on each
	// side: 1, 2, 4 or 8.
	Upsampling uint8
	// Preview reports the preview frame, which comes before the others.
	Preview bool
	// Cropped reports a frame with its own size, or a regular or
	// skip-progressive frame with its own origin (custom_size_or_origin).
	Cropped bool
	// IsLast reports the frame the header marks as the codestream's last.
	IsLast bool
	// X0 and Y0 are a cropped regular or skip-progressive frame's origin
	// on the image, which may be negative; 0 for other frames.
	X0, Y0 int32
	// XSize and YSize are the frame's size in image pixels: its own size
	// when cropped, the preview's for the preview, the image's divided by
	// 8^LFLevel (rounded up) for an LF frame, otherwise the image's.
	XSize, YSize uint64
	// CodedXSize and CodedYSize are the size the frame is coded at, in
	// coded pixels: XSize and YSize divided by Upsampling, rounded up.
	CodedXSize, CodedYSize uint64
	// Flags are the frame's flags (JXLFlagNoise, JXLFlagPatches,
	// JXLFlagSplines, ...) as stored, unknown bits included.
	Flags uint64
}

// ReadJXLHeader reads a JPEG XL codestream's headers, bare or in a
// container, without decoding anything: the image header and any embedded
// ICC profile, then each frame's header and table of contents, skipping
// its data, through the last frame. An error after the image header
// returns the JXLHeader's image fields (XYB, ColorSpace, Black, XSize,
// YSize, ExtraChannels).
//
// The fields are read as libjxl 0.12 reads them (lib/jxl/headers.cc,
// image_metadata.cc, color_encoding_internal.cc, icc_codec.cc,
// icc_codec_common.cc, frame_header.cc, loop_filter.cc, toc.cc,
// coeff_order.cc, lehmer_code.h, fields.cc), and refused where libjxl
// refuses them; the ICC profile and a permuted table of contents are
// entropy-coded, and read with the decoder in jxlentropy.go. libjxl is BSD
// 3-Clause (third_party/libjxl/LICENSE).
func ReadJXLHeader(data []byte) (JXLHeader, error) {
	return ReadJXLHeaderCheckICC(data, nil)
}

// ReadJXLHeaderCheckICC is ReadJXLHeader with check, when not nil, called
// before an embedded ICC profile's stream is read, with the image fields
// and the stream's encoded size (enc_size, at most 2^28): the walk reads
// that many symbols, of which a byte of the stream may hold 256. An error
// from check ends the walk there and is returned as it is, with the image
// fields.
func ReadJXLHeaderCheckICC(data []byte, check func(image JXLHeader, encSize uint64) error) (JXLHeader, error) {
	return readJXLHeader(data, check, nil)
}

// ReadJXLHeaderICC is ReadJXLHeaderCheckICC that also sets *stream to an
// embedded ICC profile's decoded stream, when the walk reads all of it
// without an error: its enc_size bytes, each symbol as the entropy decoder
// reads it, before libjxl's UnpredictICC turns them into the profile. It
// is for tests, which check the entropy decoder against the profile libjxl
// decodes (#161): a prefix-coded stream has no final state to check, so a
// wrong decoder could still end where the stream does. The walk itself
// keeps only the bytes it needs.
func ReadJXLHeaderICC(data []byte, check func(image JXLHeader, encSize uint64) error, stream *[]byte) (JXLHeader, error) {
	return readJXLHeader(data, check, stream)
}

// readJXLHeader is ReadJXLHeaderCheckICC, setting *stream to the ICC
// stream when stream is not nil (ReadJXLHeaderICC).
func readJXLHeader(data []byte, check func(image JXLHeader, encSize uint64) error, stream *[]byte) (JXLHeader, error) {
	var h JXLHeader
	cs, err := jxlCodestream(data, -1)
	if err != nil {
		return h, err
	}
	if !bytes.HasPrefix(cs, jxlSignature) {
		return h, fmt.Errorf("no JPEG XL signature")
	}
	r := &jxlFields{bitReader: bitReader{data: cs, pos: 8 * len(jxlSignature)}}
	var m jxlMeta
	m.xsize, m.ysize = readSizeHeader(&r.bitReader)
	readImageMetadata(r, &m)
	readTransformData(r, m.xyb)
	if err := r.check("image header"); err != nil {
		return h, err
	}
	h.XYB, h.ColorSpace, h.Black = m.xyb, m.colorSpace, m.black
	h.XSize, h.YSize, h.ExtraChannels = m.xsize, m.ysize, len(m.ecDimShift)
	image := h // what an error returns: the image fields only
	if m.wantICC {
		var iccCheck func(uint64) error
		if check != nil {
			iccCheck = func(encSize uint64) error { return check(image, encSize) }
		}
		r.skipICC(&m, iccCheck, stream)
		if err := r.check("ICC profile"); err != nil {
			return image, err
		}
	}
	r.align()

	mainFrames, varDCT := 0, 0
	for preview := m.havePreview; ; preview = false {
		f := readFrameHeader(r, &m, preview)
		if err := r.check("frame header"); err != nil {
			return image, err
		}
		x, y, xs, ys := f.size(&m, preview)
		if err := r.skipFrame(&f, xs, ys); err != nil {
			return image, err
		}
		fr := JXLFrame{
			Type: JXLFrameType(f.typ), LFLevel: uint8(f.dcLevel), Upsampling: uint8(f.upsampling),
			Preview: preview, Cropped: f.custom, IsLast: f.isLast,
			X0: f.x0, Y0: f.y0, XSize: x, YSize: y, CodedXSize: xs, CodedYSize: ys,
			Flags: f.flags,
		}
		if len(h.FrameInfo) < MaxJXLFrameInfo {
			h.FrameInfo = append(h.FrameInfo, fr)
		}
		if f.flags&JXLFlagSplines != 0 && h.FrameFlags&JXLFlagSplines == 0 {
			h.SplinesFrame, h.SplinesFrameIndex = fr, h.Frames
		}
		h.FrameFlags |= f.flags
		// Each side is at most 2^31 (the image's; a custom size is at most
		// 2^30 + 18687), so the area is below 2^62.
		if area := x * y; area > h.LargestFrameArea {
			h.LargestFrame, h.LargestFrameIndex, h.LargestFrameArea = fr, h.Frames, area
		}
		h.Frames++
		if f.ycbcr {
			shift := f.chromaShift()
			if h.YCbCrFrames > 0 && shift != h.ChromaShift {
				h.ChromaMixed = true
			}
			h.ChromaShift = shift
			h.YCbCrFrames++
		}
		if preview {
			continue
		}
		mainFrames++
		if !f.modular {
			varDCT++
		}
		if f.isLast {
			break
		}
	}
	h.SingleVarDCT = mainFrames == 1 && varDCT == 1
	h.End = r.pos / 8
	return h, nil
}

// jxlMeta is what the frames' headers depend on in the image header.
type jxlMeta struct {
	xsize, ysize       uint64
	havePreview        bool
	previewX, previewY uint64
	haveAnimation      bool
	haveTimecodes      bool
	ecDimShift         []uint64 // per extra channel
	xyb, black         bool
	colorSpace         JXLColorSpace
	wantICC            bool
	iccEncSize         uint64 // an embedded ICC profile's enc_size
}

// readImageMetadata reads ImageMetadata (image_metadata.cc).
func readImageMetadata(r *jxlFields, m *jxlMeta) {
	if r.bool() { // all_default: 8-bit sRGB in XYB, nothing else
		m.xyb = true
		return
	}
	extraFields := r.bool()
	if extraFields {
		r.read(3) // orientation
		if r.bool() {
			readSizeHeader(&r.bitReader) // intrinsic size
		}
		if r.bool() {
			m.havePreview = true
			m.previewX, m.previewY = readPreviewHeader(r)
		}
		if r.bool() {
			m.haveAnimation = true
			r.u32(val(100), val(1000), bitsOffset(10, 1), bitsOffset(30, 1)) // tps_numerator
			r.u32(val(1), val(1001), bitsOffset(8, 1), bitsOffset(10, 1))    // tps_denominator
			r.u32(val(0), bits(3), bits(16), bits(32))                       // num_loops
			m.haveTimecodes = r.bool()
		}
	}
	readBitDepth(r)
	r.bool() // modular_16_bit_buffer_sufficient
	n := r.u32(val(0), val(1), bitsOffset(4, 2), bitsOffset(12, 1))
	for i := uint64(0); i < n && r.ok(); i++ {
		readExtraChannel(r, m)
	}
	m.xyb = r.bool()
	readColorEncoding(r, m)
	if extraFields {
		readToneMapping(r)
	}
	r.extensions()
}

// readPreviewHeader reads PreviewHeader (headers.cc).
func readPreviewHeader(r *jxlFields) (xsize, ysize uint64) {
	div8 := r.bool()
	dim := func() uint64 {
		if div8 {
			return 8 * r.u32(val(16), val(32), bitsOffset(5, 1), bitsOffset(9, 33))
		}
		return r.u32(bitsOffset(6, 1), bitsOffset(8, 65), bitsOffset(10, 321), bitsOffset(12, 1345))
	}
	ysize = dim()
	if ratio := r.read(3); ratio != 0 {
		return aspectWidth(ratio, ysize), ysize
	}
	return dim(), ysize
}

// readBitDepth reads BitDepth (image_metadata.cc).
func readBitDepth(r *jxlFields) {
	if !r.bool() { // integer samples
		if bps := r.u32(val(8), val(10), val(12), bitsOffset(6, 1)); bps > 31 {
			r.fail("%d bits per sample", bps)
		}
		return
	}
	bps := r.u32(val(32), val(16), val(24), bitsOffset(6, 1))
	exp := r.read(4) + 1
	if mant := int64(bps) - int64(exp) - 1; exp < 2 || exp > 8 || mant < 2 || mant > 23 {
		r.fail("floating-point samples of %d bits with %d exponent bits", bps, exp)
	}
}

// Extra channel types (ExtraChannel in image_metadata.h).
const (
	ecAlpha     = 0
	ecSpotColor = 2
	ecBlack     = 4
	ecCFA       = 5
	ecUnknown   = 15
)

// readExtraChannel reads ExtraChannelInfo (image_metadata.cc).
func readExtraChannel(r *jxlFields, m *jxlMeta) {
	if r.bool() { // all_default: 8-bit alpha
		m.ecDimShift = append(m.ecDimShift, 0)
		return
	}
	// Alpha, depth, spot color, selection mask, black, CFA, thermal
	// (0–6), unknown (15) and optional (16).
	t := r.enum(1<<0 | 1<<1 | 1<<2 | 1<<3 | 1<<4 | 1<<5 | 1<<6 | 1<<15 | 1<<16)
	readBitDepth(r)
	dimShift := r.u32(val(0), val(3), val(4), bitsOffset(3, 1))
	if dimShift > 3 {
		r.fail("extra channel dim_shift %d", dimShift)
	}
	m.ecDimShift = append(m.ecDimShift, dimShift)
	r.skipName()
	switch t {
	case ecAlpha:
		r.bool() // alpha_associated
	case ecSpotColor:
		for range 4 {
			r.f16()
		}
	case ecCFA:
		r.u32(val(1), bits(2), bitsOffset(4, 3), bitsOffset(8, 19))
	case ecBlack:
		m.black = true
	case ecUnknown:
		r.fail("extra channel of unknown type")
	}
}

// readColorEncoding reads ColorEncoding (color_encoding_internal.cc).
func readColorEncoding(r *jxlFields, m *jxlMeta) {
	if r.bool() { // all_default: sRGB
		return
	}
	m.wantICC = r.bool()
	// RGB, gray, XYB, unknown: read with an embedded ICC profile too, which
	// then gives the rest.
	cs := JXLColorSpace(r.enum(1<<0 | 1<<1 | 1<<2 | 1<<3))
	m.colorSpace = cs
	if m.wantICC {
		return
	}
	customxy := func() {
		for range 2 {
			r.u32(bits(19), bitsOffset(19, 524288), bitsOffset(20, 1048576), bitsOffset(21, 2097152))
		}
	}
	if cs != JXLColorSpaceXYB {
		if wp := r.enum(1<<1 | 1<<2 | 1<<10 | 1<<11); wp == 2 { // D65, custom, E, DCI
			customxy()
		}
	}
	if cs != JXLColorSpaceGray && cs != JXLColorSpaceXYB {
		if pr := r.enum(1<<1 | 1<<2 | 1<<9 | 1<<11); pr == 2 { // sRGB, custom, 2100, P3
			for range 3 {
				customxy()
			}
		}
	}
	tfUnknown := false
	if cs != JXLColorSpaceXYB {
		if r.bool() { // have_gamma
			const gammaMul, maxGamma = 10000000, 8192
			if g := r.read(24); g > gammaMul || g*maxGamma < gammaMul {
				r.fail("gamma %d", g)
			}
		} else {
			// 709, unknown, linear, sRGB, PQ, DCI, HLG
			tfUnknown = r.enum(1<<1|1<<2|1<<8|1<<13|1<<16|1<<17|1<<18) == 2
		}
	}
	r.enum(1<<0 | 1<<1 | 1<<2 | 1<<3) // rendering intent
	if cs == JXLColorSpaceUnknown || tfUnknown {
		r.fail("no ICC profile for an unknown color space or transfer function")
	}
}

// readToneMapping reads ToneMapping (image_metadata.cc).
func readToneMapping(r *jxlFields) {
	if r.bool() { // all_default
		return
	}
	target := r.f16()
	minNits := r.f16()
	relative := r.bool()
	linearBelow := r.f16()
	if target <= 0 || minNits < 0 || minNits > target || linearBelow < 0 || (relative && linearBelow > 1) {
		r.fail("tone mapping out of range")
	}
}

// readTransformData reads CustomTransformData (image_metadata.cc), which
// follows ImageMetadata.
func readTransformData(r *jxlFields, xyb bool) {
	if r.bool() { // all_default
		return
	}
	if xyb && !r.bool() { // OpsinInverseMatrix, unless all_default
		for range 9 + 3 + 4 {
			r.f16()
		}
	}
	mask := r.read(3)
	for i, n := range [3]int{15, 55, 210} { // upsampling weights for 2×, 4×, 8×
		if mask&(1<<i) != 0 {
			for range n {
				r.f16()
			}
		}
	}
}

// ICC stream parameters (icc_codec.cc, icc_codec_common.h).
const (
	iccContexts     = 41      // kNumICCContexts
	iccPreambleSize = 20      // two varints of up to 10 bytes
	iccMaxEncSize   = 1 << 28 // the encoded size libjxl accepts
	iccMaxSize      = 1 << 28 // the decoded size libjxl accepts
)

// skipICC reads an embedded ICC profile's stream, which follows the image
// header (ICCReader::Init and Process in icc_codec.cc): its encoded size,
// its entropy code, then that many byte symbols. It doesn't undo the ICC
// prediction (UnpredictICC), so it keeps only what reading the symbols
// needs: the two previous bytes, which pick each symbol's context, and the
// first 20, whose sizes are checked as libjxl's CheckPreamble does. Only
// when tests pass stream (ReadJXLHeaderICC) does it keep every byte, and
// set *stream to them once the stream is read without an error.
func (r *jxlFields) skipICC(m *jxlMeta, iccCheck func(encSize uint64) error, stream *[]byte) {
	base := r.pos
	m.iccEncSize = r.u64()
	if r.short {
		return
	}
	if m.iccEncSize > iccMaxEncSize {
		r.fail("ICC profile of %d encoded bytes", m.iccEncSize)
		return
	}
	if iccCheck != nil {
		if err := iccCheck(m.iccEncSize); err != nil {
			r.err = err
			return
		}
	}
	code, contextMap := readHistograms(r, iccContexts, false, 0)
	if r.err != nil {
		return
	}
	s := newANSReader(r, code)
	size := int(m.iccEncSize)
	var preamble [iccPreambleSize]byte
	var b1, b2 uint8 // the previous two bytes
	i := 0
	next := func() {
		// libjxl stores each symbol in a byte.
		b := uint8(s.readHybridUint(r, iccContext(i, b1, b2), contextMap))
		if i < iccPreambleSize {
			preamble[i] = b
		}
		b1, b2 = b, b1
	}
	for ; i < min(2, size); i++ {
		next()
	}
	if size > iccPreambleSize {
		for ; i < iccPreambleSize; i++ {
			next()
		}
		if !r.ok() {
			return
		}
		// libjxl checks the preamble in its buffer of the decoded stream,
		// which then holds the first 1024 bytes, so commands that end past
		// them are refused. That ports a detail of libjxl's buffer, which
		// libjxl enforces as a refusal: if libjxl drops it, this refuses
		// files libjxl reads.
		checkICCPreamble(r, preamble[:], min(1024, size), m.iccEncSize)
	}
	// The rest of the stream, from symbol 2 or 20 on. A truncated stream
	// stops here at once; libjxl stops at its next checkpoint, every 512
	// symbols, with the same refusal. Tests that keep every byte
	// (ReadJXLHeaderICC) take a copy of the loop, so the walk's does no
	// more for them: after next, b1 is the byte it read, and the preamble
	// holds the first 20.
	var all []byte
	if stream != nil {
		all = make([]byte, size)
		copy(all, preamble[:])
	}
	if all == nil {
		for ; i < size && r.ok(); i++ {
			// Every 2^16 symbols libjxl takes more than 256 symbols a byte
			// for a corrupt stream (comparing in float, as here). Symbols
			// that take no bits make it: LZ77 copies, but also a prefix
			// code of one symbol or an ANS histogram of one.
			if used := float32(r.pos-base) / 8; i&0xFFFF == 0 && float32(i) > used*256 {
				r.fail("ICC stream of %d symbols in %.0f bytes", i, used)
				return
			}
			next()
		}
	} else {
		for ; i < size && r.ok(); i++ { // the same, keeping each byte
			if used := float32(r.pos-base) / 8; i&0xFFFF == 0 && float32(i) > used*256 {
				r.fail("ICC stream of %d symbols in %.0f bytes", i, used)
				return
			}
			next()
			all[i] = b1
		}
	}
	if r.ok() && !s.finalState() {
		r.fail("ICC stream ends in ANS state %#x", s.state)
	}
	if all != nil && r.ok() {
		*stream = all
	}
}

// iccContext is ICCANSContext (icc_codec_common.cc): one context for the
// first 129 bytes, then one by the kinds of the previous two.
func iccContext(i int, b1, b2 uint8) int {
	if i <= 128 {
		return 0
	}
	return 1 + int(iccByteKind1(b1)) + int(iccByteKind2(b2))*8
}

// iccByteKind1 is ByteKind1 (icc_codec_common.cc).
func iccByteKind1(b uint8) uint8 {
	switch {
	case 'a' <= b && b <= 'z', 'A' <= b && b <= 'Z':
		return 0
	case '0' <= b && b <= '9', b == '.', b == ',':
		return 1
	case b == 0:
		return 2
	case b == 1:
		return 3
	case b < 16:
		return 4
	case b == 255:
		return 6
	case b > 240:
		return 5
	}
	return 7
}

// iccByteKind2 is ByteKind2 (icc_codec_common.cc).
func iccByteKind2(b uint8) uint8 {
	switch {
	case 'a' <= b && b <= 'z', 'A' <= b && b <= 'Z':
		return 0
	case '0' <= b && b <= '9', b == '.', b == ',':
		return 1
	case b < 16:
		return 2
	case b > 240:
		return 3
	}
	return 4
}

// checkICCPreamble checks the stream's first two varints, the decoded size
// and the commands' size, as CheckPreamble (icc_codec.cc) does: both fit 32
// bits, the commands fit the first size bytes, the stream is at most 64 KiB
// larger than the profile, and the profile is at most 256 MiB.
func checkICCPreamble(r *jxlFields, preamble []byte, size int, encSize uint64) {
	pos := 0
	osize, ok := iccVarInt(preamble, size, &pos)
	if !ok || osize>>32 != 0 {
		r.fail("ICC profile size unreadable")
		return
	}
	csize, ok := iccVarInt(preamble, size, &pos)
	if !ok || csize>>32 != 0 || uint64(pos)+csize > uint64(size) {
		r.fail("ICC commands size unreadable")
		return
	}
	if osize+65536 < encSize {
		r.fail("ICC profile of %d bytes encoded in %d", osize, encSize)
		return
	}
	if osize > iccMaxSize {
		r.fail("ICC profile of %d bytes", osize)
	}
}

// iccVarInt reads a base-128 varint of up to 10 bytes, from *pos below size
// (DecodeVarInt in icc_codec.cc). Two of them fit the preamble's 20 bytes.
func iccVarInt(b []byte, size int, pos *int) (uint64, bool) {
	var v uint64
	for i := range 10 {
		if *pos >= size {
			return 0, false
		}
		c := b[*pos]
		*pos++
		if i == 9 { // the 10th byte gives only bit 63
			if c&0x80 != 0 || c&0x7E != 0 {
				return 0, false
			}
			return v | uint64(c&1)<<63, true
		}
		v |= uint64(c&0x7F) << (7 * i)
		if c&0x80 == 0 {
			return v, true
		}
	}
	return 0, false
}

// Frame types (FrameType in frame_header.h).
const (
	frameRegular         = 0
	frameDC              = 1
	frameReferenceOnly   = 2
	frameSkipProgressive = 3
)

// jxlFrame is what a frame's header says about its color and its size.
type jxlFrame struct {
	typ, flags     uint64
	modular, ycbcr bool
	channelMode    [3]uint64 // Cb, Y, Cr
	upsampling     uint64
	groupShift     uint64
	passes         uint64
	dcLevel        uint64
	custom         bool
	x0, y0         int32  // a regular or skip-progressive frame's origin
	xsize, ysize   uint64 // the custom size
	isLast         bool
}

// size is the frame's size in image pixels and in coded pixels, as
// FrameHeader::ToFrameDimensions and FrameDimensions::Set compute them.
func (f *jxlFrame) size(m *jxlMeta, preview bool) (x, y, xs, ys uint64) {
	x, y = m.xsize, m.ysize
	if preview {
		x, y = m.previewX, m.previewY
	}
	if f.custom {
		x, y = f.xsize, f.ysize
	}
	if f.dcLevel != 0 {
		x, y = divCeil(x, 1<<(3*f.dcLevel)), divCeil(y, 1<<(3*f.dcLevel))
	}
	return x, y, divCeil(x, f.upsampling), divCeil(y, f.upsampling)
}

// Chroma channel modes' shifts (YCbCrChromaSubsampling in frame_header.h).
var (
	chromaH = [4]uint8{0, 1, 1, 0}
	chromaV = [4]uint8{0, 1, 0, 1}
)

func (f *jxlFrame) maxShift() (h, v uint8) {
	for _, m := range f.channelMode {
		h, v = max(h, chromaH[m]), max(v, chromaV[m])
	}
	return h, v
}

// chromaShift is each channel's shift against the full-resolution one.
func (f *jxlFrame) chromaShift() (s [3][2]uint8) {
	mh, mv := f.maxShift()
	for c, m := range f.channelMode {
		s[c] = [2]uint8{mh - chromaH[m], mv - chromaV[m]}
	}
	return s
}

// readFrameHeader reads FrameHeader (frame_header.cc), with its
// BlendingInfo, AnimationFrame, Passes and LoopFilter.
func readFrameHeader(r *jxlFields, m *jxlMeta, preview bool) jxlFrame {
	f := jxlFrame{upsampling: 1, groupShift: 1, passes: 1, isLast: true}
	if r.bool() { // all_default: one regular VarDCT frame
		return f
	}
	f.typ = r.u32(val(frameRegular), val(frameDC), val(frameReferenceOnly), val(frameSkipProgressive))
	if preview && f.typ != frameRegular {
		r.fail("a preview frame of type %d", f.typ)
	}
	f.modular = r.bool()
	f.flags = r.u64()
	if !m.xyb {
		f.ycbcr = r.bool()
	}
	if f.ycbcr && f.flags&JXLFlagUseLFFrame == 0 {
		for c := range f.channelMode {
			f.channelMode[c] = r.read(2)
		}
	}
	if f.flags&JXLFlagUseLFFrame == 0 {
		f.upsampling = r.u32(val(1), val(2), val(4), val(8))
		for _, dimShift := range m.ecDimShift {
			if up := r.u32(val(1), val(2), val(4), val(8)) << dimShift; up < f.upsampling || up > 8 {
				r.fail("extra channel upsampling %d with color upsampling %d", up, f.upsampling)
			}
		}
	}
	if f.modular {
		f.groupShift = r.read(2)
	}
	if !f.modular && m.xyb {
		r.read(3) // x_qm_scale
		r.read(3) // b_qm_scale
	}
	if f.typ != frameReferenceOnly {
		f.passes = readPasses(r)
	}
	if f.typ == frameDC {
		f.dcLevel = r.u32(val(1), val(2), val(3), val(4))
	}
	defX, defY := m.xsize, m.ysize
	if preview {
		defX, defY = m.previewX, m.previewY
	}
	regular := f.typ == frameRegular || f.typ == frameSkipProgressive
	var x0, y0 int32
	partial := false
	if f.typ != frameDC {
		f.custom = r.bool()
		if f.custom {
			enc := [4]dist{bits(8), bitsOffset(11, 256), bitsOffset(14, 2304), bitsOffset(30, 18688)}
			if regular {
				x0, y0 = int32(unpackSigned(r.u32d(enc))), int32(unpackSigned(r.u32d(enc)))
				f.x0, f.y0 = x0, y0
			}
			f.xsize, f.ysize = r.u32d(enc), r.u32d(enc)
			if f.xsize == 0 || f.ysize == 0 {
				r.fail("a frame of %d×%d", f.xsize, f.ysize)
			}
			if regular {
				// In int32, as libjxl compares them: an image 2^31 wide
				// (2^30 high at 2:1) wraps negative there.
				imgX, imgY := int32(uint32(defX)), int32(uint32(defY))
				partial = x0 > 0 || y0 > 0 ||
					int32(f.xsize)+x0 < imgX || int32(f.ysize)+y0 < imgY
			}
		}
	}
	mode, duration := uint64(0), uint64(0) // replace
	if regular {
		nec := uint64(len(m.ecDimShift))
		mode = readBlending(r, nec, partial)
		replaceAll := mode == 0
		for range nec {
			replaceAll = readBlending(r, nec, partial) == 0 && replaceAll
		}
		if preview && (!replaceAll || f.custom) {
			r.fail("a preview frame that blends or is cropped")
		}
		if m.haveAnimation {
			duration = r.u32(val(0), val(1), bits(8), bits(32))
			if m.haveTimecodes {
				r.read(32)
			}
		}
		f.isLast = r.bool()
	} else {
		f.isLast = false
	}
	saveAsReference := uint64(0)
	if f.typ != frameDC && !f.isLast {
		saveAsReference = r.u32(val(0), val(1), val(2), val(3))
	}
	if f.typ != frameDC {
		canBeReferenced := !f.isLast && (duration == 0 || saveAsReference != 0)
		if canBeReferenced && mode == 0 && !partial && regular {
			r.bool() // save_before_color_transform
		} else if f.typ == frameReferenceOnly {
			saveBefore := r.bool()
			x, y := m.xsize, m.ysize
			if f.custom {
				x, y = f.xsize, f.ysize
			}
			if !saveBefore && (x < m.xsize || y < m.ysize) {
				r.fail("a reference frame of %d×%d that isn't for patches", x, y)
			}
		}
	}
	r.skipName()
	readLoopFilter(r, f.modular)
	r.extensions()
	return f
}

// readPasses reads Passes (frame_header.cc) and returns num_passes.
func readPasses(r *jxlFields) uint64 {
	n := r.u32(val(1), val(2), val(3), bitsOffset(3, 4))
	if n == 1 {
		return n
	}
	down := r.u32(val(0), val(1), val(2), bitsOffset(1, 3))
	if down > n {
		r.fail("%d downsampled passes of %d", down, n)
		return n
	}
	for range n - 1 {
		r.read(2) // shift
	}
	var prev uint64
	for i := range down {
		d := r.u32(val(1), val(2), val(4), val(8))
		if i > 0 && d >= prev {
			r.fail("pass downsampling not decreasing")
		}
		prev = d
	}
	for i := range down {
		last := r.u32(val(0), val(1), val(2), bits(3))
		if (i > 0 && last <= prev) || last >= n {
			r.fail("pass last_pass %d of %d", last, n)
		}
		prev = last
	}
	return n
}

// readBlending reads BlendingInfo (frame_header.cc) and returns its mode.
func readBlending(r *jxlFields, extraChannels uint64, partial bool) uint64 {
	const blend, alphaWeightedAdd, mul = 2, 3, 4
	mode := r.u32(val(0), val(1), val(2), bitsOffset(2, 3))
	if mode > mul {
		r.fail("blend mode %d", mode)
	}
	withAlpha := extraChannels > 0 && (mode == blend || mode == alphaWeightedAdd)
	if withAlpha {
		if a := r.u32(val(0), val(1), val(2), bitsOffset(3, 3)); a >= extraChannels {
			r.fail("blending alpha channel %d of %d", a, extraChannels)
		}
	}
	if withAlpha || mode == mul {
		r.bool() // clamp
	}
	if mode != 0 || partial {
		r.u32(val(0), val(1), val(2), val(3)) // source
	}
	return mode
}

// readLoopFilter reads LoopFilter (loop_filter.cc).
func readLoopFilter(r *jxlFields, modular bool) {
	if r.bool() { // all_default
		return
	}
	if r.bool() && r.bool() { // gab, gab_custom
		for range 3 {
			if w1, w2 := r.f16(), r.f16(); math.Abs(1+float64(w1+w2)*4) < 1e-8 {
				r.fail("Gaborish weights near 0")
			}
		}
	}
	if r.read(2) > 0 { // epf_iters
		if !modular && r.bool() { // epf_sharp_custom
			for range 8 {
				r.f16()
			}
		}
		if r.bool() { // epf_weight_custom
			for range 5 {
				r.f16()
			}
		}
		if r.bool() { // epf_sigma_custom
			if !modular {
				r.f16()
			}
			for range 3 {
				r.f16()
			}
		}
		if modular && r.f16() < 1e-8 { // epf_sigma_for_modular
			r.fail("EPF sigma for modular near 0")
		}
	}
	r.extensions()
}

// skipFrame reads a frame's table of contents (toc.cc) and skips its
// sections, as libjxl's FrameDecoder::InitFrame sizes them for a frame
// coded at xs × ys (jxlFrame.size).
func (r *jxlFields) skipFrame(f *jxlFrame, xs, ys uint64) error {
	// FrameDimensions::Set (frame_dimensions.h).
	mh, mv := f.maxShift()
	xBlocks := divCeil(xs, 8<<mh) << mh
	yBlocks := divCeil(ys, 8<<mv) << mv
	groupDim := uint64(128) << f.groupShift
	groups := divCeil(xs, groupDim) * divCeil(ys, groupDim)
	dcGroups := divCeil(xBlocks, groupDim) * divCeil(yBlocks, groupDim)
	// libjxl 0.12 also refuses chroma subsampling with adaptive DC
	// smoothing here; 0.13 reconstructs such a JPEG, so it isn't refused.
	const maxEntries = 65536
	entries := uint64(1)
	if groups != 1 || f.passes != 1 {
		if groups > maxEntries || dcGroups > maxEntries {
			return fmt.Errorf("JPEG XL frame of %d groups: too many TOC entries", groups)
		}
		entries = 2 + dcGroups + groups*f.passes
	}
	if entries > maxEntries {
		return fmt.Errorf("JPEG XL frame: %d TOC entries", entries)
	}
	// Each entry takes at least 12 bits (ReadToc's check_bit_budget).
	if r.bool() {
		if r.remaining() < entries*12 {
			return fmt.Errorf("JPEG XL table of contents truncated")
		}
		r.skipPermutation(entries)
		if r.err != nil {
			return r.err
		}
	}
	r.align()
	if r.remaining() < entries*12 {
		return fmt.Errorf("JPEG XL table of contents truncated")
	}
	var size uint64
	for range entries {
		size += r.u32(bits(10), bitsOffset(14, 1024), bitsOffset(22, 17408), bitsOffset(30, 4211712))
	}
	r.align()
	if r.short || r.remaining()/8 < size {
		return fmt.Errorf("JPEG XL frame truncated: %d bytes of sections, %d left", size, r.remaining()/8)
	}
	r.pos += int(size) * 8
	return nil
}

// permutationContexts is kPermutationContexts (coeff_order.h).
const permutationContexts = 8

// skipPermutation reads the permutation of a table of contents whose
// entries are stored in another order than their sections (ReadToc in
// toc.cc, DecodePermutation and ReadPermutation in coeff_order.cc): its
// entropy code, how many entries it moves, then each one's Lehmer code,
// the rank of its section among those not yet placed. The order doesn't
// change how many bytes the sections take, so the permutation isn't built:
// DecodeLehmerCode can't fail on codes that pass these checks.
func (r *jxlFields) skipPermutation(size uint64) {
	code, contextMap := readHistograms(r, permutationContexts, false, 0)
	if r.err != nil {
		return
	}
	s := newANSReader(r, code)
	end := uint64(s.readHybridUint(r, coeffOrderContext(uint32(size)), contextMap))
	if end > size {
		r.fail("permutation of %d of %d TOC entries", end, size)
		return
	}
	var last uint32
	for i := uint64(0); i < end && r.ok(); i++ {
		last = s.readHybridUint(r, coeffOrderContext(last), contextMap)
		if uint64(last) >= size-i {
			r.fail("Lehmer code %d for TOC entry %d of %d", last, i, size)
			return
		}
	}
	if r.ok() && !s.finalState() {
		r.fail("TOC permutation ends in ANS state %#x", s.state)
	}
}

// coeffOrderContext is CoeffOrderContext (coeff_order.cc): the token of v
// in a hybrid uint of split exponent 0, at most 7.
func coeffOrderContext(v uint32) int { return min(mathbits.Len32(v), permutationContexts-1) }

func divCeil(a, b uint64) uint64 { return (a + b - 1) / b }

// unpackSigned undoes PackSigned (pack_signed.h).
func unpackSigned(u uint64) int64 {
	return int64(u>>1) ^ -int64(u&1)
}

// jxlFields reads JPEG XL header fields (fields.cc) and keeps the first
// value libjxl would refuse.
type jxlFields struct {
	bitReader
	err error
	es  *entropyScratch // the entropy decoder's, from its first code
}

func (r *jxlFields) fail(format string, args ...any) {
	if r.err == nil {
		r.err = fmt.Errorf("JPEG XL header: "+format, args...)
	}
}

func (r *jxlFields) ok() bool { return r.err == nil && !r.short }

// check returns the first refused value, or an error when the reads ran
// past the end.
func (r *jxlFields) check(what string) error {
	if r.err != nil {
		return r.err
	}
	if r.short {
		return fmt.Errorf("JPEG XL %s truncated", what)
	}
	return nil
}

func (r *jxlFields) remaining() uint64 {
	if r.pos >= 8*len(r.data) {
		return 0
	}
	return uint64(8*len(r.data) - r.pos)
}

func (r *jxlFields) align() {
	r.pos = (r.pos + 7) &^ 7
	if r.pos > 8*len(r.data) {
		r.short = true
	}
}

func (r *jxlFields) skip(n uint64) {
	if n > r.remaining() {
		r.pos, r.short = 8*len(r.data), true
		return
	}
	r.pos += int(n)
}

func (r *jxlFields) bool() bool { return r.read(1) == 1 }

// dist is one of a U32's four distributions: Val(offset) when bits is 0,
// else Bits(bits) or BitsOffset(bits, offset).
type dist struct {
	bits   int
	offset uint64
}

func val(v uint64) dist                             { return dist{0, v} }
func bits(n int) dist                               { return dist{n, 0} }
func bitsOffset(n int, off uint64) dist             { return dist{n, off} }
func (r *jxlFields) u32(d0, d1, d2, d3 dist) uint64 { return r.u32d([4]dist{d0, d1, d2, d3}) }

func (r *jxlFields) u32d(d [4]dist) uint64 {
	s := d[r.read(2)]
	return r.read(s.bits) + s.offset
}

// u64 reads a U64 (U64Coder::Read).
func (r *jxlFields) u64() uint64 {
	switch r.read(2) {
	case 0:
		return 0
	case 1:
		return 1 + r.read(4)
	case 2:
		return 17 + r.read(8)
	}
	v := r.read(12)
	for shift := 12; r.read(1) == 1; shift += 8 {
		if shift == 60 {
			v |= r.read(4) << 60
			break
		}
		v |= r.read(8) << shift
	}
	return v
}

// f16 reads an F16 (F16Coder::Read): infinity and NaN are refused.
func (r *jxlFields) f16() float32 {
	b := uint32(r.read(16))
	sign, exp, mant := b>>15, b>>10&0x1F, b&0x3FF
	if exp == 31 {
		r.fail("F16 infinity or NaN")
		return 0
	}
	var v float32
	if exp == 0 {
		v = float32(mant) / 1024 / 16384
	} else {
		v = math.Float32frombits((exp+127-15)<<23 | mant<<13)
	}
	if sign != 0 {
		v = -v
	}
	return v
}

// enum reads an Enum and refuses a value outside valid, a bit per value.
func (r *jxlFields) enum(valid uint64) uint64 {
	v := r.u32(val(0), val(1), bitsOffset(4, 2), bitsOffset(6, 18))
	if v >= 64 || valid&(1<<v) == 0 {
		r.fail("enum value %d", v)
	}
	return v
}

// extensions reads a bundle's extensions field and skips the extensions
// (ReadVisitor::BeginExtensions, EndExtensions).
func (r *jxlFields) extensions() {
	ext := r.u64()
	var total uint64
	for e := ext; e != 0; e &= e - 1 {
		n := r.u64()
		if total+n < total {
			r.fail("extension sizes overflow")
			return
		}
		total += n
	}
	r.skip(total)
}

// skipName skips a name string (VisitNameString in frame_header.h).
func (r *jxlFields) skipName() {
	r.skip(8 * r.u32(val(0), bits(4), bitsOffset(5, 16), bitsOffset(10, 48)))
}
