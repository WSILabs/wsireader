# MRXS (3DHISTECH MIRAX)

**Status: supported (brightfield), `formats/mrxs`, since v0.72** (#6; plan:
[`docs/superpowers/plans/2026-12-11-mrxs-reader-plan.md`](../superpowers/plans/2026-12-11-mrxs-reader-plan.md)).
The first section says how the reader presents a slide; the rest records
what was *measured* on real files, which the reader is built on.

## Reading MIRAX slides

- **Open the `.mrxs` file** with `wsireader.OpenFile` (`formats/all`
  registers the reader). The `.mrxs` file is only a preview picture; the
  slide lives in the sibling folder of the same name. A fluorescence slide
  is refused with an error wrapping `ErrUnsupportedFormat` (out of scope).
  Stored images may be JPEG, PNG or uncompressed BMP (`IMAGE_FORMAT =
  BMP24`, `Compression` `CompressionBMP`, decoded in pure Go; #40).
- **One pyramid**, one level per zoom level. `Size` is OpenSlide's level
  size; `MPP` comes from that level's section.
- **Stitched, like BIF.** Stored images overlap and are placed by camera
  position, so every level has `OverlapMode == OverlapStitched`. A slide
  exported with overlaps removed (version 2.3, below) has no camera layout:
  its images tile the level edge to edge, and are composited the same way:
  `ReadRegion`, `ReadRegionScaled`, `ScaledStrips` and `StitchedTile`
  composite the slide. Where nothing was scanned the output is white
  (OpenSlide returns transparent there).
- **`Level.Tile(x, y)` returns a stored image** (a standalone JPEG, PNG or BMP,
  `TileSize` = the stored image size) on the level's image grid: cell
  `(x, y)` is image `(x·s, y·s)` of the `IMAGENUMBER_X × IMAGENUMBER_Y` grid,
  where s is the level's downsample from full resolution. Cells without an
  image return `ErrSparseTile`. Tiles are raw scanner output: they overlap
  and don't tile `Size`.
- **Associated images:** label (`ScanDataLayer_SlideBarcode`), overview
  (`…SlideThumbnail`, OpenSlide's "macro") and thumbnail (`…SlidePreview`).
- **Metadata:** `Magnification` (`OBJECTIVE_MAGNIFICATION`), level-0 `MPP`,
  `ScannerManufacturer` "3DHISTECH", `ScannerModel`
  (`SCANNER_HARDWARE_VERSION`), `ScannerSoftware`
  (`SCANNER_SOFTWARE_VERSION`, commas as dots), `AcquisitionDateTime`
  (`SLIDE_CREATIONDATETIME`, day/month/year), the `scan-duration-seconds`
  property, and every key of `[GENERAL]` and the scan data section as
  `mrxs.<SECTION>.<KEY>`. No ICC profile.
- **Display rotation (advisory, #37):** MIRAX stores the slide portrait
  (every sample's overview and pyramid).
  - **`SlideRotation`:** `[GENERAL] VIMSLIDE_SLIDE_ROTATION` when present
    and an integer, modulo 360 and down to a multiple of 90 (source
    `file`). Mirax2.2-1 has 90; Mirax2.2-4 and both fluorescence samples
    have 360, which is 0. So Mirax2.2-4 stays portrait, though it's stored
    the same way as Mirax2.2-1: a file value is what the file records. Without the key (CMU-1, -2, -3, the quick saves, the
    SlideMaster export), 90 by convention: SlideViewer shows CMU-3 as
    stored, and the intended view is 90° clockwise from that.
  - **`LabelRotation`:** 180 by convention when there's a label.
    CMU-1, -2, -3 and Mirax2.2-1's labels are stored upside down;
    Mirax2.2-4's is upright, so a text-orientation detector (openscope-qt
    has one) knows better.
  - **Never applied:** pixels and coordinates stay as stored.
- **`Validate`** reports index entries starting inside a data file's header
  or running past its end (`offsets-out-of-bounds`), and data files that are
  missing or belong to another slide (`non-conformant-format`).
- **Open cost:** the index and camera positions are parsed at open (CMU-1
  43 ms, Mirax2.2-1 125 ms); a level's layout is built on its first read.

Sources: OpenSlide's format description (<https://openslide.org/formats/mirax/>,
CC BY-SA 4.0; facts re-derived, not copied), the files themselves, and
OpenSlide 4.0.1's output as a black-box oracle. OpenSlide's code (LGPL) and its
ImHex patterns are not read.

## Samples measured

From openslide-testdata `Mirax/`, each zip checked against `index.yaml`'s
SHA-256, extracted to `sample_files/mrxs/` (local, gitignored):

| Sample | Version | Notes |
|---|---|---|
| CMU-1 | 1.9 | full-resolution scan; the canonical case |
| CMU-2 | 1.9 | full scan, same canvas as CMU-1 (109,240 × 220,696); openscope-qt's MRXS sample |
| CMU-3 | 1.9 | full scan, same canvas as CMU-1 |
| CMU-1-Saved-1_2 | 1.9 | quick save at 1/2 |
| CMU-1-Saved-1_16 | 1.9 | quick save at 1/16 |
| Mirax2.2-1 | 2.2 | compressed positions, different camera |
| Mirax2.2-4-PNG | 2.2 | PNG images; otherwise like Mirax2.2-1 (#40) |
| Mirax2.2-4-BMP | 2.2 | BMP24 images; a separate scan of the same slide as -PNG (positions differ by a few pixels) (#40) |
| CMU-1-Exported | 2.3 | export with overlaps removed: no camera layout (#40) |
| Mirax2-Fluorescence-1 | 2 | fluorescence (out of scope) |

CMU-2 and CMU-3 behave like CMU-1: level 0 bit-exact against OpenSlide (12
regions each), every level within 0.31 px of OpenSlide.

## Files

- **`X.mrxs` is a JPEG**: a ~42 KB preview picture, not a container or index.
  Detection must go by name: a `.mrxs` file with a sibling folder `X/`
  holding `Slidedat.ini`. Never sniff the `.mrxs` bytes for a format.
- **`X/Slidedat.ini`**: UTF-8 **with BOM**, CRLF, `KEY = VALUE` lines in
  `[SECTIONS]`. Lists every other file.
- **`X/Index.dat`** (name from `[HIERARCHICAL] INDEXFILE`) and
  **`X/DataNNNN.dat`** (names from `[DATAFILE] FILE_n`). Each name must be one
  file in `X/` (not `..`, not a Windows device name such as `NUL`), checked
  at open for every `FILE_n`.

## Slidedat.ini keys a reader needs

| Section / key | Meaning (measured) |
|---|---|
| `GENERAL.SLIDE_ID` | 32 hex chars; repeated in the index and data-file headers |
| `GENERAL.CURRENT_SLIDE_VERSION` | 1.9, 2, 2.2, 2.3 seen; gates the position encoding |
| `GENERAL.IMAGENUMBER_X/Y` | the image grid, in **full-resolution** image units (also for quick saves) |
| `GENERAL.CameraImageDivisionsPerSide` | images per camera frame per side (4 in every sample) |
| `GENERAL.SLIDE_TYPE` | `SLIDE_TYPE_BRIGHTFIELD` or `SLIDE_TYPE_FLUORESCENCE` |
| `GENERAL.OBJECTIVE_MAGNIFICATION` | e.g. 20 |
| `HIERARCHICAL.HIER_n_*`, `NONHIER_n_*` | layer/record names, counts, sections; record order = index order |
| `LAYER_0_LEVEL_k_SECTION.DIGITIZER_WIDTH/HEIGHT` | stored image size (340×256 CMU, 338×254 Mirax2.2, 347×260 fluorescence) |
| `…MICROMETER_PER_PIXEL_X/Y` | per-level MPP |
| `…OVERLAP_X/Y` | camera overlap **in that level's pixels**, halving per level, fractional at high levels (120 → 0.234) |
| `…IMAGE_CONCAT_FACTOR` | camera positions per stored image per side at a quick save's base level (4 at 1/16); absent (0) on full scans, 1 elsewhere |
| `…IMAGE_FORMAT` | JPEG; `PNG` and `BMP24` in the -4 samples |
| `…IMAGE_FILL_COLOR_BGR` | background (16777215 = white) |

Only hierarchical layer 0 ("Slide zoom level") holds image data in brightfield
samples; the "filter level" and "scan info" layers are empty, and so is the
"Microscope focus level" layer Mirax2.2-1 adds (no z-stack in the samples).
CMU-1-Exported's focus layer isn't empty but lists level 0 again: all 40,244
entries point at the same bytes as level 0's.

## Images: JPEG, PNG, BMP24 (#40)

- **PNG** (`Mirax2.2-4-PNG`): standalone PNG files, decoded with the standard
  library. Level 0 bit-exact against OpenSlide (12 regions); higher levels
  register within 0.38 px.
- **BMP24** (`Mirax2.2-4-BMP`): standalone Windows bitmaps, every one with a
  14-byte file header and 40-byte info header, 24 bits per pixel, `BI_RGB`
  (uncompressed), pixels at byte 54, BGR, rows padded to 4 bytes (338 px:
  1,014 → 1,016 bytes) and stored **bottom-up** (positive height). Decoded by
  wsireader in pure Go (`internal/assocdecode`); 32-bit and top-down rows are
  also read, other variants (palettes, bitfields, RLE) refused. Level 0
  bit-exact against OpenSlide (12 regions), which confirms the row order;
  higher levels register within 0.51 px.

## Exported slides: version 2.3, no overlaps (#40)

`CMU-1-Exported` is what 3DHISTECH SlideMaster's MRXS → MRXS export writes
when told to eliminate overlaps: the stitched slide re-tiled.

- No `CameraImageDivisionsPerSide`, no position record (`NONHIER_COUNT =
  0`), `OVERLAP_X/Y = 0` on every level, 256×256 JPEG images on a 427×862
  grid, no associated images (OpenSlide lists none either).
- **Placement:** a level-n image at grid cell (x, y) goes whole at
  (x/2ⁿ·256, y/2ⁿ·256): the images tile the canvas edge to edge. Canvas is
  427·256 × 862·256 = 109,312 × 220,672, halving per level, OpenSlide's on
  every level.
- **Measured:** level 0 bit-exact against OpenSlide (12 regions); every
  higher level identical too (MAD 0 over 14 regions), since all positions
  are integers.
- The reader takes this layout only when all three hold (no divisions, no
  positions, zero overlap); a slide missing just one is refused.

## Index file — confirmed

Every claim on OpenSlide's page held: a 5-char version (`01.02`/`01.03`),
`SLIDE_ID`, then two little-endian int32 root pointers (hierarchical,
non-hierarchical) at offset `5 + len(SLIDE_ID)`; each record points to a
linked list of pages (count, next; first page empty). Hierarchical items:
image index = `y * IMAGENUMBER_X + x`, offset, length, file number.
Non-hierarchical items: two zeros, offset, length, file number. At zoom level
k, every image coordinate is a multiple of 2^k (zero exceptions in four
samples). Level 0 may span several data files (Mirax2.2-1: two).

## Data files

Header `01.01` + `SLIDE_ID` as UTF-16LE **truncated to half its length**
(even in a 2009 v1.9 file), then the file number and padding; data starts at
296 in every record seen.

Each data file is read with the slide's `WithBacking` choice, like a
single-file slide: memory-mapped by default, falling back to `ReadAt` (#39).
Before v0.75 they were always read with `(*os.File).ReadAt`, which on Windows
holds a per-file lock: parallel raw-tile reads of CMU-1 fell from 67k
tiles/s at one goroutine to 47k at eight. Mapped: 213k at one, 250–350k at
four to eight (Windows 11, 16 cores; the rest is Go allocation per tile, the
same as a mapped SVS).

## Camera positions

- One 9-byte entry per **camera position**: flag, x, y (int32 LE). Count =
  `(IMAGENUMBER_X / divisions) × (IMAGENUMBER_Y / divisions)` (88×244 = 21,472;
  81×239 = 19,359). Flag 1 = scanned; the flagged count equals
  `NONHIERLAYER_0_SECTION.SCANNED_FOV_COUNT`.
- v1.9: `VIMSLIDE_POSITION_BUFFER/default`, raw. v2.2:
  `StitchingIntensityLayer/StitchingIntensityLevel`, a **zlib stream**
  (RFC 1950: header `78 9c`, Adler-32 trailer). OpenSlide's page says
  "DEFLATE-compressed"; the zlib wrapper is measured. (An earlier draft of
  these notes said raw DEFLATE: the survey probe had silently fallen back to
  skipping the 2-byte header.)
- **Units: the file's base-level pixels.** The 1/2 save's positions are
  exactly 8× the 1/16 save's.
- **They are measured stitching positions, not a grid.** Steps cluster at
  frame − overlap (CMU-1: ~1,240 right, ~904 down) with ±15 px jitter, and
  Mirax2.2-1's vertical steps drift 3–4 px sideways. Because each camera's
  position is absolute, that drift needs no integration (unlike BIF joints).
- OpenSlide's `bounds-x/y` equal the minimum flagged position exactly.

## Geometry

- Camera frame = `divisions × DIGITIZER_WIDTH` × `divisions × DIGITIZER_HEIGHT`
  at full resolution (CMU-1: 1,360 × 1,024).
- **Canvas (full scans):** `cols × (frameW − overlapX) + overlapX` by the
  same in y, with cols/rows = camera grid. Exact against OpenSlide for CMU-1
  (109,240 × 220,696) and Mirax2.2-1 (101,832 × 219,976).
- **Quick saves differ.** A save at 1/2ⁿ drops the n finest levels: CMU-1's
  levels 1–9 equal the 1/2 save's 0–8 (same items, files, overlaps). Index
  coordinates stay in the full-resolution grid. OpenSlide's canvas for saves
  doesn't follow the full-scan formula with the save's own level-0 overlap
  (1/2: 57,230 matches `88 × (680 − 30) + 30`, i.e. the next level's
  overlap; 1/16: 7,436 = 22 × 338). See the canvas note below.
- Level n+1 = 2×2 level-n images downsampled, overlaps baked in (as
  documented; same structure as BIF's reduced levels).

## Placement (level 0) — measured exact against OpenSlide

Composed regions match OpenSlide 4.0.1's `read_region` **bit for bit**
(identical SHA-256 of RGBA) on 108 golden regions across CMU-1/-2/-3, both
quick saves, Mirax2.2-1, Mirax2.2-4-PNG/-BMP and CMU-1-Exported (`formats/mrxs/testdata/oracle_regions.json`, regenerated
by `oracle_regions.py`). The model (`formats/mrxs/layout.go`):

- Let D be a level's downsample relative to full resolution: 1 for a full
  scan's level 0; 2ⁿ for a quick save at 1/2ⁿ (level-0 grid coordinates are
  multiples of it); and ×2 per level above.
- **D ≤ divisions:** a stored image lies inside one camera photo. It goes at
  the camera's position plus `((x mod div)/D·W, (y mod div)/D·H)`.
- **D > divisions** (the 1/16 save's level 0, `IMAGE_CONCAT_FACTOR` 4): a
  stored image is k×k camera frames side by side, **not stitched**
  (k = D/div). Each W/k × H/k piece goes at its own camera's position. This is
  the "multiple positions per image" case, and the same structure as BIF's
  subtiles.
- **Units of unscanned cameras are skipped** (their stored positions are 0).
- **Draw order: ascending image index (row-major), then pieces row-major;**
  later units cover earlier ones. No blending: alpha is only 0 or 255, and
  uncovered pixels are transparent black.
- **Canvas:** `(IMAGENUMBER_X / D)·W − (cols − 1)·(OVERLAP_X / D)` (and y),
  floored. Exact for full scans and the 1/2 save; 3–8 px over on the 1/16 save
  (7,439 × 15,502 against OpenSlide's 7,436 × 15,494). That is blank margin
  only: coordinates match OpenSlide either way, and level 0 is bit-exact
  inside it. Left as is (#40): OpenSlide's 1/16 size is exactly images ×
  (W − 2, H − 2) = 22 × 338 by 61 × 254, or equivalently our formula with
  0.5 px of overlap per camera instead of 7.5/16 = 0.47, but no single rule
  found fits it and the other two samples, and OpenSlide's format page
  doesn't say how it sizes levels. With one 1/16 sample, a rule fitted to
  it would be a guess.

## Placement above level 0 — measured against OpenSlide

The same model holds with D doubling per level, so a full scan's levels from
D = 8 up are piece-decomposed like the 1/16 save's base level. Two
differences from level 0:

- **OpenSlide draws at fractional positions (`pos / 2ⁿ`) with antialiasing**:
  its alpha has partial values at image edges from level 1 up (64/128/192 at
  level 1). So pixels can't match bit for bit, and the gate is geometric.
  We place at `pos / 2ⁿ` **rounded to nearest** (`roundShift`): registration
  against OpenSlide over 140 regions on every level of all nine samples has
  mean 0.1 px, worst 0.51 (an odd position is x.5 at level 1). Flooring is biased
  by up to +0.84 px.
- **Pieces can be fractional** (340 / 8 = 42.5 px at level 5): they are cut at
  rounded boundaries, `round(s·W/k)`, so they tile the stored image without
  gaps or drift (BIF's precise subtile crop).
- **Level n's canvas is ⌊level 0 / 2ⁿ⌋**, matching OpenSlide on every level.
- **Seams at deep levels (fixed v0.72.1).** Pieces there are a few pixels
  wide (level 9: 340/128 = 2.66 px per camera, cameras 2.42 px apart, overlap
  0.23 px). Rounding piece sizes and positions separately left 1-px columns
  between adjacent cameras uncovered, which showed as white stripes through
  the tissue at low power. A piece that stops short of an adjacent scanned
  camera by ≤ 2 px is now widened to reach it, taking the adjacent stored
  pixels. Only uncovered pixels change, so level 0 stays bit-exact. Gaps next
  to an *unscanned* camera remain: that's missing data, and OpenSlide shows
  it too. Gate: `TestNoSeams` (every adjacent scanned pair touches, every
  level).

Gates: `TestLevelsRegister` (each level vs the level below, downsampled 2×,
within 1 px; 92 pairs, worst 0.91) and `TestLevelsRegisterWithOpenSlide`
(`-tags parity`, `WSIREADER_OPENSLIDE_PYTHON`; within 0.6 px).

## Tile order in the file

Measured 2026-12-14 by sorting each level's stored tiles (`TileLocations`) by offset (#66).

- **Quick save:** the 1/16 quick save (CMU-1-Saved-1_16) is column-major on every level.
- **Export:** the version 2.3 export (CMU-1-Exported) is row-major at level 0 and nearly so above.
- **Ordering:** tiles in several data files are ordered by data file (`Slide.Sources` index), then offset.

`Level.TileOrder` reports the order per level; `Level.TilesInFileOrder` lists the stored tiles by offset, for reading a file front to back whatever its order (#66).

## Associated images

Non-hierarchical `Scan data layer` records, sizes/types declared in
`NONHIERLAYER_0_LEVEL_k_SECTION`: `ScanDataLayer_SlideBarcode` (label, JPEG),
`ScanDataLayer_SlideThumbnail` (OpenSlide "macro", JPEG),
`ScanDataLayer_SlidePreview` (OpenSlide "thumbnail", JPEG). Other records
(scan maps, histograms, XML, stitching and status maps) aren't images a reader
exposes.

## Oracle

`openslide-python` + `openslide-bin` (OpenSlide 4.0.1, official Windows build)
from pip in an isolated virtualenv reads every sample; no WSL needed.
