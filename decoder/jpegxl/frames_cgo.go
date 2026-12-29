//go:build cgo && !nocgo && !nojxl

package jpegxl

/*
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <jxl/decode.h>

#include "guard.h"

// wsi_jxl_frame is what libjxl reports for one frame (JxlFrameHeader).
typedef struct {
    uint32_t xsize, ysize;
    int32_t x0, y0;
    int32_t have_crop, is_last;
    uint32_t name_length, duration;
} wsi_jxl_frame;

typedef struct {
    uint32_t xsize, ysize, extra;
    int32_t have_preview, preview_decoded;
    uint32_t preview_xsize, preview_ysize;
    size_t frames; // JXL_DEC_FRAME events, past the caller's capacity too
    int threw;     // what wsi_jxl_process_input caught
} wsi_jxl_frames_info;

// wsi_jxl_list_frames reports src's frames as libjxl's decoder sees them
// with coalescing off: each JXL_DEC_FRAME event's frame header, in the
// stored orientation, into out (cap entries at most). It decodes the
// preview, if there is one, and no other frame: without JXL_DEC_FULL_IMAGE
// libjxl reads each frame's header and table of contents and skips its
// sections. Returns 0 when libjxl reached the end of the codestream, -1 on
// an error.
static int wsi_jxl_list_frames(const uint8_t *src, size_t len,
                               wsi_jxl_frame *out, size_t cap,
                               wsi_jxl_frames_info *info) {
    memset(info, 0, sizeof *info);
    JxlDecoder *dec = JxlDecoderCreate(NULL);
    if (!dec) return -1;
    int rc = -1;
    uint8_t *preview = NULL;
    uint32_t channels = 3;
    if (JxlDecoderSetKeepOrientation(dec, JXL_TRUE) != JXL_DEC_SUCCESS) goto done;
    if (JxlDecoderSetCoalescing(dec, JXL_FALSE) != JXL_DEC_SUCCESS) goto done;
    if (JxlDecoderSubscribeEvents(dec, JXL_DEC_BASIC_INFO | JXL_DEC_FRAME | JXL_DEC_PREVIEW_IMAGE) != JXL_DEC_SUCCESS) goto done;
    if (JxlDecoderSetInput(dec, src, len) != JXL_DEC_SUCCESS) goto done;
    JxlDecoderCloseInput(dec);
    for (;;) {
        JxlDecoderStatus st = wsi_jxl_process_input(dec, &info->threw);
        if (st == JXL_DEC_BASIC_INFO) {
            JxlBasicInfo bi;
            if (JxlDecoderGetBasicInfo(dec, &bi) != JXL_DEC_SUCCESS) goto done;
            info->xsize = bi.xsize;
            info->ysize = bi.ysize;
            info->extra = bi.num_extra_channels;
            info->have_preview = bi.have_preview ? 1 : 0;
            info->preview_xsize = bi.preview.xsize;
            info->preview_ysize = bi.preview.ysize;
            channels = bi.num_color_channels == 1 ? 1 : 3;
        } else if (st == JXL_DEC_NEED_PREVIEW_OUT_BUFFER) {
            JxlPixelFormat fmt = {channels, JXL_TYPE_UINT8, JXL_NATIVE_ENDIAN, 0};
            size_t n = 0;
            if (JxlDecoderPreviewOutBufferSize(dec, &fmt, &n) != JXL_DEC_SUCCESS) goto done;
            preview = (uint8_t *)malloc(n ? n : 1);
            if (!preview) goto done;
            if (JxlDecoderSetPreviewOutBuffer(dec, &fmt, preview, n) != JXL_DEC_SUCCESS) goto done;
        } else if (st == JXL_DEC_PREVIEW_IMAGE) {
            info->preview_decoded = 1;
        } else if (st == JXL_DEC_FRAME) {
            JxlFrameHeader fh;
            if (JxlDecoderGetFrameHeader(dec, &fh) != JXL_DEC_SUCCESS) goto done;
            if (info->frames < cap) {
                wsi_jxl_frame *f = &out[info->frames];
                f->xsize = fh.layer_info.xsize;
                f->ysize = fh.layer_info.ysize;
                f->x0 = fh.layer_info.crop_x0;
                f->y0 = fh.layer_info.crop_y0;
                f->have_crop = fh.layer_info.have_crop ? 1 : 0;
                f->is_last = fh.is_last ? 1 : 0;
                f->name_length = fh.name_length;
                f->duration = fh.duration;
            }
            info->frames++;
        } else if (st == JXL_DEC_SUCCESS) {
            rc = 0;
            goto done;
        } else if (st == JXL_DEC_ERROR || st == JXL_DEC_NEED_MORE_INPUT) {
            goto done;
        }
    }
done:
    free(preview);
    JxlDecoderDestroy(dec);
    return rc;
}

typedef struct {
    int32_t embedded; // the codestream embeds an ICC profile
    int32_t given;    // and libjxl hands it out
    int threw;        // what wsi_jxl_process_input caught
} wsi_jxl_icc_info;

// wsi_jxl_icc_profile reads src's headers up to the color encoding and,
// when the codestream embeds an ICC profile, copies libjxl's decoded
// profile (JxlDecoderGetColorAsICCProfile, the original's) into a buffer
// it allocates, *out, which the caller frees. libjxl reports no encoded
// profile exactly when the codestream embeds one, and hands out none for a
// profile of an unknown or XYB color space. Returns 0 when it read the
// headers, -1 on an error.
static int wsi_jxl_icc_profile(const uint8_t *src, size_t len,
                               uint8_t **out, size_t *out_len,
                               wsi_jxl_icc_info *info) {
    memset(info, 0, sizeof *info);
    *out = NULL;
    *out_len = 0;
    JxlDecoder *dec = JxlDecoderCreate(NULL);
    if (!dec) return -1;
    int rc = -1;
    if (JxlDecoderSubscribeEvents(dec, JXL_DEC_COLOR_ENCODING) != JXL_DEC_SUCCESS) goto done;
    if (JxlDecoderSetInput(dec, src, len) != JXL_DEC_SUCCESS) goto done;
    JxlDecoderCloseInput(dec);
    for (;;) {
        JxlDecoderStatus st = wsi_jxl_process_input(dec, &info->threw);
        if (st == JXL_DEC_COLOR_ENCODING) break;
        if (st == JXL_DEC_SUCCESS || st == JXL_DEC_ERROR || st == JXL_DEC_NEED_MORE_INPUT) goto done;
    }
    info->embedded = JxlDecoderGetColorAsEncodedProfile(dec, JXL_COLOR_PROFILE_TARGET_ORIGINAL, NULL) != JXL_DEC_SUCCESS;
    size_t n = 0;
    if (info->embedded && JxlDecoderGetICCProfileSize(dec, JXL_COLOR_PROFILE_TARGET_ORIGINAL, &n) == JXL_DEC_SUCCESS) {
        *out = (uint8_t *)malloc(n ? n : 1);
        if (!*out) goto done;
        if (JxlDecoderGetColorAsICCProfile(dec, JXL_COLOR_PROFILE_TARGET_ORIGINAL, *out, n) != JXL_DEC_SUCCESS) {
            free(*out);
            *out = NULL;
            goto done;
        }
        *out_len = n;
        info->given = 1;
    }
    rc = 0;
done:
    JxlDecoderDestroy(dec);
    return rc;
}
*/
import "C"

