// Package tiffvalidate provides structural validation helpers shared by the
// TIFF-based format readers: byte-range bounds for tile/strip data,
// orphan-IFD detection, and the compression codes SVS and OME-TIFF don't
// define (NonstandardCompression). It must NOT import the root wsireader
// package (the readers do, so importing it here would create a cycle); results
// are reported through the Sink interface, which the reader adapts to
// wsireader's probe, or returned for the reader to flag.
package tiffvalidate

import (
	"fmt"

	"github.com/wsilabs/wsireader/internal/tiff"
)

// Sink receives validation findings. The reader implements it by forwarding to
// wsireader.ValidationProbe.Flag with the right CheckCode.
type Sink interface {
	// OffsetOutOfBounds reports one tile/strip whose byte range escapes the
	// file. level is the page's level index (or -1 if unknown).
	OffsetOutOfBounds(level int, msg string)
	// OrphanIFD reports one IFD not reachable as a level/associated page.
	OrphanIFD(msg string)
}

// checkRange flags a single byte range [offset, offset+length) that does not
// fit within [0, size). Detects offset+length overflow.
func checkRange(s Sink, level int, offset, length, size uint64) {
	end := offset + length
	if end < offset { // unsigned overflow
		s.OffsetOutOfBounds(level, fmt.Sprintf("byte range offset=%d length=%d overflows", offset, length))
		return
	}
	if end > size {
		s.OffsetOutOfBounds(level, fmt.Sprintf("byte range offset=%d length=%d exceeds file size %d", offset, length, size))
	}
}

// Check walks every page of f, flagging out-of-bounds tile/strip byte ranges
// and orphan IFDs. levelOf maps a page's IFD offset to a level index for locus
// reporting (return -1 if unknown). reachable reports whether a page's IFD
// offset is referenced as a level or associated image; pages that are not
// reachable are flagged as orphan IFDs. Pass a reachable that always returns
// true to disable orphan reporting.
func Check(f *tiff.File, s Sink, levelOf func(ifdOffset int64) int, reachable func(ifdOffset int64) bool) {
	size := uint64(f.Size())
	for _, p := range f.Pages() {
		lvl := levelOf(p.IFDOffset())

		if offs, err := p.TileOffsets64(); err == nil && len(offs) > 0 {
			counts, _ := p.TileByteCounts64()
			for i, off := range offs {
				var length uint64
				if i < len(counts) {
					length = counts[i]
				}
				checkRange(s, lvl, off, length, size)
			}
		}

		if offs, err := p.ScalarArrayU64(tiff.TagStripOffsets); err == nil && len(offs) > 0 {
			counts, _ := p.ScalarArrayU64(tiff.TagStripByteCounts)
			for i, off := range offs {
				var length uint64
				if i < len(counts) {
					length = counts[i]
				}
				checkRange(s, lvl, off, length, size)
			}
		}

		if reachable != nil && !reachable(p.IFDOffset()) {
			s.OrphanIFD(fmt.Sprintf("IFD at offset %d is not referenced as a level or associated image", p.IFDOffset()))
		}
	}
}

// nonstandardCodecs names the TIFF Compression codes wsireader reads in SVS
// and OME-TIFF levels although neither format defines them: the codecs
// wsitools writes into archives only with --allow-nonconformant (#195,
// #198). OpenSlide 4.0.1 and Bio-Formats 9.0.0 refuse a file with such a
// level (measured on SVS for all four, and on OME-TIFF for JPEG XL).
// Deflate (8, 32946) isn't listed, as both read it; nor is JPEG 2000 under
// 34712, which Bio-Formats reads in SVS and no known writer uses there.
var nonstandardCodecs = map[uint32]string{
	50001: "WebP",
	50002: "JPEG XL",
	60001: "AVIF",
	60003: "HTJ2K",
}

// NonstandardCompression returns the message for level of a format
// (named as "SVS" or "OME-TIFF") stored under TIFF Compression code, and
// true, when the code is one of the codecs neither format defines; the
// reader flags it as wsireader.CheckNonstandardCompression. Otherwise it
// returns "" and false.
func NonstandardCompression(format string, level int, code uint32) (string, bool) {
	name, ok := nonstandardCodecs[code]
	if !ok {
		return "", false
	}
	return fmt.Sprintf("level %d is stored as %s (TIFF compression %d), which %s doesn't define; other %s readers, OpenSlide and Bio-Formats among them, can't read it",
		level, name, code, format, format), true
}
