package ndpi

import (
	"fmt"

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
	t.validateVendorTags(p)
}

// validateVendorTags checks two Hamamatsu tags against what every NDPI file
// we've measured carries (20 files, four scanner models; wsireader#9, #11).
// Neither changes how the file reads.
//
//   - FileFormat (65420) is 1, the only version Hamamatsu documents. Another
//     value is read the same way, flagged CheckUnverifiedVersion.
//   - A level with a McuStarts table (65426) carries AuthCode (65428, or
//     65429). One without was probably rewritten by other software:
//     CheckMissingMetadata.
func (t *tiler) validateVendorTags(p *wsireader.ValidationProbe) {
	for _, d := range t.dirSpecs {
		if v, ok := d.page.ScalarU32(tagFileFormat); ok && v != 1 {
			p.Flag(wsireader.CheckUnverifiedVersion, -1, -1,
				fmt.Sprintf("NDPI FileFormat (tag 65420) is %d; only 1 is documented and verified", v))
		}
		if d.typ != wsireader.DirLevel || !d.page.HasTag(tagMcuStarts) {
			continue
		}
		if _, tag := authCode(d.page); tag == 0 {
			p.Flag(wsireader.CheckMissingMetadata, 0, d.level,
				"level has a McuStarts table (tag 65426) but no AuthCode (65428/65429), which Hamamatsu software always writes")
		}
	}
}
