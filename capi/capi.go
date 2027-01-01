// Command capi builds libwsireader, the C API over wsireader
// (-buildmode=c-shared or c-archive). The public header is wsireader.h,
// hand-written because Go's generated header isn't MSVC-compatible;
// header_test.go keeps it in sync with the //export set.
//
// Design: docs/superpowers/specs/2026-11-23-capi-design.md.
package main

/*
#cgo CFLAGS: -DWR_NO_PROTOTYPES -DWR_BUILDING
#include <stdlib.h>
#include <string.h>
#include "wsireader.h"
#include "internal.h"
*/
import "C"

import (
	"context"
	"fmt"
	"math"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/formats/dicom"
)

func main() {} // required by -buildmode=c-shared / c-archive

// ---- errors ----

// fail records (code, msg) as the calling thread's last error and returns code.
func fail(code int, msg string) C.int {
	if msg == "" {
		C.wr__set_error(C.int(code), nil, 0)
	} else {
		C.wr__set_error(C.int(code), (*C.char)(unsafe.Pointer(unsafe.StringData(msg))), C.size_t(len(msg)))
	}
	return C.int(code)
}

func failErr(err error) C.int { return fail(codeOf(err), err.Error()) }

// ---- handles (the table is in handles.go) ----

// acquire resolves slide handle h and pins it until release; the caller
// must defer e.release() when ok.
func acquire(h C.wr_slide) (e *entry, status C.int) {
	r, ok := handles.acquire(uint64(h), kindSlide)
	if !ok {
		return nil, fail(errHandle, "wsireader: unknown or closed slide handle")
	}
	return r.e, statusOK
}

// acquirePlane resolves plane handle h and pins its slide until release.
func acquirePlane(h C.wr_plane) (e *entry, p *wsireader.Plane, status C.int) {
	r, ok := handles.acquire(uint64(h), kindPlane)
	if !ok {
		return nil, nil, fail(errHandle, "wsireader: unknown or closed plane handle")
	}
	return r.e, r.plane, statusOK
}

// acquireLevel resolves level handle h and pins its slide until release.
func acquireLevel(h C.wr_level) (e *entry, l *wsireader.Level, status C.int) {
	r, ok := handles.acquire(uint64(h), kindLevel)
	if !ok {
		return nil, nil, fail(errHandle, "wsireader: unknown or closed level handle")
	}
	return r.e, r.level, statusOK
}

// childHandle returns the plane or level handle for p / l of e's slide (the
// same one each time), failing with WR_ERR_HANDLE once wr_close has started.
func childHandle(e *entry, k handleKind, p *wsireader.Plane, l *wsireader.Level) (uint64, C.int) {
	h, ok := handles.child(e, k, p, l)
	if !ok {
		return 0, fail(errHandle, "wsireader: slide handle closed")
	}
	return h, statusOK
}

// ---- struct / buffer helpers ----

// Smallest struct_size accepted for each struct: its API 2.0 sizeof (or,
// for a struct added later, its sizeof in the version that added it), from
// the frozen layouts in internal.h. A caller built against an older 2.x
// header passes a smaller struct than this library's; it is accepted down to
// the 2.0 size (design §7). API 2.0 reset these minimums: 1.x layouts differ.
const (
	minOpenOpts       = uintptr(C.sizeof_wr__open_opts_v2_0)
	minSlideInfo      = uintptr(C.sizeof_wr__slide_info_v2_0)
	minPyramidInfo    = uintptr(C.sizeof_wr__pyramid_info_v2_0)
	minChannelInfo    = uintptr(C.sizeof_wr__channel_info_v2_0)
	minFocalPlaneInfo = uintptr(C.sizeof_wr__focal_plane_info_v2_0)
	minPlaneInfo      = uintptr(C.sizeof_wr__plane_info_v2_0)
	minLevelInfo      = uintptr(C.sizeof_wr__level_info_v2_0)
	minAssociatedInfo = uintptr(C.sizeof_wr__associated_info_v2_0)
	minDecodeOpts     = uintptr(C.sizeof_wr__decode_opts_v2_0)
	minPixels         = uintptr(C.sizeof_wr__pixels_v2_0)
	minTileLocation   = uintptr(C.sizeof_wr__tile_location_v2_0)
	minChannelDisplay = uintptr(C.sizeof_wr__channel_display_v2_1) // added in 2.1
	minRegionInfo     = uintptr(C.sizeof_wr__region_info_v2_7)     // added in 2.7
)

// checkStruct validates a caller struct's leading struct_size: at least the
// struct's API 2.0 size (minSize). Larger is fine (an older library than the
// caller's header) and so is smaller than this library's sizeof (a newer
// library than the caller's header).
func checkStruct(p unsafe.Pointer, minSize uintptr, name string) C.int {
	return checkStructSince(p, minSize, name, "2.0")
}

// checkStructSince is checkStruct for a struct whose smallest layout is
// that of API version since (a struct added after 2.0).
func checkStructSince(p unsafe.Pointer, minSize uintptr, name, since string) C.int {
	if p == nil {
		return fail(errArg, "wsireader: "+name+" is NULL")
	}
	if uintptr(*(*C.uint32_t)(p)) < minSize {
		return fail(errArg, "wsireader: "+name+".struct_size is smaller than its API "+since+" size")
	}
	return statusOK
}

// structArray validates an array of n caller structs of one type, added in
// API version since with size minSize, and returns its element stride: the
// caller's sizeof, which element 0's struct_size gives and every other
// element's must equal.
func structArray(p unsafe.Pointer, n int, minSize uintptr, name, since string) (stride uintptr, st C.int) {
	if n == 0 {
		return 0, statusOK
	}
	if st := checkStructSince(p, minSize, name+"[0]", since); st != statusOK {
		return 0, st
	}
	stride = uintptr(*(*C.uint32_t)(p))
	for i := 1; i < n; i++ {
		if got := uintptr(*(*C.uint32_t)(unsafe.Add(p, uintptr(i)*stride))); got != stride {
			return 0, fail(errArg, fmt.Sprintf("wsireader: %s[%d].struct_size is %d, element 0's is %d", name, i, got, stride))
		}
	}
	return stride, statusOK
}

// readIn copies the prefix of the caller's input struct src that both sides
// know into dst, the library's zeroed struct of size bytes. Fields beyond
// the caller's struct_size stay 0 (their default); bytes beyond the
// library's size (a newer caller) are ignored. checkStruct comes first.
func readIn(dst, src unsafe.Pointer, size uintptr) {
	n := min(uintptr(*(*C.uint32_t)(src)), size)
	C.memcpy(dst, src, C.size_t(n))
}

// writeOut copies the fully populated v (struct_size included) to the
// caller's struct: only the prefix the caller's struct has room for, and it
// zeroes any tail a newer caller's struct has beyond the library's. The
// caller's struct_size is kept.
func writeOut(dst unsafe.Pointer, v unsafe.Pointer, size uintptr) {
	callerSize := uintptr(*(*C.uint32_t)(dst))
	C.memcpy(dst, v, C.size_t(min(callerSize, size)))
	*(*C.uint32_t)(dst) = C.uint32_t(callerSize)
	if callerSize > size {
		C.memset(unsafe.Add(dst, size), 0, C.size_t(callerSize-size))
	}
}

