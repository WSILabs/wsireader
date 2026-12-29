//go:build ignore

// mkvectors writes the JPEG XL files in this directory (#181) with libjxl's
// encoder, the JPEGs it recompresses with libjpeg-turbo, and the ICC
// profiles with lcms2 (see README.md). From the repository root:
//
//	go run ./decoder/jpegxl/testdata/color/mkvectors.go decoder/jpegxl/testdata/color
package main

/*
#cgo pkg-config: libjxl libturbojpeg lcms2
#include <stdlib.h>
#include <string.h>
#include <jxl/encode.h>
#include <turbojpeg.h>
#include <lcms2.h>

typedef struct {
  uint32_t w, h;
  int gray, bits;
  float distance;  // 0 is lossless
  int xyb;         // lossy only: XYB, else uses_original_profile
  int modular;     // JXL_ENC_FRAME_SETTING_MODULAR, -1 for the default
  int frames;      // animation frames, when more than 1
  int layers;      // 2: a second frame, cropped, blended and named; 3: replacing
  int alpha, spot, black;
  int icc;           // an ICC_* profile; ICC_NONE for an enumerated color encoding
  int progressive_dc, progressive_ac, group_order, resampling, group_size;
  int intrinsic;
  float intensity;
  int custom_color;  // custom white point and primaries, a gamma, perceptual intent
  int timecodes;     // animation timecodes
  int gaborish, epf;  // frame settings, -1 for the default
} spec;

enum { ICC_NONE = 0, ICC_RGB = 1, ICC_LAB = 2, ICC_XYZ = 3 };

// icc makes an ICC profile with lcms2. ICC_RGB is sRGB's primaries with a
// tabulated tone curve, which libjxl can't name as an enumerated color
// encoding, so it keeps the profile. ICC_LAB (a version 4 Lab profile) and
// ICC_XYZ have data color spaces JPEG XL has no name for: libjxl's encoder
// records the color space as unknown. lcms2 writes the current date
// (header bytes 24–35); a fixed one keeps the files reproducible:
// 2026-12-28 00:00:00.
static int icc(int kind, void **out, cmsUInt32Number *n) {
  cmsHPROFILE p = NULL;
  if (kind == ICC_RGB) {
    cmsCIExyY d65 = {0.3127, 0.3290, 1.0};
    cmsCIExyYTRIPLE prim = {{0.64, 0.33, 1.0}, {0.30, 0.60, 1.0}, {0.15, 0.06, 1.0}};
    cmsUInt16Number tab[16];
    for (int i = 0; i < 16; i++) tab[i] = (cmsUInt16Number)((uint32_t)i * i * 65535 / 225);
    cmsToneCurve *tc = cmsBuildTabulatedToneCurve16(NULL, 16, tab);
    cmsToneCurve *curves[3] = {tc, tc, tc};
    p = cmsCreateRGBProfile(&d65, &prim, curves);
    cmsFreeToneCurve(tc);
  } else if (kind == ICC_LAB) {
    p = cmsCreateLab4Profile(NULL);
  } else if (kind == ICC_XYZ) {
    p = cmsCreateXYZProfile();
  }
  if (!p) return -1;
  *n = 0;
  cmsSaveProfileToMem(p, NULL, n);
  *out = malloc(*n);
  cmsSaveProfileToMem(p, *out, n);
  cmsCloseProfile(p);
  static const uint8_t date[12] = {0x07, 0xEA, 0, 12, 0, 28, 0, 0, 0, 0, 0, 0};
  memcpy((uint8_t *)*out + 24, date, sizeof date);
  return 0;
}

static void fill(uint8_t *p, uint32_t w, uint32_t h, int nc, int bits, int seed) {
  for (uint32_t y = 0; y < h; y++)
    for (uint32_t x = 0; x < w; x++)
      for (int c = 0; c < nc; c++) {
        uint32_t v = x * 180 / w + y * 60 / h + (uint32_t)c * 5 + (uint32_t)seed * 4;  // smooth, at most 255
        size_t i = ((size_t)y * w + x) * nc + c;
        if (bits == 16) ((uint16_t *)p)[i] = (uint16_t)(v * 257);
        else p[i] = (uint8_t)v;
      }
}

static int drain(JxlEncoder *e, uint8_t **out, size_t *outsz) {
  size_t cap = 1 << 16, used = 0;
  uint8_t *o = malloc(cap);
  for (;;) {
    uint8_t *next = o + used;
    size_t avail = cap - used;
    JxlEncoderStatus st = JxlEncoderProcessOutput(e, &next, &avail);
    used = next - o;
    if (st == JXL_ENC_SUCCESS) break;
    if (st != JXL_ENC_NEED_MORE_OUTPUT) { free(o); return -3; }
    cap *= 2;
    o = realloc(o, cap);
  }
  *out = o; *outsz = used;
  return 0;
}

static int addframe(JxlEncoderFrameSettings *fs, const spec *s, uint32_t w, uint32_t h, int seed) {
  int nc = (s->gray ? 1 : 3) + (s->alpha ? 1 : 0);
  size_t bps = s->bits == 16 ? 2 : 1;
  size_t n = (size_t)w * h * nc * bps;
  uint8_t *pix = malloc(n);
  fill(pix, w, h, nc, s->bits, seed);
  JxlPixelFormat pf = {(uint32_t)nc, s->bits == 16 ? JXL_TYPE_UINT16 : JXL_TYPE_UINT8, JXL_NATIVE_ENDIAN, 0};
  int rc = JxlEncoderAddImageFrame(fs, &pf, pix, n) == JXL_ENC_SUCCESS ? 0 : -10;
  free(pix);
  // Extra channels besides alpha get their own buffers.
  uint32_t first = s->alpha ? 1 : 0, count = (s->spot ? 2 : 0) + (s->black ? 1 : 0);
  for (uint32_t i = 0; rc == 0 && i < count; i++) {
    size_t m = (size_t)w * h * bps;
    uint8_t *ec = malloc(m);
    fill(ec, w, h, 1, s->bits, seed + 3 + (int)i);
    JxlPixelFormat ef = {1, s->bits == 16 ? JXL_TYPE_UINT16 : JXL_TYPE_UINT8, JXL_NATIVE_ENDIAN, 0};
    if (JxlEncoderSetExtraChannelBuffer(fs, &ef, ec, m, first + i) != JXL_ENC_SUCCESS) rc = -11;
    free(ec);
  }
  return rc;
}

static int enc(const spec *s, uint8_t **out, size_t *outsz) {
  *out = NULL; *outsz = 0;
  JxlEncoder *e = JxlEncoderCreate(NULL);
  if (!e) return -1;
  int rc = -2;
  JxlBasicInfo bi;
  JxlEncoderInitBasicInfo(&bi);
  bi.xsize = s->w; bi.ysize = s->h;
  bi.bits_per_sample = s->bits;
  bi.num_color_channels = s->gray ? 1 : 3;
  bi.num_extra_channels = (s->alpha ? 1 : 0) + (s->spot ? 2 : 0) + (s->black ? 1 : 0);
  bi.alpha_bits = s->alpha ? s->bits : 0;
  bi.uses_original_profile = (s->distance == 0 || !s->xyb) ? JXL_TRUE : JXL_FALSE;
  if (s->frames > 1) {
    bi.have_animation = JXL_TRUE;
    bi.animation.tps_numerator = 10; bi.animation.tps_denominator = 1;
    bi.animation.have_timecodes = s->timecodes ? JXL_TRUE : JXL_FALSE;
  }
  if (s->intrinsic) { bi.intrinsic_xsize = s->w * 2; bi.intrinsic_ysize = s->h * 2; }
  if (s->intensity > 0) bi.intensity_target = s->intensity;
  if (s->black || bi.num_extra_channels > 4) JxlEncoderSetCodestreamLevel(e, 10);
  if (JxlEncoderSetBasicInfo(e, &bi) != JXL_ENC_SUCCESS) goto done;
  uint32_t idx = 0;
  JxlExtraChannelInfo ei;
  if (s->alpha) {
    JxlEncoderInitExtraChannelInfo(JXL_CHANNEL_ALPHA, &ei);
    ei.bits_per_sample = s->bits;
    if (JxlEncoderSetExtraChannelInfo(e, idx++, &ei) != JXL_ENC_SUCCESS) goto done;
  }
  if (s->spot) {
    JxlEncoderInitExtraChannelInfo(JXL_CHANNEL_SPOT_COLOR, &ei);
    ei.bits_per_sample = s->bits;
    ei.spot_color[0] = 0.1f; ei.spot_color[1] = 0.5f; ei.spot_color[2] = 0.9f; ei.spot_color[3] = 1.0f;
    if (JxlEncoderSetExtraChannelInfo(e, idx, &ei) != JXL_ENC_SUCCESS) goto done;
    if (JxlEncoderSetExtraChannelName(e, idx++, "spot", 4) != JXL_ENC_SUCCESS) goto done;
    JxlEncoderInitExtraChannelInfo(JXL_CHANNEL_DEPTH, &ei);
    ei.bits_per_sample = s->bits;
    if (JxlEncoderSetExtraChannelInfo(e, idx, &ei) != JXL_ENC_SUCCESS) goto done;
    if (JxlEncoderSetExtraChannelName(e, idx++, "depth", 5) != JXL_ENC_SUCCESS) goto done;
  }
  if (s->black) {
    JxlEncoderInitExtraChannelInfo(JXL_CHANNEL_BLACK, &ei);
    ei.bits_per_sample = s->bits;
    if (JxlEncoderSetExtraChannelInfo(e, idx++, &ei) != JXL_ENC_SUCCESS) goto done;
  }
  if (s->icc != ICC_NONE) {
    void *p = NULL;
    cmsUInt32Number n = 0;
    if (icc(s->icc, &p, &n) != 0) goto done;
    JxlEncoderStatus st = JxlEncoderSetICCProfile(e, p, n);
    free(p);
    if (st != JXL_ENC_SUCCESS) goto done;
  } else {
    JxlColorEncoding ce;
    JxlColorEncodingSetToSRGB(&ce, s->gray ? JXL_TRUE : JXL_FALSE);
    if (s->custom_color) {
      ce.white_point = JXL_WHITE_POINT_CUSTOM;
      ce.white_point_xy[0] = 0.32; ce.white_point_xy[1] = 0.335;
      ce.primaries = JXL_PRIMARIES_CUSTOM;
      ce.primaries_red_xy[0] = 0.68; ce.primaries_red_xy[1] = 0.32;
      ce.primaries_green_xy[0] = 0.265; ce.primaries_green_xy[1] = 0.69;
      ce.primaries_blue_xy[0] = 0.15; ce.primaries_blue_xy[1] = 0.06;
      ce.transfer_function = JXL_TRANSFER_FUNCTION_GAMMA;
      ce.gamma = 1 / 2.2;
      ce.rendering_intent = JXL_RENDERING_INTENT_PERCEPTUAL;
    }
    if (JxlEncoderSetColorEncoding(e, &ce) != JXL_ENC_SUCCESS) goto done;
  }
  JxlEncoderFrameSettings *fs = JxlEncoderFrameSettingsCreate(e, NULL);
  if (s->distance == 0) {
    if (JxlEncoderSetFrameLossless(fs, JXL_TRUE) != JXL_ENC_SUCCESS) goto done;
  } else if (JxlEncoderSetFrameDistance(fs, s->distance) != JXL_ENC_SUCCESS) goto done;
  struct { int v; JxlEncoderFrameSettingId id; } opts[] = {
    {s->modular, JXL_ENC_FRAME_SETTING_MODULAR},
    {s->progressive_dc, JXL_ENC_FRAME_SETTING_PROGRESSIVE_DC},
    {s->progressive_ac, JXL_ENC_FRAME_SETTING_PROGRESSIVE_AC},
    {s->group_order, JXL_ENC_FRAME_SETTING_GROUP_ORDER},
    {s->resampling, JXL_ENC_FRAME_SETTING_RESAMPLING},
    {s->group_size, JXL_ENC_FRAME_SETTING_MODULAR_GROUP_SIZE},
    {s->gaborish, JXL_ENC_FRAME_SETTING_GABORISH},
    {s->epf, JXL_ENC_FRAME_SETTING_EPF},
  };
  for (size_t i = 0; i < sizeof opts / sizeof opts[0]; i++)
    if (opts[i].v >= 0 && JxlEncoderFrameSettingsSetOption(fs, opts[i].id, opts[i].v) != JXL_ENC_SUCCESS) goto done;
  JxlFrameHeader fh;
  if (s->frames > 1) {
    for (int i = 0; i < s->frames; i++) {
      JxlEncoderInitFrameHeader(&fh);
      fh.duration = 1;
      fh.timecode = 0x01020304u * (uint32_t)(i + 1);
      if (JxlEncoderSetFrameHeader(fs, &fh) != JXL_ENC_SUCCESS) goto done;
      if ((rc = addframe(fs, s, s->w, s->h, i)) != 0) goto done;
    }
  } else if (s->layers >= 2) {
    if ((rc = addframe(fs, s, s->w, s->h, 0)) != 0) goto done;
    JxlEncoderInitFrameHeader(&fh);
    fh.layer_info.have_crop = JXL_TRUE;
    fh.layer_info.crop_x0 = 10; fh.layer_info.crop_y0 = 12;
    fh.layer_info.xsize = 40; fh.layer_info.ysize = 30;
    fh.layer_info.blend_info.blendmode = s->layers == 3 ? JXL_BLEND_REPLACE : s->alpha ? JXL_BLEND_BLEND : JXL_BLEND_ADD;
    fh.layer_info.blend_info.source = 0;
    fh.layer_info.blend_info.alpha = 0;
    rc = -2;
    if (JxlEncoderSetFrameHeader(fs, &fh) != JXL_ENC_SUCCESS) goto done;
    if (JxlEncoderSetFrameName(fs, "top layer") != JXL_ENC_SUCCESS) goto done;
    if ((rc = addframe(fs, s, 40, 30, 1)) != 0) goto done;
  } else if ((rc = addframe(fs, s, s->w, s->h, 0)) != 0) goto done;
  JxlEncoderCloseInput(e);
  rc = drain(e, out, outsz);
done:
  JxlEncoderDestroy(e);
  return rc;
}

// jpeg compresses a w × h gradient at quality 90 with libjpeg-turbo:
// samp is a TJSAMP value (TJSAMP_GRAY for one channel), rgb writes the
// components as RGB (an Adobe marker with transform 0) instead of YCbCr.
static int jpeg(uint32_t w, uint32_t h, int samp, int rgb, uint8_t **out, size_t *outsz) {
  tjhandle t = tj3Init(TJINIT_COMPRESS);
  if (!t) return -1;
  int nc = samp == TJSAMP_GRAY ? 1 : 3;
  uint8_t *pix = malloc((size_t)w * h * nc);
  fill(pix, w, h, nc, 8, 0);
  tj3Set(t, TJPARAM_QUALITY, 90);
  tj3Set(t, TJPARAM_SUBSAMP, samp);
  if (rgb) tj3Set(t, TJPARAM_COLORSPACE, TJCS_RGB);
  unsigned char *buf = NULL;
  size_t n = 0;
  int rc = tj3Compress8(t, pix, (int)w, 0, (int)h, nc == 1 ? TJPF_GRAY : TJPF_RGB, &buf, &n);
  free(pix);
  if (rc == 0) {
    *out = malloc(n);
    memcpy(*out, buf, n);
    *outsz = n;
  }
  tj3Free(buf);
  tj3Destroy(t);
  return rc;
}

// recompress losslessly recompresses a JPEG, with its reconstruction data
// in a container when jbrd is set, LF smoothing off.
static int recompress(const uint8_t *jpg, size_t n, int jbrd, uint8_t **out, size_t *outsz) {
  *out = NULL; *outsz = 0;
  JxlEncoder *e = JxlEncoderCreate(NULL);
  if (!e) return -1;
  int rc = -2;
  if (JxlEncoderStoreJPEGMetadata(e, jbrd ? JXL_TRUE : JXL_FALSE) != JXL_ENC_SUCCESS) goto done;
  JxlEncoderFrameSettings *fs = JxlEncoderFrameSettingsCreate(e, NULL);
  if (JxlEncoderFrameSettingsSetOption(fs, JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS, 0) != JXL_ENC_SUCCESS) goto done;
  if (JxlEncoderAddJPEGFrame(fs, jpg, n) != JXL_ENC_SUCCESS) goto done;
  JxlEncoderCloseInput(e);
  rc = drain(e, out, outsz);
done:
  JxlEncoderDestroy(e);
  return rc;
}
*/
import "C"

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"
)

