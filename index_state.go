package wsireader

// IndexState says whether a level's tile positions are known, or whether
// reading the level first indexes them by reading the file (#220).
type IndexState int

const (
	// IndexNotNeeded: the file gives every tile's position, so nothing is
	// indexed. Every level of every format but DICOM, and DICOM levels with
	// a usable offset table or native (uncompressed) Pixel Data.
	IndexNotNeeded IndexState = 0
	// IndexBuilt: the level is indexed, by an earlier read of this slide,
	// or at open from the DICOM frame-index cache (dicom.SetIndexCacheMemory,
	// dicom.SetIndexCacheDir).
	IndexBuilt IndexState = 1
	// IndexNeeded: Warm or TileMaxSize indexes the level first, reading
	// every frame's 8-byte item header, and so does a tile read or
	// TileLocation for the instance it reads: a DICOM level whose instance
	// (or a part of whose concatenation) has no usable offset table. A
	// level being indexed reports IndexNeeded until it is done.
	IndexNeeded IndexState = 2
	// IndexFailed: indexing ran and failed, and reads of the frames it
	// covers fail until the slide is opened again: the file is damaged, or
	// couldn't be read at that moment (a network drive's hiccup). A file
	// cut off between two frames indexes without error; only its missing
	// tiles fail.
	IndexFailed IndexState = 3
)

// String returns "not-needed", "built", "needed" or "failed".
func (s IndexState) String() string {
	switch s {
	case IndexBuilt:
		return "built"
	case IndexNeeded:
		return "needed"
	case IndexFailed:
		return "failed"
	default:
		return "not-needed"
	}
}

// IndexState reports whether the level's tile positions are known,
// reading nothing (#220). A caller that indexes slides ahead of time skips
// the levels that don't report IndexNeeded, and indexes the others with
// Warm; it can show its progress from the states.
func (l *Level) IndexState() IndexState {
	if s, ok := indexStaterOf(l.slide.r); ok {
		return s.ImageIndexState(l.image(), l.Index)
	}
	return IndexNotNeeded
}

// indexStater is a reader that may index a level on its first read
// (DICOM's frame walk): it reports the level's IndexState.
type indexStater interface {
	ImageIndexState(image, level int) IndexState
}

// indexStaterOf finds an indexStater through the UnwrapReader chain, as
// knownTileMaxSizerOf does.
func indexStaterOf(v any) (indexStater, bool) {
	for i := 0; v != nil && i <= regionLayoutMaxHops; i++ {
		if s, ok := v.(indexStater); ok {
			return s, true
		}
		u, ok := v.(interface{ UnwrapReader() any })
		if !ok {
			return nil, false
		}
		v = u.UnwrapReader()
	}
	return nil, false
}
