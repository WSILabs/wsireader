package main

// Helpers for the Go tests, which can't use cgo themselves (cgo isn't
// supported in _test.go files): they call the exported functions with C
// structs in C memory and hand back Go values. Nothing here is exported to
// C.

/*
#include <stdlib.h>
#include <string.h>
#include "wsireader.h"
#include "internal.h"
*/
import "C"

import (
	"sync/atomic"
	"unsafe"

	"github.com/wsilabs/wsireader"
)

// testPixels is a wr_pixels after a call: its output fields and, unless the
// call was a size query, a copy of the buffer.
type testPixels struct {
	status                int
	width, height, stride int
	samples, bits         int
	colorManaged          bool
	data                  []byte
}

// testOpts are wr_decode_opts fields; a nil *testOpts passes NULL.
type testOpts struct {
	samples, bits int32
	flags         uint32
}

// callPixels runs call with o and a wr_pixels in C memory: a size query
// when capacity < 0, else a buffer of capacity bytes with row pitch stride
// (0 = tight).
func callPixels(o *testOpts, capacity, stride int, call func(*C.wr_decode_opts, *C.wr_pixels) C.int) testPixels {
	px := (*C.wr_pixels)(C.calloc(1, C.size_t(unsafe.Sizeof(C.wr_pixels{}))))
	defer C.free(unsafe.Pointer(px))
	px.struct_size = C.uint32_t(unsafe.Sizeof(*px))
	px.stride = C.int32_t(stride)
	if capacity >= 0 {
		px.data = (*C.uint8_t)(C.malloc(C.size_t(max(capacity, 1))))
		defer C.free(unsafe.Pointer(px.data))
		C.memset(unsafe.Pointer(px.data), 0xAB, C.size_t(max(capacity, 1)))
		px.capacity = C.size_t(capacity)
	}
	var op *C.wr_decode_opts
	if o != nil {
		op = (*C.wr_decode_opts)(C.calloc(1, C.size_t(unsafe.Sizeof(C.wr_decode_opts{}))))
		defer C.free(unsafe.Pointer(op))
		op.struct_size = C.uint32_t(unsafe.Sizeof(*op))
		op.samples, op.bits, op.flags = C.int32_t(o.samples), C.int32_t(o.bits), C.uint32_t(o.flags)
	}
	r := testPixels{status: int(call(op, px))}
	r.width, r.height, r.stride = int(px.width), int(px.height), int(px.stride)
	r.samples, r.bits = int(px.samples), int(px.bits)
	r.colorManaged = px.color_managed != 0
	if capacity >= 0 && r.status == statusOK {
		r.data = C.GoBytes(unsafe.Pointer(px.data), C.int(capacity))
	}
	return r
}

func testPlaneGet(s uint64, pyramid, c, z int32) (uint64, int) {
	var pl C.wr_plane
	st := wr_plane_get(C.wr_slide(s), C.int32_t(pyramid), C.int32_t(c), C.int32_t(z), &pl)
	return uint64(pl), int(st)
}

func testLevelGet(pl uint64, level int32) (uint64, int) {
	var lv C.wr_level
	st := wr_level_get(C.wr_plane(pl), C.int32_t(level), &lv)
	return uint64(lv), int(st)
}

// testTileMax returns tile_max_bytes from wr_level_info_get, then from
// wr_level_tile_max_bytes, with each call's status.
func testTileMax(lv uint64) (info uint64, infoStatus int, direct uint64, directStatus int) {
	out := (*C.wr_level_info)(C.calloc(1, C.size_t(unsafe.Sizeof(C.wr_level_info{}))))
	defer C.free(unsafe.Pointer(out))
	out.struct_size = C.uint32_t(unsafe.Sizeof(*out))
	infoStatus = int(wr_level_info_get(C.wr_level(lv), out))
	var n C.uint64_t
	directStatus = int(wr_level_tile_max_bytes(C.wr_level(lv), &n))
	return uint64(out.tile_max_bytes), infoStatus, uint64(n), directStatus
}

