package ometiff

import (
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiffvalidate"
)

// probeSink adapts wsireader.ValidationProbe to tiffvalidate.Sink.
type probeSink struct{ p *wsireader.ValidationProbe }

func (s probeSink) OffsetOutOfBounds(level int, msg string) {
	s.p.Flag(wsireader.CheckOffsetsOutOfBounds, 0, level, msg)
}
func (s probeSink) OrphanIFD(msg string) {
	s.p.Flag(wsireader.CheckOrphanIFD, -1, -1, msg)
}

// Validate contributes TIFF byte-range checks, and flags each level stored
// in a codec OME-TIFF doesn't define (CheckNonstandardCompression, #198):
// WebP, JPEG XL, AVIF or HTJ2K, which the reader decodes but OpenSlide and
// Bio-Formats refuse. Each plane's level is flagged once at its pyramid and
// level, so a pyramid's planes share the finding, its Count being the
// number of planes stored that way. Associated images aren't checked.
// Orphan detection is disabled for now (always-reachable predicate) to
// avoid false positives until a real reachability map is wired.
func (t *tiler) Validate(p *wsireader.ValidationProbe) {
	if t.file != nil {
		tiffvalidate.Check(t.file, probeSink{p}, func(int64) int { return -1 }, func(int64) bool { return true })
	}
	// A plane's image id is its position in the planes of t.images, in
	// pyramid order, then plane order (see openFromTIFFFile).
	var pyramidOf []*wsireader.Pyramid
	for k := range t.images {
		for range t.images[k].Planes {
			pyramidOf = append(pyramidOf, &t.images[k])
		}
	}
	for _, ds := range t.dirSpecs {
		if ds.typ != wsireader.DirLevel || ds.page == nil || ds.image < 0 || ds.image >= len(pyramidOf) {
			continue
		}
		code, _ := ds.page.Compression()
		msg, ok := tiffvalidate.NonstandardCompression("OME-TIFF", ds.level, code)
		if !ok {
			continue
		}
		pyr := pyramidOf[ds.image]
		if len(pyr.Planes) > 1 {
			msg += "; Count is the number of planes where it is"
		}
		p.Flag(wsireader.CheckNonstandardCompression, pyr.Index, ds.level, msg)
	}
}
