package wsireader

import (
	"errors"
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/tiff"
)

var (
	ErrUnsupportedFormat      = errors.New("wsireader: unsupported format")
	ErrUnsupportedCompression = errors.New("wsireader: unsupported compression")
	ErrTileOutOfBounds        = errors.New("wsireader: tile position out of bounds")
	ErrCorruptTile            = errors.New("wsireader: corrupt tile")
	ErrLevelOutOfRange        = errors.New("wsireader: level index out of range")
	ErrImageIndexOutOfRange   = errors.New("wsireader: image index out of range")
	ErrInvalidTIFF            = errors.New("wsireader: invalid TIFF structure")

	// ErrUnknownFormat is returned by Open and OpenFile when no format this
	// build reads claims the input (see [Formats]). It also matches
	// ErrUnsupportedFormat, which formats return when they recognize a file
	// but refuse it, so errors.Is(err, ErrUnsupportedFormat) still catches
	// every file that can't be opened. Exported in v0.91 (#109).
	ErrUnknownFormat error = unknownFormatError{}

	// ErrPyramidOutOfRange is returned by Slide.Pyramid when the index is
	// past the slide's pyramids.
	ErrPyramidOutOfRange = errors.New("wsireader: pyramid index out of range")

	// ErrPlaneOutOfRange is returned by Pyramid.Plane when the pyramid
	// stores no plane at the requested (channel, focal plane).
	ErrPlaneOutOfRange = errors.New("wsireader: no plane at that channel and focal plane")

	// ErrTooManyIFDs is returned when a TIFF IFD chain exceeds the safety cap
	// (1024 IFDs) before terminating. Either the file is corrupt, presents a
	// cycle, or is malicious. Re-exports internal/tiff.ErrTooManyIFDs so
	// callers can errors.Is(err, wsireader.ErrTooManyIFDs).
	ErrTooManyIFDs = tiff.ErrTooManyIFDs

	// Returned (wrapped in TileError) when internal/jpeg cannot parse a JPEG
	// bitstream or assemble a valid one from TIFF fragments.
	ErrBadJPEGBitstream = errors.New("wsireader: invalid JPEG bitstream")

	// Returned when an operation requires an MCU-aligned region and the
	// computed or requested region is not. Primarily an internal invariant
	// guard; consumers encounter it only on malformed slides.
	ErrMCUAlignment = errors.New("wsireader: operation requires MCU alignment")

	// ErrCGORequired matches any error caused by a codec missing from this
	// build: a nocgo build (CGO_ENABLED=0 or -tags nocgo), or a cgo build
	// with a no<codec> tag. Without cgo that covers decoded tiles, regions,
	// thumbnails and associated images, plus NDPI stripped / one-frame raw
	// tiles, the NDPI label and Philips sparse-tile fill (all cropped
	// losslessly through libjpeg-turbo).
	//
	// It is the same value as decoder.ErrCodecUnavailable, so
	// errors.Is(err, ErrCGORequired) and
	// errors.Is(err, decoder.ErrCodecUnavailable) are interchangeable.
	ErrCGORequired = decoder.ErrCodecUnavailable

	// Reserved for future use; currently unfired because v0.2 defaults the
	// NDPI tile size to 512 rather than erroring. Predefined so exporting
	// it later is not a breaking change.
	ErrTileSizeRequired = errors.New("wsireader: tile size not representable for this format")

	// ErrSparseTile is returned (wrapped in TileError) when a tile
	// position falls within the level's grid but the underlying file
	// has no compressed bytes at that cell — the format encodes
	// "absent / blank tile" as a sentinel rather than empty content:
	//   - Iris IFE: NULL_TILE (0xFFFFFFFFFF in the 40-bit offset field);
	//   - DICOM TILED_SPARSE: a cell no frame covers;
	//   - MIRAX: a cell no stored image covers;
	//   - the TIFF readers (generic TIFF, COG-WSI, SVS, OME-TIFF, Leica
	//     SCN, QPTIFF): a tile whose offset and byte count are both 0
	//     (#138). A byte count of 0 at another offset is ErrCorruptTile.
	//
	// Philips TIFF and BIF serve a blank tile for their empty cells
	// instead. Consumers typically translate this into an HTTP 404 or a
	// fixed blank image. Distinct from ErrTileOutOfBounds (the position
	// itself is past the grid). The composited pixel reads (ReadRegion,
	// ReadRegionScaled, ScaledStrips) don't return it: they render an empty
	// cell as background (white on an RGB plane, 0 on a single-sample
	// one), as they do the area outside the level.
	//
	// Added in v0.8 alongside the Iris IFE format package.
	ErrSparseTile = errors.New("wsireader: sparse tile (no compressed bytes at this position)")

	// ErrTileNotStored is returned (wrapped in TileError) by
	// Level.TileLocation when a tile's bytes are not one verbatim range of
	// a source file: wsireader builds the tile (a crop, a blank fill, a
	// decode), or the format doesn't report locations. Read it with Tile.
	//
	// Added for #24.
	ErrTileNotStored = errors.New("wsireader: tile is not stored as a byte range of a source file")

	// ErrMmapUnavailable is returned by [OpenFile] when called with
	// [WithBacking](BackingMmap) but the underlying memory-map
	// operation fails — typically because the file is on a filesystem
	// that doesn't support mmap (some FUSE or network mounts) or the
	// platform lacks `golang.org/x/exp/mmap` support. Wraps the
	// underlying error from `mmap.Open`. A file that can't be opened at
	// all returns its open error instead.
	//
	// The default backing, [BackingAuto], falls back to the os.File /
	// pread path on this error, so callers no longer need to retry.
	//
	// Added in v0.9 alongside the mmap-default OpenFile change.
	ErrMmapUnavailable = errors.New("wsireader: memory-map unavailable for this file")

	// ErrCodecNotRegistered is returned by Level.DecodedTile and friends
	// when no decoder is registered for the level's Compression. The
	// wrapping error message names the compression and the suggested
	// blank-import that fixes it.
	//
	// Added in v0.24 alongside the DecodedTile family.
	ErrCodecNotRegistered = errors.New("wsireader: codec not registered for this slide's tile compression")

	// ErrRegionEmpty is returned by Level.ReadRegion / Plane.ReadRegionScaled
	// when the requested rectangle has no in-bounds pixels.
	//
	// Added in v0.25 alongside the ReadRegion family.
	ErrRegionEmpty = errors.New("wsireader: region has no in-bounds pixels")

	// ErrFormatMismatch fails a read into a caller's image (DecodedTileInto,
	// ReadRegionInto, StitchedTileInto, ReadRegionScaledInto) whose
	// WithFormat differs from the destination's Format. With no WithFormat
	// the destination's Format decides (#69).
	ErrFormatMismatch = errors.New("wsireader: WithFormat differs from the destination image's format")

	// ErrColorManagementUnavailable fails a WithSRGB read of a slide that
	// has an ICC profile when the build has no color management (no lcms2:
	// -tags nolcms2, nocgo, or decoder/all not imported). See
	// ColorManagementAvailable and Slide.CheckSRGB.
	ErrColorManagementUnavailable = errors.New("wsireader: color management unavailable in this build (no lcms2)")

	// ErrICCProfileUnusable fails a WithSRGB read when lcms2 can't build an
	// sRGB transform from the slide's ICC profile (corrupt, or not an RGB
	// profile). See Slide.CheckSRGB.
	ErrICCProfileUnusable = errors.New("wsireader: ICC profile can't be converted to sRGB")

	// ErrDICOMSeriesNotFound is returned by [OpenFile] with
	// [WithDICOMSeriesUID] when the folder holds no WSM series with that
	// UID, or when the path is a .dcm file of a different series (the file
	// decides the series).
	ErrDICOMSeriesNotFound = errors.New("wsireader: DICOM series not found")

	// ErrDICOMConflict is returned when opening a DICOM series in which
	// files share a SOP Instance UID but describe different images: nothing
	// says which is right, so the series isn't opened. Copies of the same
	// image are not a conflict; one is kept. The listing reports conflicts
	// (SeriesInfo.Conflicts in formats/dicom).
	ErrDICOMConflict = errors.New("wsireader: DICOM series has conflicting instances")
)

// TileError wraps a per-tile failure with the (level, x, y) that produced it.
// Consumers use errors.As to extract the coordinates and errors.Is against the
// exported sentinels to branch on the underlying cause.
type TileError struct {
	Level int
	X, Y  int
	Err   error
}

func (e *TileError) Error() string {
	return fmt.Sprintf("wsireader: tile (%d,%d) on level %d: %v", e.X, e.Y, e.Level, e.Err)
}

func (e *TileError) Unwrap() error { return e.Err }

// unknownFormatError is ErrUnknownFormat's type: its own sentinel that also
// matches ErrUnsupportedFormat under errors.Is.
type unknownFormatError struct{}

func (unknownFormatError) Error() string { return "wsireader: unknown format" }

func (unknownFormatError) Is(target error) bool { return target == ErrUnsupportedFormat }