// testIndexCacheSet, testIndexCacheGet and testIndexCacheClear call the
// frame-index cache's controls (API 2.10).
func testIndexCacheSet(bytes int64) int {
	return int(wr_dicom_index_cache_memory_set(C.int64_t(bytes)))
}

func testIndexCacheGet() (int64, int) {
	var n C.int64_t
	st := wr_dicom_index_cache_memory_get(&n)
	return int64(n), int(st)
}

func testIndexCacheGetNull() int { return int(wr_dicom_index_cache_memory_get(nil)) }

func testIndexCacheClear() int { return int(wr_dicom_index_cache_clear()) }

// testIndexCacheDirSet passes dir to wr_dicom_index_cache_dir_set, or NULL
// when null.
func testIndexCacheDirSet(dir string, null bool) int {
	if null {
		return int(wr_dicom_index_cache_dir_set(nil))
	}
	c := C.CString(dir)
	defer C.free(unsafe.Pointer(c))
	return int(wr_dicom_index_cache_dir_set(c))
}

// testIndexCacheString reads wr_dicom_index_cache_dir_get, or
// wr_dicom_index_cache_default_dir when dflt, with a size query first.
func testIndexCacheString(dflt bool) (string, int) {
	call := func(dst *C.char, capacity C.size_t, n *C.size_t) C.int {
		if dflt {
			return wr_dicom_index_cache_default_dir(dst, capacity, n)
		}
		return wr_dicom_index_cache_dir_get(dst, capacity, n)
	}
	var n C.size_t
	if st := call(nil, 0, &n); st != statusOK {
		return "", int(st)
	}
	buf := (*C.char)(C.malloc(n + 1))
	defer C.free(unsafe.Pointer(buf))
	st := call(buf, n+1, &n)
	return C.GoStringN(buf, C.int(n)), int(st)
}

func testIndexCacheDiskSet(bytes int64) int {
	return int(wr_dicom_index_cache_disk_set(C.int64_t(bytes)))
}

func testIndexCacheDiskGet() (int64, int) {
	var n C.int64_t
	st := wr_dicom_index_cache_disk_get(&n)
	return int64(n), int(st)
}

// testIndexState calls wr_level_index_state.
func testIndexState(lv uint64) (int32, int) {
	var s C.int32_t
	st := wr_level_index_state(C.wr_level(lv), &s)
	return int32(s), int(st)
}

func testIndexStateNull(lv uint64) int { return int(wr_level_index_state(C.wr_level(lv), nil)) }

// testLevelIndex calls wr_level_index with a cancel flag in C memory, set
// to flag first, or NULL when null; set, if not nil, receives a function
// that sets the flag from another goroutine during the call.
func testLevelIndex(lv uint64, flag int32, null bool, set chan<- func()) int {
	if null {
		return int(wr_level_index(C.wr_level(lv), nil))
	}
	p := (*C.int32_t)(C.malloc(C.size_t(unsafe.Sizeof(C.int32_t(0)))))
	defer C.free(unsafe.Pointer(p))
	*p = C.int32_t(flag)
	if set != nil {
		set <- func() { atomic.StoreInt32((*int32)(unsafe.Pointer(p)), 1) }
	}
	return int(wr_level_index(C.wr_level(lv), p))
}

// testTileMaxNull calls wr_level_tile_max_bytes with a NULL out.
func testTileMaxNull(lv uint64) int { return int(wr_level_tile_max_bytes(C.wr_level(lv), nil)) }

func testReadRegion(lv uint64, x, y int64, w, h int32, o *testOpts, capacity int) testPixels {
	return testReadRegionStride(lv, x, y, w, h, o, capacity, 0)
}

