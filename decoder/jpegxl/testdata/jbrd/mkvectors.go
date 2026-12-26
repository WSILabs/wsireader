//go:build ignore

// mkvectors writes the JPEG reconstruction test files in this directory
// from local sample slides (see README.md). From the repository root:
//
//	go run ./decoder/jpegxl/testdata/jbrd/mkvectors.go <sample_files> decoder/jpegxl/testdata/jbrd
package main

/*
#cgo pkg-config: libjxl
#include <stdlib.h>
#include <jxl/encode.h>
#include <jxl/version.h>

// recompress recompresses a JPEG losslessly, keeping JPEG reconstruction
// data, into a container. Returns 0 on success. LF smoothing is off, as
// libjxl before 0.13 always wrote it: with it on (0.13's default for 4:4:4
// JPEGs), libjxl 0.11 and 0.12 rebuild another JPEG.
static int recompress(const uint8_t *jpg, size_t n, uint8_t **out, size_t *outsz) {
  *out = NULL; *outsz = 0;
  JxlEncoder *e = JxlEncoderCreate(NULL);
  if (!e) return -1;
  int rc = -2;
  uint8_t *o = NULL;
  if (JxlEncoderUseContainer(e, JXL_TRUE) != JXL_ENC_SUCCESS) goto done;
  if (JxlEncoderStoreJPEGMetadata(e, JXL_TRUE) != JXL_ENC_SUCCESS) goto done;
  JxlEncoderFrameSettings *fs = JxlEncoderFrameSettingsCreate(e, NULL);
#if JPEGXL_NUMERIC_VERSION >= JPEGXL_COMPUTE_NUMERIC_VERSION(0, 13, 0)
  if (JxlEncoderFrameSettingsSetOption(fs, JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS, 0) != JXL_ENC_SUCCESS) { rc = -3; goto done; }
#endif
  if (JxlEncoderAddJPEGFrame(fs, jpg, n) != JXL_ENC_SUCCESS) { rc = -100 - (int)JxlEncoderGetError(e); goto done; }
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
  *out = o; *outsz = used; o = NULL; rc = 0;
done:
  free(o);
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

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
)

func main() {
	samples, dir := os.Args[1], os.Args[2]
	for _, v := range []struct {
		name, slide string
		level       int
		tx, ty      int
	}{
		{"aperio", "svs/CMU-1-Small-Region.svs", 0, 4, 6},       // tables Q0 D0 A0 + APP14, all used
		{"philips", "philips-tiff/Philips-1.tiff", 5, 2, 2},     // Q1 D1 A1 unused
		{"own-dqt", "generic-tiff/CMU-1.tiff", 4, 2, 2},         // the tile's own DQT before SOF
		{"nonsquare", "szi/scan_618_grundium_SZI.szi", 9, 0, 0}, // 288×160, no prefix
	} {
		s, err := wsireader.OpenFile(filepath.Join(samples, v.slide))
		if err != nil {
			fail(err)
		}
		lv := s.Default().Levels[v.level]
		prefix := lv.TilePrefix()
		buf := make([]byte, lv.TileBodyMaxSize())
		n, err := lv.TileBodyInto(v.tx, v.ty, buf)
		if err != nil {
			fail(err)
		}
		body := buf[:n]
		ref, err := wsireader.ReferencedJPEGTables(prefix, body)
		if err != nil {
			fail(err)
		}
		jpg, err := wsireader.SpliceJPEGTile(ref, body)
		if err != nil {
			fail(err)
		}
		var out *C.uint8_t
		var size C.size_t
		if rc := C.recompress((*C.uint8_t)(unsafe.Pointer(&jpg[0])), C.size_t(len(jpg)), &out, &size); rc != 0 {
			fail(fmt.Errorf("%s: recompress failed (%d)", v.name, rc))
		}
		jxl := C.GoBytes(unsafe.Pointer(out), C.int(size))
		C.free(unsafe.Pointer(out))
		s.Close()
		for ext, b := range map[string][]byte{".prefix": prefix, ".body": body, ".jpg": jpg, ".jxl": jxl} {
			if err := os.WriteFile(filepath.Join(dir, v.name+ext), b, 0o644); err != nil {
				fail(err)
			}
		}
		fmt.Printf("%s: prefix %d B (referenced %d), body %d B, jpg %d B, jxl %d B\n", v.name, len(prefix), len(ref), len(body), len(jpg), len(jxl))
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