import (
	"errors"
	"runtime"
	"unsafe"
)

// libjxlFrame is what libjxl reports for a frame (JxlFrameHeader) with
// coalescing off, in the stored orientation: the frame's own size, in
// image pixels, and its crop.
type libjxlFrame struct {
	XSize, YSize         uint32
	X0, Y0               int32
	Cropped, IsLast      bool
	NameLength, Duration uint32 // the name's length in bytes; the duration in ticks
}

// libjxlFrameList is what libjxl's decoder reports of a codestream.
type libjxlFrameList struct {
	XSize, YSize   uint32 // the basic info's image size
	ExtraChannels  uint32 // and its extra channels
	Preview        bool   // the basic info declares a preview
	PreviewDecoded bool   // and libjxl decoded it
	PreviewX       uint32
	PreviewY       uint32
	// Frames are the frames libjxl reports with coalescing off, up to
	// maxLibjxlFrames; Events counts them all. libjxl reports regular
	// frames, and skip-progressive frames that are last or have a duration
	// (decode.cc, is_last_of_still), not LF, reference-only or preview
	// frames.
	Frames []libjxlFrame
	Events int
}

// maxLibjxlFrames is how many frames libjxlFrames keeps.
const maxLibjxlFrames = 4096

// libjxlFrames lists src's frames as libjxl's decoder sees them (#161):
// the walk in internal/codestream must find the same. It decodes only the
// preview, if any, and allocates through libjxl's default allocator. Tests
// use it; nothing else does.
func libjxlFrames(src []byte) (libjxlFrameList, error) {
	var l libjxlFrameList
	if len(src) == 0 {
		return l, errors.New("decoder/jpegxl: empty input")
	}
	out := make([]C.wsi_jxl_frame, maxLibjxlFrames)
	var info C.wsi_jxl_frames_info
	rc := C.wsi_jxl_list_frames((*C.uint8_t)(unsafe.Pointer(&src[0])), C.size_t(len(src)),
		&out[0], C.size_t(len(out)), &info)
	runtime.KeepAlive(src)
	l.XSize, l.YSize, l.ExtraChannels = uint32(info.xsize), uint32(info.ysize), uint32(info.extra)
	l.Preview, l.PreviewDecoded = info.have_preview != 0, info.preview_decoded != 0
	l.PreviewX, l.PreviewY = uint32(info.preview_xsize), uint32(info.preview_ysize)
	l.Events = int(info.frames)
	for _, f := range out[:min(l.Events, len(out))] {
		l.Frames = append(l.Frames, libjxlFrame{
			XSize: uint32(f.xsize), YSize: uint32(f.ysize),
			X0: int32(f.x0), Y0: int32(f.y0),
			Cropped: f.have_crop != 0, IsLast: f.is_last != 0,
			NameLength: uint32(f.name_length), Duration: uint32(f.duration),
		})
	}
	if info.threw != C.WSI_JXL_THREW_NONE {
		return l, errors.New("decoder/jpegxl: libjxl threw a C++ exception while listing frames")
	}
	if rc != 0 {
		return l, errors.New("decoder/jpegxl: libjxl refused the codestream while listing frames")
	}
	return l, nil
}

