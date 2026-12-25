package wsireader

import (
	"strconv"

	"github.com/wsilabs/wsireader/decoder"
)

// OverlapMode classifies how a level's stored/decoded tiles relate to its
// content grid.
type OverlapMode int

const (
	// OverlapNone is the clean-partition mode: tiles are a clean partition of Size. Grid tiles Size;
	// per-tile reads are verbatim content cells; verbatim tile-copy is safe.
	OverlapNone OverlapMode = iota

	// OverlapBordered is the padded-tile mode: stored/decoded tiles carry a redundant overlap border
	// (DZI/SZI Overlap>0). Grid STILL tiles Size (content cells partition it);
	// crop each decoded tile to TileContentRect, or use the region API.
	OverlapBordered

	// OverlapStitched is the stitched mode: the level is composed from stored
	// tiles placed by a layout (BIF and MRXS camera frames, the regions of a
	// multi-region Leica SCN slide). Grid does NOT tile Size; per-tile reads
	// are the raw stored tiles; use the region API.
	OverlapStitched
)

// String returns a lowercase label ("none" / "bordered" / "stitched").
func (m OverlapMode) String() string {
	switch m {
	case OverlapNone:
		return "none"
	case OverlapBordered:
		return "bordered"
	case OverlapStitched:
		return "stitched"
	default:
		return "OverlapMode(" + strconv.Itoa(int(m)) + ")"
	}
}

// Level is one resolution tier of a Plane. Its exported fields are
// inspection-only metadata (read at Open time); tile and region reads are
// methods on *Level (l.Tile, l.DecodedTile, l.ReadRegion, l.Tiles, ...).
// Obtain a *Level from a plane: p.Level(i) or &p.Levels[i], for example
// s.Default().Level(0). Level.Plane leads back to the plane.
type Level struct {
	// Index is the 0-based index of this level within the parent
	// Plane's Levels slice.
	Index int

	// Size is the pixel dimensions of this level (Width × Height).
	Size Size

	// TileSize is the tile dimensions used by this level.
	TileSize Size

	// Grid is the tile grid dimensions: ceil(Size / TileSize) per axis
	// for ordinary (non-overlapping) levels. Pre-computed for convenience.
	//
	// IMPORTANT: when OverlapMode == OverlapStitched, Grid is an index of the
	// RAW stored tiles and does NOT tile Size: on a stitched BIF level the
	// tiles overlap (Grid.W × TileSize.W > Size.W); on MRXS a cell holds a
	// stored image or nothing; on a multi-region Leica SCN level the grid
	// stacks the regions' own tile grids, one band of rows per region, and may
	// be narrower or shorter than Size. Per-tile reads address those raw
	// tiles, NOT a clean partition of the stitched image; use the region API
	// to reassemble pixels. For OverlapBordered (DZI/SZI overlap>0) and
	// OverlapNone, Grid DOES tile Size. See Overlapping / OverlapMode.
	Grid Size

	// OverlapMode classifies this level's tile/grid relationship:
	// OverlapNone (clean partition), OverlapBordered (DZI/SZI overlap>0 —
	// tiles padded with a croppable border; Grid still tiles Size), or
	// OverlapStitched (BIF, MRXS and multi-region Leica SCN — a stitched
	// layout; Grid does NOT tile Size).
	// Overlapping == (OverlapMode != OverlapNone).
	OverlapMode OverlapMode

	// Overlapping is a convenience equal to (OverlapMode != OverlapNone):
	// stored/decoded tiles carry an overlap region — a padded border for
	// OverlapBordered, raw overlapping frames for OverlapStitched — so a
	// per-tile read is NOT a verbatim TileSize content cell. Treat per-tile
	// reads as a clean partition of Size only when !Overlapping; otherwise use
	// the region API, or (OverlapBordered) crop each decoded tile to
	// TileContentRect. For the precise flavor — and specifically whether Grid
	// tiles Size (only OverlapStitched does not) — read OverlapMode.
	Overlapping bool

	// TileOverlap is the per-tile overlap magnitude. For OverlapBordered it is
	// {ov, ov} (the DZI Overlap attribute; non-zero for a conformant overlapped source). For OverlapStitched
	// it is the BIF L0 magnitude where one is meaningful, but {0,0} on BIF
	// reduced levels, MRXS and Leica SCN (per-tile placement is authoritative
	// there). Zero for OverlapNone. NOT a reliable overlap test — gate on
	// Overlapping/OverlapMode.
	TileOverlap Point

	// Compression identifies the codec for tile bytes at this level.
	// Used by l.DecodedTile to dispatch to the right decoder.
	Compression Compression

	// Predictor is the level's TIFF Predictor (tag 317) for TIFF-family
	// sources: 0 or 1 = none, 2 = horizontal differencing. It describes the
	// RAW tile bytes (RawTile / TileInto): DecodedTile and ReadRegion already
	// reverse it, so callers need it only to copy raw tiles verbatim (the
	// output must then carry the same Predictor tag). Zero for non-TIFF
	// sources and for codecs that never use one (JPEG, JPEG 2000, …).
	Predictor int

	// MPP is microns-per-pixel at this level (X and Y; usually equal).
	// Zero value (MPP.IsZero() == true) when the slide doesn't carry
	// per-level MPP metadata. Values are in microns, not millimeters.
	//
	// Changed from SizeMm (millimeters) to MPP (microns) in v1.0.
	MPP MPP

	// Downsample is the resolution factor from L0. 1.0 at level 0,
	// 2.0 at half-resolution, 4.0 at quarter, etc. Computed at Open
	// time from the level's Size relative to the image's L0 Size.
	//
	// Used by the Plane's BestLevelForDownsample and ReadRegionScaled
	// to translate L0 coords into level coords.
	//
	// Added in v0.25 alongside the ReadRegion family.
	Downsample float64

	// slide and plane are the unexported back-references to the owning
	// Slide and Plane, set when the Slide builds its navigation. They back
	// the receiver-method read API (Tile/DecodedTile/ReadRegion/…): a
	// *Level obtained via navigation reads through the Slide with its
	// plane's internal image id. Nil on a Level constructed outside a
	// Slide (a reader's Pyramids() value, a struct literal): those carry
	// metadata only.
	slide *Slide
	plane *Plane
}

