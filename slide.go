package wsireader

import (
	"context"
	"fmt"
	"io"
	"iter"
	"sync"

	"github.com/wsilabs/wsireader/internal/decoderhandle"
)

// slideReader is the unexported interface with the same method set as
// internal/format.Reader. Slide uses this type so that the wsireader package
// does not need to import internal/format (which imports wsireader, creating a
// cycle). Any format.Reader automatically satisfies slideReader because the
// method sets are identical.
type slideReader interface {
	Format() Format
	Pyramids() []Pyramid
	Level(image, level int) (Level, error)
	AssociatedImages() []AssociatedImage
	Metadata() Metadata
	ICCProfile() []byte
	WarmLevel(image, level int) error

	// Raw tile access.
	ImageRawTile(image, level, tx, ty int) ([]byte, error)
	ImageRawTileInto(image, level, tx, ty int, dst []byte) (int, error)

	// Splice-prefix optimization family.
	ImageTileMaxSize(image, level int) int
	ImageTilePrefix(image, level int) []byte
	ImageTileBodyMaxSize(image, level int) int
	ImageTileBodyInto(image, level, tx, ty int, dst []byte) (int, error)
	ImageTileReader(image, level, tx, ty int) (io.ReadCloser, error)

	// Range-over-function iterator.
	ImageRangeTiles(ctx context.Context, image, level int) iter.Seq2[Point, TileResult]

	Close() error
}

// Slide is the canonical handle for an open whole-slide image.
// Constructed via OpenFile (path) or Open (io.ReaderAt). Replaces the
// pre-v0.23 Tiler interface as the public return type of Open and
// OpenFile.
//
// Navigation: s.Pyramids() / s.Pyramid(i) list the imaged areas; each
// Pyramid holds Planes (one channel at one focal plane), and each Plane
// holds Levels. s.Default() is the brightfield shortcut: pyramid 0,
// channel 0, the nominal focal plane. Navigation is built once, at Open,
// and is immutable afterward; it returns stable pointers.
//
// Concurrency contract: all accessor methods (Format, Pyramids, Pyramid,
// Default, AssociatedImages, Metadata, ICCProfile) are safe to call
// concurrently. Reads via *Level / *Plane methods are safe concurrently.
// Close must not race with in-flight tile reads.
type Slide struct {
	r slideReader

	// path is the path OpenFile was given; "" for a slide opened from an
	// io.ReaderAt. Sources reports tile-location files relative to it.
	path string

	// size is the backing file size in bytes, captured at Open. Read by
	// (*Slide).Validate for byte-range bounds checks.
	size int64

	// v0.28: per-codec decoder pool cache. Lazy: nil until first
	// decoderFor() call. Drained by Close. Keyed by TIFF compression
	// tag (the same tag space CompressionToTIFFTag emits).
	handlesMu sync.Mutex
	handles   map[uint16]*decoderhandle.Pool

	// iters holds the strip iterators whose decode workers are running and
	// that haven't been closed. Close closes them first, so no worker reads
	// a tile after the reader closes (#157); once it has started, itersDone
	// refuses new ones.
	itersMu   sync.Mutex
	iters     map[*StripIterator]struct{}
	itersDone bool

	// Close runs once; a concurrent Close waits for it and returns its
	// error.
	closeOnce sync.Once
	closeErr  error

	// v0.30: per-Slide read-path memory budget (bytes), resolved at
	// Open from WithMemoryBudget / WSIREADER_READ_MEMORY_BUDGET /
	// default. Read by newStripIterator to size the C1 tile cache.
	readBudget int64

	// Display-tile decoded-frame cache: lazily created on first StitchedTile
	// call, byte-bounded by readBudget, drained by Close. Decode-once-blit-many
	// so adjacent display tiles sharing an overlapping source frame don't
	// re-decode it. Guarded by handlesMu (same lock as the decoder pools).
	frameCache *decodedFrameCache

	// ICC -> sRGB transforms for WithSRGB / ToSRGB, built lazily per
	// pixel format and freed by Close.
	color slideColor

	// Navigation cache backing the receiver-method read API. Built
	// exactly once by ensureNav (sync.Once; Open calls it eagerly so an
	// invalid structure fails Open), then read-only — so navigation
	// (Pyramids/Pyramid/Default and the *Pyramid/*Plane/*Level methods)
	// returns stable pointers into these slices across calls, satisfying
	// both pointer-identity and the lock-free hot-path contract.
	navOnce  sync.Once
	navErr   error
	pyramids []Pyramid
	// planes is the flattened plane list (pyramid order, then plane
	// order): planes[id] is the plane with internal image id id.
	planes []*Plane
	// defaultPlane is Default(): pyramid 0, channel 0, nominal Z.
	defaultPlane *Plane

	// Level.TileOrder results, keyed by levelKey. Measured lazily, once
	// per level.
	tileOrders sync.Map

	// Pyramid.DisplayDefaults results: displayKey → *displayEntry.
	displays sync.Map
}

