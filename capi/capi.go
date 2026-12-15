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
	"fmt"
	"sync"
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

// ---- handle table ----

// entry is one open slide. inflight counts calls currently using it, so
// wr_close can wait for them before closing the slide.
type entry struct {
	slide    *wsireader.Slide
	inflight sync.WaitGroup
}

var (
	tableMu    sync.RWMutex
	table      = map[uint64]*entry{}
	nextHandle uint64
)

// acquire resolves h and pins it until release; the caller must defer
// e.release() when ok.
func acquire(h C.wr_slide) (e *entry, status C.int) {
	tableMu.RLock()
	e = table[uint64(h)]
	if e != nil {
		e.inflight.Add(1) // under the read lock: happens-before wr_close's Wait
	}
	tableMu.RUnlock()
	if e == nil {
		return nil, fail(errHandle, "wsireader: unknown or closed slide handle")
	}
	return e, statusOK
}

func (e *entry) release() { e.inflight.Done() }

// ---- struct / buffer helpers ----

// Smallest struct_size accepted for each struct: its API 1.0 sizeof, from
// the frozen layouts in internal.h. A caller built against an older header
// passes a smaller struct than this library's; it is accepted down to the
// 1.0 size (design §7).
const (
	minOpenOpts       = uintptr(C.sizeof_wr__open_opts_v1_0)
	minSlideInfo      = uintptr(C.sizeof_wr__slide_info_v1_0)
	minPyramidInfo    = uintptr(C.sizeof_wr__pyramid_info_v1_0)
	minLevelInfo      = uintptr(C.sizeof_wr__level_info_v1_0)
	minAssociatedInfo = uintptr(C.sizeof_wr__associated_info_v1_0)
	minDecodeOpts     = uintptr(C.sizeof_wr__decode_opts_v1_0)
	minImage          = uintptr(C.sizeof_wr__image_v1_0)
	minTileLocation   = uintptr(C.sizeof_wr__tile_location_v1_4) // added in 1.4
)

