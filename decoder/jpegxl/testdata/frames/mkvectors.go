//go:build ignore

// mkvectors writes the JPEG XL files in this directory (#161) with libjxl's
// encoder, the JPEGs it recompresses with libjpeg-turbo, and the ICC
// profiles with lcms2 (see README.md). From the repository root:
//
//	go run ./decoder/jpegxl/testdata/frames/mkvectors.go decoder/jpegxl/testdata/frames
package main

/*
#cgo pkg-config: libjxl libturbojpeg lcms2
#include <stdlib.h>
#include <string.h>
#include <jxl/encode.h>
#include <turbojpeg.h>
#include <lcms2.h>

enum { PAT_GRADIENT = 0, PAT_TEXT = 1, PAT_MIXED = 2 };
enum { ICC_NONE = 0, ICC_RGB_SMALL = 1, ICC_RGB_LARGE = 2, ICC_GRAY = 3, ICC_RGB_NOISY = 4 };
enum { LAYOUT_ONE = 0, LAYOUT_ANIMATION_CROPS = 1, LAYOUT_PAST_CANVAS = 2, LAYOUT_REFERENCE = 3 };

typedef struct {
  uint32_t w, h;
  int pattern, glyphs;  // glyphs: how many distinct glyphs the text cycles through
  int gray, bits;
  float distance;       // 0 is lossless
  int xyb;              // lossy only: XYB, else uses_original_profile
  int alpha;            // an alpha channel
  int extra;            // extra channels after alpha (depth, selection mask, thermal): 0 to 3
  int icc;
  int layout;
  float photon_noise;   // ISO, when > 0
  int nopts;
  int opt_id[16], opt_val[16];
} spec;

// glyph is bit (x, y) of a 5 × 7 glyph g, from a fixed hash: about half
// the bits set, different for each g.
static int glyph(int g, int x, int y) {
  uint32_t v = (uint32_t)(g * 7 + y) * 2654435761u;
  v ^= v >> 13;
  v *= 0x5bd1e995u;
  v ^= v >> 15;
  int bit = (v >> x) & 1;
  if (x == 0 || y == 0) bit |= (g + x + y) & 1;  // no glyph is empty
  return bit;
}

// ink reports whether (x, y) of a w-wide text block is a glyph pixel:
// glyphs drawn 2× (10 × 14) in cells of 12 × 18, white margins of 3.
static int ink(uint32_t x, uint32_t y, uint32_t w, int glyphs) {
  if (x < 3 || y < 3) return 0;
  x -= 3; y -= 3;
  uint32_t cols = (w - 3) / 12;
  if (cols == 0) cols = 1;
  uint32_t cx = x / 12, cy = y / 18, gx = x % 12, gy = y % 18;
  if (cx >= cols || gx >= 10 || gy >= 14) return 0;
  int g = (int)((cy * cols + cx) % (uint32_t)(glyphs > 0 ? glyphs : 8));
  return glyph(g, (int)(gx / 2), (int)(gy / 2));
}

static void fill(uint8_t *p, uint32_t w, uint32_t h, int nc, int bits, int pattern, int glyphs, int seed) {
  for (uint32_t y = 0; y < h; y++)
    for (uint32_t x = 0; x < w; x++)
      for (int c = 0; c < nc; c++) {
        uint32_t v = x * 180 / w + y * 60 / h + (uint32_t)c * 5 + (uint32_t)seed * 4;  // smooth, at most 255
        int text = pattern == PAT_TEXT || (pattern == PAT_MIXED && y >= h / 2);
        if (text) v = ink(x, pattern == PAT_MIXED ? y - h / 2 : y, w, glyphs) ? 16 : 240;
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
  fill(pix, w, h, nc, s->bits, s->pattern, s->glyphs, seed);
  JxlPixelFormat pf = {(uint32_t)nc, s->bits == 16 ? JXL_TYPE_UINT16 : JXL_TYPE_UINT8, JXL_NATIVE_ENDIAN, 0};
  int rc = JxlEncoderAddImageFrame(fs, &pf, pix, n) == JXL_ENC_SUCCESS ? 0 : -10;
  free(pix);
  uint32_t first = s->alpha ? 1 : 0;
  for (uint32_t i = 0; rc == 0 && i < (uint32_t)s->extra; i++) {
    size_t m = (size_t)w * h * bps;
    uint8_t *ec = malloc(m);
    fill(ec, w, h, 1, s->bits, PAT_GRADIENT, 0, seed + 3 + (int)i);
    JxlPixelFormat ef = {1, s->bits == 16 ? JXL_TYPE_UINT16 : JXL_TYPE_UINT8, JXL_NATIVE_ENDIAN, 0};
    if (JxlEncoderSetExtraChannelBuffer(fs, &ef, ec, m, first + i) != JXL_ENC_SUCCESS) rc = -11;
    free(ec);
  }
  return rc;
}

// icc makes a profile lcms2 can't reduce to an enumerated color encoding,
// so libjxl embeds it: tabulated tone curves (sRGB primaries for RGB). The
// date lcms2 writes (header bytes 24–35) is fixed at 2026-12-28 00:00:00,
// so the files are reproducible.
static int icc(int kind, void **out, cmsUInt32Number *n) {
  cmsCIExyY d65 = {0.3127, 0.3290, 1.0};
  cmsCIExyYTRIPLE prim = {{0.64, 0.33, 1.0}, {0.30, 0.60, 1.0}, {0.15, 0.06, 1.0}};
  cmsHPROFILE p = NULL;
  if (kind == ICC_RGB_SMALL) {
    cmsUInt16Number tab[16];
    for (int i = 0; i < 16; i++) tab[i] = (cmsUInt16Number)((uint32_t)i * i * 65535 / 225);
    cmsToneCurve *tc = cmsBuildTabulatedToneCurve16(NULL, 16, tab);
    cmsToneCurve *curves[3] = {tc, tc, tc};
    p = cmsCreateRGBProfile(&d65, &prim, curves);
    cmsFreeToneCurve(tc);
  } else if (kind == ICC_RGB_LARGE) {
    // A curve of 256 entries per channel, each different: a profile of
    // about 2 KB, whose stream reaches the ICC contexts past byte 128.
    cmsToneCurve *curves[3];
    for (int c = 0; c < 3; c++) {
      cmsUInt16Number tab[256];
      for (uint32_t i = 0; i < 256; i++) {
        uint32_t sq = i * i, cube = sq * i;
        uint32_t v = (uint32_t)(((uint64_t)sq * 255 * (3 - c) + (uint64_t)cube * c) * 65535 / (255ull * 255 * 255 * 3));
        tab[i] = (cmsUInt16Number)v;
      }
      curves[c] = cmsBuildTabulatedToneCurve16(NULL, 256, tab);
    }
    p = cmsCreateRGBProfile(&d65, &prim, curves);
    for (int c = 0; c < 3; c++) cmsFreeToneCurve(curves[c]);
  } else if (kind == ICC_RGB_NOISY) {
    // A 256-entry ramp per channel with up to ±2000 of noise from a fixed
    // xorshift: diverse enough bytes that libjxl codes the ICC stream's
    // context map with move-to-front, which the ICC profile oracle needs
    // (#161).
    uint32_t rng = 23258;
    cmsToneCurve *curves[3];
    for (int c = 0; c < 3; c++) {
      cmsUInt16Number tab[256];
      for (uint32_t i = 0; i < 256; i++) {
        rng ^= rng << 13;
        rng ^= rng >> 17;
        rng ^= rng << 5;
        int32_t v = (int32_t)(i * 257) + (int32_t)(rng % 4001) - 2000;
        tab[i] = (cmsUInt16Number)(v < 0 ? 0 : v > 65535 ? 65535 : v);
      }
      curves[c] = cmsBuildTabulatedToneCurve16(NULL, 256, tab);
    }
    p = cmsCreateRGBProfile(&d65, &prim, curves);
    for (int c = 0; c < 3; c++) cmsFreeToneCurve(curves[c]);
  } else if (kind == ICC_GRAY) {
    cmsUInt16Number tab[64];
    for (int i = 0; i < 64; i++) tab[i] = (cmsUInt16Number)((uint32_t)i * i * 65535 / (63 * 63));
    cmsToneCurve *tc = cmsBuildTabulatedToneCurve16(NULL, 64, tab);
    p = cmsCreateGrayProfile(&d65, tc);
    cmsFreeToneCurve(tc);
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

static int frame_header(JxlEncoderFrameSettings *fs, int crop, int32_t x0, int32_t y0, uint32_t w, uint32_t h,
                        JxlBlendMode mode, uint32_t source, uint32_t duration, uint32_t save_as) {
  JxlFrameHeader fh;
  JxlEncoderInitFrameHeader(&fh);
  fh.duration = duration;
  fh.layer_info.have_crop = crop ? JXL_TRUE : JXL_FALSE;
  fh.layer_info.crop_x0 = x0; fh.layer_info.crop_y0 = y0;
  fh.layer_info.xsize = w; fh.layer_info.ysize = h;
  fh.layer_info.blend_info.blendmode = mode;
  fh.layer_info.blend_info.source = source;
  fh.layer_info.save_as_reference = save_as;
  return JxlEncoderSetFrameHeader(fs, &fh) == JXL_ENC_SUCCESS ? 0 : -2;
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
  bi.num_extra_channels = (s->alpha ? 1 : 0) + s->extra;
  bi.alpha_bits = s->alpha ? s->bits : 0;
  bi.uses_original_profile = (s->distance == 0 || !s->xyb) ? JXL_TRUE : JXL_FALSE;
  if (s->layout == LAYOUT_ANIMATION_CROPS) {
    bi.have_animation = JXL_TRUE;
    bi.animation.tps_numerator = 10; bi.animation.tps_denominator = 1;
  }
  if (JxlEncoderSetBasicInfo(e, &bi) != JXL_ENC_SUCCESS) goto done;
  uint32_t idx = 0;
  JxlExtraChannelInfo ei;
  if (s->alpha) {
    JxlEncoderInitExtraChannelInfo(JXL_CHANNEL_ALPHA, &ei);
    ei.bits_per_sample = s->bits;
    if (JxlEncoderSetExtraChannelInfo(e, idx++, &ei) != JXL_ENC_SUCCESS) goto done;
  }
  static const JxlExtraChannelType kinds[3] = {JXL_CHANNEL_DEPTH, JXL_CHANNEL_SELECTION_MASK, JXL_CHANNEL_THERMAL};
  for (int i = 0; i < s->extra; i++) {
    JxlEncoderInitExtraChannelInfo(kinds[i], &ei);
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
    if (JxlEncoderSetColorEncoding(e, &ce) != JXL_ENC_SUCCESS) goto done;
  }
  JxlEncoderFrameSettings *fs = JxlEncoderFrameSettingsCreate(e, NULL);
  if (s->distance == 0) {
    if (JxlEncoderSetFrameLossless(fs, JXL_TRUE) != JXL_ENC_SUCCESS) goto done;
  } else if (JxlEncoderSetFrameDistance(fs, s->distance) != JXL_ENC_SUCCESS) goto done;
  for (int i = 0; i < s->extra + (s->alpha ? 1 : 0); i++)
    if (JxlEncoderSetExtraChannelDistance(fs, (size_t)i, s->distance) != JXL_ENC_SUCCESS) goto done;
  for (int i = 0; i < s->nopts; i++)
    if (JxlEncoderFrameSettingsSetOption(fs, (JxlEncoderFrameSettingId)s->opt_id[i], s->opt_val[i]) != JXL_ENC_SUCCESS) goto done;
  if (s->photon_noise > 0 &&
      JxlEncoderFrameSettingsSetFloatOption(fs, JXL_ENC_FRAME_SETTING_PHOTON_NOISE, s->photon_noise) != JXL_ENC_SUCCESS) goto done;
  JxlBlendMode over = s->alpha ? JXL_BLEND_BLEND : JXL_BLEND_ADD;
  switch (s->layout) {
  case LAYOUT_ONE:
    rc = addframe(fs, s, s->w, s->h, 0);
    break;
  case LAYOUT_ANIMATION_CROPS: {
    // A full first frame, then three cropped ones, the last partly off
    // the canvas (a negative origin).
    static const int32_t crops[3][4] = {{8, 6, 16, 12}, {40, 30, 24, 18}, {-4, -3, 20, 15}};
    if ((rc = frame_header(fs, 0, 0, 0, 0, 0, JXL_BLEND_REPLACE, 0, 1, 0)) != 0) break;
    if ((rc = addframe(fs, s, s->w, s->h, 0)) != 0) break;
    for (int i = 0; i < 3 && rc == 0; i++) {
      const int32_t *c = crops[i];
      if ((rc = frame_header(fs, 1, c[0], c[1], (uint32_t)c[2], (uint32_t)c[3], over, 0, 1, 0)) != 0) break;
      rc = addframe(fs, s, (uint32_t)c[2], (uint32_t)c[3], i + 1);
    }
    break;
  }
  case LAYOUT_PAST_CANVAS:
    // A second layer at (-16, -8) and 32 pixels larger than the canvas
    // each way: a frame larger than the image, which the API allows.
    if ((rc = addframe(fs, s, s->w, s->h, 0)) != 0) break;
    if ((rc = frame_header(fs, 1, -16, -8, s->w + 32, s->h + 32, over, 0, 0, 0)) != 0) break;
    rc = addframe(fs, s, s->w + 32, s->h + 32, 1);
    break;
  case LAYOUT_REFERENCE:
    // The first frame saved as reference 1, a cropped layer blended onto
    // it from there.
    if ((rc = frame_header(fs, 0, 0, 0, 0, 0, JXL_BLEND_REPLACE, 0, 0, 1)) != 0) break;
    if ((rc = addframe(fs, s, s->w, s->h, 0)) != 0) break;
    if ((rc = frame_header(fs, 1, 10, 12, 40, 30, over, 1, 0, 0)) != 0) break;
    rc = addframe(fs, s, 40, 30, 1);
    break;
  }
  if (rc != 0) goto done;
  JxlEncoderCloseInput(e);
  rc = drain(e, out, outsz);
done:
  JxlEncoderDestroy(e);
  return rc;
}

// jpeg compresses a w × h gradient at quality 90 with libjpeg-turbo, in
// TJSAMP_* subsampling samp, progressive when asked.
static int jpeg(uint32_t w, uint32_t h, int samp, int progressive, uint8_t **out, size_t *outsz) {
  tjhandle t = tj3Init(TJINIT_COMPRESS);
  if (!t) return -1;
  uint8_t *pix = malloc((size_t)w * h * 3);
  fill(pix, w, h, 3, 8, PAT_GRADIENT, 0, 0);
  tj3Set(t, TJPARAM_QUALITY, 90);
  tj3Set(t, TJPARAM_SUBSAMP, samp);
  tj3Set(t, TJPARAM_PROGRESSIVE, progressive);
  unsigned char *buf = NULL;
  size_t n = 0;
  int rc = tj3Compress8(t, pix, (int)w, 0, (int)h, TJPF_RGB, &buf, &n);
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

// recompress losslessly recompresses a JPEG with its reconstruction data,
// LF smoothing off (#167).
static int recompress(const uint8_t *jpg, size_t n, uint8_t **out, size_t *outsz) {
  *out = NULL; *outsz = 0;
  JxlEncoder *e = JxlEncoderCreate(NULL);
  if (!e) return -1;
  int rc = -2;
  if (JxlEncoderStoreJPEGMetadata(e, JXL_TRUE) != JXL_ENC_SUCCESS) goto done;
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
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"
)

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

func goBytes(out *C.uint8_t, n C.size_t) []byte {
	b := C.GoBytes(unsafe.Pointer(out), C.int(n))
	C.free(unsafe.Pointer(out))
	return b
}

func write(dir, name string, b []byte) {
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
		fail("%v", err)
	}
	fmt.Printf("%s: %d bytes\n", name, len(b))
}

func encode(name string, s C.spec) []byte {
	var out *C.uint8_t
	var n C.size_t
	if rc := C.enc(&s, &out, &n); rc != 0 {
		fail("%s: encode failed (%d)", name, rc)
	}
	return goBytes(out, n)
}

// option adds a frame setting to s.
func option(s *C.spec, id C.JxlEncoderFrameSettingId, v int) {
	if s.nopts == C.int(len(s.opt_id)) {
		fail("too many options")
	}
	s.opt_id[s.nopts], s.opt_val[s.nopts] = C.int(id), C.int(v)
	s.nopts++
}

func main() {
	dir := os.Args[1]
	base := func(w, h int) C.spec {
		return C.spec{w: C.uint32_t(w), h: C.uint32_t(h), bits: 8, glyphs: 8}
	}
	lossy := func(w, h int) C.spec { // XYB, VarDCT, distance 1
		s := base(w, h)
		s.distance, s.xyb = 1, 1
		return s
	}
	type vec struct {
		name string
		spec C.spec
		opts [][2]int // frame settings: id, value
	}
	const (
		effort       = C.JXL_ENC_FRAME_SETTING_EFFORT
		resampling   = C.JXL_ENC_FRAME_SETTING_RESAMPLING
		ecResampling = C.JXL_ENC_FRAME_SETTING_EXTRA_CHANNEL_RESAMPLING
		patches      = C.JXL_ENC_FRAME_SETTING_PATCHES
		groupOrder   = C.JXL_ENC_FRAME_SETTING_GROUP_ORDER
		centerX      = C.JXL_ENC_FRAME_SETTING_GROUP_ORDER_CENTER_X
		centerY      = C.JXL_ENC_FRAME_SETTING_GROUP_ORDER_CENTER_Y
		responsive   = C.JXL_ENC_FRAME_SETTING_RESPONSIVE
		progAC       = C.JXL_ENC_FRAME_SETTING_PROGRESSIVE_AC
		qprogAC      = C.JXL_ENC_FRAME_SETTING_QPROGRESSIVE_AC
		progDC       = C.JXL_ENC_FRAME_SETTING_PROGRESSIVE_DC
		modular      = C.JXL_ENC_FRAME_SETTING_MODULAR
		groupSize    = C.JXL_ENC_FRAME_SETTING_MODULAR_GROUP_SIZE
		outputMode   = C.JXL_ENC_FRAME_SETTING_OUTPUT_MODE
	)
	with := func(s C.spec, edit func(*C.spec)) C.spec { edit(&s); return s }
	vecs := []vec{
		// Embedded ICC profiles.
		{"icc-gray-lossless.jxl", with(base(64, 48), func(s *C.spec) { s.gray, s.icc = 1, C.ICC_GRAY }), nil},
		{"icc-large-vardct.jxl", with(base(64, 48), func(s *C.spec) { s.distance, s.icc = 1, C.ICC_RGB_LARGE }), nil},
		{"icc-noisy-lossless.jxl", with(base(64, 48), func(s *C.spec) { s.icc = C.ICC_RGB_NOISY }), nil},
		{"icc-progressive-center.jxl", with(lossy(300, 264), func(s *C.spec) { s.icc = C.ICC_RGB_SMALL }),
			[][2]int{{progDC, 1}, {progAC, 1}, {groupOrder, 1}}},
		// Group orders: permuted tables of contents.
		{"progressive-ac-center.jxl", lossy(300, 264), [][2]int{{progAC, 1}, {groupOrder, 1}}},
		{"qprogressive-ac-corner.jxl", lossy(300, 264), [][2]int{{qprogAC, 1}, {groupOrder, 1}, {centerX, 0}, {centerY, 0}}},
		{"responsive-lossless-center.jxl", base(300, 264), [][2]int{{responsive, 1}, {groupOrder, 1}}},
		// LF frames.
		{"progressive-dc1-wide.jxl", lossy(2100, 64), [][2]int{{progDC, 1}}},
		{"progressive-dc2-ac.jxl", lossy(300, 264), [][2]int{{progDC, 2}, {progAC, 1}}},
		// Alpha and other extra channels.
		{"alpha-vardct-ecres2.jxl", with(lossy(128, 96), func(s *C.spec) { s.alpha = 1 }), [][2]int{{ecResampling, 2}}},
		{"alpha-res4-ecres8.jxl", with(lossy(300, 264), func(s *C.spec) { s.alpha = 1 }), [][2]int{{resampling, 4}, {ecResampling, 8}}},
		{"extra-channels-lossy.jxl", with(lossy(64, 48), func(s *C.spec) { s.alpha, s.extra = 1, 3 }), nil},
		{"extra-channels-lossless16.jxl", with(base(64, 48), func(s *C.spec) { s.bits, s.alpha, s.extra = 16, 1, 2 }), nil},
		// Patches, on text.
		{"patches-vardct.jxl", with(lossy(128, 72), func(s *C.spec) { s.pattern = C.PAT_TEXT }), [][2]int{{patches, 1}}},
		{"patches-lossless.jxl", with(base(128, 72), func(s *C.spec) { s.pattern = C.PAT_TEXT }), [][2]int{{patches, 1}}},
		{"patches-lossless-gray.jxl", with(base(128, 72), func(s *C.spec) { s.gray, s.pattern = 1, C.PAT_TEXT }), [][2]int{{patches, 1}}},
		// 36 distinct glyphs in a column 3 cells wide, each written twice.
		{"patches-narrow.jxl", with(base(40, 444), func(s *C.spec) { s.pattern, s.glyphs = C.PAT_TEXT, 36 }), [][2]int{{patches, 1}}},
		// 5 × 2 cells of 3 glyphs: an image little larger than its patches
		// (with 2 glyphs libjxl finds none).
		{"patches-small.jxl", with(base(64, 40), func(s *C.spec) { s.pattern, s.glyphs = C.PAT_TEXT, 3 }), [][2]int{{patches, 1}}},
		// Upsampling.
		{"resampling4.jxl", lossy(300, 264), [][2]int{{resampling, 4}}},
		{"resampling8.jxl", lossy(300, 264), [][2]int{{resampling, 8}}},
		{"resampling2-modular.jxl", with(base(300, 264), func(s *C.spec) { s.distance = 1 }), [][2]int{{resampling, 2}, {modular, 1}}},
		// Noise.
		{"noise-iso3200.jxl", with(lossy(128, 96), func(s *C.spec) { s.photon_noise = 3200 }), nil},
		// Animation and layers.
		{"animation-crops.jxl", with(base(64, 48), func(s *C.spec) { s.layout = C.LAYOUT_ANIMATION_CROPS }), nil},
		{"layers-past-canvas.jxl", with(base(64, 48), func(s *C.spec) { s.layout = C.LAYOUT_PAST_CANVAS }), nil},
		{"layers-reference.jxl", with(base(64, 48), func(s *C.spec) { s.alpha, s.layout = 1, C.LAYOUT_REFERENCE }), nil},
		// Output mode 2: jxlp boxes in the order libjxl writes them, out of
		// counter order (ftyp minor version 1). libjxl streams a frame only
		// past 8 groups, so 9 Modular groups of 128 pixels.
		{"jxlp-out-of-order.jxl", base(384, 384), [][2]int{{groupSize, 0}, {outputMode, 2}}},
		{"jxlp-out-of-order-icc.jxl", with(base(128, 1152), func(s *C.spec) { s.icc = C.ICC_RGB_SMALL }), [][2]int{{groupSize, 0}, {outputMode, 2}}},
	}
	for e := 1; e <= 9; e++ {
		vecs = append(vecs,
			vec{fmt.Sprintf("effort%d-lossy.jxl", e), with(lossy(96, 64), func(s *C.spec) { s.pattern, s.glyphs = C.PAT_MIXED, 3 }), [][2]int{{effort, e}}},
			vec{fmt.Sprintf("effort%d-lossless.jxl", e), with(base(96, 64), func(s *C.spec) { s.pattern, s.glyphs = C.PAT_MIXED, 3 }), [][2]int{{effort, e}}})
	}
	for _, v := range vecs {
		s := v.spec
		for _, o := range v.opts {
			option(&s, C.JxlEncoderFrameSettingId(o[0]), o[1])
		}
		write(dir, v.name, encode(v.name, s))
	}

	for _, j := range []struct {
		name        string
		w, h        uint32
		samp        C.int
		progressive C.int
	}{
		{"jpeg-progressive-420.jxl", 96, 64, C.TJSAMP_420, 1},
		{"jpeg-odd-420.jxl", 75, 53, C.TJSAMP_420, 0},
	} {
		var jpg *C.uint8_t
		var jn C.size_t
		if rc := C.jpeg(C.uint32_t(j.w), C.uint32_t(j.h), j.samp, j.progressive, &jpg, &jn); rc != 0 {
			fail("%s: JPEG failed", j.name)
		}
		var out *C.uint8_t
		var n C.size_t
		rc := C.recompress(jpg, jn, &out, &n)
		C.free(unsafe.Pointer(jpg))
		if rc != 0 {
			fail("%s: recompress failed (%d)", j.name, rc)
		}
		write(dir, j.name, goBytes(out, n))
	}

	write(dir, "preview.jxl", withPreview(encode("preview main", lossy(300, 264)), encode("preview", lossy(64, 48)), 300, 264, 64, 48))
}

// withPreview joins two of libjxl's codestreams into one image whose
// preview is the second's frame, as libjxl's encoder can't (JxlBasicInfo's
// have_preview isn't supported): a new image header declaring the preview,
// then each codestream's frames. Both must be 8-bit sRGB in XYB with no
// extra channels, whose ImageMetadata and CustomTransformData libjxl writes
// all_default: then their frames read the same under the new header.
func withPreview(main, preview []byte, w, h, pw, ph uint32) []byte {
	var b bitWriter
	b.put(0xFF, 8)
	b.put(0x0A, 8)
	putSize(&b, w, h)
	b.put(0, 1) // ImageMetadata not all_default
	b.put(1, 1) // extra_fields
	b.put(0, 3) // orientation 1
	b.put(0, 1) // no intrinsic size
	b.put(1, 1) // have_preview
	b.put(0, 1) // PreviewHeader: not div8
	putPreviewDim(&b, ph)
	b.put(0, 3) // ratio 0: the width follows
	putPreviewDim(&b, pw)
	b.put(0, 1) // no animation
	b.put(0, 1) // integer samples
	b.put(0, 2) // 8 bits
	b.put(1, 1) // modular_16_bit_buffer_sufficient
	b.put(0, 2) // no extra channels
	b.put(1, 1) // xyb_encoded
	b.put(1, 1) // ColorEncoding all_default: sRGB
	b.put(1, 1) // ToneMapping all_default
	b.put(0, 2) // no extensions
	b.put(1, 1) // CustomTransformData all_default
	out := b.bytes()
	out = append(out, framesOf(preview, pw, ph)...)
	return append(out, framesOf(main, w, h)...)
}

// framesOf is a codestream's frames: what follows its image header, which
// must be a SizeHeader of w × h, then all_default ImageMetadata and
// CustomTransformData, padded to a byte.
func framesOf(cs []byte, w, h uint32) []byte {
	r := bitReader{b: cs, n: 16}
	if !bytes.HasPrefix(cs, []byte{0xFF, 0x0A}) {
		fail("not a bare codestream")
	}
	// SizeHeader (headers.cc).
	small := r.get(1) == 1
	dim := func() uint32 {
		if small {
			return 8 * (uint32(r.get(5)) + 1)
		}
		return uint32(r.get([4]int{9, 13, 18, 30}[r.get(2)])) + 1
	}
	ys := dim()
	xs := uint32(0)
	switch ratio := r.get(3); ratio {
	case 0:
		xs = dim()
	default:
		num := [8]uint64{0, 1, 12, 4, 3, 16, 5, 2}[ratio]
		den := [8]uint64{0, 1, 10, 3, 2, 9, 4, 1}[ratio]
		xs = uint32(uint64(ys) * num / den)
	}
	if xs != w || ys != h || r.get(1) != 1 || r.get(1) != 1 {
		fail("codestream of %d×%d: the image header isn't a %d×%d SizeHeader and all_default metadata", xs, ys, w, h)
	}
	return cs[(r.n+7)/8:]
}

// bitReader reads bits as JPEG XL writes them.
type bitReader struct {
	b []byte
	n int // bits read
}

func (r *bitReader) get(n int) uint64 {
	var v uint64
	for i := range n {
		if r.n/8 >= len(r.b) {
			fail("codestream truncated")
		}
		v |= uint64(r.b[r.n/8]>>(r.n%8)&1) << i
		r.n++
	}
	return v
}

// putSize writes a SizeHeader (headers.cc) of w × h, not small, its
// width explicit: a valid encoding of any size, if not the shortest.
func putSize(b *bitWriter, w, h uint32) {
	dim := func(v uint32) {
		switch v--; {
		case v < 1<<9:
			b.put(0, 2)
			b.put(uint64(v), 9)
		case v < 1<<13:
			b.put(1, 2)
			b.put(uint64(v), 13)
		default:
			fail("size %d", v+1)
		}
	}
	b.put(0, 1) // not small
	dim(h)
	b.put(0, 3) // ratio 0
	dim(w)
}

// putPreviewDim writes one of a PreviewHeader's sizes, not div8: at most
// 64 in BitsOffset(6, 1).
func putPreviewDim(b *bitWriter, v uint32) {
	if v < 1 || v > 64 {
		fail("preview size %d", v)
	}
	b.put(0, 2)
	b.put(uint64(v-1), 6)
}

// bitWriter writes bits as JPEG XL reads them: each value low bit first,
// into bytes low bit first.
type bitWriter struct {
	b []byte
	n int // bits written
}

func (w *bitWriter) put(v uint64, n int) {
	for i := range n {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[len(w.b)-1] |= byte(v>>i&1) << (w.n % 8)
		w.n++
	}
}

// bytes is what was written, padded with zero bits to a byte.
func (w *bitWriter) bytes() []byte { return w.b }