// newSlide wraps an opened format reader in a Slide and builds its
// navigation. An invalid structure (see buildNavigation) closes the reader
// and fails, so every Slide that Open returns has valid navigation.
func newSlide(r slideReader, size int64, budget int64) (*Slide, error) {
	s := &Slide{r: r, size: size, readBudget: budget}
	if err := s.ensureNav(); err != nil {
		r.Close()
		return nil, err
	}
	if b, ok := findInChain[readBudgetSetter](r); ok {
		b.SetReadBudget(budget)
	}
	return s, nil
}

// readBudgetSetter is implemented by readers that size a cache from the
// Slide's read memory budget (WithMemoryBudget): NDPI's raw-tile cache of
// decoded frames.
type readBudgetSetter interface {
	SetReadBudget(bytes int64)
}

// ensureNav builds the navigation cache exactly once and returns the
// build error, if any. After the sync.Once fires, the cache is immutable
// and every Pyramid/Plane/Level carries its back-references to s, so the
// receiver-method read API can delegate.
func (s *Slide) ensureNav() error {
	s.navOnce.Do(func() {
		s.pyramids, s.planes, s.navErr = buildNavigation(s, s.r.Pyramids())
		if s.navErr != nil {
			s.pyramids, s.planes = nil, nil
			return
		}
		// Validated: pyramid 0 exists and stores (0, NominalFocalPlane).
		s.defaultPlane, _ = s.pyramids[0].nominalPlane()
	})
	return s.navErr
}

// planeByID returns the plane with internal image id id, or nil.
func (s *Slide) planeByID(id int) *Plane {
	if s.ensureNav() != nil || id < 0 || id >= len(s.planes) {
		return nil
	}
	return s.planes[id]
}