// writeBytes implements the (dst, capacity, out_len) size-query convention.
// asString adds (and requires room for) a NUL terminator.
func writeBytes(dst unsafe.Pointer, capacity C.size_t, outLen *C.size_t, b []byte, asString bool) C.int {
	if outLen == nil {
		return fail(errArg, "wsireader: out_len is NULL")
	}
	*outLen = C.size_t(len(b))
	if dst == nil {
		return statusOK
	}
	need := len(b)
	if asString {
		need++
	}
	if int(capacity) < need {
		return fail(errBuffer, "wsireader: destination buffer too small")
	}
	if len(b) > 0 {
		copy(unsafe.Slice((*byte)(dst), len(b)), b)
	}
	if asString {
		*(*byte)(unsafe.Add(dst, len(b))) = 0
	}
	return statusOK
}

func cbool(b bool) C.int32_t {
	if b {
		return 1
	}
	return 0
}

// ---- decode options & pixels ----

type decodeOpts struct {
	format decoder.PixelFormat // as asked; the zero value = the source's native format
	srgb   bool
	scale  int
	kernel int32
}

func parseDecodeOpts(p *C.wr_decode_opts) (decodeOpts, C.int) {
	d := decodeOpts{scale: 1} // native format
	if p == nil {
		return d, statusOK
	}
	if st := checkStruct(unsafe.Pointer(p), minDecodeOpts, "wr_decode_opts"); st != statusOK {
		return d, st
	}
	var local C.wr_decode_opts
	readIn(unsafe.Pointer(&local), unsafe.Pointer(p), unsafe.Sizeof(local))
	p = &local
	f, ok := pixelFormat(int32(p.samples), int32(p.bits))
	if !ok {
		return d, fail(errArg, "wsireader: wr_decode_opts.samples and bits must both be 0 (native) or both set")
	}
	d.format = f
	if uint32(p.flags)&^knownFlags != 0 {
		return d, fail(errArg, "wsireader: unknown wr_decode_opts.flags bits")
	}
	d.srgb = uint32(p.flags)&decodeSRGB != 0
	switch p.scale {
	case 0, 1:
		d.scale = 1
	case 2, 4, 8:
		d.scale = int(p.scale)
	default:
		return d, fail(errArg, "wsireader: wr_decode_opts.scale must be 0, 1, 2, 4 or 8")
	}
	d.kernel = int32(p.kernel)
	if _, ok := kernelCodes[d.kernel]; !ok && d.kernel != 0 {
		return d, fail(errArg, "wsireader: unknown wr_decode_opts.kernel")
	}
	return d, statusOK
}

// resolve is the pixel format the call returns for a source whose native
// format is native: the rule every wsireader read follows
// (decoder.ResolveFrom; Plane.ResolveFormat for a plane), so a size query,
// which answers from it without decoding, and the read, which is then
// asked for exactly this format, always agree. A format the source can't
// produce fails with WR_ERR_UNSUPPORTED.
func (d decodeOpts) resolve(native decoder.PixelFormat) (decoder.PixelFormat, C.int) {
	f, err := decoder.ResolveFrom(d.format, native)
	if err != nil {
		return f, failErr(fmt.Errorf("wsireader: %w", err))
	}
	return f, statusOK
}

// resolvePlane is resolve for a read of plane p (Plane.ResolveFormat).
func (d decodeOpts) resolvePlane(p *wsireader.Plane) (decoder.PixelFormat, C.int) {
	f, err := p.ResolveFormat(d.format)
	if err != nil {
		return f, failErr(err)
	}
	return f, statusOK
}

// profiled reports whether the slide's ICC profile describes the pixels of
// a plane whose native format is native, as the core's WithSRGB decides: a
// single-sample plane (a fluorescence channel) holds signal, not color.
func profiled(native decoder.PixelFormat) bool { return native.Samples != 1 }

// forSource drops WR_DECODE_SRGB when the slide's profile doesn't describe
// the source's pixels (profiled false): as in the core, the flag is then a
// no-op, neither checked nor applied, even to gray widened to RGB.
func (d decodeOpts) forSource(profiled bool) decodeOpts {
	if !profiled {
		d.srgb = false
	}
	return d
}

// options are the wsireader options for a read in format f (resolved).
func (d decodeOpts) options(f decoder.PixelFormat) []wsireader.DecodeOption {
	opts := []wsireader.DecodeOption{wsireader.WithFormat(f)}
	if d.scale > 1 {
		opts = append(opts, wsireader.WithScale(d.scale))
	}
	if k, ok := kernelCodes[d.kernel]; ok {
		opts = append(opts, wsireader.WithResampleKernel(k))
	}
	return opts
}

// checkPixels validates a wr_pixels before any decode work.
func checkPixels(px *C.wr_pixels) C.int {
	// Every wr_pixels field the library reads or writes is in the 2.0
	// layout, which checkStruct guarantees the caller has (see internal.h
	// before adding one).
	if st := checkStruct(unsafe.Pointer(px), minPixels, "wr_pixels"); st != statusOK {
		return st
	}
	if px.stride < 0 {
		return fail(errArg, "wsireader: wr_pixels.stride is negative")
	}
	return statusOK
}

// describe fills the output geometry of px for a w x h image in format f
// and returns the number of bytes required.
func describe(px *C.wr_pixels, w, h int, f decoder.PixelFormat) (need int, st C.int) {
	row := w * f.BytesPerPixel()
	stride := int(px.stride)
	if stride == 0 {
		stride = row
	} else if stride < row {
		return 0, fail(errArg, "wsireader: wr_pixels.stride is smaller than width * samples * bits / 8")
	}
	px.width, px.height = C.int32_t(w), C.int32_t(h)
	px.stride = C.int32_t(stride)
	px.samples, px.bits = C.int32_t(f.Samples), C.int32_t(f.Bits)
	px.color_managed = 0
	if h > 0 {
		need = stride*(h-1) + row
	}
	return need, statusOK
}

// query answers a data == NULL size query without decoding, when the
// output geometry is known up front.
func query(px *C.wr_pixels, w, h int, f decoder.PixelFormat) C.int {
	_, st := describe(px, w, h, f)
	return st
}

// checkSRGB fails an WR_DECODE_SRGB call up front, before any decode or
// size query, when the slide's profile can't be applied
// (wsireader.Slide.CheckSRGB): WR_ERR_UNSUPPORTED instead of pixels that
// aren't sRGB. A slide with no profile passes.
func checkSRGB(e *entry, d decodeOpts) C.int {
	if !d.srgb {
		return statusOK
	}
	if err := e.slide.CheckSRGB(); err != nil {
		return failErr(err)
	}
	return statusOK
}