// Plane returns the plane this level belongs to, or nil for a Level that
// didn't come from a Slide's navigation (a zero value, a struct literal, or
// a reader's own Pyramids() value).
func (l *Level) Plane() *Plane { return l.plane }

// AssociatedType is the type of an associated image (label, overview,
// thumbnail, etc.). The underlying value is the lowercase string
// surfaced by AssociatedImage.Type(). Use the AssociatedLabel /
// AssociatedOverview / … constants for comparisons.
type AssociatedType string

// AssociatedImage is a non-pyramidal slide-level image (label, overview,
// thumbnail).
//
// Standard Type() values used across wsireader's format readers.
// The choice of names follows DICOM PS3.3 / Supplement 145
// (Whole Slide Microscopic Image IOD), where the Image Type
// attribute (0008,0008) value 3 enumerates: VOLUME / LABEL /
// OVERVIEW / THUMBNAIL. wsireader uses the lowercase form,
// extended with format-specific types where the underlying file
// surfaces them:
//
//	"label"       — slide label / barcode
//	"overview"    — wide-field image of the slide. The DICOM-canonical
//	                term, also used by upstream Python opentile and by
//	                six of wsireader's eight format readers. The
//	                seventh (Iris IFE) intentionally distinguishes
//	                "overview" from "macro" per the IFE spec.
//	"thumbnail"   — full-slide downsample (typically square, JPEG)
//	"map"         — NDPI / IFE: low-magnification map / overview-of-
//	                pyramid; semantically distinct from a wide-field
//	                slide image
//	"probability" — Ventana BIF / IFE: confidence / classification map
//	"macro"       — Iris IFE only. The IFE spec defines LABEL_MACRO
//	                as a type distinct from LABEL_OVERVIEW. Other
//	                formats' wide-field slide images surface as
//	                "overview", not "macro".
//	"associated"  — generic-TIFF heuristic-fallback (v0.10+) when the
//	                classifier can't confidently match a type above
//
// Format readers use the exported AssociatedType constants; the values
// above are stable and part of the public API contract from v0.15 onward.
type AssociatedImage interface {
	Type() AssociatedType
	Size() Size
	Compression() Compression
	Bytes() ([]byte, error)
	// Decode returns the faithfully-decoded pixels for this associated
	// image, honoring opts (Format RGB/RGBA; Scale on codec-backed images
	// only). Unlike Bytes() — which is a re-encoded, predictor-dropping
	// stream for LZW labels — Decode owns all codec / TIFF-strip / predictor
	// handling. Returns decoder.ErrCodecUnavailable when the codec isn't
	// compiled in (e.g. a JPEG 2000 image under a nojp2k build), and
	// ErrUnsupportedCompression when the reader doesn't know the image's
	// compression (CompressionUnknown).
	Decode(opts decoder.DecodeOptions) (*decoder.Image, error)

	// Encoding returns the on-disk encoded form (source strips + TIFF tags)
	// for byte-identical re-emission into a new standalone single-IFD TIFF
	// without re-encoding. ok=false for non-TIFF, non-strip, or synthesized
	// associated images (DICOM frames, IFE, SZI, NDPI synthesized label,
	// OME-TIFF planar pages, Leica SCN tiled).
	Encoding() (AssociatedEncoding, bool)

	// TIFFTags returns the parsed TIFF tags of this associated image's
	// backing IFD. ok=false for non-TIFF formats (DICOM, IFE, SZI) and
	// for implementations that don't retain a page reference.
	TIFFTags() (TIFFTags, bool)

	// IFDOffset returns the byte offset of the IFD backing this associated
	// image, for in-place TIFF editing (e.g. raw IFD splice/replace).
	// ok=false for non-TIFF formats, non-strip associated images, and
	// formats where the implementation doesn't record the offset
	// (currently SVS, generic-TIFF and QPTIFF return ok=true).
	IFDOffset() (int64, bool)
}

// Standard AssociatedImage.Type() values returned by Type() across all
// format readers (documented on AssociatedImage above). Exported so
// consumers can switch/compare against named constants instead of
// hardcoding the literals. The set is open — a format reader may surface
// an additional value — so this is a naming convention, not a closed enum.
const (
	AssociatedLabel       AssociatedType = "label"       // slide label / barcode
	AssociatedOverview    AssociatedType = "overview"    // wide-field image of the slide
	AssociatedThumbnail   AssociatedType = "thumbnail"   // full-slide downsample
	AssociatedMap         AssociatedType = "map"         // NDPI / IFE low-magnification map
	AssociatedProbability AssociatedType = "probability" // BIF / IFE confidence map
	AssociatedMacro       AssociatedType = "macro"       // Iris IFE only (distinct from overview)
	AssociatedGeneric     AssociatedType = "associated"  // generic-TIFF heuristic fallback
)

// TileResult carries the yield from RangeTiles.
type TileResult struct {
	Bytes []byte
	Err   error
}
