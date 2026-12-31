package wsireader

import (
	imagelib "image"
)

// imageScaledStrips is the logic-bearing scaled-strip iterator, backing
// (*Plane).ScaledStrips. It scopes the iteration to the given plane
// (internal image id), returning horizontal strips of stripHeight rows
// scaled to outSize.
//
// Strips are in the plane's native format (Plane.Format). The parts of
// l0Rect outside the slide read as the plane's background (white on an RGB
// plane, 0 on a single-sample plane); an l0Rect entirely outside yields
// strips of background.
//
// Internally manages parallel decode workers + a per-iterator tile
// cache + lookahead pre-fetch. Caller must call Close on the
// returned iterator; Slide.Close closes any still open (#157).
func (s *Slide) imageScaledStrips(
	image int,
	l0Rect Region,
	outSize Size,
	stripHeight int,
	opts ...StripOption,
) *StripIterator {
	cfg := newStripConfig(opts)
	r := imagelib.Rect(l0Rect.Origin.X, l0Rect.Origin.Y,
		l0Rect.Origin.X+l0Rect.Size.W, l0Rect.Origin.Y+l0Rect.Size.H)
	p := imagelib.Pt(outSize.W, outSize.H)
	return newStripIterator(s, image, r, p, stripHeight, cfg)
}