// testReadRegionStride is testReadRegion with a caller row pitch.
func testReadRegionStride(lv uint64, x, y int64, w, h int32, o *testOpts, capacity, stride int) testPixels {
	return callPixels(o, capacity, stride, func(op *C.wr_decode_opts, px *C.wr_pixels) C.int {
		return wr_read_region(C.wr_level(lv), C.int64_t(x), C.int64_t(y), C.int32_t(w), C.int32_t(h), op, px)
	})
}

func testTileDecoded(lv uint64, x, y int32, o *testOpts, capacity int) testPixels {
	return callPixels(o, capacity, 0, func(op *C.wr_decode_opts, px *C.wr_pixels) C.int {
		return wr_tile_decoded(C.wr_level(lv), C.int32_t(x), C.int32_t(y), op, px)
	})
}

func testTileStitched(lv uint64, x, y int32, o *testOpts, capacity int) testPixels {
	return callPixels(o, capacity, 0, func(op *C.wr_decode_opts, px *C.wr_pixels) C.int {
		return wr_tile_stitched(C.wr_level(lv), C.int32_t(x), C.int32_t(y), op, px)
	})
}

func testMacro(s uint64, maxW, maxH int32, o *testOpts, capacity int) testPixels {
	return callPixels(o, capacity, 0, func(op *C.wr_decode_opts, px *C.wr_pixels) C.int {
		return wr_macro(C.wr_slide(s), C.int32_t(maxW), C.int32_t(maxH), op, px)
	})
}

// testChannelInfo is wr_channel_info_get's samples and bits_stored.
func testChannelInfo(s uint64, pyramid, c int32) (samples, bitsStored, status int) {
	v := C.wr_channel_info{struct_size: C.uint32_t(unsafe.Sizeof(C.wr_channel_info{}))}
	st := wr_channel_info_get(C.wr_slide(s), C.int32_t(pyramid), C.int32_t(c), &v)
	return int(v.samples), int(v.bits_stored), int(st)
}

// testPyramidInfo is wr_pyramid_info_get's focal plane count and nominal
// focal plane.
func testPyramidInfo(s uint64, pyramid int32) (focalPlanes, nominal, status int) {
	v := C.wr_pyramid_info{struct_size: C.uint32_t(unsafe.Sizeof(C.wr_pyramid_info{}))}
	st := wr_pyramid_info_get(C.wr_slide(s), C.int32_t(pyramid), &v)
	return int(v.focal_plane_count), int(v.nominal_focal_plane), int(st)
}

// testSlideRotation is wr_slide_info_get's rotations (API 2.3): slide and
// label degrees and sources, and what a 2.0-sized struct gets in them (the
// fields untouched, so all 7).
func testSlideRotation(s uint64) (got, old [4]int, status int) {
	v := C.wr_slide_info{struct_size: C.uint32_t(unsafe.Sizeof(C.wr_slide_info{}))}
	st := wr_slide_info_get(C.wr_slide(s), &v)
	o := C.wr_slide_info{struct_size: C.uint32_t(C.sizeof_wr__slide_info_v2_0),
		slide_rotation: 7, slide_rotation_source: 7, label_rotation: 7, label_rotation_source: 7}
	if st2 := wr_slide_info_get(C.wr_slide(s), &o); st2 != statusOK {
		return got, old, int(st2)
	}
	got = [4]int{int(v.slide_rotation), int(v.slide_rotation_source), int(v.label_rotation), int(v.label_rotation_source)}
	old = [4]int{int(o.slide_rotation), int(o.slide_rotation_source), int(o.label_rotation), int(o.label_rotation_source)}
	return got, old, int(st)
}

// testPyramidEDF is wr_pyramid_info_get's extended_depth_of_field (API
// 2.2), and what a 2.0-sized struct gets: the field untouched.
func testPyramidEDF(s uint64, pyramid int32) (edf, edfOld, status int) {
	v := C.wr_pyramid_info{struct_size: C.uint32_t(unsafe.Sizeof(C.wr_pyramid_info{}))}
	st := wr_pyramid_info_get(C.wr_slide(s), C.int32_t(pyramid), &v)
	old := C.wr_pyramid_info{struct_size: C.uint32_t(C.sizeof_wr__pyramid_info_v2_0), extended_depth_of_field: 7}
	if st2 := wr_pyramid_info_get(C.wr_slide(s), C.int32_t(pyramid), &old); st2 != statusOK {
		return 0, 0, int(st2)
	}
	return int(v.extended_depth_of_field), int(old.extended_depth_of_field), int(st)
}

