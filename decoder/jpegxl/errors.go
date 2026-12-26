package jpegxl

import "errors"

// ErrNoJPEGReconstruction is returned by ReconstructJPEG for a codestream
// without JPEG reconstruction data (no jbrd box): it was encoded from
// pixels, not recompressed from a JPEG, or the data was dropped.
var ErrNoJPEGReconstruction = errors.New("decoder/jpegxl: no JPEG reconstruction data")