// buildNavigation copies the reader's pyramids into the Slide's own
// navigation (the reader's slices are never written to), fills the
// defaults a reader may leave out, sets the back-references and the plane
// ids, and checks the structure:
//
//   - there is at least one pyramid, and each has at least one plane;
//   - each plane has levels, and its C and Z index the pyramid's Channels
//     and FocalPlanes;
//   - no two planes of a pyramid share (C, Z);
//   - NominalFocalPlane indexes FocalPlanes, and channel 0 has a plane at
//     it (so Default and Pyramid.RenderThumbnail always have a plane);
//   - the planes of a pyramid share their level geometry: level count, and
//     Size and TileSize per level.
//
// Defaults: no Channels → one brightfield channel ({Samples: 3,
// BitsStored: 8, Component: -1}); no FocalPlanes → one at offset 0; no
// Regions → one covering level 0. Each region must lie inside level 0. A
// plane id is its position in the flattened plane list (pyramid order,
// then plane order), which is the image index the reader's (image, level)
// methods take; with one plane per pyramid it equals the pyramid index.
//
// Errors wrap ErrUnsupportedFormat: a reader that reports such a structure
// produced a slide wsireader can't navigate.
func buildNavigation(s *Slide, src []Pyramid) ([]Pyramid, []*Plane, error) {
	if len(src) == 0 {
		return nil, nil, fmt.Errorf("%w: slide has no pyramids", ErrUnsupportedFormat)
	}
	pyrs := make([]Pyramid, len(src))
	var planes []*Plane
	for pi := range src {
		p := &pyrs[pi]
		*p = src[pi]
		// Normalize the pyramid index from document order if the
		// reader didn't set it (only pyramid 0 is ambiguous).
		if p.Index == 0 {
			p.Index = pi
		}
		p.Channels = cloneChannels(src[pi].Channels)
		if len(p.Channels) == 0 {
			p.Channels = []Channel{{Samples: 3, BitsStored: 8, Component: -1}}
		}
		p.FocalPlanes = append([]FocalPlane(nil), src[pi].FocalPlanes...)
		if len(p.FocalPlanes) == 0 {
			p.FocalPlanes = []FocalPlane{{OffsetMicrons: 0}}
		}
		if p.NominalFocalPlane < 0 || p.NominalFocalPlane >= len(p.FocalPlanes) {
			return nil, nil, fmt.Errorf("%w: pyramid %d: nominal focal plane %d outside its focal planes (%d)",
				ErrUnsupportedFormat, pi, p.NominalFocalPlane, len(p.FocalPlanes))
		}
		if len(src[pi].Planes) == 0 {
			return nil, nil, fmt.Errorf("%w: pyramid %d has no planes", ErrUnsupportedFormat, pi)
		}
		p.Planes = make([]Plane, len(src[pi].Planes))
		seen := make(map[[2]int]bool, len(p.Planes))
		for qi := range p.Planes {
			q := &p.Planes[qi]
			*q = src[pi].Planes[qi]
			if q.C < 0 || q.C >= len(p.Channels) || q.Z < 0 || q.Z >= len(p.FocalPlanes) {
				return nil, nil, fmt.Errorf("%w: pyramid %d plane %d: (c=%d, z=%d) outside its channels (%d) or focal planes (%d)",
					ErrUnsupportedFormat, pi, qi, q.C, q.Z, len(p.Channels), len(p.FocalPlanes))
			}
			if seen[[2]int{q.C, q.Z}] {
				return nil, nil, fmt.Errorf("%w: pyramid %d: two planes at (c=%d, z=%d)",
					ErrUnsupportedFormat, pi, q.C, q.Z)
			}
			seen[[2]int{q.C, q.Z}] = true
			if len(q.Levels) == 0 {
				return nil, nil, fmt.Errorf("%w: pyramid %d plane (c=%d, z=%d) has no levels",
					ErrUnsupportedFormat, pi, q.C, q.Z)
			}
			if err := sameGeometry(&p.Planes[0], q); err != nil {
				return nil, nil, fmt.Errorf("%w: pyramid %d: planes (c=%d, z=%d) and (c=%d, z=%d) differ in level geometry: %v",
					ErrUnsupportedFormat, pi, p.Planes[0].C, p.Planes[0].Z, q.C, q.Z, err)
			}
			q.Channel = p.Channels[q.C]
			q.FocalPlane = p.FocalPlanes[q.Z]
			q.slide = s
			q.pyramid = p
			q.id = len(planes)
			planes = append(planes, q)
			q.Levels = append([]Level(nil), src[pi].Planes[qi].Levels...)
			for li := range q.Levels {
				l := &q.Levels[li]
				// Reads divide by the tile size and by level sizes: a
				// level without a positive size and tile size can't be
				// read (a DICOM instance with Columns 0 opened, and
				// ReadRegion divided by zero).
				if l.Size.W <= 0 || l.Size.H <= 0 || l.TileSize.W <= 0 || l.TileSize.H <= 0 {
					return nil, nil, fmt.Errorf("%w: pyramid %d plane (c=%d, z=%d) level %d: size %v, tile size %v: not both positive",
						ErrUnsupportedFormat, pi, q.C, q.Z, li, l.Size, l.TileSize)
				}
				l.slide = s
				l.plane = q
				// Normalize the level index from loop position when the
				// reader left it at the zero value.
				if l.Index == 0 {
					l.Index = li
				}
			}
		}
		if !seen[[2]int{0, p.NominalFocalPlane}] {
			return nil, nil, fmt.Errorf("%w: pyramid %d has no plane for channel 0 at the nominal focal plane %d",
				ErrUnsupportedFormat, pi, p.NominalFocalPlane)
		}
		regions, err := pyramidRegions(src[pi].Regions, p.Planes[0].Levels[0].Size)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: pyramid %d: %v", ErrUnsupportedFormat, pi, err)
		}
		p.Regions = regions
	}
	return pyrs, planes, nil
}

// pyramidRegions returns a copy of a reader's regions, or one region
// covering level 0 (size l0) when it reports none. Each region must have a
// positive size and lie inside level 0.
func pyramidRegions(src []Region, l0 Size) ([]Region, error) {
	if len(src) == 0 {
		return []Region{{Size: l0}}, nil
	}
	for i, r := range src {
		if r.Size.W <= 0 || r.Size.H <= 0 || r.Origin.X < 0 || r.Origin.Y < 0 ||
			r.Origin.X > l0.W-r.Size.W || r.Origin.Y > l0.H-r.Size.H {
			return nil, fmt.Errorf("region %d at %v size %v: not a nonempty rectangle inside level 0 (%v)",
				i, r.Origin, r.Size, l0)
		}
	}
	return append([]Region(nil), src...), nil
}

// sameGeometry reports how b's levels differ from a's (level count, or a
// level's Size or TileSize), or nil when they match.
func sameGeometry(a, b *Plane) error {
	if len(a.Levels) != len(b.Levels) {
		return fmt.Errorf("%d levels vs %d", len(a.Levels), len(b.Levels))
	}
	for i := range a.Levels {
		la, lb := &a.Levels[i], &b.Levels[i]
		if la.Size != lb.Size || la.TileSize != lb.TileSize {
			return fmt.Errorf("level %d is %v (tile %v) vs %v (tile %v)", i, la.Size, la.TileSize, lb.Size, lb.TileSize)
		}
	}
	return nil
}

