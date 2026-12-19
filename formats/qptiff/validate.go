package qptiff

import (
	"fmt"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiffvalidate"
)

// verifiedVersion is the DescriptionVersion the format note describes and
// every sample carries.
const verifiedVersion = "2"

// probeSink adapts wsireader.ValidationProbe to tiffvalidate.Sink.
type probeSink struct{ p *wsireader.ValidationProbe }

func (s probeSink) OffsetOutOfBounds(level int, msg string) {
	s.p.Flag(wsireader.CheckOffsetsOutOfBounds, 0, level, msg)
}
func (s probeSink) OrphanIFD(msg string) {
	s.p.Flag(wsireader.CheckOrphanIFD, -1, -1, msg)
}

// Validate runs the TIFF byte-range checks (every directory belongs to the
// pyramid or is an associated image, so orphan detection is off) and flags
// a DescriptionVersion other than 2: such a file opens when its structure
// fits, but it is read as version 2 unverified.
func (t *tiler) Validate(p *wsireader.ValidationProbe) {
	if t.file != nil {
		levelOf := map[int64]int{}
		for _, s := range t.specs {
			if s.typ == wsireader.DirLevel {
				levelOf[s.page.IFDOffset()] = s.level
			}
		}
		tiffvalidate.Check(t.file, probeSink{p}, func(off int64) int {
			if l, ok := levelOf[off]; ok {
				return l
			}
			return -1
		}, func(int64) bool { return true })
	}
	seen := map[string]bool{}
	for i, v := range t.versions {
		if v == verifiedVersion || seen[v] {
			continue
		}
		seen[v] = true
		if v == "" {
			p.Flag(wsireader.CheckUnverifiedVersion, -1, -1,
				fmt.Sprintf("QPTIFF directory %d has no DescriptionVersion; only version %s is verified", i, verifiedVersion))
			continue
		}
		p.Flag(wsireader.CheckUnverifiedVersion, -1, -1,
			fmt.Sprintf("QPTIFF DescriptionVersion is %q (directory %d); only version %s is verified", v, i, verifiedVersion))
	}
}
