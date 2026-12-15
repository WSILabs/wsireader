//go:build cgo && !nocgo && !nojp2k

// Package jpeg2000 implements the JPEG 2000 decoder via openjp2.
// TIFF Compression=33003 (Aperio JP2K YCbCr convention), 33005 (Aperio
// JP2K RGB convention), and 34712 (libtiff convention). Color (RGB vs
// YCbCr) is decided from the codestream, not the tag (see decodeIsYCbCr).
// Does not support IDCT-time scaling; Decode rejects DecodeOptions.Scale != 1.
package jpeg2000

/*
#cgo pkg-config: libopenjp2
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <openjpeg.h>

// Buffer stream state for in-memory decode.
typedef struct {
    const uint8_t *data;
    size_t         len;
    size_t         pos;
} buf_stream_state_t;

static OPJ_SIZE_T buf_read(void *dst, OPJ_SIZE_T nb, void *ud) {
    buf_stream_state_t *s = (buf_stream_state_t *)ud;
    if (s->pos >= s->len) return (OPJ_SIZE_T)-1;
    size_t avail = s->len - s->pos;
    if ((size_t)nb > avail) nb = (OPJ_SIZE_T)avail;
    memcpy(dst, s->data + s->pos, (size_t)nb);
    s->pos += (size_t)nb;
    return nb;
}

static OPJ_OFF_T buf_skip(OPJ_OFF_T nb, void *ud) {
    buf_stream_state_t *s = (buf_stream_state_t *)ud;
    if (nb < 0) return -1;
    size_t avail = s->len - s->pos;
    size_t skip = (size_t)nb > avail ? avail : (size_t)nb;
    s->pos += skip;
    return (OPJ_OFF_T)skip;
}

static OPJ_BOOL buf_seek(OPJ_OFF_T nb, void *ud) {
    buf_stream_state_t *s = (buf_stream_state_t *)ud;
    if (nb < 0 || (size_t)nb > s->len) return OPJ_FALSE;
    s->pos = (size_t)nb;
    return OPJ_TRUE;
}

// No-op message handlers to suppress stderr noise.
static void noop_handler(const char *msg, void *client_data) {
    (void)msg; (void)client_data;
}

// opj_jpeg2000_dimensions reads the image header and returns the
// decoded image width/height. Returns 0 on success, -1 on failure.
// codec_format: OPJ_CODEC_J2K or OPJ_CODEC_JP2
static int opj_jpeg2000_dimensions(const uint8_t *in, size_t in_len,
                                   int codec_format, int resolution_factor,
                                   int *out_w, int *out_h, int *actual_reduce) {
    // cp_reduce beyond the codestream's available decomposition levels makes
    // opj_read_header FAIL (it does not clamp). Retry from the requested
    // factor down to 0; the caller box-finishes the residual difference.
    for (int r = resolution_factor; r >= 0; r--) {
        buf_stream_state_t state = { in, in_len, 0 };
        opj_stream_t *stream = opj_stream_default_create(OPJ_TRUE);
        if (!stream) return -1;
        opj_stream_set_user_data(stream, &state, NULL);
        opj_stream_set_user_data_length(stream, (OPJ_UINT64)in_len);
        opj_stream_set_read_function(stream, buf_read);
        opj_stream_set_skip_function(stream, buf_skip);
        opj_stream_set_seek_function(stream, buf_seek);

        opj_codec_t *codec = opj_create_decompress((OPJ_CODEC_FORMAT)codec_format);
        if (!codec) { opj_stream_destroy(stream); return -1; }
        opj_set_info_handler(codec, noop_handler, NULL);
        opj_set_warning_handler(codec, noop_handler, NULL);
        opj_set_error_handler(codec, noop_handler, NULL);

        opj_dparameters_t params;
        opj_set_default_decoder_parameters(&params);
        params.cp_reduce = (OPJ_UINT32)r;
        if (!opj_setup_decoder(codec, &params)) {
            opj_destroy_codec(codec);
            opj_stream_destroy(stream);
            return -1;
        }

        opj_image_t *image = NULL;
        if (opj_read_header(stream, codec, &image) && image) {
            // Under cp_reduce the canvas (x1-x0) stays full size; the
            // reduction lands in the per-component dims. comps[0] is the
            // full-resolution (luma) component → its w/h are the output dims.
            *out_w = (int)image->comps[0].w;
            *out_h = (int)image->comps[0].h;
            *actual_reduce = r;
            opj_image_destroy(image);
            opj_destroy_codec(codec);
            opj_stream_destroy(stream);
            return 0;
        }
        if (image) opj_image_destroy(image);
        opj_destroy_codec(codec);
        opj_stream_destroy(stream);
        // try a smaller reduction
    }
    return -1;
}

// opj_jpeg2000_decode decodes the J2K/JP2 codestream and writes packed
// pixels into out (which must be w*h*bpp bytes; bpp is 3 for RGB or 4 for
// RGBA with opaque alpha). Returns 0 on success, -1 on failure.
// The color_space_out argument receives the opj_image_t color_space value.
static int opj_jpeg2000_decode(const uint8_t *in, size_t in_len,
                               int codec_format, int resolution_factor,
                               uint8_t *out, int w, int h, int bpp,
                               int apply_ycbcr, int *color_space_out) {
    buf_stream_state_t state = { in, in_len, 0 };

    opj_stream_t *stream = opj_stream_default_create(OPJ_TRUE);
    if (!stream) return -1;
    opj_stream_set_user_data(stream, &state, NULL);
    opj_stream_set_user_data_length(stream, (OPJ_UINT64)in_len);
    opj_stream_set_read_function(stream, buf_read);
    opj_stream_set_skip_function(stream, buf_skip);
    opj_stream_set_seek_function(stream, buf_seek);

    opj_codec_t *codec = opj_create_decompress((OPJ_CODEC_FORMAT)codec_format);
    if (!codec) {
        opj_stream_destroy(stream);
        return -1;
    }
    opj_set_info_handler(codec, noop_handler, NULL);
    opj_set_warning_handler(codec, noop_handler, NULL);
    opj_set_error_handler(codec, noop_handler, NULL);

    opj_dparameters_t params;
    opj_set_default_decoder_parameters(&params);
    // Resolution-level (DWT) downscale: 1/2^resolution_factor, clamped by
    // OpenJPEG to the codestream's decomposition levels. The packing loop
    // below reads the (now reduced) per-component comps[c].w/h.
    params.cp_reduce = (OPJ_UINT32)resolution_factor;
    if (!opj_setup_decoder(codec, &params)) {
        opj_destroy_codec(codec);
        opj_stream_destroy(stream);
        return -1;
    }

    opj_image_t *image = NULL;
    if (!opj_read_header(stream, codec, &image)) {
        opj_destroy_codec(codec);
        opj_stream_destroy(stream);
        return -1;
    }

    if (!opj_decode(codec, stream, image)) {
        opj_image_destroy(image);
        opj_destroy_codec(codec);
        opj_stream_destroy(stream);
        return -1;
    }
    if (!opj_end_decompress(codec, stream)) {
        opj_image_destroy(image);
        opj_destroy_codec(codec);
        opj_stream_destroy(stream);
        return -1;
    }

    *color_space_out = (int)image->color_space;

    // We emit 3-channel RGB; the packing below reads three components.
    // Guard against an out-of-bounds read on the comps array for grayscale
    // or 2-component codestreams (we don't support those here).
    if (image->numcomps < 3) {
        opj_image_destroy(image);
        opj_destroy_codec(codec);
        opj_stream_destroy(stream);
        return -1;
    }

    // Pack component planes into packed RGB (or YCbCr -> RGB). Whether the
    // 3-component data is YCbCr is decided by the Go caller from the codestream
    // (COD MCT flag + any JP2 colorspace box), not from image->color_space —
    // a raw J2K codestream carries no colorspace, so the old "non-sRGB => YCbCr"
    // heuristic misread standard RGB / RGB-MCT codestreams (opentile-go#53). The
    // numcomps==3 guard preserves the historical RGB/RGBA-passthrough for
    // non-3-component images.
    int is_ycbcr = (image->numcomps == 3 && apply_ycbcr);

    // Each component may be chroma-subsampled (4:2:2 / 4:2:0): comps[c].data
    // holds only comps[c].w * comps[c].h samples, NOT w*h. Index every
    // component by its OWN geometry, nearest-neighbor upsampling subsampled
    // planes via the per-component subsampling factors dx/dy. Indexing all
    // three by a single i in [0, w*h) over-reads subsampled chroma planes
    // (heap over-read -> intermittent SIGBUS and color corruption).
    // Mirrors OpenJPEG's own opj_decompress color packing. See opentile-go#7.
    opj_image_comp_t *c0 = &image->comps[0];
    opj_image_comp_t *c1 = &image->comps[1];
    opj_image_comp_t *c2 = &image->comps[2];
    const int w0 = (int)c0->w, w1 = (int)c1->w, w2 = (int)c2->w;
    const int n0 = w0 * (int)c0->h, n1 = w1 * (int)c1->h, n2 = w2 * (int)c2->h;
    // Subsampling factors; floor at 1 so a malformed dx/dy can't divide by 0.
    const int dx0 = c0->dx > 0 ? (int)c0->dx : 1, dy0 = c0->dy > 0 ? (int)c0->dy : 1;
    const int dx1 = c1->dx > 0 ? (int)c1->dx : 1, dy1 = c1->dy > 0 ? (int)c1->dy : 1;
    const int dx2 = c2->dx > 0 ? (int)c2->dx : 1, dy2 = c2->dy > 0 ? (int)c2->dy : 1;

    for (int y = 0; y < h; y++) {
        for (int x = 0; x < w; x++) {
            int i0 = (y / dy0) * w0 + (x / dx0);
            int i1 = (y / dy1) * w1 + (x / dx1);
            int i2 = (y / dy2) * w2 + (x / dx2);
            // Defense in depth: clamp to each plane's sample count so an
            // inconsistent declared geometry can never drive an OOB read.
            if (i0 < 0) i0 = 0; else if (i0 >= n0) i0 = n0 - 1;
            if (i1 < 0) i1 = 0; else if (i1 >= n1) i1 = n1 - 1;
            if (i2 < 0) i2 = 0; else if (i2 >= n2) i2 = n2 - 1;

            int v0 = c0->data[i0];
            int v1 = c1->data[i1];
            int v2 = c2->data[i2];

            int r, g, b;
            if (is_ycbcr) {
                // Standard YCbCr -> RGB; chroma centered at 128.
                int Y  = v0;
                int Cb = v1 - 128;
                int Cr = v2 - 128;
                r = (int)(Y + 1.402  * Cr);
                g = (int)(Y - 0.34414 * Cb - 0.71414 * Cr);
                b = (int)(Y + 1.772  * Cb);
            } else {
                r = v0;
                g = v1;
                b = v2;
            }

            // Clamp to [0, 255].
            r = r < 0 ? 0 : (r > 255 ? 255 : r);
            g = g < 0 ? 0 : (g > 255 ? 255 : g);
            b = b < 0 ? 0 : (b > 255 ? 255 : b);

            uint8_t *px = out + ((size_t)(y * w + x)) * bpp;
            px[0] = (uint8_t)r;
            px[1] = (uint8_t)g;
            px[2] = (uint8_t)b;
            if (bpp == 4) px[3] = 0xFF;
        }
    }

    opj_image_destroy(image);
    opj_destroy_codec(codec);
    opj_stream_destroy(stream);
    return 0;
}
*/
import "C"