// emit copies a decoded image into the caller's wr_pixels (honoring its
// stride) and, for WR_DECODE_SRGB, converts the copy to sRGB with the
// slide's transform (wsireader.Slide.ToSRGB) when it has a profile;
// checkSRGB has already rejected a profile that can't be applied. A src
// already converted (an associated image, converted with its own profile
// by wsireader.Slide.DecodeAssociated) is copied as is and reported
// color-managed.
func emit(e *entry, src *decoder.Image, d decodeOpts, px *C.wr_pixels) C.int {
	need, st := describe(px, src.Width, src.Height, src.Format)
	if st != statusOK {
		return st
	}
	if px.data == nil {
		return statusOK
	}
	if int(px.capacity) < need {
		return fail(errBuffer, "wsireader: wr_pixels.capacity is too small")
	}
	if need == 0 {
		return statusOK
	}
	row := src.Width * src.Format.BytesPerPixel()
	stride := int(px.stride)
	dst := unsafe.Slice((*byte)(unsafe.Pointer(px.data)), need)
	for y := 0; y < src.Height; y++ {
		copy(dst[y*stride:y*stride+row], src.Pix[y*src.Stride:y*src.Stride+row])
	}
	if src.ColorManaged {
		px.color_managed = 1
	} else if d.srgb {
		view := decoder.Image{Width: src.Width, Height: src.Height, Stride: stride, Format: src.Format, Pix: dst}
		if e.slide.ToSRGB(&view) {
			px.color_managed = 1
		}
	}
	return statusOK
}

// pyramid resolves a pyramid index of s.
func pyramid(s *wsireader.Slide, i C.int32_t) (*wsireader.Pyramid, C.int) {
	p, err := s.Pyramid(int(i))
	if err != nil {
		return nil, failErr(err) // ErrPyramidOutOfRange: WR_ERR_RANGE
	}
	return p, statusOK
}

// pyramidIndex is p's index in s.Pyramids(), what wr_pyramid_info_get takes.
func pyramidIndex(s *wsireader.Slide, p *wsireader.Pyramid) int {
	for i, q := range s.Pyramids() {
		if q == p {
			return i
		}
	}
	return p.Index
}

func associated(s *wsireader.Slide, index C.int32_t) (wsireader.AssociatedImage, C.int) {
	imgs := s.AssociatedImages()
	if index < 0 || int(index) >= len(imgs) {
		return nil, fail(errRange, "wsireader: associated image index out of range")
	}
	return imgs[index], statusOK
}

// ---- library ----

//export wr_api_version
func wr_api_version(major, minor *C.int32_t) C.int {
	if major == nil || minor == nil {
		return fail(errArg, "wsireader: NULL argument")
	}
	*major, *minor = apiVersionMajor, apiVersionMinor
	return statusOK
}

//export wr_library_version
func wr_library_version(dst *C.char, capacity C.size_t, outLen *C.size_t) C.int {
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, []byte(libraryVersion()), true)
}

//export wr_codec_available
func wr_codec_available(compression C.int32_t, out *C.int32_t) C.int {
	if out == nil {
		return fail(errArg, "wsireader: out_available is NULL")
	}
	c, ok := compressionFromCode(int32(compression))
	if !ok {
		return fail(errArg, "wsireader: unknown compression code")
	}
	*out = cbool(wsireader.CodecAvailable(c))
	return statusOK
}

//export wr_color_management_available
func wr_color_management_available(out *C.int32_t) C.int {
	if out == nil {
		return fail(errArg, "wsireader: out_available is NULL")
	}
	*out = cbool(wsireader.ColorManagementAvailable())
	return statusOK
}

// ---- errors ----

//export wr_last_error_code
func wr_last_error_code() C.int { return C.wr__error_code() }

//export wr_last_error
func wr_last_error(dst *C.char, capacity C.size_t, outLen *C.size_t) C.int {
	var n C.size_t
	msg := C.wr__error_msg(&n)
	// Copy without touching the thread's error state (writeBytes' own
	// failures would overwrite the message being read).
	if outLen == nil {
		return errArg
	}
	*outLen = n
	if dst == nil {
		return statusOK
	}
	if capacity < n+1 {
		return errBuffer
	}
	C.memcpy(unsafe.Pointer(dst), unsafe.Pointer(msg), n)
	*(*C.char)(unsafe.Add(unsafe.Pointer(dst), n)) = 0
	return statusOK
}

// ---- lifecycle ----

//export wr_open
func wr_open(path *C.char, opts *C.wr_open_opts, out *C.wr_slide) C.int {
	if path == nil || out == nil {
		return fail(errArg, "wsireader: wr_open: path and out must be non-NULL")
	}
	var options []wsireader.Option
	backing := int32(backingDefault)
	if opts != nil {
		if st := checkStruct(unsafe.Pointer(opts), minOpenOpts, "wr_open_opts"); st != statusOK {
			return st
		}
		var local C.wr_open_opts
		readIn(unsafe.Pointer(&local), unsafe.Pointer(opts), unsafe.Sizeof(local))
		opts = &local
		if opts.tile_w < 0 || opts.tile_h < 0 || (opts.tile_w == 0) != (opts.tile_h == 0) {
			return fail(errArg, "wsireader: wr_open_opts.tile_w/tile_h must both be 0 or both positive")
		}
		if opts.tile_w > 0 {
			options = append(options, wsireader.WithTileSize(int(opts.tile_w), int(opts.tile_h)))
		}
		if opts.memory_budget < 0 {
			return fail(errArg, "wsireader: wr_open_opts.memory_budget is negative")
		}
		if opts.memory_budget > 0 {
			options = append(options, wsireader.WithMemoryBudget(int64(opts.memory_budget)))
		}
		backing = int32(opts.backing)
		switch opts.corrupt_tile_policy {
		case corruptTileError:
		case corruptTileBlank:
			options = append(options, wsireader.WithCorruptTilePolicy(wsireader.CorruptTileBlank))
		default:
			return fail(errArg, "wsireader: unknown wr_open_opts.corrupt_tile_policy")
		}
		if opts.ndpi_no_synthesized_label != 0 {
			options = append(options, wsireader.WithNDPISynthesizedLabel(false))
		}
		// NULL or "" keeps the default series.
		if opts.dicom_series_uid != nil {
			if uid := C.GoString(opts.dicom_series_uid); uid != "" {
				options = append(options, wsireader.WithDICOMSeriesUID(uid))
			}
		}
	}
	p := C.GoString(path)
	var s *wsireader.Slide
	var err error
	switch backing {
	case backingDefault:
		s, err = wsireader.OpenFile(p, append(options, wsireader.WithBacking(wsireader.BackingAuto))...)
	case backingMmap:
		s, err = wsireader.OpenFile(p, append(options, wsireader.WithBacking(wsireader.BackingMmap))...)
	case backingPread:
		s, err = wsireader.OpenFile(p, append(options, wsireader.WithBacking(wsireader.BackingPread))...)
	default:
		return fail(errArg, "wsireader: unknown wr_open_opts.backing")
	}
	if err != nil {
		return failErr(err)
	}
	*out = C.wr_slide(handles.addSlide(s))
	return statusOK
}

// wr_close removes the slide handle and its plane and level handles, waits
// for calls in flight on any of them, then closes the slide.
//
//export wr_close
func wr_close(h C.wr_slide) C.int {
	e, ok := handles.remove(uint64(h))
	if !ok {
		return fail(errHandle, "wsireader: unknown or closed slide handle")
	}
	if err := e.slide.Close(); err != nil {
		return failErr(err)
	}
	return statusOK
}

