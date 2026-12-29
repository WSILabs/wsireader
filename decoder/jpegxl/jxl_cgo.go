//go:build cgo && !nocgo && !nojxl

// Package jpegxl implements the JPEG-XL decoder via libjxl.
// TIFF Compression=50002 (wsi-tools convention; not registered with Adobe).
package jpegxl

/*
#cgo pkg-config: libjxl libjxl_threads
// guard.cpp is C++; on macOS, libjxl is built against libc++ (as openjph is,
// decoder/htj2k).
#cgo darwin LDFLAGS: -lc++
#cgo !darwin LDFLAGS: -lstdc++
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <jxl/decode.h>
#include <jxl/memory_manager.h>
#include <jxl/types.h>
#include <jxl/version.h>

#include "guard.h"

// libjxl 0.11 is the oldest version tested (CI's Ubuntu ships 0.11.1). Older
// ones, such as Ubuntu 24.04's 0.7, have never been built or tested here.
#if JPEGXL_MAJOR_VERSION == 0 && JPEGXL_MINOR_VERSION < 11
#error "decoder/jpegxl needs libjxl 0.11 or later; build with -tags nojxl to leave JPEG XL out"
#endif

// The memory budget (#158). A codestream can make libjxl allocate far more
// than its image size: up to 4096 extra channels, and frames of up to 2^30
// pixels a side, which it decodes in full before blending them onto the
// image. An 11.7 KB file with an 8 × 8 header took 656 MB. So libjxl gets a
// memory manager that refuses an allocation past the budget, the sum of:
//   - WSI_JXL_BUDGET_BASE;
//   - WSI_JXL_BUDGET_PER_SAMPLE bytes per pixel and channel of the image
//     the basic info declares, counting 3 color channels even for gray
//     (libjxl decodes a lossy gray image as XYB, in 3) and every extra
//     channel;
//   - WSI_JXL_BUDGET_PER_INPUT_BYTE bytes per byte of input, for buffers
//     libjxl sizes by its input: an embedded ICC profile (a 13 MB Leica
//     profile, 8.3 MB in the codestream, took 50 MiB to decode), and the
//     rest of a container whose first jxlp box ends inside the header,
//     which libjxl copies before it reads the basic info.
// Before the basic info, only the first and last terms apply.
//
// Measured with libjxl 0.12 on every local JPEG XL tile and image, and on
// libjxl encoder output up to 4096 × 4096 (lossless, lossy VarDCT and
// modular, progressive, JPEG recompression, resampling, noise, patches;
// 8-bit, 16-bit and float; RGB, gray, RGBA), a decode peaked at under 40%
// of its budget.
//
// The budget bounds what libjxl allocates through the manager: image
// planes, frame buffers, ICC buffers. libjxl 0.11 onward allocates its
// image planes that way and reports a refused allocation as a decode
// error. It allocates some structures with std::vector instead, which the
// budget doesn't see: splines and MA trees can take hundreds of MB from a
// file of about 100 bytes, and so can JPEG coefficients and jbrd markers
// (#161). Before libjxl runs, Decode and ReconstructJPEG refuse splines,
// and frames of more than 4 times the image's area, by which libjxl sizes
// MA trees (walk.go); ReconstructJPEG bounds jbrd markers, and JPEG
// coefficients follow the image size. When an allocation outside the
// budget fails all the same, libjxl throws std::bad_alloc;
// wsi_jxl_process_input (guard.cpp) catches it, and the decode fails with
// WSI_JXL_ERR_NOMEM instead of ending the process.
//
// What libjxl held then is freed only where libjxl was built with C++
// exceptions. Its CMake turns them off everywhere but Windows, so Linux and
// macOS builds unwind without running its destructors. Measured under a
// 256 MiB cap on Ubuntu's libjxl 0.11.1: a failure while drawing a spline
// leaked about 24 MiB each time; the other files in testdata/oom leaked
// nothing. On Windows (vcpkg's libjxl) none leaked. macOS isn't measured:
// it doesn't enforce a memory cap.
#define WSI_JXL_BUDGET_BASE ((size_t)32 << 20)
#define WSI_JXL_BUDGET_PER_SAMPLE 16
#define WSI_JXL_BUDGET_PER_INPUT_BYTE 16

// JPEG XL Level 5 allows at most 4 extra channels (Level 10: 256).
// wsireader decodes RGB or RGBA, so channels past alpha are decoded only to
// be dropped; no local sample has more than one.
#define WSI_JXL_MAX_EXTRA_CHANNELS 4

enum {
    WSI_JXL_OK = 0,
    WSI_JXL_ERR = -1,        // libjxl failed
    WSI_JXL_ERR_BUDGET = -2, // libjxl asked for more memory than the budget
    WSI_JXL_ERR_SIZE = -3,   // libjxl's image size isn't the header's
    WSI_JXL_ERR_EXTRA = -4,  // more than WSI_JXL_MAX_EXTRA_CHANNELS
    WSI_JXL_ERR_DST = -5,    // libjxl's image size isn't the caller's Dst
    WSI_JXL_ERR_NO_JPEG = -6, // no JPEG reconstruction (it would decode pixels)
    WSI_JXL_ERR_OUTPUT = -7, // the reconstructed JPEG outgrew max_out
    WSI_JXL_ERR_NOMEM = -8,  // an allocation failed: libjxl threw std::bad_alloc, or malloc failed (#161)
    WSI_JXL_ERR_THREW = -9   // libjxl threw another exception
};

// wsi_jxl_budget counts what libjxl holds through the memory manager. A
// decode runs on one thread (no parallel runner is set), so the counts need
// no locking.
typedef struct {
    size_t used;    // bytes allocated and not yet freed
    size_t peak;    // largest used
    size_t limit;   // an allocation past this is refused
    size_t count;   // allocations asked for
    size_t fail_at; // tests: refuse allocation number fail_at; 0 = never
    int refused;    // an allocation was refused
    int nomem;      // malloc failed
} wsi_jxl_budget;

// Each block carries its size in a 16-byte header, which keeps malloc's
// alignment (libjxl aligns its planes itself).
#define WSI_JXL_BLOCK_HEADER 16

static void *wsi_jxl_alloc(void *opaque, size_t size) {
    wsi_jxl_budget *b = (wsi_jxl_budget *)opaque;
    b->count++;
    if (b->count == b->fail_at || size > b->limit || b->used > b->limit - size ||
        size > SIZE_MAX - WSI_JXL_BLOCK_HEADER) {
        b->refused = 1;
        return NULL;
    }
    unsigned char *p = (unsigned char *)malloc(size + WSI_JXL_BLOCK_HEADER);
    if (!p) {
        b->nomem = 1;
        return NULL;
    }
    memcpy(p, &size, sizeof size);
    b->used += size;
    if (b->used > b->peak) b->peak = b->used;
    return p + WSI_JXL_BLOCK_HEADER;
}

static void wsi_jxl_free(void *opaque, void *address) {
    if (!address) return;
    wsi_jxl_budget *b = (wsi_jxl_budget *)opaque;
    unsigned char *p = (unsigned char *)address - WSI_JXL_BLOCK_HEADER;
    size_t size;
    memcpy(&size, p, sizeof size);
    b->used -= size;
    free(p);
}

// wsi_jxl_failure is the status for a decode that failed with WSI_JXL_ERR:
// what ran out, if anything did. An allocation that failed (libjxl's
// std::bad_alloc, or malloc) comes before one the budget refused, which
// libjxl may have met on its way out.
static int wsi_jxl_failure(const wsi_jxl_budget *b, int threw) {
    if (threw == WSI_JXL_THREW_BAD_ALLOC || b->nomem) return WSI_JXL_ERR_NOMEM;
    if (threw) return WSI_JXL_ERR_THREW;
    if (b->refused) return WSI_JXL_ERR_BUDGET;
    return WSI_JXL_ERR;
}

// wsi_jxl_limit is the budget for src_len bytes of input declaring an image
// of xsize × ysize pixels and extra extra channels, saturating at SIZE_MAX.
// With xsize or ysize 0 it is the budget before the basic info.
static size_t wsi_jxl_limit(size_t src_len, uint32_t xsize, uint32_t ysize, uint32_t extra) {
    size_t limit = WSI_JXL_BUDGET_BASE;
    if (src_len > (SIZE_MAX - limit) / WSI_JXL_BUDGET_PER_INPUT_BYTE) return SIZE_MAX;
    limit += src_len * WSI_JXL_BUDGET_PER_INPUT_BYTE;
    size_t px = (size_t)xsize * (size_t)ysize; // < 2^64
    size_t per = (size_t)WSI_JXL_BUDGET_PER_SAMPLE * (3 + (size_t)extra);
    if (px > (SIZE_MAX - limit) / per) return SIZE_MAX;
    return limit + px * per;
}

typedef struct {
    uint32_t xsize, ysize, extra; // from the basic info
    size_t limit, peak, count;
    size_t left; // bytes libjxl didn't free (tests: always 0)
    int refused;
    int nomem; // malloc failed
    int threw; // what wsi_jxl_process_input caught
} wsi_jxl_result;

// wsi_jxl_decode decodes a JPEG-XL codestream (bare or container) into
// packed UINT8 pixels. channels must be 3 (RGB) or 4 (RGBA).
//
// want_w × want_h is the image size the codestream's SizeHeader declares as
// wsireader read it; libjxl must report the same size, either way round (it
// applies a transposing orientation). dst_w × dst_h, when not 0, is the
// size the caller's destination holds. Both are checked at the basic info,
// before libjxl allocates the image.
//
// On WSI_JXL_OK, *out_buf points to a malloc'd buffer of
// xsize × ysize × channels bytes that the caller must free.
static int wsi_jxl_decode(
    const uint8_t *src, size_t src_len,
    int channels,
    uint32_t want_w, uint32_t want_h,
    uint32_t dst_w, uint32_t dst_h,
    size_t fail_at,
    wsi_jxl_result *res,
    uint8_t **out_buf)
{
    memset(res, 0, sizeof *res);
    *out_buf = NULL;

    wsi_jxl_budget b;
    memset(&b, 0, sizeof b);
    b.limit = wsi_jxl_limit(src_len, 0, 0, 0); // until the basic info
    b.fail_at = fail_at;
    JxlMemoryManager mm = {&b, wsi_jxl_alloc, wsi_jxl_free};

    int rc = WSI_JXL_ERR;
    int threw = WSI_JXL_THREW_NONE;
    uint8_t *buf = NULL;
    JxlPixelFormat fmt;
    fmt.num_channels = (uint32_t)channels;
    fmt.data_type    = JXL_TYPE_UINT8;
    fmt.endianness   = JXL_NATIVE_ENDIAN;
    fmt.align        = 0;

    JxlDecoder *dec = JxlDecoderCreate(&mm);
    if (!dec) goto done;

    // Subscribe ONLY to the bit-flag events (BASIC_INFO, FULL_IMAGE).
    // JXL_DEC_NEED_IMAGE_OUT_BUFFER is a RETURN-ONLY status (value 5, not a
    // power-of-two subscribable flag); passing it to JxlDecoderSubscribeEvents
    // makes libjxl reject the whole mask (JXL_DEC_ERROR), which previously broke
    // every decode. ProcessInput still emits NEED_IMAGE_OUT_BUFFER on its own;
    // it is handled in the loop below.
    if (JxlDecoderSubscribeEvents(dec,
            JXL_DEC_BASIC_INFO | JXL_DEC_FULL_IMAGE)
            != JXL_DEC_SUCCESS) goto done;
    if (JxlDecoderSetInput(dec, src, src_len) != JXL_DEC_SUCCESS) goto done;
    JxlDecoderCloseInput(dec);

    for (;;) {
        JxlDecoderStatus st = wsi_jxl_process_input(dec, &threw);
        if (st == JXL_DEC_BASIC_INFO) {
            JxlBasicInfo info;
            if (JxlDecoderGetBasicInfo(dec, &info) != JXL_DEC_SUCCESS) goto done;
            res->xsize = info.xsize;
            res->ysize = info.ysize;
            res->extra = info.num_extra_channels;
            if (!((info.xsize == want_w && info.ysize == want_h) ||
                  (info.xsize == want_h && info.ysize == want_w))) {
                rc = WSI_JXL_ERR_SIZE;
                goto done;
            }
            if (info.num_extra_channels > WSI_JXL_MAX_EXTRA_CHANNELS) {
                rc = WSI_JXL_ERR_EXTRA;
                goto done;
            }
            if (dst_w != 0 && (info.xsize != dst_w || info.ysize != dst_h)) {
                rc = WSI_JXL_ERR_DST;
                goto done;
            }
            b.limit = wsi_jxl_limit(src_len, info.xsize, info.ysize, info.num_extra_channels);
        } else if (st == JXL_DEC_NEED_IMAGE_OUT_BUFFER) {
            if (res->xsize == 0 || res->ysize == 0) goto done;
            size_t bsz = (size_t)res->xsize * (size_t)res->ysize * (size_t)channels;
            buf = (uint8_t *)malloc(bsz);
            if (!buf) {
                b.nomem = 1;
                goto done;
            }
            if (JxlDecoderSetImageOutBuffer(dec, &fmt, buf, bsz) != JXL_DEC_SUCCESS) goto done;
        } else if (st == JXL_DEC_FULL_IMAGE) {
            rc = WSI_JXL_OK;
            goto done;
        } else if (st == JXL_DEC_SUCCESS) {
            // Finished without seeing FULL_IMAGE — shouldn't happen normally.
            if (buf) rc = WSI_JXL_OK;
            goto done;
        } else if (st == JXL_DEC_ERROR || st == JXL_DEC_NEED_MORE_INPUT) {
            goto done;
        }
        // Other status codes (e.g. JXL_DEC_COLOR_ENCODING, JXL_DEC_FRAME):
        // ignore and continue pumping.
    }

done:
    if (dec) JxlDecoderDestroy(dec);
    if (rc == WSI_JXL_ERR) rc = wsi_jxl_failure(&b, threw);
    if (rc == WSI_JXL_OK) {
        *out_buf = buf;
    } else {
        free(buf);
    }
    res->limit = b.limit;
    res->peak = b.peak;
    res->count = b.count;
    res->left = b.used;
    res->refused = b.refused;
    res->nomem = b.nomem;
    res->threw = threw;
    return rc;
}

// wsi_jxl_reconstruct rebuilds the JPEG a JPEG XL codestream was recompressed
// from, using its JPEG reconstruction data (#156). It checks the basic info
// as wsi_jxl_decode does and decodes within the same budget. The output
// starts at init_cap bytes (0: twice src_len plus 64 KiB) and grows,
// doubling, to at most max_out. libjxl 0.12 writes the whole JPEG or
// nothing: when it runs out of room it asks for more and writes it all
// again, so the first guess is generous (a JPEG was at most 35 times its
// JPEG XL on the local samples, a near-blank tile of a few KB).
//
// On WSI_JXL_OK, *out_buf points to a malloc'd buffer of *out_len bytes
// that the caller must free.
static int wsi_jxl_reconstruct(
    const uint8_t *src, size_t src_len,
    uint32_t want_w, uint32_t want_h,
    size_t init_cap, size_t max_out,
    size_t fail_at,
    wsi_jxl_result *res,
    uint8_t **out_buf, size_t *out_len)
{
    memset(res, 0, sizeof *res);
    *out_buf = NULL;
    *out_len = 0;

    wsi_jxl_budget b;
    memset(&b, 0, sizeof b);
    b.limit = wsi_jxl_limit(src_len, 0, 0, 0); // until the basic info
    b.fail_at = fail_at;
    JxlMemoryManager mm = {&b, wsi_jxl_alloc, wsi_jxl_free};

    int rc = WSI_JXL_ERR;
    int threw = WSI_JXL_THREW_NONE;
    uint8_t *buf = NULL;
    size_t cap = 0;
    int got = 0;
    JxlDecoder *dec = JxlDecoderCreate(&mm);
    if (!dec) goto done;
    if (JxlDecoderSubscribeEvents(dec,
            JXL_DEC_BASIC_INFO | JXL_DEC_JPEG_RECONSTRUCTION | JXL_DEC_FULL_IMAGE)
            != JXL_DEC_SUCCESS) goto done;
    if (JxlDecoderSetInput(dec, src, src_len) != JXL_DEC_SUCCESS) goto done;
    JxlDecoderCloseInput(dec);

    for (;;) {
        JxlDecoderStatus st = wsi_jxl_process_input(dec, &threw);
        if (st == JXL_DEC_BASIC_INFO) {
            JxlBasicInfo info;
            if (JxlDecoderGetBasicInfo(dec, &info) != JXL_DEC_SUCCESS) goto done;
            res->xsize = info.xsize;
            res->ysize = info.ysize;
            res->extra = info.num_extra_channels;
            if (!((info.xsize == want_w && info.ysize == want_h) ||
                  (info.xsize == want_h && info.ysize == want_w))) {
                rc = WSI_JXL_ERR_SIZE;
                goto done;
            }
            if (info.num_extra_channels > WSI_JXL_MAX_EXTRA_CHANNELS) {
                rc = WSI_JXL_ERR_EXTRA;
                goto done;
            }
            b.limit = wsi_jxl_limit(src_len, info.xsize, info.ysize, info.num_extra_channels);
        } else if (st == JXL_DEC_JPEG_RECONSTRUCTION) {
            got = 1;
            cap = init_cap ? init_cap : 2 * src_len + 65536;
            if (cap > max_out) cap = max_out;
            buf = (uint8_t *)malloc(cap);
            if (!buf) {
                b.nomem = 1;
                goto done;
            }
            if (JxlDecoderSetJPEGBuffer(dec, buf, cap) != JXL_DEC_SUCCESS) goto done;
        } else if (st == JXL_DEC_JPEG_NEED_MORE_OUTPUT) {
            size_t used = cap - JxlDecoderReleaseJPEGBuffer(dec);
            if (cap >= max_out) {
                rc = WSI_JXL_ERR_OUTPUT;
                goto done;
            }
            size_t grown = cap > max_out / 2 ? max_out : cap * 2;
            uint8_t *nb = (uint8_t *)realloc(buf, grown);
            if (!nb) {
                b.nomem = 1;
                goto done;
            }
            buf = nb;
            cap = grown;
            if (JxlDecoderSetJPEGBuffer(dec, buf + used, cap - used) != JXL_DEC_SUCCESS) goto done;
        } else if (st == JXL_DEC_NEED_IMAGE_OUT_BUFFER) {
            // libjxl wants pixels: it has no JPEG to rebuild.
            rc = got ? WSI_JXL_ERR : WSI_JXL_ERR_NO_JPEG;
            goto done;
        } else if (st == JXL_DEC_FULL_IMAGE) {
            if (!got) {
                rc = WSI_JXL_ERR_NO_JPEG;
                goto done;
            }
            *out_len = cap - JxlDecoderReleaseJPEGBuffer(dec);
            rc = WSI_JXL_OK;
            goto done;
        } else if (st == JXL_DEC_SUCCESS) {
            rc = got ? WSI_JXL_ERR : WSI_JXL_ERR_NO_JPEG;
            goto done;
        } else if (st == JXL_DEC_ERROR || st == JXL_DEC_NEED_MORE_INPUT) {
            goto done;
        }
    }

done:
    if (dec) JxlDecoderDestroy(dec);
    if (rc == WSI_JXL_ERR) rc = wsi_jxl_failure(&b, threw);
    if (rc == WSI_JXL_OK) {
        *out_buf = buf;
    } else {
        free(buf);
        *out_len = 0;
    }
    res->limit = b.limit;
    res->peak = b.peak;
    res->count = b.count;
    res->left = b.used;
    res->refused = b.refused;
    res->nomem = b.nomem;
    res->threw = threw;
    return rc;
}

// wsi_jxl_inspect reads ONLY the basic info (header) of a JPEG-XL codestream and
// reports the color-channel count, extra-channel count, bit depth, and whether
// it is coded in XYB (uses_original_profile false). It stops at
// JXL_DEC_BASIC_INFO and never decodes the image (opentile-go#41 header-only inspect).
// The header is read within the budget before the basic info.
// Returns 0 on success, -2 when an allocation failed, -1 on another error.
static int wsi_jxl_inspect(
    const uint8_t *src, size_t src_len,
    int *out_channels, int *out_extra, int *out_bits, int *out_xyb)
{
    *out_channels = 0;
    *out_extra    = 0;
    *out_bits     = 0;
    *out_xyb      = 0;

    wsi_jxl_budget b;
    memset(&b, 0, sizeof b);
    b.limit = wsi_jxl_limit(src_len, 0, 0, 0);
    JxlMemoryManager mm = {&b, wsi_jxl_alloc, wsi_jxl_free};
    JxlDecoder *dec = JxlDecoderCreate(&mm);
    if (!dec) return -1;
    if (JxlDecoderSubscribeEvents(dec, JXL_DEC_BASIC_INFO) != JXL_DEC_SUCCESS) {
        JxlDecoderDestroy(dec);
        return -1;
    }
    if (JxlDecoderSetInput(dec, src, src_len) != JXL_DEC_SUCCESS) {
        JxlDecoderDestroy(dec);
        return -1;
    }
    JxlDecoderCloseInput(dec);

    int threw = WSI_JXL_THREW_NONE;
    for (;;) {
        JxlDecoderStatus st = wsi_jxl_process_input(dec, &threw);
        if (st == JXL_DEC_BASIC_INFO) {
            JxlBasicInfo info;
            if (JxlDecoderGetBasicInfo(dec, &info) != JXL_DEC_SUCCESS) {
                JxlDecoderDestroy(dec);
                return -1;
            }
            *out_channels = (int)info.num_color_channels;
            *out_extra    = (int)info.num_extra_channels;
            *out_bits     = (int)info.bits_per_sample;
            *out_xyb      = info.uses_original_profile ? 0 : 1;
            JxlDecoderDestroy(dec);
            return 0;
        } else if (st == JXL_DEC_ERROR || st == JXL_DEC_NEED_MORE_INPUT || st == JXL_DEC_SUCCESS) {
            JxlDecoderDestroy(dec);
            return wsi_jxl_failure(&b, threw) == WSI_JXL_ERR_NOMEM ? -2 : -1;
        }
        // Other statuses before BASIC_INFO: keep pumping.
    }
}
*/
import "C"