import (
	"fmt"
	"runtime"
	"unsafe"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/boxhalve"
	"github.com/wsilabs/wsireader/internal/j2kheader"
)

func init() {
	decoder.Register(&factory{})
}

type factory struct{}

func (f *factory) Name() string                  { return "jpeg2000" }
func (f *factory) TIFFCompressionTags() []uint16 { return []uint16{33003, 33005, 34712} }
func (f *factory) New() decoder.Decoder          { return &cgoDecoder{} }

// Inspect parses the JPEG 2000 main header (SIZ + COD, and the JP2 box structure
// for boxed inputs) without decoding any tile data (opentile-go#41). Pure-Go marker
// parsing via internal/j2kheader — no OpenJPEG call — so it's library-version
// independent.
func (f *factory) Inspect(src []byte) (decoder.CodestreamInfo, error) {
	h, err := j2kheader.Parse(src)
	if err != nil {
		return decoder.CodestreamInfo{}, fmt.Errorf("decoder/jpeg2000: inspect: %w", decoder.ErrCorruptInput)
	}
	ci := h.CodestreamInfo()
	ci.DecodedColorSpace = decodedColorSpaceFromHeader(h)
	return ci, nil
}

type cgoDecoder struct{}

// detectCodecFormat returns OPJ_CODEC_J2K or OPJ_CODEC_JP2 based on
// the first 2 bytes of the codestream.
// J2K SOC marker = FF 4F; JP2 box signature starts with 00 00 00 0C.
func detectCodecFormat(src []byte) C.int {
	if len(src) >= 2 && src[0] == 0xFF && src[1] == 0x4F {
		return C.OPJ_CODEC_J2K
	}
	return C.OPJ_CODEC_JP2
}

