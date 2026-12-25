//go:build ignore

// mkvectors writes the JPEG XL files in this directory with libjxl's
// encoder (see README.md). From the repository root:
//
//	go run ./decoder/jpegxl/testdata/budget/mkvectors.go decoder/jpegxl/testdata/budget
package main

/*
#cgo pkg-config: libjxl
#include <stdlib.h>
#include <string.h>
#include <jxl/encode.h>

// enc writes a cw × ch image whose only frame is a lw × lh layer at (0, 0)
// (cropped when it differs from the image), with nc color channels (1 or
// 3) and nec 8-bit extra channels (the first one alpha), all samples
// constant, at Level 10. distance 0 is lossless; otherwise lossy modular
// (XYB) at that distance.
static int enc(uint32_t cw, uint32_t ch, uint32_t lw, uint32_t lh, uint32_t nc, uint32_t nec,
               float distance, int effort, int orientation, uint8_t **out, size_t *outsz) {
  *out = NULL; *outsz = 0;
  JxlEncoder *e = JxlEncoderCreate(NULL);
  if (!e) return -1;
  int rc = -2;
  uint8_t *pix = NULL, *ec = NULL, *o = NULL;
  if (JxlEncoderSetCodestreamLevel(e, 10) != JXL_ENC_SUCCESS) goto done;
  JxlBasicInfo bi;
  JxlEncoderInitBasicInfo(&bi);
  bi.xsize = cw; bi.ysize = ch;
  bi.bits_per_sample = 8;
  bi.num_color_channels = nc;
  bi.num_extra_channels = nec;
  bi.alpha_bits = nec > 0 ? 8 : 0;
  bi.uses_original_profile = distance == 0 ? JXL_TRUE : JXL_FALSE;
  bi.orientation = (JxlOrientation)orientation;
  if (JxlEncoderSetBasicInfo(e, &bi) != JXL_ENC_SUCCESS) goto done;
  JxlColorEncoding ce;
  JxlColorEncodingSetToSRGB(&ce, nc == 1 ? JXL_TRUE : JXL_FALSE);
  if (JxlEncoderSetColorEncoding(e, &ce) != JXL_ENC_SUCCESS) goto done;
  for (uint32_t i = 0; i < nec; i++) {
    JxlExtraChannelInfo info;
    JxlEncoderInitExtraChannelInfo(i == 0 ? JXL_CHANNEL_ALPHA : JXL_CHANNEL_OPTIONAL, &info);
    info.bits_per_sample = 8;
    if (JxlEncoderSetExtraChannelInfo(e, i, &info) != JXL_ENC_SUCCESS) goto done;
  }
  JxlEncoderFrameSettings *fs = JxlEncoderFrameSettingsCreate(e, NULL);
  if (distance == 0) {
    if (JxlEncoderSetFrameLossless(fs, JXL_TRUE) != JXL_ENC_SUCCESS) goto done;
  } else {
    if (JxlEncoderSetFrameDistance(fs, distance) != JXL_ENC_SUCCESS) goto done;
    JxlEncoderFrameSettingsSetOption(fs, JXL_ENC_FRAME_SETTING_MODULAR, 1);
  }
  JxlEncoderFrameSettingsSetOption(fs, JXL_ENC_FRAME_SETTING_EFFORT, effort);
  if (lw != cw || lh != ch) {
    JxlFrameHeader fh;
    JxlEncoderInitFrameHeader(&fh);
    fh.layer_info.have_crop = JXL_TRUE;
    fh.layer_info.crop_x0 = 0; fh.layer_info.crop_y0 = 0;
    fh.layer_info.xsize = lw; fh.layer_info.ysize = lh;
    if (JxlEncoderSetFrameHeader(fs, &fh) != JXL_ENC_SUCCESS) goto done;
  }
  size_t n = (size_t)lw * lh;
  JxlPixelFormat pf = {nc, JXL_TYPE_UINT8, JXL_NATIVE_ENDIAN, 0};
  pix = malloc(n * nc);
  ec = malloc(n);
  if (!pix || !ec) goto done;
  memset(pix, 100, n * nc);
  memset(ec, 255, n);
  if (JxlEncoderAddImageFrame(fs, &pf, pix, n * nc) != JXL_ENC_SUCCESS) goto done;
  JxlPixelFormat epf = {1, JXL_TYPE_UINT8, JXL_NATIVE_ENDIAN, 0};
  for (uint32_t i = 0; i < nec; i++) {
    if (JxlEncoderSetExtraChannelBuffer(fs, &epf, ec, n, i) != JXL_ENC_SUCCESS) goto done;
  }
  JxlEncoderCloseInput(e);
  size_t cap = 1 << 16, used = 0;
  o = malloc(cap);
  if (!o) goto done;
  for (;;) {
    uint8_t *next = o + used;
    size_t avail = cap - used;
    JxlEncoderStatus st = JxlEncoderProcessOutput(e, &next, &avail);
    used = next - o;
    if (st == JXL_ENC_NEED_MORE_OUTPUT) {
      cap *= 2;
      uint8_t *g = realloc(o, cap);
      if (!g) goto done;
      o = g;
      continue;
    }
    if (st != JXL_ENC_SUCCESS) goto done;
    break;
  }
  *out = o; *outsz = used; o = NULL;
  rc = 0;
done:
  free(pix); free(ec); free(o);
  JxlEncoderDestroy(e);
  return rc;
}
*/
import "C"

import (
	"fmt"
	"os"
	"path/filepath"
	"unsafe"
)

func main() {
	dir := os.Args[1]
	for _, v := range []struct {
		name                    string
		cw, ch, lw, lh, nc, nec uint32
		distance                float32
		effort, orientation     int
	}{
		{"ec4.jxl", 64, 40, 64, 40, 3, 4, 0, 7, 1},
		{"ec5.jxl", 64, 40, 64, 40, 3, 5, 0, 7, 1},
		{"rotate90-64x40.jxl", 64, 40, 64, 40, 3, 0, 0, 7, 6},
		{"layer4096.jxl", 8, 8, 4096, 4096, 3, 0, 0, 7, 1},
		{"layer2048-ec4.jxl", 8, 8, 2048, 2048, 3, 4, 0, 7, 1},
		{"gray-lossy-64x40.jxl", 64, 40, 64, 40, 1, 0, 1, 7, 1},
	} {
		var out *C.uint8_t
		var n C.size_t
		if rc := C.enc(C.uint32_t(v.cw), C.uint32_t(v.ch), C.uint32_t(v.lw), C.uint32_t(v.lh), C.uint32_t(v.nc), C.uint32_t(v.nec),
			C.float(v.distance), C.int(v.effort), C.int(v.orientation), &out, &n); rc != 0 {
			fmt.Fprintf(os.Stderr, "%s: encode failed (%d)\n", v.name, rc)
			os.Exit(1)
		}
		b := C.GoBytes(unsafe.Pointer(out), C.int(n))
		C.free(unsafe.Pointer(out))
		if err := os.WriteFile(filepath.Join(dir, v.name), b, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("%s: %d bytes\n", v.name, len(b))
	}
}