// checkStruct validates a caller struct's leading struct_size: at least the
// struct's API 1.0 size (minSize). Larger is fine (an older library than the
// caller's header) and so is smaller than this library's sizeof (a newer
// library than the caller's header).
func checkStruct(p unsafe.Pointer, minSize uintptr, name string) C.int {
	if p == nil {
		return fail(errArg, "wsireader: "+name+" is NULL")
	}
	if uintptr(*(*C.uint32_t)(p)) < minSize {
		return fail(errArg, "wsireader: "+name+".struct_size is smaller than its API 1.0 size")
	}
	return statusOK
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

// ---- decode options & images ----

type decodeOpts struct {
	format decoder.PixelFormat
	srgb   bool
	scale  int
	kernel int32
}

func parseDecodeOpts(p *C.wr_decode_opts) (decodeOpts, C.int) {
	d := decodeOpts{format: decoder.RGB8} // WR_PIXEL_RGB8, the default
	if p == nil {
		return d, statusOK
	}
	if st := checkStruct(unsafe.Pointer(p), minDecodeOpts, "wr_decode_opts"); st != statusOK {
		return d, st
	}
	var local C.wr_decode_opts
	readIn(unsafe.Pointer(&local), unsafe.Pointer(p), unsafe.Sizeof(local))
	p = &local
	switch p.pixel_format {
	case pixelRGB8:
		d.format = decoder.RGB8
	case pixelRGBA8:
		d.format = decoder.RGBA8
	default:
		return d, fail(errArg, "wsireader: unknown wr_decode_opts.pixel_format")
	}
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

func (d decodeOpts) options() []wsireader.DecodeOption {
	opts := []wsireader.DecodeOption{wsireader.WithFormat(d.format)}
	if d.scale > 1 {
		opts = append(opts, wsireader.WithScale(d.scale))
	}
	if k, ok := kernelCodes[d.kernel]; ok {
		opts = append(opts, wsireader.WithResampleKernel(k))
	}
	return opts
}

// checkImage validates an wr_image before any decode work.
func checkImage(img *C.wr_image) C.int {
	// Every wr_image field the library reads or writes is in the 1.0 layout,
	// which checkStruct guarantees the caller has (see internal.h before
	// adding one).
	if st := checkStruct(unsafe.Pointer(img), minImage, "wr_image"); st != statusOK {
		return st
	}
	if img.stride < 0 {
		return fail(errArg, "wsireader: wr_image.stride is negative")
	}
	return statusOK
}

// describe fills the output geometry of img for a w x h image in format f
// and returns the number of bytes required.
func describe(img *C.wr_image, w, h int, f decoder.PixelFormat) (need int, st C.int) {
	row := w * f.BytesPerPixel()
	stride := int(img.stride)
	if stride == 0 {
		stride = row
	} else if stride < row {
		return 0, fail(errArg, "wsireader: wr_image.stride is smaller than width * bytes per pixel")
	}
	img.width, img.height = C.int32_t(w), C.int32_t(h)
	img.stride = C.int32_t(stride)
	img.pixel_format = C.int32_t(pixelCode(f))
	img.color_managed = 0
	if h > 0 {
		need = stride*(h-1) + row
	}
	return need, statusOK
}

// query answers a data == NULL size query without decoding, when the
// output geometry is known up front.
func query(img *C.wr_image, w, h int, f decoder.PixelFormat) C.int {
	_, st := describe(img, w, h, f)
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

// emit copies a decoded image into the caller's wr_image (honoring its
// stride) and, for WR_DECODE_SRGB, converts the copy to sRGB with the
// slide's transform (wsireader.Slide.ToSRGB) when it has a profile;
// checkSRGB has already rejected a profile that can't be applied. A src
// already converted (an associated image, converted with its own profile
// by wsireader.Slide.DecodeAssociated) is copied as is and reported
// color-managed.
func emit(e *entry, src *decoder.Image, d decodeOpts, img *C.wr_image) C.int {
	need, st := describe(img, src.Width, src.Height, src.Format)
	if st != statusOK {
		return st
	}
	if img.data == nil {
		return statusOK
	}
	if int(img.capacity) < need {
		return fail(errBuffer, "wsireader: wr_image.capacity is too small")
	}
	if need == 0 {
		return statusOK
	}
	row := src.Width * src.Format.BytesPerPixel()
	stride := int(img.stride)
	dst := unsafe.Slice((*byte)(unsafe.Pointer(img.data)), need)
	for y := 0; y < src.Height; y++ {
		copy(dst[y*stride:y*stride+row], src.Pix[y*src.Stride:y*src.Stride+row])
	}
	if src.ColorManaged {
		img.color_managed = 1
	} else if d.srgb {
		view := decoder.Image{Width: src.Width, Height: src.Height, Stride: stride, Format: src.Format, Pix: dst}
		if e.slide.ToSRGB(&view) {
			img.color_managed = 1
		}
	}
	return statusOK
}

// plane resolves a C API 1.x pyramid index to that pyramid's plane of
// channel 0 at the nominal focal plane: the plane every 1.x read means.
func plane(s *wsireader.Slide, pyramid C.int32_t) (*wsireader.Plane, C.int) {
	pyr, err := s.Pyramid(int(pyramid))
	if err != nil {
		return nil, fail(errRange, "wsireader: pyramid index out of range")
	}
	p, err := pyr.Plane(0, pyr.NominalFocalPlane)
	if err != nil {
		return nil, failErr(err)
	}
	return p, statusOK
}

// level resolves (pyramid, level) on the pyramid's nominal plane.
func level(s *wsireader.Slide, pyramid, lvl C.int32_t) (*wsireader.Level, C.int) {
	p, st := plane(s, pyramid)
	if st != statusOK {
		return nil, st
	}
	l, err := p.Level(int(lvl))
	if err != nil {
		return nil, failErr(err)
	}
	return l, statusOK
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
		// API 1.2; readIn leaves it NULL for an older caller's struct.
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
	tableMu.Lock()
	nextHandle++
	h := nextHandle
	table[h] = &entry{slide: s}
	tableMu.Unlock()
	*out = C.wr_slide(h)
	return statusOK
}

//export wr_close
func wr_close(h C.wr_slide) C.int {
	tableMu.Lock()
	e := table[uint64(h)]
	delete(table, uint64(h))
	tableMu.Unlock()
	if e == nil {
		return fail(errHandle, "wsireader: unknown or closed slide handle")
	}
	e.inflight.Wait()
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

// ---- metadata ----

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
	}
	writeOut(unsafe.Pointer(out), unsafe.Pointer(&v), unsafe.Sizeof(v))
	return statusOK
}

//export wr_pyramid_info_get
func wr_pyramid_info_get(h C.wr_slide, pyramid C.int32_t, out *C.wr_pyramid_info) C.int {
	if st := checkStruct(unsafe.Pointer(out), minPyramidInfo, "wr_pyramid_info"); st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	p, st := plane(e.slide, pyramid)
	if st != statusOK {
		return st
	}
	v := C.wr_pyramid_info{level_count: C.int32_t(len(p.Levels))}
	writeOut(unsafe.Pointer(out), unsafe.Pointer(&v), unsafe.Sizeof(v))
	return statusOK
}

//export wr_level_info_get
func wr_level_info_get(h C.wr_slide, pyramid, lvl C.int32_t, out *C.wr_level_info) C.int {
	if st := checkStruct(unsafe.Pointer(out), minLevelInfo, "wr_level_info"); st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	l, st := level(e.slide, pyramid, lvl)
	if st != statusOK {
		return st
	}
	sg := l.StitchedGrid()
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
		focal_plane:    C.double(l.Plane().FocalPlane.OffsetMicrons),
		tile_max_bytes: C.uint64_t(max(l.TileMaxSize(), 0)),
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

//export wr_tiff_tags_json
func wr_tiff_tags_json(h C.wr_slide, pyramid, lvl C.int32_t, dst *C.char, capacity C.size_t, outLen *C.size_t) C.int {
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	l, st := level(e.slide, pyramid, lvl)
	if st != statusOK {
		return st
	}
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
func wr_tile_raw(h C.wr_slide, pyramid, lvl, x, y C.int32_t, dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	if outLen == nil {
		return fail(errArg, "wsireader: out_len is NULL")
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	l, st := level(e.slide, pyramid, lvl)
	if st != statusOK {
		return st
	}
	b, err := l.Tile(int(x), int(y))
	if err != nil {
		return failErr(err)
	}
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, b, false)
}

//export wr_tile_location_get
func wr_tile_location_get(h C.wr_slide, pyramid, lvl, x, y C.int32_t, out *C.wr_tile_location) C.int {
	if st := checkStruct(unsafe.Pointer(out), minTileLocation, "wr_tile_location"); st != statusOK {
		return st
	}
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	l, st := level(e.slide, pyramid, lvl)
	if st != statusOK {
		return st
	}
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
func wr_tile_prefix(h C.wr_slide, pyramid, lvl C.int32_t, dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	e, st := acquire(h)
	if st != statusOK {
		return st
	}
	defer e.release()
	l, st := level(e.slide, pyramid, lvl)
	if st != statusOK {
		return st
	}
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
func wr_tile_decoded(h C.wr_slide, pyramid, lvl, x, y C.int32_t, opts *C.wr_decode_opts, img *C.wr_image) C.int {
	return levelImage(h, pyramid, lvl, opts, img, nil, func(l *wsireader.Level, o []wsireader.DecodeOption) (*decoder.Image, error) {
		return l.DecodedTile(int(x), int(y), o...)
	})
}

//export wr_tile_stitched
func wr_tile_stitched(h C.wr_slide, pyramid, lvl, x, y C.int32_t, opts *C.wr_decode_opts, img *C.wr_image) C.int {
	return levelImage(h, pyramid, lvl, opts, img, nil, func(l *wsireader.Level, o []wsireader.DecodeOption) (*decoder.Image, error) {
		return l.StitchedTile(int(x), int(y), o...)
	})
}

//export wr_read_region
func wr_read_region(h C.wr_slide, pyramid, lvl C.int32_t, x, y C.int64_t, w, ht C.int32_t, opts *C.wr_decode_opts, img *C.wr_image) C.int {
	if w <= 0 || ht <= 0 {
		return fail(errArg, "wsireader: wr_read_region: w and h must be positive")
	}
	size := &wsireader.Size{W: int(w), H: int(ht)}
	return levelImage(h, pyramid, lvl, opts, img, size, func(l *wsireader.Level, o []wsireader.DecodeOption) (*decoder.Image, error) {
		return l.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: int(x), Y: int(y)}, Size: *size}, o...)
	})
}

// levelImage is the shared body of the level-scoped pixel calls. known,
// when non-nil, is the output size at scale 1, letting a size query skip
// the decode.
func levelImage(h C.wr_slide, pyramid, lvl C.int32_t, opts *C.wr_decode_opts, img *C.wr_image,
	known *wsireader.Size, read func(*wsireader.Level, []wsireader.DecodeOption) (*decoder.Image, error)) C.int {
	if st := checkImage(img); st != statusOK {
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
	if st := checkSRGB(e, d); st != statusOK {
		return st
	}
	l, st := level(e.slide, pyramid, lvl)
	if st != statusOK {
		return st
	}
	if img.data == nil && known != nil && d.scale == 1 {
		return query(img, known.W, known.H, d.format)
	}
	src, err := read(l, d.options())
	if err != nil {
		return failErr(err)
	}
	return emit(e, src, d, img)
}

//export wr_read_region_scaled
func wr_read_region_scaled(h C.wr_slide, pyramid C.int32_t, x, y, w, ht C.int64_t, outW, outH C.int32_t, opts *C.wr_decode_opts, img *C.wr_image) C.int {
	if w <= 0 || ht <= 0 || outW <= 0 || outH <= 0 {
		return fail(errArg, "wsireader: wr_read_region_scaled: sizes must be positive")
	}
	if st := checkImage(img); st != statusOK {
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
	if st := checkSRGB(e, d); st != statusOK {
		return st
	}
	p, st := plane(e.slide, pyramid)
	if st != statusOK {
		return st
	}
	if img.data == nil {
		return query(img, int(outW), int(outH), d.format)
	}
	src := wsireader.Region{Origin: wsireader.Point{X: int(x), Y: int(y)}, Size: wsireader.Size{W: int(w), H: int(ht)}}
	out, err := p.ReadRegionScaled(src, wsireader.Size{W: int(outW), H: int(outH)}, d.options()...)
	if err != nil {
		return failErr(err)
	}
	return emit(e, out, d, img)
}

// ---- rendered & associated images ----

// checkFitBounds validates a thumbnail/macro fit box. As in RenderThumbnail
// and RenderMacro, 0 leaves an axis unconstrained; at least one must be set.
func checkFitBounds(maxW, maxH C.int32_t, fn string) C.int {
	if maxW < 0 || maxH < 0 || (maxW == 0 && maxH == 0) {
		return fail(errArg, "wsireader: "+fn+": max_w and max_h must be >= 0, with at least one positive")
	}
	return statusOK
}

// slideImage is the shared body of the slide-scoped pixel calls. size reports
// the output size without rendering, so a size query (data == NULL) answers
// from it instead of running render (opentile-go#146); it fails exactly where render's
// sizing would. The output size does not depend on wr_decode_opts.scale,
// which these calls ignore.
func slideImage(h C.wr_slide, opts *C.wr_decode_opts, img *C.wr_image,
	size func(*wsireader.Slide) (wsireader.Size, error),
	render func(*wsireader.Slide, decodeOpts) (*decoder.Image, error)) C.int {
	if st := checkImage(img); st != statusOK {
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
	if st := checkSRGB(e, d); st != statusOK {
		return st
	}
	if img.data == nil {
		sz, err := size(e.slide)
		if err != nil {
			return failErr(err)
		}
		return query(img, sz.W, sz.H, d.format)
	}
	out, err := render(e.slide, d)
	if err != nil {
		return failErr(err)
	}
	return emit(e, out, d, img)
}

//export wr_thumbnail
func wr_thumbnail(h C.wr_slide, maxW, maxH C.int32_t, opts *C.wr_decode_opts, img *C.wr_image) C.int {
	if st := checkFitBounds(maxW, maxH, "wr_thumbnail"); st != statusOK {
		return st
	}
	bounds := wsireader.Size{W: int(maxW), H: int(maxH)}
	return slideImage(h, opts, img,
		func(s *wsireader.Slide) (wsireader.Size, error) { return s.ThumbnailSize(bounds) },
		func(s *wsireader.Slide, d decodeOpts) (*decoder.Image, error) {
			return s.RenderThumbnail(bounds, d.options()...)
		})
}

//export wr_macro
func wr_macro(h C.wr_slide, maxW, maxH C.int32_t, opts *C.wr_decode_opts, img *C.wr_image) C.int {
	if st := checkFitBounds(maxW, maxH, "wr_macro"); st != statusOK {
		return st
	}
	bounds := wsireader.Size{W: int(maxW), H: int(maxH)}
	return slideImage(h, opts, img,
		func(s *wsireader.Slide) (wsireader.Size, error) { return s.MacroSize(bounds) },
		func(s *wsireader.Slide, d decodeOpts) (*decoder.Image, error) {
			// The core converts only the tissue under WithSRGB, leaving the
			// white background at 255 (opentile-go#147); emit then sees ColorManaged and
			// doesn't convert the whole canvas again.
			o := d.options()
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
func wr_associated_decode(h C.wr_slide, index C.int32_t, opts *C.wr_decode_opts, img *C.wr_image) C.int {
	if st := checkImage(img); st != statusOK {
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
	// WR_DECODE_SRGB follows the profile that describes the image, its own
	// or the slide's (wsireader.Slide.DecodeAssociated): fail up front,
	// before a size query, only when that one can't be applied.
	if d.srgb {
		if err := e.slide.CheckAssociatedSRGB(a); err != nil {
			return failErr(err)
		}
	}
	if img.data == nil && d.scale == 1 {
		sz := a.Size()
		return query(img, sz.W, sz.H, d.format)
	}
	do := d.options()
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
	return emit(e, out, d, img)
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