func (d *cgoDecoder) Decode(src []byte, opts decoder.DecodeOptions) (*decoder.Image, error) {
	if len(src) == 0 {
		return nil, fmt.Errorf("decoder/jpeg2000: empty input: %w", decoder.ErrCorruptInput)
	}

	// Map DecodeOptions.Scale to a DWT resolution-reduction factor
	// (1/2^r), matching the jpeg decoder's {1,2,4,8} contract.
	scale := opts.Scale
	if scale == 0 {
		scale = 1
	}
	var resFactor int
	switch scale {
	case 1:
		resFactor = 0
	case 2:
		resFactor = 1
	case 4:
		resFactor = 2
	case 8:
		resFactor = 3
	default:
		return nil, fmt.Errorf("decoder/jpeg2000: scale=%d (want 1,2,4,8): %w", scale, decoder.ErrUnsupportedScale)
	}

	// Pixel format / bpp (RGB default, RGBA with opaque alpha). A Dst's own
	// format wins over opts.Format; a zero one is the native RGB8.
	format, err := decoder.ResolveRGB8(opts.Format)
	if err != nil {
		return nil, fmt.Errorf("decoder/jpeg2000: %w", err)
	}
	if opts.Dst != nil {
		if format, err = decoder.ResolveRGB8(opts.Dst.Format); err != nil {
			return nil, fmt.Errorf("decoder/jpeg2000: dst: %w", err)
		}
	}
	bpp := format.BytesPerPixel()

	codecFmt := detectCodecFormat(src)

	// Phase 1: read header for the codec-reduced dimensions. Because
	// cp_reduce beyond the codestream's levels fails (not clamps), the C
	// side retries down to the max reduction it supports and reports the
	// actual factor applied; we box-finish the residual to land on exactly
	// ceil(src/Scale).
	var cW, cH, cActualReduce C.int
	rc := C.opj_jpeg2000_dimensions(
		(*C.uint8_t)(unsafe.Pointer(&src[0])),
		C.size_t(len(src)),
		C.int(codecFmt), C.int(resFactor),
		&cW, &cH, &cActualReduce,
	)
	if rc != 0 {
		return nil, fmt.Errorf("decoder/jpeg2000: failed to read header dimensions: %w", decoder.ErrCorruptInput)
	}
	codecW, codecH := int(cW), int(cH)
	if codecW <= 0 || codecH <= 0 {
		return nil, fmt.Errorf("decoder/jpeg2000: invalid dimensions %dx%d: %w", codecW, codecH, decoder.ErrCorruptInput)
	}
	boxTimes := resFactor - int(cActualReduce)

	// Final dims = codec dims ceil-halved boxTimes times (== ceil(src/Scale)).
	finalW, finalH := codecW, codecH
	for i := 0; i < boxTimes; i++ {
		finalW = (finalW + 1) / 2
		finalH = (finalH + 1) / 2
	}

	// A caller-provided Dst is validated against the FINAL dimensions.
	if opts.Dst != nil && (opts.Dst.Width != finalW || opts.Dst.Height != finalH) {
		return nil, fmt.Errorf("decoder/jpeg2000: dst %dx%d != decoded %dx%d: %w",
			opts.Dst.Width, opts.Dst.Height, finalW, finalH, decoder.ErrDestinationSize)
	}
	if opts.Dst != nil {
		opts.Dst.Format = format // fills in a zero (native) Format
	}

	// Phase 2: decode at the codec-reduced resolution. With no box-finish we
	// decode straight into Dst; otherwise into a scratch, then box-finish.
	var decodeImg *decoder.Image
	if boxTimes == 0 && opts.Dst != nil {
		decodeImg = opts.Dst
	} else {
		decodeImg = decoder.NewImageFormat(codecW, codecH, format)
	}

	applyYCbCr := C.int(0)
	if decodeIsYCbCr(src) {
		applyYCbCr = 1
	}

	var colorSpaceOut C.int
	rc = C.opj_jpeg2000_decode(
		(*C.uint8_t)(unsafe.Pointer(&src[0])),
		C.size_t(len(src)),
		C.int(codecFmt), cActualReduce,
		(*C.uint8_t)(unsafe.Pointer(&decodeImg.Pix[0])),
		cW, cH, C.int(bpp),
		applyYCbCr,
		&colorSpaceOut,
	)
	runtime.KeepAlive(src)
	runtime.KeepAlive(decodeImg)
	if rc != 0 {
		return nil, fmt.Errorf("decoder/jpeg2000: decode failed (color_space=%d): %w",
			int(colorSpaceOut), decoder.ErrCorruptInput)
	}

	if boxTimes == 0 {
		return decodeImg, nil
	}
	finished := boxhalve.Halve(decodeImg, boxTimes)
	if opts.Dst != nil {
		copy(opts.Dst.Pix, finished.Pix)
		return opts.Dst, nil
	}
	return finished, nil
}

func (d *cgoDecoder) Close() error { return nil }