// ---- DICOM ----

//export wr_dicom_list_series
func wr_dicom_list_series(path *C.char, dst *C.char, capacity C.size_t, outLen *C.size_t) C.int {
	if path == nil || outLen == nil {
		return fail(errArg, "wsireader: wr_dicom_list_series: path and out_len must be non-NULL")
	}
	list, err := dicom.ListWSMSeries(C.GoString(path))
	if err != nil {
		return failErr(err)
	}
	b, err := seriesListJSON(list)
	if err != nil {
		return failErr(err)
	}
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, b, true)
}

//export wr_dicom_index_cache_memory_set
func wr_dicom_index_cache_memory_set(bytes C.int64_t) C.int {
	dicom.SetIndexCacheMemory(int64(bytes))
	return statusOK
}

//export wr_dicom_index_cache_memory_get
func wr_dicom_index_cache_memory_get(out *C.int64_t) C.int {
	if out == nil {
		return fail(errArg, "wsireader: wr_dicom_index_cache_memory_get: out is NULL")
	}
	*out = C.int64_t(dicom.IndexCacheMemory())
	return statusOK
}

//export wr_dicom_index_cache_clear
func wr_dicom_index_cache_clear() C.int {
	dicom.ClearIndexCache()
	return statusOK
}

//export wr_dicom_index_cache_dir_set
func wr_dicom_index_cache_dir_set(dir *C.char) C.int {
	d := ""
	if dir != nil {
		d = C.GoString(dir)
	}
	if err := dicom.SetIndexCacheDir(d); err != nil {
		return failErr(err)
	}
	return statusOK
}

//export wr_dicom_index_cache_dir_get
func wr_dicom_index_cache_dir_get(dst *C.char, capacity C.size_t, outLen *C.size_t) C.int {
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, []byte(dicom.IndexCacheDir()), true)
}

//export wr_dicom_index_cache_default_dir
func wr_dicom_index_cache_default_dir(dst *C.char, capacity C.size_t, outLen *C.size_t) C.int {
	d, err := dicom.DefaultIndexCacheDir()
	if err != nil {
		return failErr(err)
	}
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, []byte(d), true)
}

//export wr_dicom_index_cache_disk_set
func wr_dicom_index_cache_disk_set(bytes C.int64_t) C.int {
	dicom.SetIndexCacheDisk(int64(bytes))
	return statusOK
}

//export wr_dicom_index_cache_disk_get
func wr_dicom_index_cache_disk_get(out *C.int64_t) C.int {
	if out == nil {
		return fail(errArg, "wsireader: wr_dicom_index_cache_disk_get: out is NULL")
	}
	*out = C.int64_t(dicom.IndexCacheDisk())
	return statusOK
}

// ---- slide metadata ----

//export wr_slide_info_get
func wr_slide_info_get(h C.wr_slide, out *C.wr_slide_info) C.int {
	if st := checkStruct(unsafe.Pointer(out), minSlideInfo, "wr_slide_info"); st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	s := e.slide
	md := s.Metadata()
	v := C.wr_slide_info{
		format:           C.int32_t(formatCode(s.Format())),
		pyramid_count:    C.int32_t(len(s.Pyramids())),
		associated_count: C.int32_t(len(s.AssociatedImages())),
		magnification:    C.double(md.Magnification),
		mpp_x:            C.double(md.MPP.X),
		mpp_y:            C.double(md.MPP.Y),
		icc_size:         C.uint64_t(len(s.ICCProfile())),

		slide_rotation:        C.int32_t(md.SlideRotation.Degrees),
		slide_rotation_source: C.int32_t(rotationSourceCode(md.SlideRotation.Source)),
		label_rotation:        C.int32_t(md.LabelRotation.Degrees),
		label_rotation_source: C.int32_t(rotationSourceCode(md.LabelRotation.Source)),
	}
	writeOut(unsafe.Pointer(out), unsafe.Pointer(&v), unsafe.Sizeof(v))
	return statusOK
}

//export wr_metadata_json
func wr_metadata_json(h C.wr_slide, dst *C.char, capacity C.size_t, outLen *C.size_t) C.int {
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	b, err := metadataJSON(e.slide)
	if err != nil {
		return failErr(err)
	}
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, b, true)
}

//export wr_icc_profile
func wr_icc_profile(h C.wr_slide, dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, e.slide.ICCProfile(), false)
}

//export wr_srgb_check
func wr_srgb_check(h C.wr_slide) C.int {
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	if err := e.slide.CheckSRGB(); err != nil {
		return failErr(err)
	}
	return statusOK
}

// ---- navigation ----

//export wr_pyramid_info_get
func wr_pyramid_info_get(h C.wr_slide, index C.int32_t, out *C.wr_pyramid_info) C.int {
	if st := checkStruct(unsafe.Pointer(out), minPyramidInfo, "wr_pyramid_info"); st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	p, st := pyramid(e.slide, index)
	if st != statusOK {
		return st
	}
	sz := p.Size()
	v := C.wr_pyramid_info{
		level_count:         C.int32_t(p.LevelCount()),
		channel_count:       C.int32_t(len(p.Channels)),
		focal_plane_count:   C.int32_t(len(p.FocalPlanes)),
		nominal_focal_plane: C.int32_t(p.NominalFocalPlane),
		width:               C.int32_t(sz.W),
		height:              C.int32_t(sz.H),
		// API 2.4.
		edf_focal_planes:                C.int32_t(p.EDFFocalPlanes),
		edf_focal_plane_spacing_microns: C.double(p.EDFFocalPlaneSpacingMicrons),
		// API 2.7.
		region_count: C.int32_t(len(p.Regions)),
	}
	if p.ExtendedDepthOfField {
		v.extended_depth_of_field = 1
	}
	if p.FocalPlaneSpacingUnknown { // API 2.6
		v.focal_plane_spacing_unknown = 1
	}
	writeOut(unsafe.Pointer(out), unsafe.Pointer(&v), unsafe.Sizeof(v))
	return statusOK
}

//export wr_channel_info_get
func wr_channel_info_get(h C.wr_slide, index, c C.int32_t, out *C.wr_channel_info) C.int {
	if st := checkStruct(unsafe.Pointer(out), minChannelInfo, "wr_channel_info"); st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	p, st := pyramid(e.slide, index)
	if st != statusOK {
		return st
	}
	if c < 0 || int(c) >= len(p.Channels) {
		return fail(errRange, fmt.Sprintf("wsireader: channel %d of %d", c, len(p.Channels)))
	}
	ch := p.Channels[c]
	v := C.wr_channel_info{
		samples:     C.int32_t(ch.Samples),
		bits_stored: C.int32_t(ch.BitsStored),
		component:   C.int32_t(ch.Component),
	}
	name := truncateUTF8(ch.Name, len(v.name)-1) // the rest of v.name stays NUL
	for i := 0; i < len(name); i++ {
		v.name[i] = C.char(name[i])
	}
	if ch.Color != nil {
		v.has_color = 1
		v.color_rgb = [3]C.uint8_t{C.uint8_t(ch.Color.R), C.uint8_t(ch.Color.G), C.uint8_t(ch.Color.B)}
	}
	writeOut(unsafe.Pointer(out), unsafe.Pointer(&v), unsafe.Sizeof(v))
	return statusOK
}

