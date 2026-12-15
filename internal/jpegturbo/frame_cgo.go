//go:build cgo && !nocgo

package jpegturbo

/*
#cgo pkg-config: libjpeg
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <setjmp.h>
#include <jpeglib.h>

// Error manager: errors longjmp back; warnings (corrupt data) are recorded,
// never printed. tjTransform fails a transform that warned, so a frame or
// crop that warns is reported as an error and the caller falls back to Crop,
// which then fails the same way.
typedef struct {
	struct jpeg_error_mgr pub;
	jmp_buf jb;
	int warned;
	char msg[JMSG_LENGTH_MAX];
} wr_jerr;

static void wr_jerr_exit(j_common_ptr c) {
	wr_jerr *e = (wr_jerr *)c->err;
	(*c->err->format_message)(c, e->msg);
	longjmp(e->jb, 1);
}

static void wr_jerr_emit(j_common_ptr c, int level) {
	wr_jerr *e = (wr_jerr *)c->err;
	if (level < 0 && !e->warned) {
		e->warned = 1;
		(*c->err->format_message)(c, e->msg);
	}
}

// The libjpeg API differs by JPEG_LIB_VERSION: 62 (vcpkg's default) or 80
// (libjpeg-turbo built WITH_JPEG8, as Ubuntu and Homebrew ship it). The crop
// follows transupp.c's branch for whichever version it is compiled against.
#if JPEG_LIB_VERSION >= 70
#define WR_MIN_DCT_H(d) ((d)->min_DCT_h_scaled_size)
#define WR_MIN_DCT_V(d) ((d)->min_DCT_v_scaled_size)
#else
#define WR_MIN_DCT_H(d) ((d)->min_DCT_scaled_size)
#define WR_MIN_DCT_V(d) ((d)->min_DCT_scaled_size)
#endif

static void wr_jerr_init(wr_jerr *e) {
	jpeg_std_error(&e->pub);
	e->pub.error_exit = wr_jerr_exit;
	e->pub.emit_message = wr_jerr_emit;
	e->warned = 0;
	e->msg[0] = '\0';
}

// wr_frame is a JPEG decoded to DCT coefficients. After wr_frame_open
// returns, it is only read: rows[] holds a pointer to every block row
// (collected once, so crops never call the memory manager of d), and
// jpeg_copy_critical_parameters and the saved marker list only read d.
// Concurrent wr_frame_crop calls on one frame are therefore safe.
typedef struct {
	struct jpeg_decompress_struct d;
	wr_jerr err;
	int created;
	int width, height;   // image size
	int mcu_w, mcu_h;    // iMCU size in pixels
	int nrows[MAX_COMPONENTS];
	JBLOCKROW *rows[MAX_COMPONENTS];
	unsigned long long coef_bytes;
} wr_frame;

static void wr_frame_free(wr_frame *f) {
	if (f == NULL) return;
	for (int ci = 0; ci < MAX_COMPONENTS; ci++) free(f->rows[ci]);
	if (f->created) jpeg_destroy_decompress(&f->d);
	free(f);
}

// wr_frame_open decodes src to coefficients, saving markers the way
// tjTransform does (jcopy_markers_setup with JCOPYOPT_ALL: COM and every
// APPn). src is read only during this call: libjpeg has consumed it by the
// time jpeg_read_coefficients returns, and the source manager's pointer
// into it is cleared before returning, so no pointer to src is kept.
// Returns NULL with msg set on failure, including when libjpeg warned or
// the first marker is an Exif APP1 (tjTransform rewrites Exif dimensions in
// the copy; not mirrored here).
static wr_frame *wr_frame_open(const unsigned char *src, unsigned long n,
                               char *msg, int cap) {
	wr_frame *f = (wr_frame *)calloc(1, sizeof(wr_frame));
	if (f == NULL) {
		snprintf(msg, cap, "out of memory");
		return NULL;
	}
	wr_jerr_init(&f->err);
	f->d.err = &f->err.pub;
	if (setjmp(f->err.jb)) {
		snprintf(msg, cap, "%s", f->err.msg);
		wr_frame_free(f);
		return NULL;
	}
	jpeg_create_decompress(&f->d);
	f->created = 1;
	jpeg_mem_src(&f->d, src, n);
	jpeg_save_markers(&f->d, JPEG_COM, 0xFFFF);
	for (int m = 0; m < 16; m++) jpeg_save_markers(&f->d, JPEG_APP0 + m, 0xFFFF);
	jpeg_read_header(&f->d, TRUE);
	jpeg_saved_marker_ptr m0 = f->d.marker_list;
	if (m0 != NULL && m0->marker == JPEG_APP0 + 1 && m0->data_length >= 6 &&
	    memcmp(m0->data, "Exif\0\0", 6) == 0) {
		snprintf(msg, cap, "Exif APP1 marker: not supported");
		wr_frame_free(f);
		return NULL;
	}
#if JPEG_LIB_VERSION >= 80
	jpeg_core_output_dimensions(&f->d);  // as jtransform_request_workspace
#endif
	jvirt_barray_ptr *coefs = jpeg_read_coefficients(&f->d);
	if (f->err.warned) {
		snprintf(msg, cap, "%s", f->err.msg);
		wr_frame_free(f);
		return NULL;
	}
	f->width = (int)f->d.image_width;
	f->height = (int)f->d.image_height;
	if (f->d.num_components == 1) {
		f->mcu_w = WR_MIN_DCT_H(&f->d);
		f->mcu_h = WR_MIN_DCT_V(&f->d);
	} else {
		f->mcu_w = f->d.max_h_samp_factor * WR_MIN_DCT_H(&f->d);
		f->mcu_h = f->d.max_v_samp_factor * WR_MIN_DCT_V(&f->d);
	}
	for (int ci = 0; ci < f->d.num_components; ci++) {
		jpeg_component_info *cp = f->d.comp_info + ci;
		int v = cp->v_samp_factor;
		int h = (int)((cp->height_in_blocks + v - 1) / v) * v;  // whole iMCU rows
		f->rows[ci] = (JBLOCKROW *)malloc(sizeof(JBLOCKROW) * (size_t)h);
		if (f->rows[ci] == NULL) {
			snprintf(msg, cap, "out of memory");
			wr_frame_free(f);
			return NULL;
		}
		f->nrows[ci] = h;
		for (int by = 0; by < h; by += v) {
			JBLOCKARRAY a = (*f->d.mem->access_virt_barray)(
				(j_common_ptr)&f->d, coefs[ci], (JDIMENSION)by, (JDIMENSION)v, FALSE);
			for (int k = 0; k < v; k++) f->rows[ci][by + k] = a[k];
		}
		f->coef_bytes += (unsigned long long)h * cp->width_in_blocks * sizeof(JBLOCK);
	}
	f->d.src->next_input_byte = NULL;
	f->d.src->bytes_in_buffer = 0;
	return f;
}

// wr_frame_crop writes the region (x, y, w, h) of f as a JPEG, mirroring
// tj3Transform with TJXOP_NONE and TJXOPT_CROP | TJXOPT_PERFECT
// (libjpeg-turbo turbojpeg.c, transupp.c): copy the critical parameters, set
// the image size, write the coefficients and the saved markers (minus a
// duplicate JFIF or Adobe marker), then copy the region's blocks (do_crop).
// The caller has checked that the region is iMCU-aligned and inside the
// image. *out is allocated with malloc; the caller frees it even on error.
static int wr_frame_crop(wr_frame *f, int x, int y, int w, int h,
                         unsigned char **out, unsigned long *outsz,
                         char *msg, int cap) {
	struct jpeg_decompress_struct *d = &f->d;
	struct jpeg_compress_struct c;
	wr_jerr err;
	volatile int created = 0;
	wr_jerr_init(&err);
	c.err = &err.pub;
	*out = NULL;
	*outsz = 0;
	if (setjmp(err.jb)) {
		snprintf(msg, cap, "%s", err.msg);
		if (created) jpeg_destroy_compress(&c);
		return -1;
	}
	jpeg_create_compress(&c);
	created = 1;
	jpeg_mem_dest(&c, out, outsz);
	jpeg_copy_critical_parameters(d, &c);
	if (d->num_components == 1) {
		c.comp_info[0].h_samp_factor = 1;
		c.comp_info[0].v_samp_factor = 1;
	}
	// jtransform_adjust_parameters: the 8 API sizes the output through
	// jpeg_width/jpeg_height (image_width/height keep the source's); the 6.2
	// API through image_width/height.
#if JPEG_LIB_VERSION >= 80
	c.jpeg_width = (JDIMENSION)w;
	c.jpeg_height = (JDIMENSION)h;
#else
	c.image_width = (JDIMENSION)w;
	c.image_height = (JDIMENSION)h;
#endif
	c.restart_interval = 0;          // tj3Transform's defaults
	c.restart_in_rows = 0;
	JDIMENSION wi = (JDIMENSION)((w + f->mcu_w - 1) / f->mcu_w);
	JDIMENSION hi = (JDIMENSION)((h + f->mcu_h - 1) / f->mcu_h);
	jvirt_barray_ptr dst[MAX_COMPONENTS];
	for (int ci = 0; ci < d->num_components; ci++) {
		int hs = d->num_components == 1 ? 1 : d->comp_info[ci].h_samp_factor;
		int vs = d->num_components == 1 ? 1 : d->comp_info[ci].v_samp_factor;
		dst[ci] = (*c.mem->request_virt_barray)((j_common_ptr)&c, JPOOL_IMAGE, FALSE,
			wi * (JDIMENSION)hs, hi * (JDIMENSION)vs, (JDIMENSION)vs);
	}
	jpeg_write_coefficients(&c, dst);
	for (jpeg_saved_marker_ptr m = d->marker_list; m != NULL; m = m->next) {
		if (c.write_JFIF_header && m->marker == JPEG_APP0 &&
		    m->data_length >= 5 && memcmp(m->data, "JFIF", 5) == 0)
			continue;
		if (c.write_Adobe_marker && m->marker == JPEG_APP0 + 14 &&
		    m->data_length >= 5 && memcmp(m->data, "Adobe", 5) == 0)
			continue;
		jpeg_write_marker(&c, m->marker, m->data, m->data_length);
	}
	for (int ci = 0; ci < c.num_components; ci++) {
		jpeg_component_info *cp = c.comp_info + ci;
		JDIMENSION xb = (JDIMENSION)(x / f->mcu_w) * (JDIMENSION)cp->h_samp_factor;
		JDIMENSION yb = (JDIMENSION)(y / f->mcu_h) * (JDIMENSION)cp->v_samp_factor;
		for (JDIMENSION by = 0; by < cp->height_in_blocks; by += cp->v_samp_factor) {
			JBLOCKARRAY db = (*c.mem->access_virt_barray)((j_common_ptr)&c, dst[ci], by,
				(JDIMENSION)cp->v_samp_factor, TRUE);
			for (int oy = 0; oy < cp->v_samp_factor; oy++) {
				JDIMENSION sy = by + yb + (JDIMENSION)oy;
				if ((int)sy >= f->nrows[ci]) break;
				memcpy(db[oy], f->rows[ci][sy] + xb, cp->width_in_blocks * sizeof(JBLOCK));
			}
		}
	}
	jpeg_finish_compress(&c);
	int warned = err.warned;
	jpeg_destroy_compress(&c);
	if (warned) {
		snprintf(msg, cap, "%s", err.msg);
		return -1;
	}
	return 0;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"unsafe"
)

// ErrFrameRegion is returned by Frame.Crop for a region it does not
// handle: not aligned to the JPEG's iMCU grid, empty, or not wholly inside
// the image. Callers fall back to Crop or CropWithBackground for those.
var ErrFrameRegion = errors.New("jpegturbo: region not supported by Frame.Crop")

// Frame is a JPEG decoded once to its DCT coefficients. Crop cuts regions
// out of it losslessly, with output byte-identical to Crop on the same
// source and region (tjTransform), but without decoding the source again
// for each region. Crop is safe for concurrent use; Close must not run
// concurrently with Crop.
type Frame struct {
	p          *C.wr_frame
	w, h       int
	mcuW, mcuH int
	bytes      int64
}

// OpenFrame decodes src to DCT coefficients. It fails (and callers should
// use Crop instead) when libjpeg reports any warning, such as truncated
// data, or when the first marker is an Exif APP1, whose dimensions
// tjTransform rewrites and Frame does not.
func OpenFrame(src []byte) (*Frame, error) {
	if len(src) == 0 {
		return nil, fmt.Errorf("jpegturbo: empty source")
	}
	const errBufLen = 256
	errBuf := make([]byte, errBufLen)
	errPtr := (*C.char)(unsafe.Pointer(&errBuf[0]))
	// src is read only during the call; wr_frame_open keeps no pointer to it.
	p := C.wr_frame_open((*C.uchar)(unsafe.Pointer(&src[0])), C.ulong(len(src)), errPtr, C.int(errBufLen))
	if p == nil {
		return nil, fmt.Errorf("jpegturbo: open frame: %s", C.GoString(errPtr))
	}
	return &Frame{
		p:     p,
		w:     int(p.width),
		h:     int(p.height),
		mcuW:  int(p.mcu_w),
		mcuH:  int(p.mcu_h),
		bytes: int64(p.coef_bytes),
	}, nil
}

// Bytes is the memory the decoded coefficients occupy.
func (f *Frame) Bytes() int64 { return f.bytes }

// Crop returns the region r as a JPEG, byte-identical to Crop(src, r).
// It returns ErrFrameRegion for a region it does not handle (see
// ErrFrameRegion).
func (f *Frame) Crop(r Region) ([]byte, error) {
	if f.p == nil {
		return nil, fmt.Errorf("jpegturbo: frame is closed")
	}
	if r.Width <= 0 || r.Height <= 0 || r.X < 0 || r.Y < 0 ||
		r.X%f.mcuW != 0 || r.Y%f.mcuH != 0 ||
		r.X+r.Width > f.w || r.Y+r.Height > f.h {
		return nil, ErrFrameRegion
	}
	var dst *C.uchar
	var dstSize C.ulong
	const errBufLen = 256
	errBuf := make([]byte, errBufLen)
	errPtr := (*C.char)(unsafe.Pointer(&errBuf[0]))
	rc := C.wr_frame_crop(f.p, C.int(r.X), C.int(r.Y), C.int(r.Width), C.int(r.Height),
		&dst, &dstSize, errPtr, C.int(errBufLen))
	if dst != nil {
		defer C.free(unsafe.Pointer(dst))
	}
	if rc != 0 {
		return nil, fmt.Errorf("jpegturbo: frame crop: %s", C.GoString(errPtr))
	}
	return C.GoBytes(unsafe.Pointer(dst), C.int(dstSize)), nil
}

// Close frees the coefficients. It must not run concurrently with Crop.
func (f *Frame) Close() {
	if f.p != nil {
		C.wr_frame_free(f.p)
		f.p = nil
	}
}