// testPyramidEDFProvenance is wr_pyramid_info_get's edf_focal_planes and
// edf_focal_plane_spacing_microns (API 2.4), and what a 2.2-sized struct
// gets: extended_depth_of_field, and the two new fields untouched. The 2.2
// size ends at extended_depth_of_field, from that field's offset, so the
// test doesn't follow the new fields if they move.
func testPyramidEDFProvenance(s uint64, pyramid int32) (n int, spacing float64, edf22, nOld int, spacingOld float64, status int) {
	v := C.wr_pyramid_info{struct_size: C.uint32_t(unsafe.Sizeof(C.wr_pyramid_info{}))}
	st := wr_pyramid_info_get(C.wr_slide(s), C.int32_t(pyramid), &v)
	old := C.wr_pyramid_info{
		struct_size:                     C.uint32_t(unsafe.Offsetof(v.extended_depth_of_field) + unsafe.Sizeof(v.extended_depth_of_field)),
		extended_depth_of_field:         7,
		edf_focal_planes:                7,
		edf_focal_plane_spacing_microns: 7.5,
	}
	if st2 := wr_pyramid_info_get(C.wr_slide(s), C.int32_t(pyramid), &old); st2 != statusOK {
		return 0, 0, 0, 0, 0, int(st2)
	}
	return int(v.edf_focal_planes), float64(v.edf_focal_plane_spacing_microns), int(old.extended_depth_of_field),
		int(old.edf_focal_planes), float64(old.edf_focal_plane_spacing_microns), int(st)
}

// testPyramidSpacingUnknown is wr_pyramid_info_get's
// focal_plane_spacing_unknown (API 2.6), and what a 2.4-sized struct
// (ending at edf_focal_plane_spacing_microns) gets: untouched.
func testPyramidSpacingUnknown(s uint64, pyramid int32) (unknown, old, status int) {
	v := C.wr_pyramid_info{struct_size: C.uint32_t(unsafe.Sizeof(C.wr_pyramid_info{}))}
	st := wr_pyramid_info_get(C.wr_slide(s), C.int32_t(pyramid), &v)
	o := C.wr_pyramid_info{
		struct_size:                 C.uint32_t(unsafe.Offsetof(v.focal_plane_spacing_unknown)),
		focal_plane_spacing_unknown: 7,
	}
	if st2 := wr_pyramid_info_get(C.wr_slide(s), C.int32_t(pyramid), &o); st2 != statusOK {
		return 0, 0, int(st2)
	}
	return int(v.focal_plane_spacing_unknown), int(o.focal_plane_spacing_unknown), int(st)
}

// testPyramidRegionCount is wr_pyramid_info_get's region_count (API 2.7),
// and what a 2.6-sized struct (ending at reserved0, the 2.6 tail padding)
// gets: untouched.
func testPyramidRegionCount(s uint64, pyramid int32) (count, old, status int) {
	v := C.wr_pyramid_info{struct_size: C.uint32_t(unsafe.Sizeof(C.wr_pyramid_info{}))}
	st := wr_pyramid_info_get(C.wr_slide(s), C.int32_t(pyramid), &v)
	o := C.wr_pyramid_info{
		struct_size:  C.uint32_t(unsafe.Offsetof(v.region_count)),
		region_count: 7,
	}
	if st2 := wr_pyramid_info_get(C.wr_slide(s), C.int32_t(pyramid), &o); st2 != statusOK {
		return 0, 0, int(st2)
	}
	return int(v.region_count), int(o.region_count), int(st)
}