//export wr_focal_plane_info_get
func wr_focal_plane_info_get(h C.wr_slide, index, z C.int32_t, out *C.wr_focal_plane_info) C.int {
	if st := checkStruct(unsafe.Pointer(out), minFocalPlaneInfo, "wr_focal_plane_info"); st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	p, st := pyramid(e.slide, index)
	if st != statusOK {
		return st
	}
	if z < 0 || int(z) >= len(p.FocalPlanes) {
		return fail(errRange, fmt.Sprintf("wsireader: focal plane %d of %d", z, len(p.FocalPlanes)))
	}
	v := C.wr_focal_plane_info{offset_microns: C.double(p.FocalPlanes[z].OffsetMicrons)}
	writeOut(unsafe.Pointer(out), unsafe.Pointer(&v), unsafe.Sizeof(v))
	return statusOK
}

//export wr_region_info_get
func wr_region_info_get(h C.wr_slide, index, r C.int32_t, out *C.wr_region_info) C.int {
	if st := checkStructSince(unsafe.Pointer(out), minRegionInfo, "wr_region_info", "2.7"); st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	p, st := pyramid(e.slide, index)
	if st != statusOK {
		return st
	}
	if r < 0 || int(r) >= len(p.Regions) {
		return fail(errRange, fmt.Sprintf("wsireader: region %d of %d", r, len(p.Regions)))
	}
	reg := p.Regions[r]
	v := C.wr_region_info{
		x:      C.int32_t(reg.Origin.X),
		y:      C.int32_t(reg.Origin.Y),
		width:  C.int32_t(reg.Size.W),
		height: C.int32_t(reg.Size.H),
	}
	writeOut(unsafe.Pointer(out), unsafe.Pointer(&v), unsafe.Sizeof(v))
	return statusOK
}

