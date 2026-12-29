package wsireader

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/wsilabs/wsireader/internal/jpeg"
)

// Severity ranks a validation Finding.
type Severity int

const (
	// Info is a legal-but-unusual observation (e.g. an orphan IFD).
	Info Severity = iota
	// Warning is unusual and possibly wrong, but not provably broken.
	Warning
	// Error is a structural defect: the file is not well-formed per
	// wsireader's reader.
	Error
)

// String renders a Severity for human output.
func (s Severity) String() string {
	switch s {
	case Info:
		return "info"
	case Warning:
		return "warning"
	case Error:
		return "error"
	default:
		return "unknown"
	}
}

// CheckCode is a stable, human-meaningful category of validation problem —
// the "general nature" of a Finding and the primary thing callers branch on.
// String-underlying so the catalog is open-ended (new codes are additive).
type CheckCode string

const (
	CheckUnopenable         CheckCode = "unopenable"
	CheckOffsetsOutOfBounds CheckCode = "offsets-out-of-bounds"
	CheckTileGridMismatch   CheckCode = "tile-grid-mismatch"
	// CheckNonConformantFormat flags a file that breaks its format's
	// specification in a way the reader works around, but other readers may
	// not: e.g. a DICOM offset table that doesn't match the fragments. (COG-WSI
	// conformance is still enforced fatally at Open.)
	CheckNonConformantFormat CheckCode = "non-conformant-format"
	CheckInconsistentPyramid CheckCode = "inconsistent-pyramid"
	CheckMissingMetadata     CheckCode = "missing-metadata"
	// CheckUnverifiedIndex flags a frame index in the file that the reader
	// couldn't verify and so didn't use, though the file's specification
	// allows it: e.g. a DICOM Basic Offset Table whose last frame spans
	// several fragments. The slide reads correctly; locating its frames costs
	// a scan. A Warning.
	CheckUnverifiedIndex CheckCode = "unverified-index"
	// CheckUnverifiedVersion flags a file declaring a format version the
	// reader hasn't been checked against: e.g. an NDPI FileFormat (tag
	// 65420) other than 1. It is read as the known version; the finding
	// says the result is unverified. A Warning.
	CheckUnverifiedVersion CheckCode = "unverified-version"
	// CheckCorruptData flags compressed image data whose structure is
	// broken, so it can't be decoded whole: e.g. a JPEG with a second SOI
	// marker or none at its end (EOI). Found by walking its markers, not by
	// decoding. An Error.
	CheckCorruptData CheckCode = "corrupt-data"
	// CheckEmptyLevel flags a level with no stored tile: every cell is
	// empty (ErrSparseTile), e.g. a TIFF level whose tile offsets and byte
	// counts are all 0. A sparse level leaves out its background tiles, so
	// one that leaves out every tile is more likely damage (#148). A
	// Warning: the level reads as background.
	CheckEmptyLevel CheckCode = "empty-level"
	// CheckProvisionalValue flags a value the file's specification doesn't
	// list yet, which a change to the specification in progress would add:
	// e.g. a DICOM Whole Slide Microscopy image whose Photometric
	// Interpretation is XYB. PS3.3 C.8.12.4.1.5 doesn't list XYB, and CP 2693
	// would add it (#189). The slide reads the same; readers that check the
	// list may refuse it. A Warning.
	CheckProvisionalValue CheckCode = "provisional-value"
	// CheckNonstandardCompression flags a level stored in a codec its
	// format doesn't define: e.g. an SVS level in JPEG XL (TIFF compression
	// 50002), which wsitools writes into archives only with
	// --allow-nonconformant (#198). The slide reads correctly in wsireader;
	// OpenSlide and Bio-Formats refuse it. A Warning.
	CheckNonstandardCompression CheckCode = "nonstandard-compression"
	// CheckPhotometricMismatch flags a label that contradicts how the image
	// data is coded: e.g. a DICOM JPEG XL instance whose Photometric
	// Interpretation is RGB while its frames are coded in XYB or YCbCr, or
	// YBR_FULL_422 under a JPEG XL transfer syntax other than JPEG
	// Recompression, which PS3.5 Table 8.2.15-1 doesn't allow. JPEG XL
	// decoders ignore the label (PS3.5 8.2.15), so the slide reads the same;
	// a copier or validator that trusts the label is misled. A Warning.
	CheckPhotometricMismatch CheckCode = "photometric-mismatch"
	// CheckOrphanIFD is reserved: orphan-IFD detection is wired off in v1 (the
	// TIFF hooks pass an always-reachable predicate). Kept for when a reachability
	// map is added.
	CheckOrphanIFD CheckCode = "orphan-ifd"
)