import (
	"fmt"
	"math"
	"runtime"
	"unsafe"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
)

func init() {
	decoder.Register(&factory{})
}

type factory struct{}

func (f *factory) Name() string                  { return "jpegxl" }
func (f *factory) TIFFCompressionTags() []uint16 { return []uint16{50002} }
func (f *factory) New() decoder.Decoder          { return &cgoDecoder{} }

// Inspect reads the JPEG-XL header (JxlBasicInfo) without decoding the frame
// (opentile-go#41). Components is color + extra (alpha) channels. ColorEncoding,
// ChromaSubsampling and Lossless are how the color is coded (#181): XYB from
// the basic info, YCbCr or RGB and the subsampling from the frame headers,
// which libjxl's API doesn't report (codedColor).
func (f *factory) Inspect(src []byte) (decoder.CodestreamInfo, error) {
	if len(src) == 0 {
		return decoder.CodestreamInfo{}, fmt.Errorf("decoder/jpegxl: empty input: %w", decoder.ErrCorruptInput)
	}
	var ch, extra, bits, xyb C.int
	rc := C.wsi_jxl_inspect((*C.uint8_t)(unsafe.Pointer(&src[0])), C.size_t(len(src)), &ch, &extra, &bits, &xyb)
	runtime.KeepAlive(src)
	if rc == -2 {
		return decoder.CodestreamInfo{}, fmt.Errorf("decoder/jpegxl: inspect: out of memory (an allocation failed): %w", decoder.ErrMemoryLimit)
	}
	if rc != 0 {
		return decoder.CodestreamInfo{}, fmt.Errorf("decoder/jpegxl: inspect failed: %w", decoder.ErrCorruptInput)
	}
	ci := decoder.CodestreamInfo{
		Components: int(ch) + int(extra),
		BitDepth:   int(bits),
		Boxed:      isJXLContainer(src),

		JPEGReconstruction: HasJPEGReconstruction(src),
	}
	h, err := codestream.ReadJXLHeader(src)
	ci.ColorEncoding, ci.ChromaSubsampling, ci.Lossless = codedColor(int(ch), xyb != 0, h, err)
	switch {
	case ch == 1:
		ci.DecodedColorSpace = decoder.ColorGrayscale
	case ch == 3 && xyb == 0 && h.ColorSpace == codestream.JXLColorSpaceUnknown:
		// A color space only the ICC profile names, Lab or XYZ say:
		// libjxl hands back the samples as stored (measured on Lab).
		ci.DecodedColorSpace = decoder.ColorUnknown
	case ch == 3:
		ci.DecodedColorSpace = decoder.ColorRGB // libjxl converts XYB and YCbCr
	default:
		ci.DecodedColorSpace = decoder.ColorUnknown
	}
	return ci, nil
}