// testRegionInfo is wr_region_info_get's rectangle, with struct_size size
// (0: the full struct).
func testRegionInfo(s uint64, pyramid, r int32, size uintptr) (x, y, w, h, status int) {
	if size == 0 {
		size = unsafe.Sizeof(C.wr_region_info{})
	}
	v := C.wr_region_info{struct_size: C.uint32_t(size)}
	st := wr_region_info_get(C.wr_slide(s), C.int32_t(pyramid), C.int32_t(r), &v)
	return int(v.x), int(v.y), int(v.width), int(v.height), int(st)
}

// testFocalPlaneInfo is wr_focal_plane_info_get's offset.
func testFocalPlaneInfo(s uint64, pyramid, z int32) (offset float64, status int) {
	v := C.wr_focal_plane_info{struct_size: C.uint32_t(unsafe.Sizeof(C.wr_focal_plane_info{}))}
	st := wr_focal_plane_info_get(C.wr_slide(s), C.int32_t(pyramid), C.int32_t(z), &v)
	return float64(v.offset_microns), int(st)
}

// testAssociatedInfo is wr_associated_info_get's type and size.
func testAssociatedInfo(s uint64, index int32) (typ string, w, h, status int) {
	v := C.wr_associated_info{struct_size: C.uint32_t(unsafe.Sizeof(C.wr_associated_info{}))}
	st := wr_associated_info_get(C.wr_slide(s), C.int32_t(index), &v)
	return C.GoString(&v._type[0]), int(v.width), int(v.height), int(st)
}

// testAssociatedDecode is wr_associated_decode (see callPixels).
func testAssociatedDecode(s uint64, index int32, o *testOpts, capacity, stride int) testPixels {
	return callPixels(o, capacity, stride, func(op *C.wr_decode_opts, px *C.wr_pixels) C.int {
		return wr_associated_decode(C.wr_slide(s), C.int32_t(index), op, px)
	})
}

// testDefaultPlane is wr_default_plane.
func testDefaultPlane(s uint64) (uint64, int) {
	var pl C.wr_plane
	st := wr_default_plane(C.wr_slide(s), &pl)
	return uint64(pl), int(st)
}

// testPlaneZ is wr_plane_info_get's channel and focal plane.
func testPlaneZ(pl uint64) (c, z, status int) {
	v := C.wr_plane_info{struct_size: C.uint32_t(unsafe.Sizeof(C.wr_plane_info{}))}
	st := wr_plane_info_get(C.wr_plane(pl), &v)
	return int(v.c), int(v.z), int(st)
}

// testPlaneInfo is wr_plane_info_get's samples and bits.
func testPlaneInfo(pl uint64) (samples, bits, status int) {
	v := C.wr_plane_info{struct_size: C.uint32_t(unsafe.Sizeof(C.wr_plane_info{}))}
	st := wr_plane_info_get(C.wr_plane(pl), &v)
	return int(v.samples), int(v.bits), int(st)
}

func testReadRegionScaled(pl uint64, src wsireader.Region, out wsireader.Size, o *testOpts, capacity int) testPixels {
	return callPixels(o, capacity, 0, func(op *C.wr_decode_opts, px *C.wr_pixels) C.int {
		return wr_read_region_scaled(C.wr_plane(pl), C.int64_t(src.Origin.X), C.int64_t(src.Origin.Y),
			C.int64_t(src.Size.W), C.int64_t(src.Size.H), C.int32_t(out.W), C.int32_t(out.H), op, px)
	})
}

func testThumbnail(s uint64, maxW, maxH int32, o *testOpts, capacity int) testPixels {
	return callPixels(o, capacity, 0, func(op *C.wr_decode_opts, px *C.wr_pixels) C.int {
		return wr_thumbnail(C.wr_slide(s), C.int32_t(maxW), C.int32_t(maxH), op, px)
	})
}

// testDisplays is a C array of wr_channel_display: n elements spaced
// stride bytes apart (0 = sizeof), each with struct_size stride, the bytes
// past the library's struct filled with 0xAB.
type testDisplays struct {
	p      unsafe.Pointer
	n      int
	stride uintptr
}

