package svs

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
// in a codec SVS doesn't define (CheckNonstandardCompression, #198): WebP,
// JPEG XL, AVIF or HTJ2K, which the reader decodes but OpenSlide and
// Bio-Formats refuse. Associated images aren't checked. Orphan detection is
// disabled for now (always-reachable predicate) to avoid false positives
// until a real reachability map is wired.
func (t *tiler) Validate(p *wsireader.ValidationProbe) {
	if t.file == nil {
		return
	}
	tiffvalidate.Check(t.file, probeSink{p}, func(int64) int { return -1 }, func(int64) bool { return true })
	pages := t.file.Pages()
	for _, ds := range t.dirSpecs {
		if ds.typ != wsireader.DirLevel || ds.pageIdx < 0 || ds.pageIdx >= len(pages) {
			continue
		}
		code, _ := pages[ds.pageIdx].Compression()
		if msg, ok := tiffvalidate.NonstandardCompression("SVS", ds.level, code); ok {
			p.Flag(wsireader.CheckNonstandardCompression, 0, ds.level, msg)
		}
	}
}