// isJXLContainer reports whether src is the ISOBMFF-boxed JXL form (the 12-byte
// JXL signature box) rather than a raw codestream (which starts 0xFF 0x0A).
func isJXLContainer(src []byte) bool {
	sig := []byte{0x00, 0x00, 0x00, 0x0C, 0x4A, 0x58, 0x4C, 0x20, 0x0D, 0x0A, 0x87, 0x0A}
	if len(src) < len(sig) {
		return false
	}
	for i, b := range sig {
		if src[i] != b {
			return false
		}
	}
	return true
}

type cgoDecoder struct {
	closed bool
}

// maxExtraChannels is WSI_JXL_MAX_EXTRA_CHANNELS.
const maxExtraChannels = int(C.WSI_JXL_MAX_EXTRA_CHANNELS)

// decodeBudget is wsi_jxl_limit: what libjxl may allocate through its
// memory manager decoding srcLen bytes that declare an xsize × ysize image
// with extra extra channels, saturating at the largest size_t.
func decodeBudget(srcLen int, xsize, ysize uint64, extra int) uint64 {
	if xsize > math.MaxUint32 || ysize > math.MaxUint32 || extra < 0 || extra > math.MaxUint32 {
		return math.MaxUint64
	}
	return uint64(C.wsi_jxl_limit(C.size_t(srcLen), C.uint32_t(xsize), C.uint32_t(ysize), C.uint32_t(extra)))
}

