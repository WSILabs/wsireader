//go:build cgo && !nocgo

// Package jpeg implements the JPEG decoder via libjpeg-turbo.
// TIFF Compression=7. Supports IDCT-time scale factors 1, 2, 4, 8.
//
// Output is RGB8 or RGBA8 from any JPEG, and Gray8 from a 1-component
// (grayscale) JPEG only: its one component is the stored sample. Gray8 from
// a color JPEG would be a lossy conversion and fails with
// decoder.ErrUnsupportedPixelFormat.
package jpeg

/*
#cgo pkg-config: libturbojpeg
#include <stdlib.h>
#include <turbojpeg.h>
*/
import "C"

import (
	"fmt"
	"sync"
	"unsafe"

	"github.com/wsilabs/wsireader/decoder"
)

func init() {
	decoder.Register(&factory{})
}

type factory struct{}

func (f *factory) Name() string                  { return "jpeg" }
func (f *factory) TIFFCompressionTags() []uint16 { return []uint16{7} }
func (f *factory) New() decoder.Decoder          { return newCGODecoder() }

// Inspect reads the JPEG header (up to SOF) via tjDecompressHeader3 without
// decoding the scan (opentile-go#41). Baseline/progressive DCT JPEG is always lossy
// and 8-bit; the component count and color encoding come from the detected
// colorspace.
func (f *factory) Inspect(src []byte) (decoder.CodestreamInfo, error) {
	if len(src) == 0 {
		return decoder.CodestreamInfo{}, fmt.Errorf("decoder/jpeg: empty src: %w", decoder.ErrCorruptInput)
	}
	h := C.tjInitDecompress()
	if h == nil {
		return decoder.CodestreamInfo{}, fmt.Errorf("decoder/jpeg: tjInitDecompress failed")
	}
	defer C.tjDestroy(h)
	var w, hgt, subsamp, colorspace C.int
	if rc := C.tjDecompressHeader3(h,
		(*C.uchar)(unsafe.Pointer(&src[0])), C.ulong(len(src)),
		&w, &hgt, &subsamp, &colorspace); rc != 0 {
		return decoder.CodestreamInfo{}, fmt.Errorf("decoder/jpeg: tjDecompressHeader3: %s: %w",
			C.GoString(C.tjGetErrorStr2(h)), decoder.ErrCorruptInput)
	}
	// tjDecompressHeader3 can report success with zero dimensions on truncated
	// input (observed on Linux libjpeg-turbo) — treat that as corrupt, matching
	// the Decode path.
	if w <= 0 || hgt <= 0 {
		return decoder.CodestreamInfo{}, fmt.Errorf("decoder/jpeg: inspect: invalid dimensions %dx%d: %w", int(w), int(hgt), decoder.ErrCorruptInput)
	}
	ci := decoder.CodestreamInfo{BitDepth: 8, Lossless: decoder.LosslessNo}
	switch colorspace {
	case C.TJCS_GRAY:
		ci.Components, ci.ColorEncoding = 1, decoder.ColorGrayscale
		ci.DecodedColorSpace = decoder.ColorGrayscale
	case C.TJCS_RGB:
		ci.Components, ci.ColorEncoding = 3, decoder.ColorRGB
		ci.DecodedColorSpace = decoder.ColorRGB
	case C.TJCS_YCbCr:
		ci.Components, ci.ColorEncoding = 3, decoder.ColorYCbCr
		ci.DecodedColorSpace = decoder.ColorRGB // libjpeg-turbo converts YCbCr→RGB
	case C.TJCS_CMYK, C.TJCS_YCCK:
		ci.Components, ci.ColorEncoding = 4, decoder.ColorUnknown
		ci.DecodedColorSpace = decoder.ColorUnknown
	default:
		ci.Components, ci.ColorEncoding = 3, decoder.ColorUnknown
		ci.DecodedColorSpace = decoder.ColorUnknown
	}
	switch subsamp {
	case C.TJSAMP_444:
		ci.ChromaSubsampling = decoder.Subsampling444
	case C.TJSAMP_422:
		ci.ChromaSubsampling = decoder.Subsampling422
	case C.TJSAMP_420:
		ci.ChromaSubsampling = decoder.Subsampling420
	case C.TJSAMP_440:
		ci.ChromaSubsampling = decoder.Subsampling440
	case C.TJSAMP_411:
		ci.ChromaSubsampling = decoder.Subsampling411
	case C.TJSAMP_GRAY:
		ci.ChromaSubsampling = decoder.SubsamplingNone
	default:
		ci.ChromaSubsampling = decoder.SubsamplingUnknown
	}
	return ci, nil
}

type cgoDecoder struct {
	mu     sync.Mutex
	handle C.tjhandle
	closed bool
}

func newCGODecoder() *cgoDecoder {
	return &cgoDecoder{handle: C.tjInitDecompress()}
}

