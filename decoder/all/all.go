// Package all blank-imports every decoder subpackage so all codecs
// register at init() time. Most consumers wanting "every codec
// available" should blank-import this package:
//
//	import _ "github.com/wsilabs/wsireader/decoder/all"
//
// Consumers wanting a smaller cgo footprint can blank-import only the
// codec subpackages they need.
package all

import (
	// Pure-Go decoders — always built.
	_ "github.com/wsilabs/wsireader/decoder/deflate"
	_ "github.com/wsilabs/wsireader/decoder/lzw"
	_ "github.com/wsilabs/wsireader/decoder/none"

	// cgo decoders — register stubs when not built.
	_ "github.com/wsilabs/wsireader/decoder/avif"
	_ "github.com/wsilabs/wsireader/decoder/htj2k"
	_ "github.com/wsilabs/wsireader/decoder/jpeg"
	_ "github.com/wsilabs/wsireader/decoder/jpeg2000"
	_ "github.com/wsilabs/wsireader/decoder/jpegxl"
	_ "github.com/wsilabs/wsireader/decoder/webp"

	// lcms2 ICC -> sRGB for wsireader.WithSRGB / Slide.ToSRGB (cgo; left
	// out by -tags nolcms2 or nocgo).
	_ "github.com/wsilabs/wsireader/internal/color"
)
