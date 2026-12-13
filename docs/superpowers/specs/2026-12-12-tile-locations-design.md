# Tile byte locations (#24): design

Status: **agreed** (2026-12-12; decisions at the end). Not yet implemented.

## Goal

A tile server that reads slides from object storage needs to know where a
tile's bytes live in the source file, so it can fetch the tile with one HTTP
range request instead of parsing the file at serve time. wsireader reports
that location when, and only when, the tile is stored verbatim.

wsireader only reports facts about the source file. Building indexes, pack
files, or repacking synthesized tiles stays with the caller.

## What the files actually do (measured)

For every local sample, every pyramid level, up to 8 tiles per level
(corners, center and interior), we read `Tile`, `TilePrefix` and
`TileBodyInto`, then searched the source file(s) for the bytes. Codes:

- **W**: `Tile()` itself is a verbatim byte range of a source file.
- **B**: the body is a verbatim range, and `SpliceJPEGTile(TilePrefix(), body)
  == Tile()`.
- **S**: an empty cell (`ErrSparseTile`).
- **—**: synthesized by wsireader (crop, fill or decode).

| Format | Samples | Result |
|---|---|---|
| SVS, JPEG | CMU-1-Small-Region, 239551 (3 levels) | **B** everywhere (prefix = JPEGTables, 301 B) |
| SVS, JPEG 2000 / LZW / none | 590_crop_* (ImageScope) | **W** |
| Generic TIFF (JPEG) | CMU-1-Small-Region.stripped | **B** (prefix 285 B) |
| COG-WSI | CMU-1-Small-Region_cog-wsi | **W** |
| OME-TIFF, tiled | CMU-1-Small-Region.ome | **W** |
| Leica SCN | Leica-Fluorescence-1 (4 levels) | **W** |
| Philips TIFF | Philips-4 (9 levels) | **B** for stored tiles; blank-filled tiles **—** |
| NDPI | CMU-1 (4 levels) | **—** everywhere: stripped and one-frame levels are cropped |
| BIF, DP 200 | Ventana-1 (8 levels) | **W** |
| BIF, legacy iScan | OS-2 (10 levels) | **B** (prefix 570 B) |
| IFE | cervix_2x_jpeg (9 levels) | **W** |
| DICOM, encapsulated | 3DHISTECH-JP2K/-HTJ2K, IDC LUAD/HNSC, Leica-4, Grundium (JPEG, JP2K, HTJ2K) | **W** |
| DICOM, sparse | 3DHISTECH-2 (10 levels) | **W** where a frame exists; absent frames error |
| MRXS | CMU-1, both quick saves (all levels) | **W** for stored images; empty cells **S** |