func (d *cgoDecoder) Decode(src []byte, opts decoder.DecodeOptions) (*decoder.Image, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, fmt.Errorf("decoder/jpeg: decoder closed")
	}
	if len(src) == 0 {
		return nil, fmt.Errorf("decoder/jpeg: empty src: %w", decoder.ErrCorruptInput)
	}

	scale := opts.Scale
	if scale == 0 {
		scale = 1
	}
	if scale != 1 && scale != 2 && scale != 4 && scale != 8 {
		return nil, fmt.Errorf("decoder/jpeg: scale=%d (want 1,2,4,8): %w", scale, decoder.ErrUnsupportedScale)
	}
	// Gray8 is the one format a grayscale JPEG gives that a color one
	// doesn't; it is checked against the header below.
	format := opts.Format
	if format != decoder.Gray8 {
		var err error
		if format, err = decoder.ResolveRGB8(opts.Format); err != nil {
			return nil, fmt.Errorf("decoder/jpeg: %w", err)
		}
	}

	// Read JPEG header to get full-resolution dimensions.
	var srcW, srcH, subsamp, colorspace C.int
	if rc := C.tjDecompressHeader3(d.handle,
		(*C.uchar)(unsafe.Pointer(&src[0])),
		C.ulong(len(src)),
		&srcW, &srcH, &subsamp, &colorspace); rc != 0 {
		return nil, fmt.Errorf("decoder/jpeg: tjDecompressHeader3: %s: %w",
			C.GoString(C.tjGetErrorStr2(d.handle)), decoder.ErrCorruptInput)
	}
	if format == decoder.Gray8 && colorspace != C.TJCS_GRAY {
		return nil, fmt.Errorf("decoder/jpeg: %w: Gray8 from a %d-component color JPEG (RGB8 or RGBA8 only)",
			decoder.ErrUnsupportedPixelFormat, componentsOf(colorspace))
	}

	// Compute scaled output dimensions: ceil(srcDim / scale).
	// This matches libjpeg-turbo's TJSCALED(dim, {1, scale}) behavior.
	outW := (int(srcW) + scale - 1) / scale
	outH := (int(srcH) + scale - 1) / scale

	// tjDecompressHeader3 can report success with zero dimensions on some
	// malformed/truncated inputs (observed on Linux libjpeg-turbo); guard
	// before allocating/indexing so &dst.Pix[0] can't panic on an empty
	// image.
	if outW <= 0 || outH <= 0 {
		return nil, fmt.Errorf("decoder/jpeg: invalid dimensions %dx%d: %w", outW, outH, decoder.ErrCorruptInput)
	}

	pixelFormat, bpp := C.int(C.TJPF_RGB), 3
	switch format {
	case decoder.RGBA8:
		pixelFormat, bpp = C.TJPF_RGBA, 4
	case decoder.Gray8:
		pixelFormat, bpp = C.TJPF_GRAY, 1
	}

	// A caller's Dst must hold the decoded format: libjpeg-turbo writes
	// outH rows of outW*bpp bytes at Dst's row pitch, and a wrong format
	// or a short buffer would label or overrun it.
	stride := outW * bpp
	var dst *decoder.Image
	if opts.Dst == nil {
		dst = decoder.NewImageFormat(outW, outH, format)
	} else {
		if opts.Dst.Width != outW || opts.Dst.Height != outH {
			return nil, fmt.Errorf("decoder/jpeg: dst %dx%d != decoded %dx%d: %w",
				opts.Dst.Width, opts.Dst.Height, outW, outH, decoder.ErrDestinationSize)
		}
		dst = opts.Dst
		switch {
		case dst.Format.IsZero():
			dst.Format = format
		case dst.Format != format:
			return nil, fmt.Errorf("decoder/jpeg: %w: dst is %v, decoding to %v",
				decoder.ErrUnsupportedPixelFormat, dst.Format, format)
		}
		if dst.Stride == 0 {
			dst.Stride = stride
		}
		if dst.Stride < stride || len(dst.Pix) < dst.Stride*(outH-1)+stride {
			return nil, fmt.Errorf("decoder/jpeg: dst stride %d, %d bytes: too small for %dx%d %v: %w",
				dst.Stride, len(dst.Pix), outW, outH, format, decoder.ErrDestinationSize)
		}
		stride = dst.Stride
	}

	if rc := C.tjDecompress2(d.handle,
		(*C.uchar)(unsafe.Pointer(&src[0])),
		C.ulong(len(src)),
		(*C.uchar)(unsafe.Pointer(&dst.Pix[0])),
		C.int(outW),
		C.int(stride),
		C.int(outH),
		pixelFormat,
		0); rc != 0 {
		return nil, fmt.Errorf("decoder/jpeg: tjDecompress2: %s: %w",
			C.GoString(C.tjGetErrorStr2(d.handle)), decoder.ErrCorruptInput)
	}
	return dst, nil
}

// componentsOf is the component count of a JPEG colorspace, for messages.
func componentsOf(cs C.int) int {
	switch cs {
	case C.TJCS_GRAY:
		return 1
	case C.TJCS_CMYK, C.TJCS_YCCK:
		return 4
	}
	return 3
}

func (d *cgoDecoder) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	C.tjDestroy(d.handle)
	d.closed = true
	return nil
}