// Finding is one rolled-up validation problem. Many occurrences of the same
// (Code, locus) are aggregated into a single Finding with a Count — the report
// conveys the general nature and scale, not a per-occurrence repair list.
type Finding struct {
	Severity Severity
	Code     CheckCode
	Message  string // human context, e.g. "200 tiles reference offsets past EOF"
	Pyramid  int    // coarse locus; -1 when whole-file / not applicable
	Level    int    // coarse locus; -1 when not applicable
	Count    int    // occurrences rolled up under this (Code, locus); >= 1
}

// Report is the result of validating one file.
type Report struct {
	Format   Format // detected format; FormatUnknown when Unopenable
	Findings []Finding
}

// OK reports whether the file is well-formed per wsireader's reader:
// true iff there are no Error-severity findings. Warning/Info do not affect OK.
func (r *Report) OK() bool {
	for _, f := range r.Findings {
		if f.Severity == Error {
			return false
		}
	}
	return true
}

// Worst returns the highest severity present, or Info for an empty report.
func (r *Report) Worst() Severity {
	worst := Info
	for _, f := range r.Findings {
		if f.Severity > worst {
			worst = f.Severity
		}
	}
	return worst
}

// codeSeverity is the canonical severity for each CheckCode. Defining it once
// keeps severity assignment in a single place; readers/engine never pass it.
var codeSeverity = map[CheckCode]Severity{
	CheckUnopenable:             Error,
	CheckOffsetsOutOfBounds:     Error,
	CheckTileGridMismatch:       Error,
	CheckNonConformantFormat:    Error,
	CheckInconsistentPyramid:    Warning,
	CheckMissingMetadata:        Warning,
	CheckUnverifiedIndex:        Warning,
	CheckUnverifiedVersion:      Warning,
	CheckCorruptData:            Error,
	CheckEmptyLevel:             Warning,
	CheckProvisionalValue:       Warning,
	CheckNonstandardCompression: Warning,
	CheckPhotometricMismatch:    Warning,
	CheckOrphanIFD:              Info,
}

// ValidationProbe is the collector handed to a reader's Validate hook. Readers
// call Flag once per problem occurrence; the engine rolls occurrences up by
// (Code, Pyramid, Level) into count-only Findings. Readers never count and
// never assign severity.
type ValidationProbe struct {
	size int64
	agg  map[probeKey]*Finding
	keys []probeKey // insertion order, for deterministic output
}

type probeKey struct {
	code           CheckCode
	pyramid, level int
}

func newProbe(size int64) *ValidationProbe {
	return &ValidationProbe{size: size, agg: map[probeKey]*Finding{}}
}

// Size is the backing file size in bytes (for byte-range bounds checks).
func (p *ValidationProbe) Size() int64 { return p.size }

// Flag records one occurrence of a problem at the given locus. Use pyramid=-1
// and/or level=-1 when the locus is the whole file or not applicable. The first
// occurrence's msg is kept as the Finding's Message; later occurrences only
// bump the Count.
func (p *ValidationProbe) Flag(code CheckCode, pyramid, level int, msg string) {
	k := probeKey{code, pyramid, level}
	if f, ok := p.agg[k]; ok {
		f.Count++
		return
	}
	p.agg[k] = &Finding{
		Severity: codeSeverity[code],
		Code:     code,
		Message:  msg,
		Pyramid:  pyramid,
		Level:    level,
		Count:    1,
	}
	p.keys = append(p.keys, k)
}