func write(dir, name string, out *C.uint8_t, n C.size_t) {
	b := C.GoBytes(unsafe.Pointer(out), C.int(n))
	C.free(unsafe.Pointer(out))
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%s: %d bytes\n", name, len(b))
}

func main() {
	dir := os.Args[1]
	base := func() C.spec {
		return C.spec{w: 300, h: 264, bits: 8, modular: -1, progressive_dc: -1, progressive_ac: -1,
			group_order: -1, resampling: -1, group_size: -1, gaborish: -1, epf: -1}
	}
	type vec struct {
		name string
		edit func(*C.spec)
	}
	for _, v := range []vec{
		{"xyb.jxl", func(s *C.spec) { s.distance, s.xyb = 1, 1 }},
		{"xyb-icc.jxl", func(s *C.spec) { s.distance, s.xyb, s.icc = 1, 1, C.ICC_RGB }},
		{"rgb-vardct.jxl", func(s *C.spec) { s.distance = 1 }},
		{"rgb-vardct-2100x24.jxl", func(s *C.spec) { s.distance, s.w, s.h = 1, 2100, 24 }},
		{"rgb-vardct-progressive-ac.jxl", func(s *C.spec) { s.distance, s.progressive_ac = 1, 1 }},
		{"rgb-vardct-progressive-dc.jxl", func(s *C.spec) { s.distance, s.progressive_dc = 1, 1 }},
		{"rgb-vardct-group-order.jxl", func(s *C.spec) { s.distance, s.group_order = 1, 1 }},
		{"rgb-vardct-resampling2.jxl", func(s *C.spec) { s.distance, s.resampling = 1, 2 }},
		{"rgb-modular-lossy.jxl", func(s *C.spec) { s.distance, s.modular = 1, 1 }},
		{"rgb-lossless.jxl", func(s *C.spec) { s.intrinsic, s.intensity = 1, 1000 }},
		{"rgb-lossless-custom-color.jxl", func(s *C.spec) { s.custom_color = 1 }},
		{"rgb-vardct-progressive-dc2.jxl", func(s *C.spec) { s.distance, s.progressive_dc = 1, 2 }},
		{"rgb-vardct-filters.jxl", func(s *C.spec) { s.distance, s.gaborish, s.epf = 1, 0, 3 }},
		{"rgb-modular-epf.jxl", func(s *C.spec) { s.distance, s.modular, s.epf = 1, 1, 2 }},
		{"gray-xyb.jxl", func(s *C.spec) { s.gray, s.distance, s.xyb = 1, 1, 1 }},
		{"animation-timecodes.jxl", func(s *C.spec) { s.w, s.h, s.frames, s.timecodes = 64, 48, 3, 1 }},
		{"rgb-lossless-group128.jxl", func(s *C.spec) { s.group_size = 0 }},
		{"rgb-lossless-group1024.jxl", func(s *C.spec) { s.group_size = 3 }},
		{"rgb16-lossless.jxl", func(s *C.spec) { s.bits = 16 }},
		{"rgb-lossless-icc.jxl", func(s *C.spec) { s.icc = C.ICC_RGB }},
		{"gray-lossless.jxl", func(s *C.spec) { s.gray = 1 }},
		{"gray-vardct.jxl", func(s *C.spec) { s.gray, s.distance = 1, 1 }},
		{"animation.jxl", func(s *C.spec) { s.w, s.h, s.frames = 64, 48, 3 }},
		{"layers-alpha.jxl", func(s *C.spec) { s.w, s.h, s.layers, s.alpha = 64, 48, 2, 1 }},
		{"layers-replace.jxl", func(s *C.spec) { s.w, s.h, s.layers = 64, 48, 3 }},
		{"extra-channels.jxl", func(s *C.spec) { s.w, s.h, s.alpha, s.spot = 64, 48, 1, 1 }},
		{"cmyk.jxl", func(s *C.spec) { s.w, s.h, s.black = 64, 48, 1 }},
		// ICC profiles of color spaces JPEG XL has no name for.
		{"lab-lossless-icc.jxl", func(s *C.spec) { s.w, s.h, s.icc = 64, 48, C.ICC_LAB }},
		{"xyz-lossless-icc.jxl", func(s *C.spec) { s.w, s.h, s.icc = 64, 48, C.ICC_XYZ }},
		{"lab-vardct-icc.jxl", func(s *C.spec) { s.w, s.h, s.distance, s.icc = 64, 48, 1, C.ICC_LAB }},
	} {
		s := base()
		v.edit(&s)
		var out *C.uint8_t
		var n C.size_t
		if rc := C.enc(&s, &out, &n); rc != 0 {
			fmt.Fprintf(os.Stderr, "%s: encode failed (%d)\n", v.name, rc)
			os.Exit(1)
		}
		write(dir, v.name, out, n)
		if s.icc != C.ICC_NONE {
			// The profile embedded: the ICC profile oracle checks the walk's
			// against it where libjxl hands out none.
			var p unsafe.Pointer
			var pn C.cmsUInt32Number
			if C.icc(s.icc, &p, &pn) != 0 {
				fmt.Fprintf(os.Stderr, "%s: ICC profile failed\n", v.name)
				os.Exit(1)
			}
			b := C.GoBytes(p, C.int(pn))
			C.free(p)
			fmt.Printf("  its ICC profile: %d bytes, SHA-256 %x\n", len(b), sha256.Sum256(b))
		}
	}
	for _, j := range []struct {
		name      string
		samp      C.int
		rgb, jbrd bool
	}{
		{"jpeg-420.jxl", C.TJSAMP_420, false, true},
		{"jpeg-422.jxl", C.TJSAMP_422, false, true},
		{"jpeg-440.jxl", C.TJSAMP_440, false, true},
		{"jpeg-444.jxl", C.TJSAMP_444, false, true},
		{"jpeg-gray.jxl", C.TJSAMP_GRAY, false, true},
		{"jpeg-rgb.jxl", C.TJSAMP_444, true, true},
		{"jpeg-420-nojbrd.jxl", C.TJSAMP_420, false, false},
	} {
		var jpg *C.uint8_t
		var jn C.size_t
		rgb := C.int(0)
		if j.rgb {
			rgb = 1
		}
		if rc := C.jpeg(300, 264, j.samp, rgb, &jpg, &jn); rc != 0 {
			fmt.Fprintf(os.Stderr, "%s: JPEG failed\n", j.name)
			os.Exit(1)
		}
		jbrd := C.int(0)
		if j.jbrd {
			jbrd = 1
		}
		var out *C.uint8_t
		var n C.size_t
		rc := C.recompress(jpg, jn, jbrd, &out, &n)
		C.free(unsafe.Pointer(jpg))
		if rc != 0 {
			fmt.Fprintf(os.Stderr, "%s: recompress failed (%d)\n", j.name, rc)
			os.Exit(1)
		}
		write(dir, j.name, out, n)
	}
}