//export wr_plane_get
func wr_plane_get(h C.wr_slide, index, c, z C.int32_t, out *C.wr_plane) C.int {
	if out == nil {
		return fail(errArg, "wsireader: wr_plane_get: out is NULL")
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	p, st := pyramid(e.slide, index)
	if st != statusOK {
		return st
	}
	pl, err := p.Plane(int(c), int(z))
	if err != nil {
		return failErr(err) // ErrPlaneOutOfRange: WR_ERR_RANGE
	}
	ph, st := childHandle(e, kindPlane, pl, nil)
	if st != statusOK {
		return st
	}
	*out = C.wr_plane(ph)
	return statusOK
}

//export wr_default_plane
func wr_default_plane(h C.wr_slide, out *C.wr_plane) C.int {
	if out == nil {
		return fail(errArg, "wsireader: wr_default_plane: out is NULL")
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	ph, st := childHandle(e, kindPlane, e.slide.Default(), nil)
	if st != statusOK {
		return st
	}
	*out = C.wr_plane(ph)
	return statusOK
}

//export wr_plane_info_get
func wr_plane_info_get(h C.wr_plane, out *C.wr_plane_info) C.int {
	if st := checkStruct(unsafe.Pointer(out), minPlaneInfo, "wr_plane_info"); st != statusOK {
		return st
	}
	e, p, st := acquirePlane(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	f := p.Format()
	v := C.wr_plane_info{
		pyramid:     C.int32_t(pyramidIndex(e.slide, p.Pyramid())),
		c:           C.int32_t(p.C),
		z:           C.int32_t(p.Z),
		samples:     C.int32_t(f.Samples),
		bits:        C.int32_t(f.Bits),
		level_count: C.int32_t(len(p.Levels)),
	}
	writeOut(unsafe.Pointer(out), unsafe.Pointer(&v), unsafe.Sizeof(v))
	return statusOK
}

//export wr_level_get
func wr_level_get(h C.wr_plane, index C.int32_t, out *C.wr_level) C.int {
	if out == nil {
		return fail(errArg, "wsireader: wr_level_get: out is NULL")
	}
	e, p, st := acquirePlane(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	l, err := p.Level(int(index))
	if err != nil {
		return failErr(err) // ErrLevelOutOfRange: WR_ERR_RANGE
	}
	lh, st := childHandle(e, kindLevel, p, l)
	if st != statusOK {
		return st
	}
	*out = C.wr_level(lh)
	return statusOK
}

//export wr_level_info_get
func wr_level_info_get(h C.wr_level, out *C.wr_level_info) C.int {
	if st := checkStruct(unsafe.Pointer(out), minLevelInfo, "wr_level_info"); st != statusOK {
		return st
	}
	e, l, st := acquireLevel(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	sg := l.StitchedGrid()
	tileMax, _ := l.KnownTileMaxSize() // 0 when only reading the file would tell (#213)
	v := C.wr_level_info{
		width: C.int32_t(l.Size.W), height: C.int32_t(l.Size.H),
		tile_w: C.int32_t(l.TileSize.W), tile_h: C.int32_t(l.TileSize.H),
		grid_w: C.int32_t(l.Grid.W), grid_h: C.int32_t(l.Grid.H),
		stitched_grid_w: C.int32_t(sg.W), stitched_grid_h: C.int32_t(sg.H),
		overlap_mode:   C.int32_t(overlapCode(l.OverlapMode)),
		tile_overlap_x: C.int32_t(l.TileOverlap.X), tile_overlap_y: C.int32_t(l.TileOverlap.Y),
		compression: C.int32_t(compressionCode(l.Compression)),
		downsample:  C.double(l.Downsample),
		mpp_x:       C.double(l.MPP.X), mpp_y: C.double(l.MPP.Y),
		tile_max_bytes: C.uint64_t(max(tileMax, 0)),
	}
	writeOut(unsafe.Pointer(out), unsafe.Pointer(&v), unsafe.Sizeof(v))
	return statusOK
}

//export wr_level_tile_max_bytes
func wr_level_tile_max_bytes(h C.wr_level, out *C.uint64_t) C.int {
	if out == nil {
		return fail(errArg, "wsireader: wr_level_tile_max_bytes: out is NULL")
	}
	e, l, st := acquireLevel(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	*out = C.uint64_t(max(l.TileMaxSize(), 0))
	return statusOK
}

//export wr_level_index_state
func wr_level_index_state(h C.wr_level, out *C.int32_t) C.int {
	if out == nil {
		return fail(errArg, "wsireader: wr_level_index_state: out is NULL")
	}
	e, l, st := acquireLevel(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	*out = C.int32_t(indexStateCodes[l.IndexState()])
	return statusOK
}

//export wr_level_index
func wr_level_index(h C.wr_level, cancel *C.int32_t) C.int {
	e, l, st := acquireLevel(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	if l.IndexState() != wsireader.IndexNeeded {
		return statusOK // nothing to index; Warm's page warming isn't this call's
	}
	ctx := context.Background()
	if cancel != nil {
		var stop func()
		ctx, stop = cancelOnFlag((*int32)(unsafe.Pointer(cancel)))
		defer stop()
	}
	if err := l.WarmContext(ctx); err != nil {
		return failErr(err)
	}
	return statusOK
}

// cancelOnFlag returns a context cancelled once *flag is nonzero, which a
// goroutine checks every cancelPoll until stop. stop waits for that
// goroutine, so the C caller's flag is never read after the call returns.
func cancelOnFlag(flag *int32) (ctx context.Context, stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	if atomic.LoadInt32(flag) != 0 {
		cancel()
		return ctx, func() {}
	}
	exited := make(chan struct{})
	cancelWatchers.Add(1)
	go func() {
		defer close(exited)
		defer cancelWatchers.Add(-1)
		t := time.NewTicker(cancelPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if atomic.LoadInt32(flag) != 0 {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, func() {
		cancel()
		<-exited
	}
}

// cancelPoll is how often wr_level_index checks its cancel flag.
const cancelPoll = 2 * time.Millisecond

// cancelWatchers counts the flag watchers running (tests: none after stop).
var cancelWatchers atomic.Int32

//export wr_tiff_tags_json
func wr_tiff_tags_json(h C.wr_level, dst *C.char, capacity C.size_t, outLen *C.size_t) C.int {
	e, l, st := acquireLevel(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	tags, ok := l.TIFFTags()
	if !ok {
		return fail(errUnsupported, "wsireader: this level has no TIFF tags")
	}
	b, err := tiffTagsJSON(tags)
	if err != nil {
		return failErr(err)
	}
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, b, true)
}

// ---- tiles & regions ----

//export wr_tile_raw
func wr_tile_raw(h C.wr_level, x, y C.int32_t, dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	if outLen == nil {
		return fail(errArg, "wsireader: out_len is NULL")
	}
	e, l, st := acquireLevel(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	b, err := l.Tile(int(x), int(y))
	if err != nil {
		return failErr(err)
	}
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, b, false)
}

//export wr_tile_location_get
func wr_tile_location_get(h C.wr_level, x, y C.int32_t, out *C.wr_tile_location) C.int {
	if st := checkStruct(unsafe.Pointer(out), minTileLocation, "wr_tile_location"); st != statusOK {
		return st
	}
	e, l, st := acquireLevel(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	loc, err := l.TileLocation(int(x), int(y))
	if err != nil {
		return failErr(err)
	}
	v := C.wr_tile_location{
		source: C.int32_t(loc.Source),
		offset: C.int64_t(loc.Offset),
		length: C.int64_t(loc.Length),
	}
	writeOut(unsafe.Pointer(out), unsafe.Pointer(&v), unsafe.Sizeof(v))
	return statusOK
}

//export wr_tile_prefix
func wr_tile_prefix(h C.wr_level, dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	e, l, st := acquireLevel(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, l.TilePrefix(), false)
}

//export wr_source_count
func wr_source_count(h C.wr_slide, outCount *C.int32_t) C.int {
	if outCount == nil {
		return fail(errArg, "wsireader: out_count is NULL")
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	*outCount = C.int32_t(len(e.slide.Sources()))
	return statusOK
}

//export wr_source_path
func wr_source_path(h C.wr_slide, index C.int32_t, dst *C.char, capacity C.size_t, outLen *C.size_t) C.int {
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	src := e.slide.Sources()
	if index < 0 || int(index) >= len(src) {
		return fail(errRange, fmt.Sprintf("wsireader: source %d of %d", index, len(src)))
	}
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, []byte(src[index]), true)
}

//export wr_tile_decoded
func wr_tile_decoded(h C.wr_level, x, y C.int32_t, opts *C.wr_decode_opts, px *C.wr_pixels) C.int {
	return levelPixels(h, opts, px, nil, func(l *wsireader.Level, o []wsireader.DecodeOption) (*decoder.Image, error) {
		return l.DecodedTile(int(x), int(y), o...)
	})
}

//export wr_tile_stitched
func wr_tile_stitched(h C.wr_level, x, y C.int32_t, opts *C.wr_decode_opts, px *C.wr_pixels) C.int {
	return levelPixels(h, opts, px, nil, func(l *wsireader.Level, o []wsireader.DecodeOption) (*decoder.Image, error) {
		return l.StitchedTile(int(x), int(y), o...)
	})
}

//export wr_read_region
func wr_read_region(h C.wr_level, x, y C.int64_t, w, ht C.int32_t, opts *C.wr_decode_opts, px *C.wr_pixels) C.int {
	if w <= 0 || ht <= 0 {
		return fail(errArg, "wsireader: wr_read_region: w and h must be positive")
	}
	size := &wsireader.Size{W: int(w), H: int(ht)}
	return levelPixels(h, opts, px, size, func(l *wsireader.Level, o []wsireader.DecodeOption) (*decoder.Image, error) {
		return l.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: int(x), Y: int(y)}, Size: *size}, o...)
	})
}

// levelPixels is the shared body of the level-scoped pixel calls. known,
// when non-nil, is the output size at scale 1, letting a size query skip
// the decode.
func levelPixels(h C.wr_level, opts *C.wr_decode_opts, px *C.wr_pixels,
	known *wsireader.Size, read func(*wsireader.Level, []wsireader.DecodeOption) (*decoder.Image, error)) C.int {
	if st := checkPixels(px); st != statusOK {
		return st
	}
	d, st := parseDecodeOpts(opts)
	if st != statusOK {
		return st
	}
	e, l, st := acquireLevel(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	f, st := d.resolvePlane(l.Plane())
	if st != statusOK {
		return st
	}
	d = d.forSource(profiled(l.Plane().Format()))
	if st := checkSRGB(e, d); st != statusOK {
		return st
	}
	if px.data == nil && known != nil && d.scale == 1 {
		return query(px, known.W, known.H, f)
	}
	src, err := read(l, d.options(f))
	if err != nil {
		return failErr(err)
	}
	return emit(e, src, d, px)
}

//export wr_read_region_scaled
func wr_read_region_scaled(h C.wr_plane, x, y, w, ht C.int64_t, outW, outH C.int32_t, opts *C.wr_decode_opts, px *C.wr_pixels) C.int {
	if w <= 0 || ht <= 0 || outW <= 0 || outH <= 0 {
		return fail(errArg, "wsireader: wr_read_region_scaled: sizes must be positive")
	}
	if st := checkPixels(px); st != statusOK {
		return st
	}
	d, st := parseDecodeOpts(opts)
	if st != statusOK {
		return st
	}
	e, p, st := acquirePlane(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	f, st := d.resolvePlane(p)
	if st != statusOK {
		return st
	}
	d = d.forSource(profiled(p.Format()))
	if st := checkSRGB(e, d); st != statusOK {
		return st
	}
	if px.data == nil {
		return query(px, int(outW), int(outH), f)
	}
	src := wsireader.Region{Origin: wsireader.Point{X: int(x), Y: int(y)}, Size: wsireader.Size{W: int(w), H: int(ht)}}
	out, err := p.ReadRegionScaled(src, wsireader.Size{W: int(outW), H: int(outH)}, d.options(f)...)
	if err != nil {
		return failErr(err)
	}
	return emit(e, out, d, px)
}

// ---- channels: display settings and composites (API 2.1) ----

//export wr_display_defaults
func wr_display_defaults(h C.wr_slide, index, z C.int32_t, out *C.wr_channel_display, capacity C.int32_t, count *C.int32_t) C.int {
	if count == nil {
		return fail(errArg, "wsireader: wr_display_defaults: count is NULL")
	}
	if capacity < 0 {
		return fail(errArg, "wsireader: wr_display_defaults: cap is negative")
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	p, st := pyramid(e.slide, index)
	if st != statusOK {
		return st
	}
	d, err := p.DisplayDefaults(int(z))
	if err != nil {
		return failErr(err)
	}
	*count = C.int32_t(len(d))
	if out == nil {
		return statusOK
	}
	if int(capacity) < len(d) {
		return fail(errBuffer, fmt.Sprintf("wsireader: wr_display_defaults: cap %d is less than the %d channels", capacity, len(d)))
	}
	stride, st := structArray(unsafe.Pointer(out), len(d), minChannelDisplay, "wr_channel_display", "2.1")
	if st != statusOK {
		return st
	}
	for i, cd := range d {
		v := cDisplay(cd)
		writeOut(unsafe.Add(unsafe.Pointer(out), uintptr(i)*stride), unsafe.Pointer(&v), unsafe.Sizeof(v))
	}
	return statusOK
}

//export wr_render_composite
func wr_render_composite(h C.wr_slide, index, z C.int32_t, x, y, w, ht C.int64_t, outW, outH C.int32_t,
	d *C.wr_channel_display, n, mode C.int32_t, px *C.wr_pixels) C.int {
	if w <= 0 || ht <= 0 || outW <= 0 || outH <= 0 {
		return fail(errArg, "wsireader: wr_render_composite: sizes must be positive")
	}
	if st := checkPixels(px); st != statusOK {
		return st
	}
	cm, ok := combineFromCode(int32(mode))
	if !ok {
		return fail(errArg, fmt.Sprintf("wsireader: wr_render_composite: unknown mode %d", mode))
	}
	disp, st := readDisplays(d, n)
	if st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	p, st := pyramid(e.slide, index)
	if st != statusOK {
		return st
	}
	src := wsireader.Region{Origin: wsireader.Point{X: int(x), Y: int(y)}, Size: wsireader.Size{W: int(w), H: int(ht)}}
	out := wsireader.Size{W: int(outW), H: int(outH)}
	// The core's own checks, so a size query fails exactly where the
	// render would.
	if err := p.CheckComposite(int(z), src, out, disp, cm); err != nil {
		return failErr(err)
	}
	if px.data == nil {
		return query(px, int(outW), int(outH), decoder.RGB8)
	}
	img, err := p.RenderComposite(int(z), src, out, disp, cm)
	if err != nil {
		return failErr(err)
	}
	return emit(e, img, decodeOpts{}, px) // not color: no WR_DECODE_SRGB
}

// cDisplay is cd as a wr_channel_display, struct_size set.
func cDisplay(cd wsireader.ChannelDisplay) C.wr_channel_display {
	var v C.wr_channel_display
	v.struct_size = C.uint32_t(unsafe.Sizeof(v))
	v.channel = C.int32_t(cd.Channel)
	v.color_rgb = [3]C.uint8_t{C.uint8_t(cd.Color.R), C.uint8_t(cd.Color.G), C.uint8_t(cd.Color.B)}
	v.visible = cbool(cd.Visible)
	v.start, v.end = C.double(cd.Start), C.double(cd.End)
	v.min, v.max = C.double(cd.Min), C.double(cd.Max)
	return v
}

// readDisplays reads the caller's n display entries at d. A visible
// entry's window must be finite (WR_ERR_ARG); channels are checked against
// the pyramid by checkComposite.
func readDisplays(d *C.wr_channel_display, n C.int32_t) ([]wsireader.ChannelDisplay, C.int) {
	if n < 0 {
		return nil, fail(errArg, "wsireader: wr_render_composite: n is negative")
	}
	if n > 0 && d == nil {
		return nil, fail(errArg, "wsireader: wr_render_composite: d is NULL")
	}
	stride, st := structArray(unsafe.Pointer(d), int(n), minChannelDisplay, "wr_channel_display", "2.1")
	if st != statusOK {
		return nil, st
	}
	out := make([]wsireader.ChannelDisplay, n)
	for i := range out {
		var v C.wr_channel_display
		readIn(unsafe.Pointer(&v), unsafe.Add(unsafe.Pointer(d), uintptr(i)*stride), unsafe.Sizeof(v))
		cd := wsireader.ChannelDisplay{
			Channel: int(v.channel),
			Color:   wsireader.RGB{R: uint8(v.color_rgb[0]), G: uint8(v.color_rgb[1]), B: uint8(v.color_rgb[2])},
			Start:   float64(v.start), End: float64(v.end),
			Min: float64(v.min), Max: float64(v.max),
			Visible: v.visible != 0,
		}
		if cd.Visible && (!finite(cd.Start) || !finite(cd.End)) {
			return nil, fail(errArg, fmt.Sprintf("wsireader: wr_channel_display[%d]: start and end must be finite", i))
		}
		out[i] = cd
	}
	return out, statusOK
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// ---- rendered & associated images ----

// checkFitBounds validates a thumbnail/macro fit box. As in RenderThumbnail
// and RenderMacro, 0 leaves an axis unconstrained; at least one must be set.
func checkFitBounds(maxW, maxH C.int32_t, fn string) C.int {
	if maxW < 0 || maxH < 0 || (maxW == 0 && maxH == 0) {
		return fail(errArg, "wsireader: "+fn+": max_w and max_h must be >= 0, with at least one positive")
	}
	return statusOK
}

// slidePixels is the shared body of the slide-scoped pixel calls. source
// gives the output's native format (what samples = bits = 0 asks for) and
// whether the slide's ICC profile describes its pixels (if not,
// WR_DECODE_SRGB is a no-op). size reports the output size without
// rendering, so a size query (data == NULL) answers from it instead of
// running render (opentile-go#146); it fails exactly where render's sizing
// would. The output size does not depend on wr_decode_opts.scale, which
// these calls ignore.
func slidePixels(h C.wr_slide, opts *C.wr_decode_opts, px *C.wr_pixels,
	source func(*wsireader.Slide) (native decoder.PixelFormat, profiled bool),
	size func(*wsireader.Slide) (wsireader.Size, error),
	render func(*wsireader.Slide, decodeOpts, decoder.PixelFormat) (*decoder.Image, error)) C.int {
	if st := checkPixels(px); st != statusOK {
		return st
	}
	d, st := parseDecodeOpts(opts)
	if st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	native, prof := source(e.slide)
	f, st := d.resolve(native)
	if st != statusOK {
		return st
	}
	d = d.forSource(prof)
	if st := checkSRGB(e, d); st != statusOK {
		return st
	}
	if px.data == nil {
		sz, err := size(e.slide)
		if err != nil {
			return failErr(err)
		}
		return query(px, sz.W, sz.H, f)
	}
	out, err := render(e.slide, d, f)
	if err != nil {
		return failErr(err)
	}
	return emit(e, out, d, px)
}

// compositeThumbnail reports whether s.RenderThumbnail renders the
// composite of pyramid 0's channels (Pyramid.RenderThumbnail's rule: more
// than one channel, or a 1-sample one) rather than the default plane.
func compositeThumbnail(s *wsireader.Slide) bool {
	return s.Default().Pyramid().RendersComposite()
}

// thumbnailSource is wr_thumbnail's source: a composite is RGB8 and holds
// signal, not colors the profile describes; otherwise the default plane.
func thumbnailSource(s *wsireader.Slide) (decoder.PixelFormat, bool) {
	if compositeThumbnail(s) {
		return decoder.RGB8, false
	}
	f := s.Default().Format()
	return f, profiled(f)
}

// macroSource is wr_macro's: the tissue from the default plane, as RGB at
// that plane's bit depth (16 bits never narrow to 8).
func macroSource(s *wsireader.Slide) (decoder.PixelFormat, bool) {
	f := s.Default().Format()
	return rgbOf(f), profiled(f)
}

// rgbOf is RGB at f's bit depth: RGB16 for 16-bit samples, else RGB8.
func rgbOf(f decoder.PixelFormat) decoder.PixelFormat {
	if f.Bits == 16 {
		return decoder.RGB16
	}
	return decoder.RGB8
}

//export wr_thumbnail
func wr_thumbnail(h C.wr_slide, maxW, maxH C.int32_t, opts *C.wr_decode_opts, px *C.wr_pixels) C.int {
	if st := checkFitBounds(maxW, maxH, "wr_thumbnail"); st != statusOK {
		return st
	}
	bounds := wsireader.Size{W: int(maxW), H: int(maxH)}
	return slidePixels(h, opts, px, thumbnailSource,
		func(s *wsireader.Slide) (wsireader.Size, error) { return s.ThumbnailSize(bounds) },
		func(s *wsireader.Slide, d decodeOpts, f decoder.PixelFormat) (*decoder.Image, error) {
			return s.RenderThumbnail(bounds, d.options(f)...)
		})
}

//export wr_macro
func wr_macro(h C.wr_slide, maxW, maxH C.int32_t, opts *C.wr_decode_opts, px *C.wr_pixels) C.int {
	if st := checkFitBounds(maxW, maxH, "wr_macro"); st != statusOK {
		return st
	}
	bounds := wsireader.Size{W: int(maxW), H: int(maxH)}
	return slidePixels(h, opts, px, macroSource,
		func(s *wsireader.Slide) (wsireader.Size, error) { return s.MacroSize(bounds) },
		func(s *wsireader.Slide, d decodeOpts, f decoder.PixelFormat) (*decoder.Image, error) {
			// The core converts only the tissue under WithSRGB, leaving the
			// white background at 255 (opentile-go#147); emit then sees ColorManaged and
			// doesn't convert the whole canvas again.
			o := d.options(f)
			if d.srgb {
				o = append(o, wsireader.WithSRGB())
			}
			return s.RenderMacro(bounds, o...)
		})
}

//export wr_associated_info_get
func wr_associated_info_get(h C.wr_slide, index C.int32_t, out *C.wr_associated_info) C.int {
	if st := checkStruct(unsafe.Pointer(out), minAssociatedInfo, "wr_associated_info"); st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	a, st := associated(e.slide, index)
	if st != statusOK {
		return st
	}
	sz := a.Size()
	src, icc := e.slide.AssociatedColor(a)
	v := C.wr_associated_info{
		width: C.int32_t(sz.W), height: C.int32_t(sz.H),
		compression:  C.int32_t(compressionCode(a.Compression())),
		color_source: C.int32_t(colorSourceCode(src)),
		icc_size:     C.uint64_t(len(icc)),
	}
	t := string(a.Type())
	if len(t) > len(v._type)-1 {
		t = t[:len(v._type)-1]
	}
	for i := 0; i < len(t); i++ {
		v._type[i] = C.char(t[i])
	}
	writeOut(unsafe.Pointer(out), unsafe.Pointer(&v), unsafe.Sizeof(v))
	return statusOK
}

//export wr_associated_decode
func wr_associated_decode(h C.wr_slide, index C.int32_t, opts *C.wr_decode_opts, px *C.wr_pixels) C.int {
	if st := checkPixels(px); st != statusOK {
		return st
	}
	d, st := parseDecodeOpts(opts)
	if st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	a, st := associated(e.slide, index)
	if st != statusOK {
		return st
	}
	f, st := d.resolve(decoder.RGB8)
	if st != statusOK {
		return st
	}
	// WR_DECODE_SRGB follows the profile that describes the image, its own
	// or the slide's (wsireader.Slide.DecodeAssociated): fail up front,
	// before a size query, only when that one can't be applied.
	if d.srgb {
		if err := e.slide.CheckAssociatedSRGB(a); err != nil {
			return failErr(err)
		}
	}
	if px.data == nil && d.scale == 1 {
		sz := a.Size()
		return query(px, sz.W, sz.H, f)
	}
	do := d.options(f)
	if d.srgb {
		do = append(do, wsireader.WithSRGB())
	}
	out, err := e.slide.DecodeAssociated(a, do...)
	if err != nil {
		return failErr(err)
	}
	// emit must not convert again: out is already sRGB when it had a
	// profile, and must stay unconverted when it hadn't.
	d.srgb = false
	return emit(e, out, d, px)
}

//export wr_associated_raw
func wr_associated_raw(h C.wr_slide, index C.int32_t, dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	if outLen == nil {
		return fail(errArg, "wsireader: out_len is NULL")
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	a, st := associated(e.slide, index)
	if st != statusOK {
		return st
	}
	b, err := a.Bytes()
	if err != nil {
		return failErr(err)
	}
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, b, false)
}

//export wr_associated_icc_profile
func wr_associated_icc_profile(h C.wr_slide, index C.int32_t, dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	if outLen == nil {
		return fail(errArg, "wsireader: out_len is NULL")
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	a, st := associated(e.slide, index)
	if st != statusOK {
		return st
	}
	_, icc := e.slide.AssociatedColor(a)
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, icc, false)
}

//export wr_associated_srgb_check
func wr_associated_srgb_check(h C.wr_slide, index C.int32_t) C.int {
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	a, st := associated(e.slide, index)
	if st != statusOK {
		return st
	}
	if err := e.slide.CheckAssociatedSRGB(a); err != nil {
		return failErr(err)
	}
	return statusOK
}

//export wr_associated_tiff_tags_json
func wr_associated_tiff_tags_json(h C.wr_slide, index C.int32_t, dst *C.char, capacity C.size_t, outLen *C.size_t) C.int {
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	a, st := associated(e.slide, index)
	if st != statusOK {
		return st
	}
	tags, ok := a.TIFFTags()
	if !ok {
		return fail(errUnsupported, "wsireader: this associated image has no TIFF tags")
	}
	b, err := tiffTagsJSON(tags)
	if err != nil {
		return failErr(err)
	}
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, b, true)
}