// Decode limits what libjxl may allocate (#158, #161):
//   - libjxl must read the image size internal/codestream reads from the
//     header, which the readers check against the tile or image size
//     before decoding (#155);
//   - the codestream may declare at most 4 extra channels, or Decode fails
//     with ErrUnsupportedPixelFormat;
//   - what libjxl allocates through its memory manager may total at most
//     32 MiB, plus 16 bytes per pixel and channel of that image (3 color
//     channels and the extra ones), plus 16 bytes per byte of src, or
//     Decode fails with ErrMemoryLimit;
//   - before libjxl runs, Decode reads every frame's header and refuses
//     what libjxl would allocate outside its memory manager, with
//     ErrMemoryLimit: a frame that draws splines, and a frame, of any type
//     and the preview included, whose area in image pixels is more than 4
//     times the image's (libjxl sizes its MA trees, patches and context
//     maps by the frame's area). An embedded ICC profile whose encoded size
//     is more than the budget above is refused the same way before its
//     stream is read: libjxl stores it through the manager. Headers Decode
//     can't read fail with ErrCorruptInput.
//
// A container whose jxlp boxes come out of order (ftyp minor version 1)
// fails with ErrCodecUnavailable when the linked libjxl is older than
// 0.12: it reads them in file order, not the order the headers were read
// in.
//
// When an allocation fails, inside the budget or outside it, Decode fails
// with ErrMemoryLimit; libjxl's std::bad_alloc doesn't reach the caller.
// Where libjxl is built without C++ exceptions (Linux and macOS, by its
// CMake), some of what it held may not be freed (see the budget's comment).
func (d *cgoDecoder) Decode(src []byte, opts decoder.DecodeOptions) (*decoder.Image, error) {
	if d.closed {
		return nil, fmt.Errorf("decoder/jpegxl: decoder closed")
	}
	// Codec-domain scaled decode (opentile-go#11) is not implemented for JPEG XL: the
	// only header-level reduced-resolution path is the 1/8 VarDCT DC image,
	// whose libjxl API (JXL_DEC_DC_IMAGE) is deprecated/removed in modern
	// libjxl, and it would yield only Scale=8 (finer factors need progressive
	// passes). So we return ErrUnsupportedScale and let the consumer fall back
	// to full-decode + spatial reduction — same as AVIF.
	if opts.Scale != 0 && opts.Scale != 1 {
		return nil, fmt.Errorf("decoder/jpegxl: scale=%d not supported: %w", opts.Scale, decoder.ErrUnsupportedScale)
	}
	if len(src) == 0 {
		return nil, fmt.Errorf("decoder/jpegxl: empty input: %w", decoder.ErrCorruptInput)
	}

	format, err := decoder.ResolveRGB8(opts.Format)
	if err != nil {
		return nil, fmt.Errorf("decoder/jpegxl: %w", err)
	}
	if opts.Dst != nil && opts.Dst.Format.IsZero() {
		opts.Dst.Format = format
	}
	w, h, _, err := codestream.Size(codestream.JXL, src)
	if err != nil {
		return nil, fmt.Errorf("decoder/jpegxl: header: %v: %w", err, decoder.ErrCorruptInput)
	}
	if err := checkHeaders(src); err != nil {
		return nil, err
	}
	img, _, err := decode(src, format, opts.Dst, w, h, 0)
	return img, err
}