// libjxlICC returns the ICC profile libjxl's decoder reads from src
// (#161): embedded reports that the codestream embeds one, and icc is
// libjxl's copy of it, the original profile (JxlDecoderGetColorAsICCProfile),
// or nil where libjxl hands out none: for a profile of an unknown or XYB
// color space. The ICC profile oracle compares it with what the walk in
// internal/codestream decodes. It allocates through libjxl's default
// allocator. Tests use it; nothing else does.
func libjxlICC(src []byte) (icc []byte, embedded bool, err error) {
	if len(src) == 0 {
		return nil, false, errors.New("decoder/jpegxl: empty input")
	}
	var out *C.uint8_t
	var n C.size_t
	var info C.wsi_jxl_icc_info
	rc := C.wsi_jxl_icc_profile((*C.uint8_t)(unsafe.Pointer(&src[0])), C.size_t(len(src)), &out, &n, &info)
	runtime.KeepAlive(src)
	if out != nil {
		icc = C.GoBytes(unsafe.Pointer(out), C.int(n))
		C.free(unsafe.Pointer(out))
	}
	if info.threw != C.WSI_JXL_THREW_NONE {
		return nil, false, errors.New("decoder/jpegxl: libjxl threw a C++ exception while reading the ICC profile")
	}
	if rc != 0 {
		return nil, false, errors.New("decoder/jpegxl: libjxl refused the codestream's headers")
	}
	return icc, info.embedded != 0, nil
}