// findings returns the rolled-up findings in a deterministic order: by severity
// (Error first), then code, then level.
func (p *ValidationProbe) findings() []Finding {
	out := make([]Finding, 0, len(p.keys))
	for _, k := range p.keys {
		out = append(out, *p.agg[k])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Severity != out[j].Severity {
			return out[i].Severity > out[j].Severity // Error first
		}
		if out[i].Code != out[j].Code {
			return out[i].Code < out[j].Code
		}
		return out[i].Level < out[j].Level
	})
	return out
}

// Validator is implemented by format readers that contribute Tier-1 structural
// findings. The method is exported because readers live in other packages. A
// reader that does not implement it still gets the format-agnostic engine
// checks. Readers call ValidationProbe.Flag once per problem occurrence.
type Validator interface {
	Validate(p *ValidationProbe)
}

// validatorOfAny walks the UnwrapReader chain (like tiffProviderOf) looking for
// a reader that implements Validator.
func validatorOfAny(start any) (Validator, bool) {
	cur := start
	for cur != nil {
		if v, ok := cur.(Validator); ok {
			return v, true
		}
		u, ok := cur.(interface{ UnwrapReader() any })
		if !ok {
			return nil, false
		}
		cur = u.UnwrapReader()
	}
	return nil, false
}

// validatorOf finds the Validator behind a Slide's reader, if any.
func validatorOf(s *Slide) (Validator, bool) { return validatorOfAny(s.r) }

// ValidateOption is the additive seam for future decode-based checks (Tier 2).
// v1 ships zero options.
type ValidateOption func(*validateConfig)

type validateConfig struct{}

// ValidateFile opens path and validates it (tiers 0 + 1). The returned error is
// operational only (path missing / unreadable); a file that fails to open or is
// structurally broken yields a *Report whose findings describe the problem.
//
// We stat first so a genuinely absent/unreadable path is an operational error,
// while a path that exists but fails to open/parse becomes a CheckUnopenable
// finding. OpenFile handles both the single-file and DICOM series-directory
// cases.
func ValidateFile(path string, opts ...ValidateOption) (*Report, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return validateOpened(func() (*Slide, error) { return OpenFile(path) }, opts...)
}

// Validate validates an in-memory / streamed source of the given size
// (tiers 0 + 1). Operational error semantics match ValidateFile.
func Validate(r io.ReaderAt, size int64, opts ...ValidateOption) (*Report, error) {
	if size <= 0 {
		return nil, fmt.Errorf("wsireader: Validate: non-positive size %d", size)
	}
	return validateOpened(func() (*Slide, error) { return Open(r, size) }, opts...)
}

// validateOpened runs Tier 0 (open) then Tier 1 (slide.Validate). An open
// failure is reported as a CheckUnopenable finding, not an operational error.
func validateOpened(open func() (*Slide, error), opts ...ValidateOption) (*Report, error) {
	s, err := open()
	if err != nil {
		return &Report{
			Format: FormatUnknown,
			Findings: []Finding{{
				Severity: Error,
				Code:     CheckUnopenable,
				Message:  err.Error(),
				Pyramid:  -1,
				Level:    -1,
				Count:    1,
			}},
		}, nil
	}
	defer s.Close()
	return s.Validate(opts...), nil
}

// Validate runs the Tier-1 structural checks on an already-open Slide. There is
// no Tier 0 (it already opened) and no operation can fail, so there is no error
// return. Reuses the Slide's parsed state.
func (s *Slide) Validate(opts ...ValidateOption) *Report {
	p := newProbe(s.size)
	// Layer 1: format-agnostic geometry checks over every pyramid's levels,
	// then the associated images' JPEG markers.
	// MPP is a slide-level property; several readers expose it only via
	// Metadata.MPP (not per-level Level.MPP), so treat it as the source of
	// truth for the missing-metadata check (opentile-go#55).
	slideHasMPP := !s.r.Metadata().MPP.IsZero()
	s.ensureNav()
	for pi := range s.pyramids {
		checkPyramidGeometry(p, &s.pyramids[pi], slideHasMPP)
		checkEmptyLevels(p, &s.pyramids[pi])
	}
	checkAssociatedImages(p, s.AssociatedImages())
	// Layer 2: per-reader hook, if the reader implements Validator.
	if v, ok := validatorOf(s); ok {
		v.Validate(p)
	}
	return &Report{Format: s.r.Format(), Findings: p.findings()}
}

