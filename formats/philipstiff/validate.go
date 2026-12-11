package philipstiff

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

// Validate contributes TIFF byte-range checks. Orphan detection is disabled
// for now (always-reachable predicate) to avoid false positives until a real
// reachability map is wired.
func (t *tiler) Validate(p *wsireader.ValidationProbe) {
	if t.file == nil {
		return
	}
	tiffvalidate.Check(t.file, probeSink{p}, func(int64) int { return -1 }, func(int64) bool { return true })
}
