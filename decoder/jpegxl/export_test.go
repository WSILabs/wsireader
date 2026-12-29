//go:build cgo && !nocgo && !nojxl

package jpegxl

// For the external tests (package jpegxl_test), which read the JPEG XL
// tiles of slides through the wsireader package; it imports this one, so
// they can't be in package jpegxl.
type (
	LibjxlFrame     = libjxlFrame
	LibjxlFrameList = libjxlFrameList
)

var (
	LibjxlFrames = libjxlFrames
	CheckHeaders = checkHeaders
	LibjxlICC    = libjxlICC
)
