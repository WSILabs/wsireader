# DICOM WSI (VL Whole Slide Microscopy)

**v0.32 shipped the 11th wsireader format — a DICOM WSI reader for VL Whole Slide
Microscopy Image series.** wsireader reads DICOM WSM via `OpenFile` on either a
directory (scans all WSM instances in it) or any one DICOM file (bounded sibling-scan
within the same directory for the same `SeriesInstanceUID`). Files are recognized by
their DICM preamble, not their name: `.dcm` or no extension at all (3DHISTECH
SlideMaster writes `4_1`, `4_2`, …; #28). This is the first
multi-file format wsireader reads; upstream Python opentile does not support DICOM
(it is TIFF-only via tifffile), so DICOM is firmly in the "superset of opentile,
openslide-like" territory. The reference readers are
[`wsidicom`](https://github.com/imi-bigpicture/wsidicom) (Python, same
imi-bigpicture/Sectra lineage as opentile), `pydicom` for low-level parsing semantics,
and openslide's C DICOM support as an independent implementation.

DICOM WSI is the standardized digital-pathology container defined by DICOM Supplement
145, **VL Whole Slide Microscopy Image** (WSM), SOP Class UID
`1.2.840.10008.5.1.4.1.1.77.1.6`. Unlike every other format wsireader reads, **a
DICOM "slide" is not one file** — it is a set of SOP-instance files (`.dcm`) in a
directory, grouped by `SeriesInstanceUID`, one instance per pyramid level and one per
associated image.

## What's supported

| Capability | Status | Notes |
|---|---|---|
| `OpenFile(dir)` — open a whole directory | ✅ | Scans all WSM instances; non-WSM skipped |
| `OpenFile(any DICOM file)` — open a single instance | ✅ | Bounded sibling-scan for the same SeriesUID in the same directory; any file name (#28) |
| Concatenations (`ConcatenationUID 0020,9161`) — a level split across instances (#28) | ✅ | Parts ordered by In-concatenation Number and joined into one level; each part's Concatenation Frame Offset Number must equal the frames before it, parts must match in size, tiling, transfer syntax and series, and In-concatenation Total Number (when present) must equal the parts found — otherwise the series doesn't open. Counted as one level in listing and the dominant-series rule. Verified on openslide-testdata 3DHISTECH-2 (local-only, 2.4 GB) by cross-level registration |
| Sparse layout without the `TILED_SPARSE` token (#28) | ✅ | Every Dimension Organization Type but `TILED_FULL`, including an absent one, takes frame positions from the per-frame Plane Position (Slide), as wsidicom and libdicom do. Before #28 an absent type was read as raster order, which scrambled sparse levels. A sparse level without a position for every frame (required by PS3.3 A.32.8.4) doesn't open rather than being guessed into raster order |
| Duplicate / conflicting instances (#15) | ✅ | Files sharing a SOP Instance UID and describing the same image (series, total and tile size, frames, samples per pixel; transfer syntax and Photometric Interpretation are storage) are reduced to one: decodable in this build, then usable offset table, then first by path. Same UID, different image → the series fails to open with `ErrDICOMConflict`; listing reports it |
| TILED_FULL organization | ✅ | Raster frame-index (`ty*tilesAcross + tx`); 3DHISTECH + Grundium |
| TILED_SPARSE organization | ✅ | Per-frame `(ColumnPosition, RowPosition)` map built at Open; Leica GT450 |
| JPEG Baseline levels | ✅ | libjpeg-turbo decode via the existing decoder pool |
| JPEG 2000 levels (`.90` / `.91`) | ✅ | OpenJPEG decode; frame extraction is codec-agnostic (raw J2K codestream), only the transfer-syntax → `CompressionJP2K` mapping was needed. Color verified within 1 LSB vs the original JPEG via a lossless `gdcmconv --j2k` transcode |
| HTJ2K levels (`.201` / `.202` / `.203`) | ✅ | openjph decode. `github.com/WSILabs/dicom` recognizes the HTJ2K transfer syntaxes directly, so the cold-path parse is a plain `ParseFile`. (Upstream `suyashkumar/dicom` v1.1.0 didn't know them and SIGSEGV'd on the nil byte order, so `internal/dicom` used to substitute a `.91` proxy UID in the meta header; that workaround was retired when we moved to the fork.) Color verified within 5 LSB vs the original JPEG (ojph_compress + pydicom lossless transcode). Subject to the `nohtj2k` build tag |
| JPEG XL levels and associated images (`.110` Lossless / `.111` JPEG Recompression / `.112`) (#155) | ✅ | `CompressionJPEGXL`, libjxl decode. Each frame is one fragment (PS3.5 A.4.12), a bare codestream or a container; a `.111` frame's JPEG reconstruction data is ignored and the frame decodes to pixels. Photometric Interpretation isn't used: the JPEG XL stream says how to decode it (PS3.5 8.2.15). Before #155 these levels were reported and decoded as JPEG. Verified on `formats/dicom/testdata/jxl` (one 3DHISTECH-1 area in each syntax, from wsitools and dcmjs): `.110` exact against the JPEG series it was made from, `.111` within 3 (libjxl's own DCT math, not libjpeg-turbo's), lossy `.112` within 22. A frame whose header declares more than its tile allows is refused before decoding (`ErrCorruptTile`). libjxl then decodes within a memory budget, and a codestream with more than 4 extra channels is refused (#158). Before libjxl runs, every frame header is read and what libjxl would allocate outside its memory manager is refused with `ErrMemoryLimit`: splines, a frame of more than 4 times the image's area, and an embedded ICC profile larger than the budget; a header that can't be read fails as `ErrCorruptInput`. When an allocation fails all the same, the decode returns `ErrMemoryLimit` instead of ending the process (#161). Subject to the `nojxl` build tag |
| Transfer syntaxes wsireader doesn't decode (RLE, JPEG-LS, JPEG 2000 Part 2, ...) | raw only | `CompressionUnknown`: the series opens and raw tiles read, but decoding fails with `ErrUnsupportedCompression`. Levels used to be guessed as JPEG (#155). A syntax `WSILabs/dicom` doesn't know at all (Deflated Image Frame `.1.2.8.1`, Encapsulated Uncompressed `.1.2.1.98`, private UIDs) can't be parsed, so its instances are skipped and such a series doesn't open; no sample has one |
| Uncompressed associated images | ✅ | `decoder/none` raw passthrough; Leica GT450 label |
| JPEG associated images | ✅ | label / overview / thumbnail per `ImageType` tokens |
| Navigation (`Default()`, `Pyramid` → `Plane` → `Level`) / `Metadata()` / tile reads via `Level.Tile` / `Level.DecodedTile` / `Level.ReadRegion` / `Plane.ScaledStrips` | ✅ | Standard wsireader interfaces |
| Fluorescence series, one instance per (level, optical path) (#42 step 4) | ✅ | One Gray8 or Gray16 plane per optical path, even with one path. Refused since v0.73 until then. See [Fluorescence channels](#fluorescence-channels-42-step-4) |
| Z-stacks: every focal plane of a level in one TILED_FULL instance or concatenation, beside an extended-depth-of-field (EDF) copy (#85) | ✅ | Two pyramids: the EDF image first (pyramid 0, `ExtendedDepthOfField`), then the Z-stack, one plane per focal plane. See [Z-stacks and EDF images](#z-stacks-and-edf-images-85) |
| Verified scanners | Leica GT450, 3DHISTECH, Grundium | Cross-scanner byte-identical frame extraction confirmed |
| `wsireader.FormatDICOM` enum | ✅ | Format string `"dicom"` |
| `internal/dicom` parser (cold path) | ✅ | Wraps `github.com/WSILabs/dicom` (pure Go); no new cgo |
| Header-only open and listing (wsireader#21) | ✅ | An own header walk finds Pixel Data without reading values; the attribute parse sees only the bytes before it. Opening and listing cost a few ms whatever the file size (352 MB instance: ~1.1 s → ~10 ms) |
| Frames read from the file on demand | ✅ | One open file per level, `ReadAt` per frame; no in-memory copy, no mmap. Frame positions from the Extended Offset Table, else the Basic Offset Table, else a one-time walk of the item headers on first use. A table that fails a consistency check (starts at 0, strictly increasing, last frame ends at the sequence delimiter) is ignored: some writers leave the BOT zero-filled (wsitools before WSILabs/wsitools#49) |
| Frame indexes kept after close (#220) | ✅ | A walked level's index stays in a process-wide cache when the slide closes, so opening the file again reads back three item headers rather than every frame's, and `Level.KnownTileMaxSize` is known at open. An entry is keyed by the file's absolute path, size and modification time; the SOP Instance UID and transfer syntax must also match, and the item headers of the first, middle and last frames, and the sequence delimiter after the last, are read back before it is used. Otherwise the level is walked again. 4 bytes per frame, at most 64 MiB by default (`dicom.SetIndexCacheMemory`, `WSIREADER_DICOM_INDEX_CACHE_MEMORY`; 0 turns it off; `dicom.ClearIndexCache`). Opt-in, the indexes are also kept on disk, so other processes skip the walk (`dicom.SetIndexCacheDir`, e.g. `dicom.DefaultIndexCacheDir`, `<user cache folder>/wsireader/dicom-index`; `WSIREADER_DICOM_INDEX_CACHE_DIR`): one file per instance, holding a hash of the path, UID, transfer syntax, size and modification time, the item lengths and a CRC-32C (no path or UID in readable form, though someone who knows a slide's path can tell it was cached), written by rename, checked as in memory, deleted when it fails and kept when it can't be checked just now; at most 256 MiB by default (`dicom.SetIndexCacheDisk`, `WSIREADER_DICOM_INDEX_CACHE_DISK`). `Level.IndexState` (C: `wr_level_index_state`) says whether a level is indexed without indexing it: not needed (an offset table or native Pixel Data), built, needed, or failed. `Level.WarmContext` (C: `wr_level_index` with a cancel flag) indexes a level and can be stopped partway; a stopped walk records nothing for the instance it was walking (a concatenation's instances already walked keep theirs), and the next one starts it over. On a WG-26 Pramana series, the first tile of all 9 levels took 830 ms with the file in the OS file cache, then 0.5 ms in total reopened |
| `Validate` offset-table checks | ✅ | Walks every level's items, also where the frame-index cache supplied the index; an offset table that breaks PS3.5 §A.4 (zero-filled, not increasing, entries not at fragment items, wrong Extended lengths) is a `non-conformant-format` Error; a valid table the reader can't verify and so doesn't use (a last frame spanning several fragments) is an `unverified-index` Warning; a broken item walk is `offsets-out-of-bounds`. The slide reads correctly in every case |
| `Validate` Photometric Interpretation checks | ✅ | Warnings only: JPEG XL decoders ignore the label (PS3.5 8.2.15), so the slide reads the same. `provisional-value`: an instance labeled XYB, which the Whole Slide Microscopy list (PS3.3 C.8.12.4.1.5) doesn't have yet (#189). `photometric-mismatch`: a three-sample JPEG XL (`.110`, `.111`, `.112`) instance whose label contradicts how its first frame is coded, which is read from the frame's headers as `Inspect` reads them, without decoding: RGB coded in XYB (the dcmjs sample in `testdata/jxl`; whether that is valid is unsettled) or in YCbCr; XYB coded in RGB or YCbCr; YBR_FULL_422 coded in RGB or XYB; and YBR_FULL_422 under `.110` or `.112`, which PS3.5 Table 8.2.15-1 allows for three samples only under `.111`. A coding the walk can't tell, other labels and chroma subsampling aren't flagged. Levels are flagged at their pyramid and level, labels, overviews and thumbnails at −1/−1 |

## What's not supported (deferred)

| Capability | Status |
|---|---|
| Multi-fragment-per-frame pixel data | ❌ deferred; not present in fixture corpus |
| JPEG-LS / RLE transfer syntaxes | ❌ deferred; JP2K (`.90`/`.91`), HTJ2K (`.201`–`.203`) and JPEG XL (`.110`–`.112`) now supported, JPEG-LS / RLE remain deferred. Both open raw only (above): JPEG-LS used to be reported as JPEG, whose marker structure it shares (#155). No sample has either |
| Several optical paths in one instance; TILED_SPARSE Z-stacks (per-frame Z offsets); Z-stacks with channels; signed or partly stored (`BitsStored` < `BitsAllocated`) fluorescence samples | ❌ **refused** at open, naming what is missing: no sample has them |
| VOLUME instance covering a different extent than level 0 | left out of the pyramid (v0.73), `Validate` warns `inconsistent-pyramid`. IDC tcga_hnsc: a 144×54 VOLUME instance imaging 1.02×0.38 mm beside a 2040×1536 level 0 imaging 1.02×0.77 mm; wsidicom leaves it out too |
| DICOMweb / PACS network fetch | ❌ permanent YAGNI for this library |
| Raw DICOM attribute access API | ❌ deferred; `s.TIFFDirectories()` returns `ok=false` for DICOM |

## Fluorescence channels (#42 step 4)

Measured on every IDC fluorescence collection (htan_ohsu, htan_wustl,
htan_hms, htan_tnp_sardana): a series stores **one instance per (level,
optical path)**, all sharing one Pyramid UID; every instance is MONOCHROME2
with one unsigned sample (8-bit OHSU; 16 bits allocated and stored on the
others), and every optical path's Illumination Type is **DCM 111743
(Epifluorescence illumination)**. Every brightfield instance we hold is
DCM 111744 (Brightfield illumination). No file gives a display color.

- **When:** a series whose every optical path is epifluorescence opens as
  channel planes, whatever their number (a single downloaded channel opens
  as one Gray16 plane). A single-path series that fails the channel checks
  below opens as one plane, as it did before. Brightfield gray (MONOCHROME2
  without that code) stays one RGB plane, as before. A series mixing the
  two is refused.
- **Planes:** one per optical path, ordered by Optical Path Identifier as
  numbers when every identifier is a non-negative integer (`"0"` … `"39"`
  on every IDC series), else as strings. wsidicom lists them in file order.
  Each path's levels must have the same sizes and tile sizes as every
  other path's.
- **Channels:** `Name` is the Optical Path Description (`DNA`, `CD45`, …),
  else the identifier; `BitsStored` is Bits Stored; `Color` is nil (the
  default palette applies); `Properties` carry `dicom.optical_path_id` and,
  when given, `dicom.illumination_wavelength_nm`.
- **Pixels:** native frames decode as Gray8 or Gray16 (little-endian);
  JPEG 2000 frames (1-component codestreams) too; 8-bit JPEG baseline
  frames as Gray8. Raw tiles are each instance's frames.
- **Refused at open** (several paths) until a sample has them, wrapping
  `ErrUnsupportedFormat`, with the message `OpenFile` reports: several optical paths or focal planes in one
  instance, signed samples, fewer bits stored than allocated, mixed bit
  depths, other photometrics, transfer syntaxes that don't decode to gray
  (HTJ2K, JPEG-LS, RLE), and paths whose levels differ.
- **Checked:** every channel and level of IDC-HTAN-OHSU (60), IDC-HTAN-WUSTL
  (27), and the two coarsest levels of an htan_hms (72) and an
  htan_tnp_sardana series (80, JPEG 2000) read bit-exact against wsidicom
  0.38 (which exposes only OHSU's level 0, so OHSU's other levels were
  checked against frames assembled with pydicom, as were WUSTL and HMS). wsi-fixtures v14 adds IDC-HTAN-WUSTL and Sardana's coarsest
  level for CI.

## Z-stacks and EDF images (#85)

Measured on the one sample, a 3DHISTECH Pannoramic MIDI scan from the
DICOM WG-26 2025 Connectathon (`sample_files/dicom/3DHISTECH-ZSTACK`, CC BY
4.0, local only): brightfield H&E, JPEG baseline, TILED_FULL, 1024×1024
tiles, 10 levels from 48128×68608 (~0.19 µm/px).

- **Layout:** every VOLUME level is stored twice in the same series, at the
  same size. One instance is a Z-stack: Extended Depth of Field (0048,0012)
  `NO`, Total Pixel Matrix Focal Planes (0048,0303) 5, Spacing Between
  Slices (0018,0088) 0.001 mm, all 5 planes in that one instance (level 0's
  in a concatenation of two parts, split inside plane 3). The other is the
  EDF image: `YES`, one plane, Number of Focal Planes (0048,0013) 5 and
  Distance Between Focal Planes (0048,0014) 1 µm. No instance gives a
  plane's Z offset (no Plane Position (Slide) under TILED_FULL). The label,
  overview and thumbnail are single images; the thumbnail is EDF and
  pictures the whole slide area (about 22 × 50 mm), not the scanned
  region, with its Total Pixel Matrix columns and rows swapped against its
  frame (2024 × 896 for an 896 × 2024 JPEG). wsireader reports the frame's
  size and `Validate` flags the mismatch (#87). Blank tiles at levels 0–3 are one canned JPEG, progressive 4:2:0,
  under the baseline transfer syntax (every other frame is baseline 4:2:2);
  it decodes.
- **Frame order:** TILED_FULL frames run along each row, down the rows,
  then through the focal planes from the glass toward the coverslip (PS3.3
  C.7.6.17.3). Plane z of a level is frames [z·n, (z+1)·n) of its n tiles,
  counted across the parts of a concatenation.
- **Pyramids:** a series whose EDF and other VOLUME instances share a
  level size opens as two pyramids: the EDF image first (pyramid 0, what `Default()` and the
  thumbnail show; it is sharper than any single plane), then the Z-stack,
  with one plane per focal plane (`Plane(0, z)`). `Pyramid.ExtendedDepthOfField`
  marks the EDF pyramid. Otherwise the series is one pyramid as before,
  marked EDF when every level is: no sample mixes EDF and other levels of
  different sizes, and splitting them would leave pyramids without their
  larger levels. No other local DICOM sample has an EDF instance.
- **How the EDF image was made (#96):** `Pyramid.EDFFocalPlanes` and
  `EDFFocalPlaneSpacingMicrons` are Number of Focal Planes (0048,0013) and
  Distance Between Focal Planes (0048,0014), 5 and 1 µm on the sample.
  PS3.3 C.8.12.4 requires both when Extended Depth of Field is YES, so a
  writer copying the image as EDF needs them. They describe planes the
  scanner combined, not stored ones (the notes under both attributes set
  them apart from Total Pixel Matrix Focal Planes and Spacing Between
  Slices). Each is read from every instance of the pyramid's levels,
  concatenation parts included, and is 0 unless all record the same usable
  value; it is 0 on a pyramid that isn't EDF. `Validate` reports an EDF
  instance (a level, or a label, overview or thumbnail; the sample's
  thumbnail is EDF) that lacks either attribute as a `missing-metadata`
  Warning naming the file (the first, when several at one level or several
  associated images roll up into one finding). Only presence is checked: the standard gives no
  range for the values. Every EDF instance of the sample records both.
- **Focal planes:** `FocalPlanes[z].OffsetMicrons` is (z − nominal) × the
  spacing, growing toward the coverslip: the direction `FocalPlane`
  documents for every format, which for DICOM the standard states (Z Offset
  in Slide Coordinate System grows with distance from the glass, PS3.3
  C.8.12.2) (#104). The file marks no plane in focus,
  so the nominal plane is the middle one, (Z − 1) / 2, as for OME-TIFF:
  z = 2, offsets −2 … +2 µm. On the sample, the middle plane is the
  sharpest on average (Laplacian variance over the tissue tiles of levels 1
  and 2), falling off evenly on both sides.
- **Files:** a Z-stack's planes share their levels' open files and frame
  indexes; a plane reads its own range of frames.
- **Refused at open** until a sample needs them, wrapping
  `ErrUnsupportedFormat`: levels with different numbers of focal planes,
  a Z-stack that isn't TILED_FULL, a level whose frames aren't planes ×
  tiles, a missing, non-positive or differing Spacing Between Slices, Z
  with several optical paths, and fluorescence focal planes (even one
  path, which would otherwise open as brightfield).
- **Checked:** all 25,494 raw tiles of each complete series (50,988 in
  all; every plane and level of both pyramids) equal pydicom's frames, read from each
  instance's items and placed by the TILED_FULL order; at level 3 the EDF
  image and the middle plane register (mean absolute difference 3.4,
  against 33.7 shifted by 512 px).
- **CI fixture:** `dicom/3DHISTECH-ZSTACK-crop` (wsi-fixtures v16):
  8192 × 4096 px of level 0 at (0, 16384), every focal plane of every
  level, the series' structure kept (level 0's Z-stack in two parts, the
  canned blank tiles in column 0, the label, overview and thumbnail).
  Levels 0–4 keep the source's frames; levels 5–9 are re-encoded. All 294
  raw tiles equal pydicom's frames.
- **Series in the sample's folder:** 5 Series Instance UIDs from one scan.
  Two are complete (21 VOLUME instances each, 10 EDF and 11 Z-stack, as
  level 0's Z-stack is in two parts, plus a label, an overview and a
  thumbnail; identical frames). The overview of one, …672926, is damaged:
  its JPEG starts over from its own first byte after 1 MiB (a second SOI,
  no EOI), so it doesn't decode; `Validate` reports it as `corrupt-data`
  (#88). The repeat lines up with the JPEG's start, not the file's, so the
  writer did it, not a download. One is a
  partial copy: it holds only the second part of level 0's Z-stack
  concatenation and lacks two Z-stack levels, so it doesn't open (a
  missing part is refused, as always), and its UID sorts first. The others
  are a lone label and a lone EDF level 0. See
  [The dominant series](#the-dominant-series).

## Open contracts

**Contract 1 — `OpenFile(path)` only, not `Open(io.ReaderAt, size)`.**
DICOM WSM is a multi-file format. The standard `Open(io.ReaderAt, size)` entry
point operates on a single byte stream and cannot walk siblings; DICOM is
reachable only via `OpenFile` on a directory or a `.dcm` file.

**Contract 2 — single `.dcm` triggers a bounded sibling-scan.**
When `OpenFile` receives a path to a single `.dcm` file it reads the
`SeriesInstanceUID` from that file and scans the same parent directory for other
WSM instances sharing the same SeriesUID. The scan is bounded to the parent
directory only — it does not recurse.

## Choosing an entry point: file vs directory

DICOM WSM is inherently multi-file (a *Series* = many *Instances*), so opening
always gathers files. Two models, both supported:

- **Single `.dcm` (precise, recommended for unattended use).** Anchors to that
  file's `SeriesUID` and assembles only same-series siblings — *unambiguous*
  even if the directory holds other series. The OpenSlide-style model.
- **Directory (convenient).** Globs all WSM instances and **dominant-picks**
  the series with the most levels, distinct VOLUME sizes (ties by intact associated images, then first SeriesUID). Mirrors
  wsidicom's folder model. Convenient, but resolves a multi-series directory
  on its own (the opened slide's `dicom.series_count` property says how many
  series there were). To pick one, list them and open by UID (below).

### `ListWSMSeries(path) ([]SeriesInfo, error)`

Enumerates the WSM series under a path **without opening a slide**, so a caller
can show every slide in a folder (a case dumped into one directory), or detect
a multi-series directory and refuse it instead of trusting the dominant-pick.
Returns one `SeriesInfo` per distinct WSM series, sorted by `SeriesUID`, with
the identifying attributes below plus `Roles`, `OpenPath` and `Dominant`; a
single `.dcm` path returns exactly one anchored entry (flagged `Dominant`). The
scan is metadata-only (skips PixelData), fast-rejects non-DICOM files by DICM
magic, and parses with a bounded worker pool — but it is O(files) (a file's
series is only knowable by reading it) and does **not** truncate, so it stays
correct on large directories. A `DICOMDIR` fast-path (enumerate from the index
in O(1) reads) is a deferred optimization. `OpenSeries` scans through the same
code, so the two always agree (see below), and the output is deterministic.

## Listing and choosing a series

A folder can hold several slides — one WSM *series* each. `ListWSMSeries`
(Go), `wr_dicom_list_series` (C API 1.2) and `wsireader.dicom_list_series`
(Python) list them; `wsireader.WithDICOMSeriesUID` (Go),
`wr_open_opts.dicom_series_uid` (C) and `series_uid=` (Python) open one.

### Per-series attributes

Series-level values come from the series' **level-0 VOLUME instance** (largest
`TotalPixelMatrixColumns`, ties broken by path), or from its first file by path
when it has no VOLUME instance.

| `SeriesInfo` field | C / Python JSON key | Source |
|---|---|---|
| `SeriesUID` | `series_uid` | Series Instance UID `(0020,000E)` |
| `StudyUID` | `study_uid` | Study Instance UID `(0020,000D)` |
| `FrameOfReferenceUID` | `frame_of_reference_uid` | Frame of Reference UID `(0020,0052)` |
| `ContainerIdentifier` | `container_identifier` | Container Identifier `(0040,0512)` — the slide's ID / barcode |
| `SpecimenIdentifiers` | `specimen_identifiers` | Specimen Identifier `(0040,0551)` of each Specimen Description Sequence `(0040,0560)` item; empty values skipped, duplicates dropped, item order kept |
| `AccessionNumber` | `accession_number` | Accession Number `(0008,0050)` |
| `SeriesDescription` | `series_description` | Series Description `(0008,103E)` |
| `SeriesNumber` + `HasSeriesNumber` | `series_number` (`null` when absent, empty or not an integer) | Series Number `(0020,0011)` |
| `InstanceCount` | `instance_count` | WSM instances in the series (all roles) |
| `LevelCount` | `volume_level_count` | pyramid levels over the series' pyramids: distinct VOLUME sizes, EDF and other instances counted apart (a concatenation's parts and a fluorescence series' optical paths count once, #42 step 4; a concatenation missing a part doesn't count, #85, when the loss shows: a gap in the frame offsets, fewer parts than In-concatenation Total Number, or a TILED_FULL frame count short of every tile) |
| `Roles` | `roles` | ImageType roles present, in the order VOLUME, LABEL, OVERVIEW, THUMBNAIL |
| `OpenPath` | `open_path` | Absolute path of the level-0 VOLUME file (else the first file); opening it opens this series |
| `Dominant` | `dominant` | The series `OpenFile(folder)` opens |
| `Manufacturer` / `Model` / `Magnification` | `manufacturer` / `model` / `magnification` (`null` when 0) | `(0008,0070)` / `(0008,1090)` / ObjectiveLensPower `(0048,0112)` |

The C document is an object, `{"api_version": [2, 4], "series": [...]}`;
missing strings are `""`, missing numbers `null` and arrays are never `null`.
Example (`scan_621_grundium_dicom`):

```json
{"api_version":[1,2],"series":[{"series_uid":"1.2.246.606.1.3.0.3447.1778024193.102559",
  "study_uid":"1.2.246.606.1.2.0.3447.1778024193.102560",
  "frame_of_reference_uid":"1.2.246.606.1.3.0.3447.1778024193.102561",
  "container_identifier":"scan_621_","specimen_identifiers":["scan_621_"],
  "accession_number":"","series_description":"","series_number":1,
  "instance_count":6,"volume_level_count":3,
  "roles":["VOLUME","LABEL","OVERVIEW","THUMBNAIL"],
  "open_path":"C:\\...\\scan_621_grundium_dicom\\scan_621__pyr00.dcm","dominant":true,
  "manufacturer":"Grundium","model":"Ocus 40","magnification":null}]}
```

### The dominant series

`OpenFile(folder)` opens the series with the **most levels**: distinct
VOLUME sizes, counted apart for EDF and other instances (an EDF pyramid and
a Z-stack of 10 levels each count 20; #85), without a concatenation that is
missing a part (it wouldn't open). VOLUME instances were counted before #42
step 4, so a fluorescence series' many optical paths outranked a
brightfield pyramid. Among series tied on levels, the first (by Series
Instance UID) whose JPEG label, overview and thumbnail pass `Validate`'s
marker walk (#88) wins; failing that, the **lexicographically first Series
Instance UID**. Those images are read only on a tie (#89). In the Z-stack
sample's folder, the partial copy (17 levels) loses to the complete copies
(20) though its UID sorts first, and of the two complete copies, …770079
wins: …672926 sorts first, but its overview is damaged. One function
(`dominantSeriesUID`) decides it for both `OpenSeries` and `ListWSMSeries`, over
the same scan — files with the DICM preamble (any name), parsed in parallel, kept
only when they are WSM (`1.2.840.10008.5.1.4.1.1.77.1.6`) with a positive total
pixel matrix, ordered by path — so `dominant: true` is exactly what a plain
folder open picks. A single-`.dcm` listing has one entry, always dominant.

### Opening by UID

`WithDICOMSeriesUID(uid)` (trimmed of whitespace / NUL padding; `""` = the
default) makes `OpenFile` try only the DICOM reader:

| Path | Result |
|---|---|
| folder holding that series | opens it |
| folder without it | `ErrDICOMSeriesNotFound` (C `WR_ERR_RANGE`) |
| `.dcm` of that series | opens it |
| `.dcm` of another series | `ErrDICOMSeriesNotFound` — the file decides the series |
| not DICOM (e.g. an `.svs`, or a folder with no DICOM file) | error wrapping `ErrUnsupportedFormat` (C `WR_ERR_FORMAT`); no fall-through to the other readers |
| missing path | the stat error (C `WR_ERR_IO`) |

In Go the same is available as `dicom.OpenSeriesUID(path, uid)`.

### Properties of an opened slide

An opened DICOM slide's `Metadata().Properties` carries, when non-empty:
`dicom.SeriesInstanceUID`, `dicom.StudyInstanceUID`,
`dicom.ContainerIdentifier`, `dicom.AccessionNumber`,
`dicom.SeriesDescription`, `dicom.SeriesNumber` (all from the level-0 VOLUME
instance) and `dicom.series_count` — the number of WSM series in the scanned
folder, so a caller can tell that opening a folder chose one of several
(`dicom.Metadata.SeriesCount` holds the same number). The library never logs.

## Tile order in the file

Measured 2026-12-14 by sorting each level's stored tiles (`TileLocations`) by offset (#66).

- **Row-major:** IDC-TCGA-LUAD, 3DHISTECH-2 (TILED_SPARSE, two concatenated instances at level 0) and Grundium are row-major on every level.
- **Leica GT450** (Leica-4, TILED_SPARSE) stores the bottom row first, each row left to right. It is no known strategy, which is why `TileOrder` measures rather than trusting the dimension organization.

`Level.TileOrder` reports the order per level; `Level.TilesInFileOrder` lists the stored tiles by offset, for reading a file front to back whatever its order (#66).

## Implementation references

- Reader package: `formats/dicom/`
- Metadata parser: `internal/dicom/` — wraps `github.com/WSILabs/dicom` for
  cold-path attribute parsing (preamble + group-0002 meta, nested undefined-length
  SQ traversal for functional-group sequences, encapsulated PixelData header),
  run over the header bytes only; `internal/dicom/header.go` locates Pixel Data
  and the Extended Offset Table. `formats/dicom/frames.go` indexes and reads the
  frames from the file on demand (wsireader#21).
- The header walk checks every value length before the parser, which
  allocates each value at its declared length, sees it (#133), and the parser
  must read every header as the walk did.
  - **Cut from what the parser sees:**
    - the Extended Offset Table, which the walk reads itself;
    - every Per-Frame Functional Groups Sequence, which `readFramePositions`
      reads (#27). Inside it the walk allows what only the parser would
      misread, such as a nested UN of undefined length;
    - a top-level element whose VR the parser reads with another header
      layout than PS3.5 Table 7.1-1, found by asking the linked parser how it
      reads each VR (`internal/dicom/parserlayout.go`, #202);
    - a private top-level UN of undefined length, Implicit VR inside (PS3.5
      §6.2.2), which the parser reads as the file's syntax (#203). An empty
      one, with no items or only empty ones, reads the same in both and is
      left alone.
  - **Refused, since they can't be cut:** such elements inside a sequence or
    in the file meta group, and headers the two would read differently, all
    malformed (#203):
    - a delimiter with a nonzero length (§7.5);
    - a 2-byte length of 0xFFFF, which the parser takes for undefined. No
      value has an odd length;
    - an item or delimiter tag where a data element belongs. A zero-length
      Item Delimitation Item ending a defined-length item isn't conformant
      either, but both read it alike, so it is accepted;
    - an undefined length the parser doesn't read as a sequence of items. It
      asks the parser's own `tag.GetVRKind`, with the VR from the file or, in
      Implicit VR, from the parser's dictionary. It reads Pixel Data by tag
      whatever the VR;
    - an undefined length in the file meta group;
    - a second Transfer Syntax UID, or one that isn't a plain UID (digits
      and dots, then padding). The parser takes the first, trims both ends
      and splits on backslashes, so a leading space or a second value made
      it read the data set under another syntax than the walk checked;
    - a standard tag written as a UN of undefined length, whose contents
      cutting would lose.
  - **Skipped:** Pixel Data nested in a sequence, such as an Icon Image (#203).
  - Parser versions up to `v1.1.0-wsilabs.2` read OV, SV and UV with a 2-byte
    length and lost sync after an Extended Offset Table (#202).
- Design spec: `docs/superpowers/specs/2026-06-02-dicom-reader-design.md`
- Plan: `docs/superpowers/plans/2026-06-02-dicom-reader.md`
- Work branch: `feat/dicom-reader`

---

## Format basics

- **Container**: per SOP instance — a 128-byte preamble, the `DICM`
  magic at offset 128, a group-0002 **File Meta Information** header
  (always Explicit VR Little Endian) carrying the Transfer Syntax UID,
  then the main data set encoded per that transfer syntax. WSM data sets
  are Explicit VR Little Endian in practice.
- **Detection**: `DICM` at byte 128 identifies a DICOM file;
  `SOPClassUID (0008,0016) == VLWholeSlideMicroscopyImageStorage`
  identifies WSM. Assembling the *slide* additionally requires scanning
  sibling `.dcm` files in the directory and grouping by
  `SeriesInstanceUID (0020,000E)`.
- **Mental model**: one series = one slide. VOLUME instances of
  decreasing `TotalPixelMatrix` size are the pyramid levels; LABEL /
  OVERVIEW / THUMBNAIL instances are associated images. Each instance's
  pixel data is **tiled into frames**; one frame = one compressed tile.
- **Associated image size**: a label, overview or thumbnail reports its
  Total Pixel Matrix. A single-frame one's frame (Columns × Rows) must
  hold it: it may be larger, a tile padded past the image, but when the
  Total Pixel Matrix doesn't fit (3DHISTECH's thumbnail swaps it) the
  frame's size is used, which is what it decodes to, and `Validate`
  reports `non-conformant-format` for it, at pyramid and level −1 (#87).
- **Tiles → frames**: the image is stored as `NumberOfFrames (0028,0008)`
  frames inside encapsulated `PixelData (7FE0,0010)`. Frame dimensions
  are `Rows (0028,0010)` × `Columns (0028,0011)`. A frame's compressed
  bytes are a complete, self-contained codestream — the natural unit for
  a `RawTile` passthrough.
- **Frame ordering** — `DimensionOrganizationType (0020,9311)`:
  - **TILED_FULL**: implicit raster order; frame index =
    `row*ceil(TotalPixelMatrixColumns/Columns) + col`. No per-frame
    metadata.
  - **TILED_SPARSE**: each frame's grid position is given explicitly in
    the Per-Frame Functional Groups Sequence (see below). **This is what
    Leica emits** — see "Corrected assumptions".
- **Codecs**: selected by Transfer Syntax UID — and they line up with
  codecs wsireader already owns:

  | Transfer syntax | UID | wsireader codec |
  |---|---|---|
  | JPEG Baseline | `1.2.840.10008.1.2.4.50` | ✅ `decoder/jpeg` (libjpeg-turbo) |
  | Uncompressed (native) | `1.2.840.10008.1.2.1` | ✅ pyramid levels since v0.73: frames located by computed offset; 8-bit RGB (either planar configuration) and 8-bit MONOCHROME2 (as gray RGB) decode; a fluorescence channel's 8- or 16-bit samples decode as Gray8 or Gray16 (#42 step 4). Brightfield >8-bit, MONOCHROME1 and YBR return `decoder.ErrUnsupportedPixelFormat` (raw tiles still readable). Associated images: as before |
  | JPEG 2000 | `…4.90` / `…4.91` | ✅ `decoder/jpeg2000` (OpenJPEG) |
  | HTJ2K | `…4.201`–`.203` | ✅ `decoder/htj2k` (openjph); the parser proxy-substitution it once needed was retired with the move to `WSILabs/dicom` |
  | JPEG XL | `…4.110`–`.112` | ✅ `decoder/jpegxl` (libjxl), since #155 |
  | JPEG-LS | `…4.80` / `…4.81` | ❌ deferred; raw tiles only (`CompressionUnknown`) |
  | RLE Lossless | `1.2.840.10008.1.2.5` | ❌ deferred; raw tiles only (`CompressionUnknown`) |
  | Deflated Image Frame, Encapsulated Uncompressed | `…1.2.8.1`, `…1.2.1.98` | ❌ the instance is skipped: `WSILabs/dicom` doesn't know these UIDs, so it can't parse the file |

## Fixture inventory — `sample_files/dicom/`

| Fixture | Form | Notes |
|---|---|---|
| `Leica-4/` (extracted) | directory of 6 `.dcm` | **Leica GT450** export via "Leica ScnUtility" 1.0.1; the inspected reference (below) |
| `Leica-4.zip` | 81 MB | zipped form of the above |
| `3DHISTECH-1.zip` | 345 MB | 3DHISTECH-scanned DICOM WSI |
| `scan_621_grundium_dicom.zip` | 340 MB | Grundium-scanned DICOM WSI |

A broader public corpus exists at the NCI **Imaging Data Commons (IDC)**
and openslide-testdata.

## `Leica-4` — the inspected reference series

Six instances, one `SeriesInstanceUID`. Scanner: Leica Biosystems
**GT450** (the same scanner family behind our SVS GT450 fixtures),
DeviceSerialNumber `SS12143`, SoftwareVersions `1.0.1`, writer AE Title
`Leica ScnUtility`. All frames JPEG Baseline **except the label**, which
is uncompressed.

| Instance | `ImageType (0008,0008)` | Size (px) | Frames (grid) | Tile | Encoding (PhotometricInterp) | Role |
|---|---|---:|---|---|---|---|
| 65 MB | `DERIVED\PRIMARY\VOLUME\RESAMPLED` | 23374×22079 | 8004 (92×87) | 256×256 | JPEG Baseline (**RGB**) | **Level 0** — 1.05 µm/px |
| 16 MB | `…VOLUME\RESAMPLED` | 5843×5519 | 506 (23×22) | 256×256 | JPEG Baseline (RGB) | **Level 1** — 4.2 µm/px |
| 13 MB | `…VOLUME\RESAMPLED` | 1460×1379 | 36 (6×6) | 256×256 | JPEG Baseline (RGB) | **Level 2** — 16.8 µm/px |
| 13 MB | `…THUMBNAIL\RESAMPLED` | 1920×1813 | 1 (whole) | — | JPEG Baseline | associated **thumbnail** |
| 980 KB | `ORIGINAL\PRIMARY\LABEL\NONE` | 608×547 | 1 (whole) | — | **uncompressed** (native RGB) | associated **label** |
| 128 KB | `ORIGINAL\PRIMARY\OVERVIEW\NONE` | 1491×605 | 1 (whole) | — | JPEG Baseline | associated **overview** (macro) |

The VOLUME pyramid is a clean 4× ladder (23374 → 5843 → 1460).
`ImageType` cleanly separates levels (VOLUME) from associated images
(LABEL / OVERVIEW / THUMBNAIL → our `AssociatedImage.Type()`).
`ObjectiveLensPower` = 40; `ImagedVolumeWidth/Height` ≈ 24.6 × 23.2 mm;
`PixelSpacing` is per-instance.

### TILED_SPARSE position mechanism (as observed)

Every instance — even the single-frame label — declares
`TILED_SPARSE`. Per-frame grid position lives in:

```
(5200,9230) PerFrameFunctionalGroupsSequence
  └─ item[frame]
       └─ (0048,021A) PlanePositionSlideSequence
            └─ item  (#=5)
                 (0040,072A) XOffsetInSlideCoordinateSystem   DS  (mm)
                 (0040,073A) YOffsetInSlideCoordinateSystem   DS  (mm)
                 (0040,074A) ZOffsetInSlideCoordinateSystem   DS
                 (0048,021E) ColumnPositionInTotalImagePixelMatrix  SL  (1-based px)
                 (0048,021F) RowPositionInTotalImagePixelMatrix     SL  (1-based px)
```

The integer **`ColumnPositionInTotalImagePixelMatrix` /
`RowPositionInTotalImagePixelMatrix`** are 1-based **pixel** coordinates
of each tile's top-left corner. Tile index =
`tx = (col-1)/Columns`, `ty = (row-1)/Rows` (e.g. col 257, row 1281 with
256-px tiles → `tx=1, ty=5`). The reader builds the
`(tx,ty) → frameIndex` map once at Open. Note: although declared SPARSE,
these grids are **dense** (frames == full grid), so no blank-fill is
actually needed for `Leica-4` — but frame order is not guaranteed raster,
so the position map must still be read.

### PixelData encapsulation (as observed)

```
(7FE0,0010) OB (PixelSequence)
  (FFFE,E000) item  ← Basic Offset Table, EMPTY (0 bytes)
  (FFFE,E000) item  ← frame 1: complete JFIF JPEG (FF D8 FF E0 …)
  (FFFE,E000) item  ← frame 2: complete JFIF JPEG
  …
```

- The **Basic Offset Table is empty** and there is **no Extended Offset
  Table** (`7FE0,0001`). So there is no O(1) frame seek for free — the
  reader walks the fragment items once at Open to record each
  frame's byte offset/length, then freezes that table (lock-free hot
  path, same as our other formats).
- Each frame is exactly **one fragment = one complete standalone JFIF
  JPEG**. No shared JPEG tables to splice (unlike some SVS), so `RawTile`
  is a trivial fragment slice. (Multi-fragment-per-frame is deferred.)

## Corrected assumptions (why we inspected before designing)

Inspecting `Leica-4` moved two items from "deferrable" to "day-one
mandatory" and surfaced two silent-corruption risks. (These were the
*Leica-only* corrections; the cross-scanner section below corrects them
further — most importantly, **TILED_FULL turns out to be the common
case**, not the SPARSE one.)

1. **TILED_SPARSE must be supported from day one** — but it is Leica's
   organization, **not** universal. A Leica DICOM reader must implement
   the Per-Frame position map ("support TILED_FULL first, defer SPARSE"
   would not read Leica at all), *and* must support TILED_FULL, which the
   other two scanners use (see cross-scanner section).
2. **Empty Basic Offset Table** → must scan fragments at Open to build
   the frame index; cannot rely on the BOT.
3. **Mixed encoding within one series** → JPEG frames for
   VOLUME/THUMBNAIL/OVERVIEW but **uncompressed** native pixels for the
   LABEL. The reader needs both the codec path and a raw passthrough in
   the same slide.
4. **JPEG photometric is RGB, not YBR** → the JPEG decode must **not**
   apply a YCbCr→RGB color transform for these frames. Getting it wrong
   yields color-swapped tiles — a real parity-risk knob.
5. **Metadata and per-frame data are nested in functional-group
   sequences** (`PixelSpacing`/`ObjectiveLensPower` under Shared
   Functional Groups → Pixel Measures; positions under Per-Frame
   Functional Groups → Plane Position). The parser cannot be
   top-level-only — it needs real undefined-length SQ traversal (items +
   delimiters).

What held up from the initial speculation: the multi-file-series model,
the 1:1 frame↔raw-tile fit, the `ImageType`→level/associated split, and
that the codecs we already own (JPEG + uncompressed) cover this file
with zero gaps.

## Cross-scanner validation (Leica + 3DHISTECH + Grundium)

A throwaway prototype (`suyashkumar/dicom` for cold metadata + an own
mmap fragment-offset-walk for raw frames) was run against all three
fixture scanners. The offset-walk reproduced every frame **byte-identical**
to the library on all three (Grundium 16384 frames, 3DHISTECH 3304
frames) while holding ~16 bytes/frame instead of the library's ~50
MB/level. The scanners diverge substantially:

| | Leica GT450 | 3DHISTECH | Grundium |
|---|---|---|---|
| Organization | **TILED_SPARSE** | **TILED_FULL** | **TILED_FULL** |
| Tile size | 256² | 1024² | 512² |
| Levels / downsample | 3 / 4× | 10 / **2×** | 3 / 4× |
| Base px | 23374×22079 | 57344×60416 | 65536² |
| JPEG 2nd marker | APP0 (JFIF) | COM | DQT |
| Basic Offset Table | empty | empty | empty |
| Label codec | **uncompressed** | JPEG | JPEG |
| Series hygiene | clean | non-WSM / 0×0 instances present | clean |
| File naming | UID | `0000NN.dcm` | semantic |

Lessons the reader absorbs from v1:

- **Both organizations are mandatory; TILED_FULL is the common case**
  (2 of 3). FULL needs a computed raster frame-index
  (`ty*tilesAcross + tx`); SPARSE needs the position map.
- **Tile size, level count, and downsample ratio all vary** — derive
  every geometry value per-instance from `TotalPixelMatrix`; assume no
  fixed ladder.
- **Frames are opaque JPEG** — three different second markers
  (APP0 / COM / DQT). Treat as SOI-delimited; never assume JFIF.
- **Empty BOT is universal** — always build the offset table by walking
  fragments.
- **Series hygiene** — filter by `SOPClassUID == WSM` and skip instances
  with zero/missing `TotalPixelMatrix` (3DHISTECH carries such instances
  in the series).

The full reader design:
[`docs/superpowers/specs/2026-06-02-dicom-reader-design.md`](../superpowers/specs/2026-06-02-dicom-reader-design.md).

## Architecture notes

- **Multi-file Open is the defining architectural distinction.** The
  standard factory takes a single `io.ReaderAt + int64 size`; DICOM's
  directory/series-aware entry point is wired as a path-aware `OpenFile`
  hook in `formats/dicom/`. The standard `Open(io.ReaderAt, size)` call
  cannot reach DICOM.
- **`internal/dicom` parser is the cold-path layer.** Handles preamble +
  `DICM`, group-0002 meta header → transfer syntax, Explicit-VR data set,
  **nested undefined-length SQ traversal**, encapsulated PixelData
  fragment header. Backed by `github.com/WSILabs/dicom` (pure Go —
  no new cgo). The attribute set actually read at Open is small and
  knowable; the library is not used on the hot path.
- **`RawTile` fit is clean**: find frame index for `(tx,ty)` via the
  SPARSE position map or FULL raster formula → read the fragment from the
  level's file at its offset-table (or walked) position → return bytes.
  (Before wsireader#21 the whole instance was copied into memory at Open.) `DecodedTile` routes to the
  existing pooled decoder by transfer syntax; uncompressed instances go
  through `decoder/none`.
- **TIFF-tag API is N/A** — like IFE/SZI, `s.TIFFDirectories()` returns
  `ok=false`. A raw DICOM-attribute exposure API is a separate future
  opportunity.
- **Robustness note**: `Leica-4`'s `AcquisitionDateTime` carries a
  garbage timezone suffix (`+429496728900`, ~`0xFFFFFFFF`). The parser
  tolerates malformed DT/DS values without failing Open.

## Metadata mapping

| DICOM source | wsireader `Metadata` |
|---|---|
| `PixelSpacing (0028,0030)` (Shared FG → Pixel Measures) or `ImagedVolumeWidth ÷ TotalPixelMatrixColumns` | `MPP.X`/`MPP.Y` |
| `ObjectiveLensPower (0048,0112)` | `Magnification` |
| `Manufacturer (0008,0070)` / `ManufacturerModelName (0008,1090)` / `SoftwareVersions (0018,1020)` | `ScannerManufacturer` / `ScannerModel` / `ScannerSoftware` |
| `SourceApplicationEntityTitle (0002,0016)` or `ImplementationVersionName (0002,0013)` | `Writer` |
| Optical Path Sequence → `ICCProfile (0028,2000)` | `ICCProfile()` (from the first VOLUME level) |
| An associated instance's own `ICCProfile (0028,2000)` | its `wsireader.ICCProfiler.ICCProfile()` → `Slide.AssociatedColor` = `ColorSourceOwn` |
| `ImageType (0008,0008)` token (LABEL/OVERVIEW/THUMBNAIL) | `AssociatedImage.Type()` |
| Series / Study Instance UID, Container Identifier, Accession Number, Series Description, Series Number; series count of the folder | `Properties` `dicom.*` (see [Properties of an opened slide](#properties-of-an-opened-slide)) |

## Color management

Each DICOM instance carries its own optional ICC profile in its Optical Path
Sequence, so a label, overview or thumbnail instance can have a profile of its
own, or none (opentile-go#147). The slide's `ICCProfile()` is the pyramid's (first VOLUME
level) and is applied only to pyramid pixels (`WithSRGB` on Level/Pyramid
reads, `RenderThumbnail`, the tissue of `RenderMacro`). An associated image is
described by **its own** instance's profile: `Slide.DecodeAssociated(a,
WithSRGB())` (C `wr_associated_decode` + `WR_DECODE_SRGB`) converts it with
that profile, and returns an instance without one unconverted. Identical
profiles share one lcms2 transform per slide. The Grundium fixture
(`scan_621_grundium_dicom`) carries the same sRGB-v4 profile on its label,
overview and thumbnail as on its pyramid.

## Parity opportunity

Because `Leica-4` is a **GT450** — the same scanner behind our SVS GT450
fixtures — a future DICOM-vs-SVS pixel comparison on a matched slide
would be a strong *independent* correctness oracle (the two paths share
no decoder lineage). More generally, openslide's C DICOM reader is an
independent implementation suitable for a pixel-tolerance oracle, the
way openslide already serves the benchmark suite.

## References

- DICOM standard: PS3.3 (WSM IOD / Supplement 145), PS3.5 (encoding,
  encapsulated pixel data, Basic/Extended Offset Table), PS3.6 (data
  dictionary).
- `wsidicom` (Apache 2.0): https://github.com/imi-bigpicture/wsidicom —
  the canonical WSI-DICOM reader, same lineage as opentile.
- `pydicom`: low-level parsing reference.
- openslide DICOM support (LGPL 2.1, read-for-understanding only):
  independent C implementation; series assembly + level detection.
- `WSILabs/dicom` (MIT): https://github.com/WSILabs/dicom — a maintained
  fork of [`suyashkumar/dicom`](https://github.com/suyashkumar/dicom); the
  pure-Go DICOM parser used for cold-path attribute parsing in
  `internal/dicom/`. No new cgo.
- Inspection tooling: DCMTK `dcmdump` (`brew install dcmtk`).
- Fixtures: `sample_files/dicom/` (`Leica-4/` extracted; 3DHISTECH and
  Grundium zips); NCI Imaging Data Commons for a broader corpus.