Not measured locally: SZI (no sample here; tile entries are required to be
stored uncompressed, so they should be **W** at the entry's data offset),
bare DZI (each tile is its own file), uncompressed DICOM frames (offset is
computed, so should be **W**), NDPI natively tiled levels (no sample known),
OME-TIFF one-frame levels (cropped, so **—**).

Two findings from the measurement:

1. **The prefix matters on three formats.** SVS JPEG, generic-TIFF JPEG and
   legacy BIF store tiles without their JPEG tables. Philips does too. A
   location is only useful with `TilePrefix()`, which is what #24 proposed.
2. **DICOM's absent sparse frames don't return `ErrSparseTile`** (they return
   a plain "tile absent" error), while MRXS does. That is a separate bug to
   fix first, so "not stored" means the same thing everywhere.

## API

```go
// TileLocation is where a stored tile's bytes live in a source file.
type TileLocation struct {
	Source int   // index into Slide.Sources()
	Offset int64 // byte offset in that file
	Length int64 // byte count
}

// TileLocation reports where tile (tx, ty)'s stored bytes live.
//
// When err is nil: the bytes at [Offset, Offset+Length) of
// Sources()[Source], spliced with TilePrefix() by SpliceJPEGTile (or used
// as they are when TilePrefix() is nil), equal Tile(tx, ty).
//
// ErrTileNotStored: the tile is synthesized (cropped, filled, decoded) or
// its bytes are not one contiguous range. Fall back to Tile.
// ErrSparseTile: the cell is empty. Out-of-range coordinates and I/O
// errors are returned as for Tile.
func (l *Level) TileLocation(tx, ty int) (TileLocation, error)

// TileLocations walks the level in row-major order, one result per tile,
// like Tiles.
func (l *Level) TileLocations(ctx context.Context) iter.Seq2[Point, TileLocationResult]

// Sources lists the files TileLocation refers to, in a fixed order: the
// slide file for single-file formats, the data files for MRXS, the
// instance files for DICOM. Paths are relative to the path the slide was
// opened from (its directory, for a file), with forward slashes, so an
// index built from them stays valid when the slide moves. A slide opened
// from an io.ReaderAt has one source, "", meaning that reader.
func (s *Slide) Sources() []string

var ErrTileNotStored = errors.New("wsireader: tile is not stored verbatim")
```

Differences from the proposal in #24, and why:

- **An error instead of `ok bool`.** A location can fail for reasons other
  than "synthesized": out-of-range coordinates, an empty cell, or I/O (DICOM
  builds some frame indexes on first use). The sentinel keeps the common
  check a one-liner: `errors.Is(err, wsireader.ErrTileNotStored)`.
- **Bare DZI reports `ErrTileNotStored`.** Each DZI tile is already its own
  file, so a server can range-read it without help. Listing every tile file
  in `Sources()` would make it huge.
- **BIF and MRXS report the stored tiles** (`OverlapStitched`): a location
  points at the same bytes `Tile` returns, which are raw overlapping frames
  or camera images, not display tiles. The documentation says so; callers
  that can't handle overlap shouldn't serve those levels from locations.

## Implementation

- An internal optional interface, found through the `UnwrapReader` chain
  like `Validator`:

  ```go
  type tileLocator interface {
  	ImageTileLocation(image, level, tx, ty int) (source int, off, n int64, err error)
  	Sources() []string
  }
  ```

  A reader without it returns `ErrTileNotStored` for every tile, so formats
  can be added one at a time.
- Per format, the offset tables the readers already hold:
  - TIFF family (SVS, generic TIFF, COG-WSI via its inner reader, OME-TIFF
    tiled, Leica SCN, Philips stored tiles, BIF): `TileOffsets` /
    `TileByteCounts` of the level's page. One-frame, stripped and filled
    tiles return `ErrTileNotStored`.
  - NDPI: `ErrTileNotStored` (no natively tiled level known).
  - IFE: its tile table.
  - DICOM: the frame index (file, offset, length) per instance; native
    frames at `i × frameSize`.
  - MRXS: the index item (data file, offset, length).
  - SZI: the ZIP entry's data offset (entries are stored, per spec).
- **Fix first:** DICOM absent sparse frames return `ErrSparseTile`.

## C and Python

C API 1.4:

- `wr_tile_location(level, tx, ty, &wr_tile_location)` fills
  `{struct_size, source, offset, length}`. It returns `WR_ERR_NOT_STORED`
  (new code) or `WR_ERR_SPARSE`.
- `wr_source_count` / `wr_source_path` use the size-query buffer pattern.

Python: `level.tile_location(x, y)` returns a `(source, offset, length)`
tuple or `None`, and `slide.sources` is a list.

## Tests

- **Round-trip on every fixture**, made permanent from this measurement: for
  sampled tiles with a location, read the range from `Sources()[Source]`,
  splice the prefix, and compare with `Tile`. The public-fixture
  integration job runs it in CI.
- **Negative cases:** NDPI stripped and one-frame levels, Philips filled
  tiles and OME one-frame levels return `ErrTileNotStored`; MRXS and DICOM
  empty cells return `ErrSparseTile`.
- **Mutation check:** an off-by-one in any reader's offset must fail the
  round-trip.

## Decisions (2026-12-12)

1. Bare DZI returns `ErrTileNotStored`.
2. `Sources()` paths are relative to the opened path.
3. Order of work: the DICOM sparse-error fix; the Go API with the TIFF
   family; DICOM, MRXS, IFE, SZI; then C API 1.4 and Python.