// decodeStats is what the memory manager counted during a decode.
type decodeStats struct {
	limit, peak, allocs uint64
	left                uint64 // bytes libjxl didn't free
	refused             bool
	nomem               bool // malloc failed
	threw               int  // what wsi_jxl_process_input caught (WSI_JXL_THREW_*)
}

// decode runs wsi_jxl_decode on an image whose header declares wantW ×
// wantH, into dst unless it is nil. failAt refuses that allocation, counting
// from 1 (tests); 0 refuses none.
func decode(src []byte, format decoder.PixelFormat, dst *decoder.Image, wantW, wantH int, failAt uint64) (*decoder.Image, decodeStats, error) {
	channels := format.BytesPerPixel()
	var dstW, dstH C.uint32_t
	if dst != nil {
		dstW, dstH = C.uint32_t(dst.Width), C.uint32_t(dst.Height)
	}
	var res C.wsi_jxl_result
	var outBuf *C.uint8_t
	rc := C.wsi_jxl_decode(
		(*C.uint8_t)(unsafe.Pointer(&src[0])),
		C.size_t(len(src)),
		C.int(channels),
		C.uint32_t(wantW), C.uint32_t(wantH),
		dstW, dstH,
		C.size_t(failAt),
		&res,
		&outBuf,
	)
	runtime.KeepAlive(src)
	st := statsOf(&res)
	w, h := int(res.xsize), int(res.ysize)

	if rc == C.WSI_JXL_ERR_DST {
		return nil, st, fmt.Errorf("decoder/jpegxl: dst %d×%d != decoded %d×%d: %w",
			dst.Width, dst.Height, w, h, decoder.ErrDestinationSize)
	}
	if err := resultError(rc, &res, st, wantW, wantH, "decode"); err != nil {
		return nil, st, err
	}
	if outBuf == nil {
		return nil, st, fmt.Errorf("decoder/jpegxl: nil output buffer: %w", decoder.ErrCorruptInput)
	}
	defer C.free(unsafe.Pointer(outBuf))
	pix := unsafe.Slice((*byte)(unsafe.Pointer(outBuf)), w*h*channels)

	if dst != nil {
		if dst.Width != w || dst.Height != h {
			return nil, st, fmt.Errorf("decoder/jpegxl: dst %d×%d != decoded %d×%d: %w",
				dst.Width, dst.Height, w, h, decoder.ErrDestinationSize)
		}
		if len(dst.Pix) < len(pix) {
			return nil, st, fmt.Errorf("decoder/jpegxl: dst holds %d bytes, a %d×%d image needs %d: %w",
				len(dst.Pix), w, h, len(pix), decoder.ErrDestinationSize)
		}
		copy(dst.Pix[:len(pix)], pix)
		return dst, st, nil
	}
	img := decoder.NewImageFormat(w, h, format)
	copy(img.Pix, pix)
	return img, st, nil
}