// checkAssociatedImages walks the markers of every JPEG associated image
// (label, overview, thumbnail, ...) and flags one whose structure is broken
// (CheckCorruptData, at pyramid and level -1): a 3DHISTECH overview that
// starts over from its first byte after 1 MiB failed to decode while
// Validate said nothing (#88). Structural, like the rest of Tier 1: no
// pixel decode, and cheap, a few small images per slide. Only the walk's
// verdict is reported: an image whose bytes can't be had (a codec this
// build lacks, or a layout the reader doesn't assemble, such as a
// multi-strip Philips label) is skipped, since that says nothing about the
// data.
func checkAssociatedImages(p *ValidationProbe, as []AssociatedImage) {
	for i, a := range as {
		if a.Compression() != CompressionJPEG {
			continue
		}
		b, err := a.Bytes()
		if err != nil {
			continue
		}
		if err := jpeg.CheckStructure(b); err != nil {
			p.Flag(CheckCorruptData, -1, -1, fmt.Sprintf("associated image %d (%s): %v", i, a.Type(), err))
		}
	}
}

// checkPyramidGeometry runs the format-agnostic Tier-1 checks for one
// pyramid: grid math and monotone downsampling on every plane's levels, and
// MPP presence once for the pyramid. Findings carry the pyramid's index.
// slideHasMPP is true when the slide carries an MPP at the slide level
// (Metadata.MPP); MPP is fundamentally a slide property, so the
// missing-metadata check is evaluated once per pyramid against the
// slide-level MPP OR any per-level MPP, not per level — several readers
// populate only the slide-level Metadata.MPP and leave Level.MPP zero, which
// must not be reported as missing (opentile-go#55).
func checkPyramidGeometry(p *ValidationProbe, pyr *Pyramid, slideHasMPP bool) {
	pyramidHasMPP := slideHasMPP
	for qi := range pyr.Planes {
		if checkLevelGeometry(p, pyr.Index, pyr.Planes[qi].Levels) {
			pyramidHasMPP = true
		}
	}
	if !pyramidHasMPP {
		p.Flag(CheckMissingMetadata, pyr.Index, -1,
			"no MPP (microns-per-pixel) metadata at the slide or any level")
	}
}

// checkLevelGeometry runs the grid and downsampling checks for one plane's
// levels and reports whether any level carries an MPP.
func checkLevelGeometry(p *ValidationProbe, pyramid int, levels []Level) (hasMPP bool) {
	for _, l := range levels {
		if !l.MPP.IsZero() {
			hasMPP = true
		}
		if l.Size.W <= 0 || l.Size.H <= 0 ||
			l.TileSize.W <= 0 || l.TileSize.H <= 0 {
			p.Flag(CheckTileGridMismatch, pyramid, l.Index,
				fmt.Sprintf("level %d has degenerate size %dx%d / tile %dx%d",
					l.Index, l.Size.W, l.Size.H, l.TileSize.W, l.TileSize.H))
			continue
		}
		// The tile grid must COVER the image: Grid >= ceil(Size/Tile) per axis.
		// A grid larger than that is legitimate padding, not corruption — e.g. a
		// BIF level-0 reports a stitched content Size (smaller than the raw tile
		// grid × tile, because adjacent camera frames overlap and the right edge
		// is padded to a tile multiple), so Grid.W can exceed ceil(Size.W/Tile.W)
		// by the phantom padding column(s) (opentile-go#60). Only under-coverage — too few
		// tiles to span the image — is a real defect.
		//
		// A stitched level's grid is an index of its stored tiles, not a
		// partition of Size (see Level.Grid), so it needn't cover Size: a
		// multi-region Leica SCN level stacks its regions' tile grids, one
		// band of rows per region, which can be narrower or shorter than
		// Size (#152).
		if l.OverlapMode == OverlapStitched {
			continue
		}
		wantW := ceilDiv(l.Size.W, l.TileSize.W)
		wantH := ceilDiv(l.Size.H, l.TileSize.H)
		if l.Grid.W < wantW || l.Grid.H < wantH {
			p.Flag(CheckTileGridMismatch, pyramid, l.Index,
				fmt.Sprintf("level %d grid %dx%d does not cover ceil(size/tile) %dx%d",
					l.Index, l.Grid.W, l.Grid.H, wantW, wantH))
		}
	}
	for i := 1; i < len(levels); i++ {
		if levels[i].Size.W > levels[i-1].Size.W ||
			levels[i].Size.H > levels[i-1].Size.H {
			p.Flag(CheckInconsistentPyramid, pyramid, levels[i].Index,
				fmt.Sprintf("level %d (%dx%d) is larger than level %d (%dx%d)",
					levels[i].Index, levels[i].Size.W, levels[i].Size.H,
					levels[i-1].Index, levels[i-1].Size.W, levels[i-1].Size.H))
		}
	}
	return hasMPP
}