func newTestDisplays(n int, stride uintptr) *testDisplays {
	if stride == 0 {
		stride = unsafe.Sizeof(C.wr_channel_display{})
	}
	size := max(uintptr(n)*stride, 1)
	t := &testDisplays{p: C.malloc(C.size_t(size)), n: n, stride: stride}
	C.memset(t.p, 0xAB, C.size_t(size))
	for i := 0; i < n; i++ {
		t.setSize(i, uint32(stride))
	}
	return t
}

func (t *testDisplays) free() { C.free(t.p) }

func (t *testDisplays) elem(i int) unsafe.Pointer { return unsafe.Add(t.p, uintptr(i)*t.stride) }

func (t *testDisplays) setSize(i int, size uint32) { *(*C.uint32_t)(t.elem(i)) = C.uint32_t(size) }

func (t *testDisplays) size(i int) uint32 { return uint32(*(*C.uint32_t)(t.elem(i))) }

// set writes cd into element i, as much of it as the element's stride
// holds, keeping its struct_size.
func (t *testDisplays) set(i int, cd wsireader.ChannelDisplay) {
	v := cDisplay(cd)
	size := t.size(i)
	C.memcpy(t.elem(i), unsafe.Pointer(&v), C.size_t(min(t.stride, unsafe.Sizeof(v))))
	t.setSize(i, size)
}

// get reads element i (as much as the library's struct has).
func (t *testDisplays) get(i int) wsireader.ChannelDisplay {
	var v C.wr_channel_display
	C.memcpy(unsafe.Pointer(&v), t.elem(i), C.size_t(min(t.stride, unsafe.Sizeof(v))))
	return wsireader.ChannelDisplay{
		Channel: int(v.channel),
		Color:   wsireader.RGB{R: uint8(v.color_rgb[0]), G: uint8(v.color_rgb[1]), B: uint8(v.color_rgb[2])},
		Start:   float64(v.start), End: float64(v.end),
		Min: float64(v.min), Max: float64(v.max),
		Visible: v.visible != 0,
	}
}

// tail returns element i's bytes past the library's struct.
func (t *testDisplays) tail(i int) []byte {
	lib := unsafe.Sizeof(C.wr_channel_display{})
	if t.stride <= lib {
		return nil
	}
	return C.GoBytes(unsafe.Add(t.elem(i), lib), C.int(t.stride-lib))
}

// testDisplayDefaults calls wr_display_defaults with out = d (nil: NULL) and
// cap; count NULL when nullCount.
func testDisplayDefaults(s uint64, pyramid, z int32, d *testDisplays, capacity int32, nullCount bool) (count int32, status int) {
	var out *C.wr_channel_display
	if d != nil {
		out = (*C.wr_channel_display)(d.p)
	}
	c := C.int32_t(-7)
	cp := &c
	if nullCount {
		cp = nil
	}
	st := wr_display_defaults(C.wr_slide(s), C.int32_t(pyramid), C.int32_t(z), out, C.int32_t(capacity), cp)
	return int32(c), int(st)
}

// testRenderComposite calls wr_render_composite with the n entries of d
// (nil: NULL).
func testRenderComposite(s uint64, pyramid, z int32, src wsireader.Region, out wsireader.Size,
	d *testDisplays, n, mode int32, capacity, stride int) testPixels {
	var dp *C.wr_channel_display
	if d != nil {
		dp = (*C.wr_channel_display)(d.p)
	}
	return callPixels(nil, capacity, stride, func(_ *C.wr_decode_opts, px *C.wr_pixels) C.int {
		return wr_render_composite(C.wr_slide(s), C.int32_t(pyramid), C.int32_t(z),
			C.int64_t(src.Origin.X), C.int64_t(src.Origin.Y), C.int64_t(src.Size.W), C.int64_t(src.Size.H),
			C.int32_t(out.W), C.int32_t(out.H), dp, C.int32_t(n), C.int32_t(mode), px)
	})
}