func (d *cgoDecoder) Close() error {
	d.closed = true
	return nil
}

// statsOf is what the memory manager counted, from a wsi_jxl_result.
func statsOf(res *C.wsi_jxl_result) decodeStats {
	return decodeStats{
		limit:   uint64(res.limit),
		peak:    uint64(res.peak),
		allocs:  uint64(res.count),
		left:    uint64(res.left),
		refused: res.refused != 0,
		nomem:   res.nomem != 0,
		threw:   int(res.threw),
	}
}

// resultError is the error for a wsi_jxl_decode or wsi_jxl_reconstruct
// status other than WSI_JXL_ERR_DST, or nil for WSI_JXL_OK; what names the
// operation in a generic failure.
func resultError(rc C.int, res *C.wsi_jxl_result, st decodeStats, wantW, wantH int, what string) error {
	w, h := int(res.xsize), int(res.ysize)
	switch rc {
	case C.WSI_JXL_OK:
		return nil
	case C.WSI_JXL_ERR_BUDGET:
		if w == 0 || h == 0 {
			return fmt.Errorf("decoder/jpegxl: libjxl needed more than the %d MiB it may use before reading the image size: %w",
				st.limit>>20, decoder.ErrMemoryLimit)
		}
		return fmt.Errorf("decoder/jpegxl: libjxl needed more than the %d MiB allowed for this %d×%d image: %w",
			st.limit>>20, w, h, decoder.ErrMemoryLimit)
	case C.WSI_JXL_ERR_NOMEM:
		return fmt.Errorf("decoder/jpegxl: %s: out of memory (an allocation failed): %w",
			what, decoder.ErrMemoryLimit)
	case C.WSI_JXL_ERR_THREW:
		return fmt.Errorf("decoder/jpegxl: %s: libjxl threw a C++ exception: %w", what, decoder.ErrCorruptInput)
	case C.WSI_JXL_ERR_SIZE:
		return fmt.Errorf("decoder/jpegxl: libjxl reads a %d×%d image, the header %d×%d: %w",
			w, h, wantW, wantH, decoder.ErrCorruptInput)
	case C.WSI_JXL_ERR_EXTRA:
		return extraChannelsError(int(res.extra))
	case C.WSI_JXL_ERR_NO_JPEG:
		return fmt.Errorf("decoder/jpegxl: libjxl found no JPEG to reconstruct (its jbrd box unused: a libjxl built without JPEG transcoding, or the box inside the first frame): %w",
			ErrNoJPEGReconstruction)
	default:
		return fmt.Errorf("decoder/jpegxl: %s failed: %w", what, decoder.ErrCorruptInput)
	}
}