// checkEmptyLevels flags each level of the pyramid's planes whose every
// cell is empty (CheckEmptyLevel), once per plane: a pyramid's planes
// share the finding, its Count being the number of planes empty there.
//
// It walks only what the file stores, as TilesInFileOrder does: where the
// reader lists the cells holding stored tiles (DICOM, MRXS, Leica SCN),
// only those, so a grid the file merely declares isn't visited cell by
// cell (a walk of the declared grid took 6 s and 1.15 GB on an 8 KB DICOM
// file declaring 24 million sparse cells), and the cells between Leica
// SCN regions don't count. Elsewhere the walk follows the tile table and
// stops at the first cell that isn't empty. A format without tile
// locations reports ErrTileNotStored and stops at once.
func checkEmptyLevels(p *ValidationProbe, pyr *Pyramid) {
	for qi := range pyr.Planes {
		for li := range pyr.Planes[qi].Levels {
			l := &pyr.Planes[qi].Levels[li]
			if !levelEmpty(l) {
				continue
			}
			msg := fmt.Sprintf("level %d: none of its %d × %d tiles is stored (every cell is empty); more likely damage than background",
				l.Index, l.Grid.W, l.Grid.H)
			if len(pyr.Planes) > 1 {
				msg += "; Count is the number of planes where it is"
			}
			p.Flag(CheckEmptyLevel, pyr.Index, l.Index, msg)
		}
	}
}

// levelEmpty reports whether every tile of the level is empty
// (ErrSparseTile). Where the reader lists the cells holding stored tiles,
// it asks those in the order listed, stopping at the first that isn't
// empty: unlike storedLocations it needs no row-major sort, which cost
// MRXS slides 50–150 ms. An empty list asks (0, 0), as storedLocations
// does, so a level of built tiles (ErrTileNotStored) isn't empty.
// Otherwise the grid is walked to its first cell that isn't empty. A level
// without cells isn't empty in this sense (Open refuses one anyway).
func levelEmpty(l *Level) bool {
	if l.Grid.W <= 0 || l.Grid.H <= 0 {
		return false
	}
	sparse := func(x, y int) bool {
		_, err := l.TileLocation(x, y)
		return errors.Is(err, ErrSparseTile)
	}
	if lister, ok := findInChain[storedCellLister](l.slide.r); ok {
		if cells, ok := lister.ImageStoredCells(l.image(), l.Index); ok {
			if len(cells) == 0 {
				return sparse(0, 0)
			}
			for _, c := range cells {
				if !sparse(c.X, c.Y) {
					return false
				}
			}
			return true
		}
	}
	for y := 0; y < l.Grid.H; y++ {
		for x := 0; x < l.Grid.W; x++ {
			if !sparse(x, y) {
				return false
			}
		}
	}
	return true
}

func ceilDiv(a, b int) int {
	if b == 0 {
		return 0
	}
	return (a + b - 1) / b
}