// testLastError is the calling thread's last error message. The tests lock
// their goroutine to a thread around a call and this.
func testLastError() string {
	var n C.size_t
	msg := C.wr__error_msg(&n)
	return C.GoStringN(msg, C.int(n))
}

func testSizeofChannelDisplay() uintptr { return unsafe.Sizeof(C.wr_channel_display{}) }

// raw returns element i's bytes, stride of them.
func (t *testDisplays) raw(i int) []byte { return C.GoBytes(t.elem(i), C.int(t.stride)) }

// testClose is wr_close.
func testClose(s uint64) int { return int(wr_close(C.wr_slide(s))) }

// cBytes copies b into C memory (nil for an empty b); free it after.
func cBytes(b []byte) *C.uint8_t {
	if len(b) == 0 {
		return nil
	}
	p := (*C.uint8_t)(C.malloc(C.size_t(len(b))))
	copy(unsafe.Slice((*byte)(unsafe.Pointer(p)), len(b)), b)
	return p
}

// testJPEGCall runs one of the API 2.8 byte functions ("splice",
// "unsplice", "referenced" with a and b; "reconstruct" with a, expecting
// the size w × h) with its inputs in C memory: a size query when capacity
// < 0, else a buffer of capacity bytes. It returns the status, *out_len and
// the output bytes.
func testJPEGCall(op string, a, b []byte, capacity int) (status, outLen int, out []byte) {
	return testJPEGCallSized(op, a, b, 0, 0, capacity)
}

func testJPEGCallSized(op string, a, b []byte, w, h int32, capacity int) (status, outLen int, out []byte) {
	pa, pb := cBytes(a), cBytes(b)
	defer C.free(unsafe.Pointer(pa))
	defer C.free(unsafe.Pointer(pb))
	var dst *C.uint8_t
	if capacity >= 0 {
		dst = (*C.uint8_t)(C.malloc(C.size_t(max(capacity, 1))))
		defer C.free(unsafe.Pointer(dst))
	}
	var n C.size_t
	var rc C.int
	switch op {
	case "splice":
		rc = wr_jpeg_splice(pa, C.size_t(len(a)), pb, C.size_t(len(b)), dst, C.size_t(max(capacity, 0)), &n)
	case "unsplice":
		rc = wr_jpeg_unsplice(pa, C.size_t(len(a)), pb, C.size_t(len(b)), dst, C.size_t(max(capacity, 0)), &n)
	case "referenced":
		rc = wr_jpeg_referenced_tables(pa, C.size_t(len(a)), pb, C.size_t(len(b)), dst, C.size_t(max(capacity, 0)), &n)
	case "reconstruct":
		rc = wr_jpegxl_reconstruct(pa, C.size_t(len(a)), C.int32_t(w), C.int32_t(h), dst, C.size_t(max(capacity, 0)), &n)
	case "digest":
		rc = wr_jpegxl_add_digest(pa, C.size_t(len(a)), pb, C.size_t(len(b)), dst, C.size_t(max(capacity, 0)), &n)
	}
	if rc == statusOK && dst != nil {
		out = C.GoBytes(unsafe.Pointer(dst), C.int(n))
	}
	return int(rc), int(n), out
}

// testJPEGNullInput calls wr_jpeg_splice with a NULL body of nonzero length.
func testJPEGNullInput() int {
	var n C.size_t
	return int(wr_jpeg_splice(nil, 0, nil, 5, nil, 0, &n))
}

// testJPEGXLHas is wr_jpegxl_has_reconstruction with src in C memory.
func testJPEGXLHas(src []byte) (has, status int) {
	p := cBytes(src)
	defer C.free(unsafe.Pointer(p))
	var out C.int32_t = 7
	st := wr_jpegxl_has_reconstruction(p, C.size_t(len(src)), &out)
	return int(out), int(st)
}
