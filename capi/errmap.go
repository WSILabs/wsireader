package main

import (
	"context"
	"errors"
	"io/fs"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/decoder/jpegxl"
)

// Status codes; must match WR_* in wsireader.h (checked by header_test.go).
const (
	statusOK       = 0
	errGeneric     = -1
	errHandle      = -2
	errArg         = -3
	errBuffer      = -4
	errRange       = -5
	errFormat      = -6
	errIO          = -7
	errCodec       = -8
	errCorrupt     = -9
	errUnsupported = -10
	errSparse      = -11
	errNotStored   = -12
	errCancelled   = -13
)

// errorCodes maps Go errors to status codes; first errors.Is match wins.
var errorCodes = []struct {
	err  error
	code int
}{
	{wsireader.ErrLevelOutOfRange, errRange},
	{wsireader.ErrImageIndexOutOfRange, errRange},
	{wsireader.ErrPyramidOutOfRange, errRange},
	{wsireader.ErrPlaneOutOfRange, errRange},
	{wsireader.ErrTileOutOfBounds, errRange},
	{wsireader.ErrRegionEmpty, errRange},
	{wsireader.ErrDICOMSeriesNotFound, errRange},
	{wsireader.ErrUnsupportedFormat, errFormat},
	{wsireader.ErrDICOMConflict, errFormat},
	{wsireader.ErrInvalidTIFF, errFormat},
	{decoder.ErrCodecUnavailable, errCodec}, // also wsireader.ErrCGORequired (same value)
	{wsireader.ErrCodecNotRegistered, errCodec},
	{wsireader.ErrUnsupportedCompression, errCodec},
	{wsireader.ErrCorruptTile, errCorrupt},
	{decoder.ErrCorruptInput, errCorrupt},
	{wsireader.ErrBadJPEGBitstream, errCorrupt},
	{wsireader.ErrBadJPEGSplice, errCorrupt},
	{jpegxl.ErrNoJPEGReconstruction, errUnsupported},
	{jpegxl.ErrJPEGDigestMismatch, errCorrupt},
	{decoder.ErrUnsupportedScale, errUnsupported},
	{decoder.ErrUnsupportedPixelFormat, errUnsupported},
	{decoder.ErrMemoryLimit, errUnsupported},
	{wsireader.ErrTileSizeRequired, errUnsupported},
	{wsireader.ErrColorManagementUnavailable, errUnsupported},
	{wsireader.ErrICCProfileUnusable, errUnsupported},
	{wsireader.ErrSparseTile, errSparse},
	{wsireader.ErrTileNotStored, errNotStored},
	{context.Canceled, errCancelled},
	{context.DeadlineExceeded, errCancelled},
}

// codeOf classifies err into a status code.
func codeOf(err error) int {
	for _, m := range errorCodes {
		if errors.Is(err, m.err) {
			return m.code
		}
	}
	var pe *fs.PathError
	if errors.As(err, &pe) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		return errIO
	}
	return errGeneric
}