// maxJPEGSide is the largest width or height a JPEG frame header holds.
const maxJPEGSide = 65535

// ReconstructJPEG returns the JPEG a JPEG XL codestream was recompressed
// from, using its JPEG reconstruction data: a jbrd box, as libjxl's encoder
// writes when it recompresses a JPEG with JxlEncoderStoreJPEGMetadata, and
// as DICOM's JPEG XL JPEG Recompression frames (1.2.840.10008.1.2.4.111)
// carry (#156). It never decodes and re-encodes: a codestream without
// reconstruction data returns ErrNoJPEGReconstruction, and
// HasJPEGReconstruction tells without reconstructing.
//
// width × height is the JPEG's expected size, as the caller knows it
// independently of src: the stored tile's or frame's size (the level's
// tile size where every stored tile has it; DZI and SZI edge tiles and
// small levels are smaller), or a size recorded when archiving. Taking it
// from src's own header defeats the bound. A codestream declaring another
// size is refused (ErrDestinationSize) before libjxl runs: libjxl
// allocates for the size a header declares, some of it outside its memory
// budget (#161), so the caller's size is what bounds it.
//
// Also refused before libjxl: reconstruction data declaring more marker
// bytes than the output may hold. The JPEG may be at most 16 bytes per
// pixel, plus 16 per byte of src, plus 1 MiB (ErrMemoryLimit). On the
// local samples, a JPEG was at most 35 times its JPEG XL, far below that;
// metadata that compresses more than 16:1 (a 2 MB ICC profile of zeros on
// a 64×64 image) is refused. The frame headers are then checked as Decode
// checks them: splines, a frame of more than 4 times the image's area, or
// an embedded ICC profile larger than the budget is refused
// (ErrMemoryLimit), and headers it can't read fail (ErrCorruptInput).
// libjxl then runs under Decode's memory budget, and a failed allocation
// returns ErrMemoryLimit as Decode's does.
//
// What libjxl still allocates outside the budget is the JPEG's DCT
// coefficients, which it holds for the whole image at 2 bytes each: 6
// bytes per pixel of width × height for a 4:4:4 JPEG, 3 for 4:2:0.
// Rebuilding a uniform 8192 × 8192 4:2:0 JPEG with libjxl 0.12 committed
// 1,050 MiB, 853 MiB of it through the budget and 192 MiB of coefficients
// outside it.
//
// It needs libjxl 0.13 or later (#166). libjxl 0.11 and 0.12 apply
// adaptive LF smoothing to the DC coefficients while rebuilding a JPEG
// whose frame has it on, as libjxl 0.13's encoder leaves it by default
// for a 4:4:4 JPEG, and so return another JPEG with no error. Linked with
// an older libjxl, ReconstructJPEG checks src as described here, then
// returns an error wrapping decoder.ErrCodecUnavailable, as a build
// without libjxl does. Decoding to pixels isn't affected.
//
// When the container records the JPEG's digest (AddJPEGDigest), the JPEG
// is checked against it, and a mismatch returns ErrJPEGDigestMismatch.
//
// HasJPEGReconstruction's box rules are checked first; a jbrd box placed
// inside the codestream's first frame passes them, and libjxl then finds
// no reconstruction data (ErrNoJPEGReconstruction).
func ReconstructJPEG(src []byte, width, height int) ([]byte, error) {
	if len(src) == 0 {
		return nil, fmt.Errorf("decoder/jpegxl: empty input: %w", decoder.ErrCorruptInput)
	}
	if width <= 0 || height <= 0 || width > maxJPEGSide || height > maxJPEGSide {
		return nil, fmt.Errorf("decoder/jpegxl: expected size %d×%d isn't a JPEG's (1 to %d a side): %w",
			width, height, maxJPEGSide, decoder.ErrDestinationSize)
	}
	jbrd, err := codestream.JXLReconstructionData(src)
	if err != nil {
		return nil, reconstructionError("reconstruct a JPEG", err)
	}
	dig, err := jpegDigest(src)
	if err != nil {
		return nil, err
	}
	w, h, _, err := codestream.Size(codestream.JXL, src)
	if err != nil {
		return nil, fmt.Errorf("decoder/jpegxl: header: %v: %w", err, decoder.ErrCorruptInput)
	}
	if w != width || h != height {
		return nil, fmt.Errorf("decoder/jpegxl: the codestream declares %d×%d, not the expected %d×%d: %w",
			w, h, width, height, decoder.ErrDestinationSize)
	}
	maxOut := 16*uint64(w)*uint64(h) + 16*uint64(len(src)) + 1<<20
	markers, err := codestream.JBRDMarkerBytes(jbrd)
	if err != nil {
		return nil, fmt.Errorf("decoder/jpegxl: %v: %w", err, decoder.ErrCorruptInput)
	}
	if markers > maxOut {
		return nil, fmt.Errorf("decoder/jpegxl: the reconstruction data declares %d bytes of markers, more than the %d bytes allowed for a %d×%d JPEG: %w",
			markers, maxOut, w, h, decoder.ErrMemoryLimit)
	}
	if err := checkHeaders(src); err != nil {
		return nil, err
	}
	if v := linkedVersion(); v < minReconstructVersion {
		return nil, fmt.Errorf("decoder/jpegxl: JPEG reconstruction needs libjxl 0.13 or later; this build links %s, which can rebuild a JPEG wrongly with no error: %w",
			versionString(v), decoder.ErrCodecUnavailable)
	}
	out, _, err := reconstruct(src, w, h, 0, maxOut, 0)
	if err != nil {
		return nil, err
	}
	if err := dig.check(out); err != nil {
		return nil, err
	}
	return out, nil
}

