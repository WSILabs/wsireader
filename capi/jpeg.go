package main

// JPEG tiles and JPEG XL reconstruction (API 2.8, #156): byte operations
// for reversible JPEG XL archives. They take no handle.

/*
#include <stddef.h>
#include <stdint.h>
*/
import "C"

import (
	"errors"
	"unsafe"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/decoder/jpegxl"
)

// inBytes is a caller's (pointer, length) as a slice of the caller's
// memory, valid for the call; ok is false for a NULL pointer with a
// nonzero length.
func inBytes(p *C.uint8_t, n C.size_t) (b []byte, ok bool) {
	if n == 0 {
		return nil, true
	}
	if p == nil {
		return nil, false
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(p)), int(n)), true
}

// twoInputs runs op on two caller buffers and writes its result.
func twoInputs(a *C.uint8_t, aLen C.size_t, b *C.uint8_t, bLen C.size_t,
	dst *C.uint8_t, capacity C.size_t, outLen *C.size_t, op func(a, b []byte) ([]byte, error)) C.int {
	if outLen == nil {
		return fail(errArg, "wsireader: out_len is NULL")
	}
	x, ok1 := inBytes(a, aLen)
	y, ok2 := inBytes(b, bLen)
	if !ok1 || !ok2 {
		return fail(errArg, "wsireader: NULL input with a nonzero length")
	}
	out, err := op(x, y)
	if err != nil {
		*outLen = 0
		return failErr(err)
	}
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, out, false)
}

//export wr_jpeg_splice
func wr_jpeg_splice(prefix *C.uint8_t, prefixLen C.size_t, body *C.uint8_t, bodyLen C.size_t,
	dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	return twoInputs(prefix, prefixLen, body, bodyLen, dst, capacity, outLen, wsireader.SpliceJPEGTile)
}

//export wr_jpeg_unsplice
func wr_jpeg_unsplice(prefix *C.uint8_t, prefixLen C.size_t, jpeg *C.uint8_t, jpegLen C.size_t,
	dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	return twoInputs(prefix, prefixLen, jpeg, jpegLen, dst, capacity, outLen, wsireader.UnspliceJPEGTile)
}

//export wr_jpeg_referenced_tables
func wr_jpeg_referenced_tables(prefix *C.uint8_t, prefixLen C.size_t, tile *C.uint8_t, tileLen C.size_t,
	dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	return twoInputs(prefix, prefixLen, tile, tileLen, dst, capacity, outLen, wsireader.ReferencedJPEGTables)
}

//export wr_jpegxl_reconstruct
func wr_jpegxl_reconstruct(src *C.uint8_t, srcLen C.size_t, width, height C.int32_t,
	dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	if outLen == nil {
		return fail(errArg, "wsireader: out_len is NULL")
	}
	if width <= 0 || height <= 0 || width > 65535 || height > 65535 {
		*outLen = 0
		return fail(errArg, "wsireader: width and height must be 1 to 65535")
	}
	b, ok := inBytes(src, srcLen)
	if !ok {
		return fail(errArg, "wsireader: NULL input with a nonzero length")
	}
	out, err := jpegxl.ReconstructJPEG(b, int(width), int(height))
	if err != nil {
		*outLen = 0
		if errors.Is(err, decoder.ErrDestinationSize) {
			// Not the expected tile: as a reader reports a tile whose
			// header doesn't fit it.
			return fail(errCorrupt, err.Error())
		}
		return failErr(err)
	}
	return writeBytes(unsafe.Pointer(dst), capacity, outLen, out, false)
}

//export wr_jpegxl_add_digest
func wr_jpegxl_add_digest(jxl *C.uint8_t, jxlLen C.size_t, jpeg *C.uint8_t, jpegLen C.size_t,
	dst *C.uint8_t, capacity C.size_t, outLen *C.size_t) C.int {
	return twoInputs(jxl, jxlLen, jpeg, jpegLen, dst, capacity, outLen, jpegxl.AddJPEGDigest)
}

//export wr_jpegxl_has_reconstruction
func wr_jpegxl_has_reconstruction(src *C.uint8_t, srcLen C.size_t, out *C.int32_t) C.int {
	if out == nil {
		return fail(errArg, "wsireader: out is NULL")
	}
	b, ok := inBytes(src, srcLen)
	if !ok {
		return fail(errArg, "wsireader: NULL input with a nonzero length")
	}
	*out = cbool(jpegxl.HasJPEGReconstruction(b))
	return statusOK
}