// cloneChannels copies a reader's channel list, Properties maps included.
func cloneChannels(src []Channel) []Channel {
	if len(src) == 0 {
		return nil
	}
	out := make([]Channel, len(src))
	for i, c := range src {
		out[i] = c
		if c.Color != nil {
			col := *c.Color
			out[i].Color = &col
		}
		if c.Properties != nil {
			out[i].Properties = make(map[string]string, len(c.Properties))
			for k, v := range c.Properties {
				out[i].Properties[k] = v
			}
		}
	}
	return out
}

// Format returns the canonical format identifier.
func (s *Slide) Format() Format { return s.r.Format() }

// Pyramids returns the pyramids (imaged areas) carried by this file:
// usually one; multi-image OME-TIFF exposes several. The pointers are
// stable across calls (they point into the Slide's navigation cache).
func (s *Slide) Pyramids() []*Pyramid {
	s.ensureNav()
	out := make([]*Pyramid, len(s.pyramids))
	for i := range s.pyramids {
		out[i] = &s.pyramids[i]
	}
	return out
}

// Pyramid returns the i-th pyramid, or an error wrapping
// ErrPyramidOutOfRange if i is out of range. The pointer is stable across
// calls.
func (s *Slide) Pyramid(i int) (*Pyramid, error) {
	s.ensureNav()
	if i < 0 || i >= len(s.pyramids) {
		return nil, fmt.Errorf("%w: %d (slide has %d)", ErrPyramidOutOfRange, i, len(s.pyramids))
	}
	return &s.pyramids[i], nil
}

// Default returns the slide's default plane: pyramid 0, channel 0, at the
// nominal focal plane. For a brightfield slide it is the slide's only
// plane, and reads through it are what a single-pyramid reader shows.
// Every slide Open returns has one; the pointer is stable across calls.
func (s *Slide) Default() *Plane {
	s.ensureNav()
	return s.defaultPlane
}

// AssociatedImages returns the auxiliary images (label, macro, thumbnail,
// overview, ...) embedded in this slide.
func (s *Slide) AssociatedImages() []AssociatedImage { return s.r.AssociatedImages() }

// Metadata returns the cross-format metadata view.
func (s *Slide) Metadata() Metadata { return s.r.Metadata() }

// ICCProfile returns the embedded color profile bytes, or nil if the
// slide has none.
func (s *Slide) ICCProfile() []byte { return s.r.ICCProfile() }

// Close releases the Slide's resources: closes every StripIterator not
// yet closed, drains every cached decoder pool, then delegates to the
// underlying reader (which closes the mmap or file handle and tears down
// format-specific state).
//
// v0.27 contract: Close must not race with in-flight tile reads. v0.28
// preserves that. A racing Borrow gets ErrClosed; a racing Decode
// completes against an already-borrowed Decoder, then Return closes
// it directly via the pool's closed-pool branch. A strip iterator's
// decode workers aren't the caller's reads, so Close stops them itself
// and waits for them (#157): an iterator left open used to keep reading
// tiles after the file was closed or unmapped. So Close returns only once
// each worker has finished the tile it was decoding. The iterator's Next
// then returns io.ErrClosedPipe, as does that of one made after Close.
//
// Close runs once: a second call, concurrent or later, waits for the
// first and returns its error.
func (s *Slide) Close() error {
	s.closeOnce.Do(func() { s.closeErr = s.close() })
	return s.closeErr
}

func (s *Slide) close() error {
	s.itersMu.Lock()
	iters := s.iters
	s.iters = nil
	s.itersDone = true
	s.itersMu.Unlock()
	for it := range iters {
		it.Close()
	}

	s.handlesMu.Lock()
	handles := s.handles
	s.handles = nil
	s.frameCache = nil
	s.handlesMu.Unlock()

	var firstErr error
	for _, pool := range handles {
		if err := pool.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	s.closeColor()
	if err := s.r.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// trackIterator records a strip iterator about to start its workers, for
// Close, and reports false once Close has started; untrackIterator drops
// it once it is closed.
func (s *Slide) trackIterator(it *StripIterator) bool {
	s.itersMu.Lock()
	defer s.itersMu.Unlock()
	if s.itersDone {
		return false
	}
	if s.iters == nil {
		s.iters = make(map[*StripIterator]struct{})
	}
	s.iters[it] = struct{}{}
	return true
}

func (s *Slide) untrackIterator(it *StripIterator) {
	s.itersMu.Lock()
	defer s.itersMu.Unlock()
	delete(s.iters, it)
}

// UnwrapReader returns the underlying format-specific reader.
// Format packages use this to chain-walk through *Slide to their
// own concrete reader type (e.g., bif.MetadataOf(slide) walks the
// chain to find the BIF *Tiler).
func (s *Slide) UnwrapReader() any { return s.r }
