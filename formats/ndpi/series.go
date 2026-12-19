package ndpi

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// pageType classifies an NDPI TIFF page by its semantic role.
type pageType int

const (
	pageUnknown pageType = iota
	pageLevel            // pyramid level (tiled or one-frame)
	pageMacro            // overview / macro (associated image)
	pageMap              // map-view (skipped in v0.2; associated in v0.3+)
)

// classifyPage maps an NDPI TIFF page to its semantic role by reading tag
// 65421 (Magnification, FLOAT). This ports tifffile's _series_ndpi logic:
//
//	mag > 0   → pyramid level
//	mag == -1 → Macro (overview)
//	mag == -2 → Map
//
// Direct port of cgohlke/tifffile _series_ndpi (around line 5394 of
// tifffile.py at the time of writing). If tag 65421 is missing or not
// parseable, the page is classified as pageUnknown — upstream treats such
// pages as skip-worthy rather than erroring, and we match that behavior.
func classifyPage(p *tiff.Page) pageType {
	mag, ok := p.Float32(65421)
	if !ok {
		return pageUnknown
	}
	switch {
	case mag > 0:
		return pageLevel
	case mag == -1.0:
		return pageMacro
	case mag == -2.0:
		return pageMap
	default:
		return pageUnknown
	}
}

// checkFocalPlanes refuses an NDPI that stores two or more pyramid-level
// pages at one size (#94). tifffile's series_ndpi makes pages of one shape
// and encoding (one page hash) a Z axis, with each page's
// ZOffsetFromSlideCenter (tag 65424, nm) as its focal offset; grouping by
// size alone refuses at least those. This reader would instead append
// every such page as another level, so a Z-stack would open as a pyramid
// with bogus extra levels and nothing would report it. Until a sample
// shows how NDPI stores focal planes (#12), the file is refused, naming
// the pages. Two level pages of one size can't make a pyramid whatever
// their offsets, so the offsets don't need to differ. All 22 NDPI files
// measured (4 scanner models) store one level page per size, every one at
// offset 0.
func checkFocalPlanes(pages []*tiff.Page) error {
	type size struct{ w, h uint32 }
	groups := make(map[size][]*tiff.Page)
	var order []size
	for _, p := range pages {
		if classifyPage(p) != pageLevel {
			continue
		}
		w, okW := p.ImageWidth()
		h, okH := p.ImageLength()
		if !okW || !okH {
			continue // building the level reports the missing size
		}
		k := size{w, h}
		if _, seen := groups[k]; !seen {
			order = append(order, k)
		}
		groups[k] = append(groups[k], p)
	}
	for _, k := range order {
		g := groups[k]
		if len(g) < 2 {
			continue
		}
		offsets := make([]string, len(g))
		for i, p := range g {
			offsets[i] = "none"
			if v, ok := p.ScalarU32(tagZOffsetFromSlideCenter); ok {
				offsets[i] = strconv.Itoa(int(int32(v))) + " nm" // SLONG
			}
		}
		mag, _ := g[0].Float32(tagMagnification)
		return fmt.Errorf("ndpi: %d pages at %sx (%d × %d) with focal offsets %s: NDPI focal planes (Z-stacks) aren't supported until a sample needs them (#12): %w",
			len(g), strconv.FormatFloat(float64(mag), 'g', -1, 32), k.w, k.h,
			strings.Join(offsets, ", "), wsireader.ErrUnsupportedFormat)
	}
	return nil
}