// reconstruct runs wsi_jxl_reconstruct on a codestream whose header
// declares wantW × wantH. initCap is the output's first size (0: a guess
// from len(src)), maxOut its limit; failAt refuses that allocation (tests).
func reconstruct(src []byte, wantW, wantH int, initCap, maxOut, failAt uint64) ([]byte, decodeStats, error) {
	var res C.wsi_jxl_result
	var outBuf *C.uint8_t
	var outLen C.size_t
	rc := C.wsi_jxl_reconstruct(
		(*C.uint8_t)(unsafe.Pointer(&src[0])),
		C.size_t(len(src)),
		C.uint32_t(wantW), C.uint32_t(wantH),
		C.size_t(initCap), C.size_t(maxOut),
		C.size_t(failAt),
		&res,
		&outBuf, &outLen,
	)
	runtime.KeepAlive(src)
	st := statsOf(&res)
	if rc == C.WSI_JXL_ERR_OUTPUT {
		return nil, st, fmt.Errorf("decoder/jpegxl: the reconstructed JPEG is larger than the %d bytes allowed for a %d×%d image: %w",
			maxOut, wantW, wantH, decoder.ErrMemoryLimit)
	}
	if err := resultError(rc, &res, st, wantW, wantH, "JPEG reconstruction"); err != nil {
		return nil, st, err
	}
	if outBuf == nil {
		return nil, st, fmt.Errorf("decoder/jpegxl: nil output buffer: %w", decoder.ErrCorruptInput)
	}
	defer C.free(unsafe.Pointer(outBuf))
	out := make([]byte, int(outLen))
	copy(out, unsafe.Slice((*byte)(unsafe.Pointer(outBuf)), int(outLen)))
	return out, st, nil
}

// minReconstructVersion is the oldest libjxl ReconstructJPEG runs on,
// 0.13.0, in JxlDecoderVersion's encoding (major·10⁶ + minor·10³ + patch).
const minReconstructVersion = 13000

// linkedVersion is the linked libjxl's JxlDecoderVersion: the library
// loaded at run time, which is what rebuilds the JPEG. Tests replace it.
var linkedVersion = func() uint32 { return uint32(C.JxlDecoderVersion()) }

// libjxlVersion is the linked libjxl's version, "major.minor.patch".
func libjxlVersion() string { return versionString(linkedVersion()) }

// versionString is a JxlDecoderVersion as "major.minor.patch".
func versionString(v uint32) string {
	return fmt.Sprintf("%d.%d.%d", v/1000000, v/1000%1000, v%1000)
}
