# QPTIFF (Akoya / PerkinElmer Vectra)

**Status: supported (whole-slide scans), `formats/qptiff`, since v0.90**
(#13; plan:
[`docs/superpowers/plans/2026-12-19-qptiff-reader-plan.md`](../superpowers/plans/2026-12-19-qptiff-reader-plan.md)).
The first section says how the reader presents a slide; the rest records
what was *measured* on real files, which the reader is built on.

## Reading QPTIFF slides

- **Detection:** a TIFF or BigTIFF whose first directory's `Software` tag
  starts with `PerkinElmer-QPI`. `formats/all` registers the reader ahead
  of generic-TIFF, which used to claim the brightfield scans (see
  [Before the QPTIFF reader](#before-the-qptiff-reader-v089)). Open with
  `wsireader.OpenFile` or `wsireader.Open`.
- **Roles from `ImageType`:** every directory's ImageDescription is parsed
  (one that isn't valid UTF-8 reads as Windows-1252, as in tifffile), and
  the `ImageType`s must come in the order every sample follows: the
  full-resolution images, the thumbnail, levels of reduced images (one per
  band), then an overview and a label in either order. Roles are never
  guessed from image sizes.
- **Brightfield** (one RGB full-resolution image): one pyramid with one
  RGB8 plane.
- **Fluorescence** (one 8-bit, 1-sample image per band): one pyramid with
  one Gray8 plane per band, in file order (`Plane.C` is the band). Each
  `Channel` takes its band's `Name` and `Color` (`r,g,b`), and its
  `ExposureTime` (µs) as the property `qptiff.exposure_time`. LuCa's bands
  are `DAPI`, `FITC`, `CY3`, `Texas Red` and `CY5`. `DisplayDefaults`,
  `RenderComposite` and the composite thumbnail work as for OME-TIFF
  channels. A single 1-sample image opens as a one-band scan.
- **Levels:** one per resolution, each the one above halved (`Downsample`
  2, 4, 8, …); `MPP` is level 0's scaled to the level. Tiled levels (JPEG,
  LZW or uncompressed; 512 × 512 in every sample) return their stored
  tiles from `Level.Tile`, and `TileLocation` gives their byte ranges.
- **The coarsest level is stored in strips.** `internal/striplevel`
  (shared with OME-TIFF) assembles it on first read, in a cache of a
  quarter of `WithMemoryBudget`, and serves it as tiles of level 0's tile
  size. Decoded reads crop the assembled pixels exactly. `Level.Tile`
  re-encodes the crop (JPEG strips as JPEG of quality 95, LZW or
  uncompressed strips losslessly as LZW), and `TileLocation` reports
  `ErrTileNotStored`. A scan stored only in strips takes `WithTileSize`,
  else 512 × 512.
- **Associated images:** `thumbnail`, `overview` and `label`, by
  `ImageType`: RGB in LZW strips, decoded in pure Go. No sample carries an
  ICC profile, on these or on the pyramid.
- **Metadata:**
  - `MPP`: level 0's `XResolution` / `YResolution` when `ResolutionUnit`
    is cm, the scanner's calibrated pixel size (0.4989 µm for the H&E
    scans, 0.4980 µm for LuCa). Any other unit means "unknown" in the
    format note: `MPP` stays 0.
  - `Magnification`: `ScanProfile`'s `ScanResolution` `Magnification` (20
    in all three scans), the magnification that goes with the pixel size;
    failing that, the number `Objective` starts with. The objective itself
    is in the properties (`qptiff.Objective`,
    `qptiff.ScanResolution.ObjectiveName`): `10x` for LuCa.
  - `ScannerManufacturer` `PerkinElmer` (what the files say; Akoya took
    over the Vectra line). `ScannerSoftware` and `Writer` from
    `AcquisitionSoftware` (`VectraPolaris 1.0`). `AcquisitionDateTime` from
    the TIFF `DateTime` tag, which has no time zone.
  - Properties: `qptiff.<Element>` for every leaf element of the first
    directory's description but `ScanProfile` and `ValidationCode`
    (`SlideID`, `Identifier`, `ComputerName`, `CameraName`, …); in a
    fluorescence scan that directory is band 0's, so `qptiff.Name`,
    `qptiff.Color` and `qptiff.ExposureTime` are band 0's.
    `qptiff.ScanResolution.<Element>` for `PixelSizeMicrons` (the nominal
    0.5), `Magnification`, `ObjectiveName` and `Binning`, and
    `qptiff.Software` for the `Software` tag. `Metadata.ImageDescription` is
    the first directory's XML.
  - `TIFFDirectories` lists every directory: levels by band and level,
    associated images by type.
- **`Validate`:** the TIFF byte-range checks (`offsets-out-of-bounds`), and
  a `DescriptionVersion` other than 2 as `unverified-version` (a Warning:
  such a file opens when its structure fits, read as version 2). The three
  scans have no finding.
- **Refused**, with an error naming the directory and what doesn't fit:
  - **inForm component exports** (`IsUnmixedComponent` `True`, or float
    samples in a pyramid image): analysis output, not slides. All four
    sample exports are refused.
  - **Layouts no sample shows:** `ImageType`s out of order; a level that
    isn't the one above halved, or whose bands differ in size or storage,
    or are named unlike level 0's; a second overview or label; samples
    other than 8-bit chunky RGB or one 8-bit gray band per image; codecs
    other than JPEG, LZW or none (LZW or none for associated images);
    `Predictor`, shared `JPEGTables`, JPEG strips of a gray band or in a
    single strip; tiles over 4,096 × 4,096 and associated images over
    512 MiB decoded.
  - Broken TIFF structure (missing size tags, tile or strip tables that
    don't match the image or run past the end of the file) wraps
    `ErrInvalidTIFF`; every other refusal wraps `ErrUnsupportedFormat`.
- **Open cost:** every directory sits at the head of the file and is
  parsed at open: 2 ms for the H&E scans, 9 ms for LuCa (warm cache).

Sources: PerkinElmer's format note (*PerkinElmer image format*, P. Miller,
2014, revised 2015; `PKI_Image Format.docx` in the OME sample set), the files
themselves, and tifffile (BSD) as reference reader and pixel oracle.
Bio-Formats (GPL) is a black box only: its output is read, never its code.
Issue #13's notes were checked against these sources and are used only where
they agree.

## Samples measured

OME's public set, <https://downloads.openmicroscopy.org/images/Vectra-QPTIFF/perkinelmer/>
(CC BY 4.0, © PerkinElmer), in `sample_files/qptiff/` (local, gitignored).
Every size matches the server listing.

| Sample | Kind | Size | Images |
|---|---|---|---|
| `PKI_scans/HandEcompressed_Scan1.qptiff` | whole-slide scan, brightfield | 422 MB | RGB, JPEG tiles |
| `PKI_scans/HandEuncompressed_Scan1.qptiff` | whole-slide scan, brightfield | 2.76 GB | RGB, LZW tiles |
| `PKI_scans/LuCa-7color_Scan1.qptiff` | whole-slide scan, fluorescence | 2.09 GB | 5 × 8-bit bands, LZW tiles |
| `PKI_fields/HnE_3_1x1component_data.tif` | inForm unmixed components | 24 MB | 2 × float32, LZW strips |
| `PKI_fields/HandEcompressed_[11004,54205]_2x2component_data.tif` | inForm unmixed components | 117 MB | 2 × float32, LZW tiles + strips |
| `PKI_fields/LuCa-7color_[13860,52919]_1x1component_data.tif` | inForm unmixed components | 85 MB | 8 × float32, LZW strips |
| `PKI_fields/LuCa-7color_[17572,60173]_3x3component_data.tif` | inForm unmixed components | 923 MB | 8 × float32, LZW tiles + strips |

All carry `DescriptionVersion` 2, the version the format note describes.

**CI fixtures** (wsi-fixtures v17, `qptiff.tar`, CC BY 4.0): crops of two
of the scans, cut by wsi-fixtures' `scripts/make_qptiff_crops.py`. Each
keeps the source's directories, tags and descriptions in the source's
order; only the image sizes and the offset and byte count tables change,
and the image data follows directory by directory rather than interleaved.
Their `.PROVENANCE` files say how they were cut.

| Fixture | Size | Images |
|---|---|---|
| `qptiff/HandEcompressed_crop.qptiff` | 35.7 MB | RGB, classic TIFF, 3,840 × 3,520 → 240 × 220 (5 levels); levels 0–3 the scanner's JPEG tiles byte for byte, level 4 JPEG strips re-encoded with the scanner's settings and markers |
| `qptiff/LuCa-7color_crop.qptiff` | 52.0 MB | 5 × 8-bit bands, BigTIFF, 2,528 × 2,656 → 79 × 83 (6 levels); LZW re-encoded, levels 0–4 in tiles, level 5 in strips |

Both keep the whole slide's thumbnail, overview and label byte for byte.
The LuCa crop is the rectangle of `ome-tiff/LuCa-7color_crop.ome.tiff`
(Bio-Formats' OME-TIFF of the same scan) and decodes to the same pixels,
band for band and level for level.

## Container

- **Little-endian TIFF or BigTIFF.** The LuCa scan is **BigTIFF** though
  the file is 2.09 GB; every other sample is classic TIFF, including the
  2.76 GB uncompressed H&E scan. The note says the choice depends on image
  size, and the uncompressed pixels fit that: LuCa's are 4.3 GB (5 bands ×
  24,960 × 34,560), the H&E scan's 2.5 GB.
- **Detection:** the `Software` tag (305) is `PerkinElmer-QPI` on every
  directory of every sample (the note: "starts with `PerkinElmer-QPI`").
  Every directory also has an `ImageDescription` whose root element is
  `<PerkinElmer-QPI-ImageDescription>`.
- **Every directory is at the head of the file**, before any image data.
  The pyramid levels' data is interleaved through the file, not stored
  level by level; within a level, tiles and strips are in row-major order.

## Directory layout

The note's rule, confirmed on every sample: with **N** images per
resolution (N = 1 for brightfield RGB; N = number of bands for fluorescence
or unmixed components, each a 1-sample image):

| Directories | `ImageType` | Content |
|---|---|---|
| 0 … N−1 | `FullResolution` | the full-resolution images |
| N | `Thumbnail` | RGB, LZW strips, 270–480 px on its long side |
| next N, repeated | `ReducedResolution` | each level half the size of the one above (exactly, in every sample), until ≤ 2K × 2K |
| then | `Overview` | RGB, LZW strips (whole-slide scans only) |
| last | `Label` | RGB, LZW strips (whole-slide scans only) |

- **`ImageType` agrees with position in every directory of every sample.**
  tifffile's reader (`series_qpi`) goes by shape alone: consecutive
  directories of the full-resolution shape, then the thumbnail, then levels
  of exactly half the size, then overview and label by position.
- The format note lists the overview before the label in its table, and the
  label first in its text. The files put the **overview first**.
- `NewSubfileType` is 0 for full-resolution images and associated images, 1
  for reduced levels.
- **The coarsest level is stored in strips, not tiles**, in every sample
  with more than one level (the note: tiled only above about 2K × 2K).
  Strips are 16 rows. The component exports of ≤ 2K × 2K have one level, in
  strips.

## Storage, per image

Brightfield scans (both samples, same layout):

| Directory | Size | Storage |
|---|---|---|
| 0 | 30,720 × 26,640 | 512 × 512 tiles, 3,180 |
| 1 thumbnail | 480 × 416 | LZW strips |
| 2–4 | 15,360 × 13,320 → 3,840 × 3,330 | 512 × 512 tiles |
| 5 | 1,920 × 1,665 | strips, 16 rows, same codec as the tiles |
| 6 overview | 2,084 × 4,024 | LZW strips |
| 7 label | 521 × 449 | LZW strips |

- **Codec:** JPEG (7) for every pyramid image of `HandEcompressed`, LZW (5)
  for every pyramid image of `HandEuncompressed`; the thumbnail, overview
  and label are LZW in both. No `Predictor`, no ICC profile.
- **`Photometric` = RGB (2), `PlanarConfiguration` = 1** for every RGB image.
- **The JPEGs are RGB-encoded, not YCbCr:** component IDs `R`, `G`, `B`
  (82, 71, 66), 1 × 1 sampling, no APP14 marker, no `JPEGTables`: each tile
  and each strip is a complete JPEG with its own tables. A strip of the
  coarsest level is a 1,920 × 16 JPEG (the last one 1,920 × 1). wsireader's
  JPEG decoder reads these as RGB: a level-0 tile decodes bit-identically to
  tifffile, as does an LZW tile of the uncompressed scan.

The fluorescence scan (LuCa, N = 5):

| Directories | Size | Storage |
|---|---|---|
| 0–4 | 24,960 × 34,560 | one per band, 8-bit gray (`Photometric` 1), LZW, 512 × 512 tiles |
| 5 thumbnail | 195 × 270 | RGB, LZW strips |
| 6–10, 11–15, 16–20, 21–25 | 12,480 × 17,280 → 1,560 × 2,160 | 5 bands per level, LZW tiles |
| 26–30 | 780 × 1,080 | 5 bands, LZW strips, 16 rows |
| 31 overview | 2,090 × 4,036 | RGB, LZW strips |
| 32 label | 522 × 450 | RGB, LZW strips |

Within a level, bands are in the same order as the full-resolution images
(each directory names its band). The scan is portrait.

No sample has an empty tile. As in the other TIFF readers, a tile whose
offset and byte count are both 0 reads as empty: `ErrSparseTile`, and
background in region reads. A byte count of 0 at another offset is
`ErrCorruptTile` (#138; see [generictiff.md](generictiff.md#empty-tiles)).

## ImageDescription

XML, one per directory. Elements seen, in order:

| Element | Values seen |
|---|---|
| `DescriptionVersion` | `2` |
| `AcquisitionSoftware` | `VectraPolaris 1.0` (scans), `Jenga` (inForm exports) |
| `ImageType` | as above |
| `Identifier` | a GUID, the same in every directory of a file |
| `SlideID`, `Barcode`, `ComputerName` | present; `Barcode` empty in every sample |
| `IsUnmixedComponent` | `False` (scans), `True` (inForm exports) |
| `ExposureTime` | µs: 10000 for the brightfield scan; per band for LuCa (1592, 2021, 11621, 48317, 3180); 50 for overviews and labels; 0 in inForm exports |
| `SignalUnits` | 64 (scans: raw counts, peak), 68 (H&E components: OD, peak), 33 (LuCa components) |
| `Name`, `Color` | per band image; absent on RGB images |
| `Responsivity` | LuCa's band images: one `<Filter>` (`Name`, `Response`, `Date`, `FilterID`) for the band's filter, e.g. `DAPI`, `Semrock:FF02-409/LP-25 Emission / Semrock:FF01-387/11-25 Excitation`; the LuCa inForm exports: five `<Band>` entries, one per scan filter (`DAPI`, `FITC or AF488`, `Cy3 or TRITC`, `Texas Red or AF594`, `Cy5 or AF647`), the same in every component; absent from the H&E scans and exports; not in the format note |
| `Objective` | `20x` (H&E), `10x` (LuCa), `20x [20x]` / `10x [10x]` (inForm); `WideFOV` on overview and label |
| `CameraName` | every directory of the scans: `C11440-50U-53`; not in the format note |
| `ScanProfile` | first directory only: a serialized scan protocol, 5–29 KB |
| `ValidationCode` | a hash; readers ignore it |

`ScanProfile` of a scan holds `CameraSettings` (12-bit camera, gain,
1,920 × 1,440 ROI), `ScanBands` (one entry per band: `Brightfield` for the
H&E scans; `DAPI`, `FITC`, `CY3`, `Texas Red`, `CY5` for LuCa, as emission
filter names), `ScanResolution` and `MsiResolution`, `FilterColors`, among
others. In an inForm export it holds the unmixing library (`Marker`,
`Stain`, `ScalingInfo`) instead, with no pixel size or magnification.

## Bands

- **Each band directory's `Name` and `Color` name and color its band.** In
  LuCa: `DAPI` `0,0,255`, `FITC` `0,255,0`, `CY3` `255,255,0`, `Texas Red`
  `255,128,0`, `CY5` `255,0,0`, in that order at every level. They match the
  `ScanBands` emission filter names one for one, and are distinct.
- Issue #13 warns that `Name` can repeat across bands (a 7-color file
  repeating `Cy5 or AF647`) and recommends `ScanBands` instead. No sample
  shows that, so the warning is unverified here.

## Magnification

| Sample | `Objective` | `ScanResolution`: `ObjectiveName`, `Magnification`, `Binning`, `PixelSizeMicrons` | Calibrated pixel |
|---|---|---|---|
| H&E scans | `20x` | `20x`, 20, 2, 0.5 | 0.4989 µm |
| LuCa scan | `10x` | `10x`, 20, 1, 0.5 | 0.4980 µm |

The scanner records two numbers: the objective (`Objective`, `ObjectiveName`)
and the scan resolution's magnification (`Magnification`), which goes with
the pixel size: 20 at 0.5 µm in all three scans. They differ for LuCa: a
10x objective without binning gives the same pixel size as 20x with binning
2.
Bio-Formats' OME-TIFF of LuCa gives `NominalMagnification` 10 (the
objective).

## Resolution and position

- `ResolutionUnit` = 3 (cm) everywhere; `XResolution` = `YResolution`,
  stored with numerator 4,294,967,295 (2³² − 1), e.g. 4294967295/214273 =
  20,044.6 px/cm = **0.4989 µm** for the brightfield scans.
- That is the scanner's calibrated pixel size; `ScanProfile`'s
  `PixelSizeMicrons` 0.5 is the nominal one. tifffile reports the nominal
  value; Bio-Formats (in the OME-TIFF it wrote for LuCa) reports the
  calibrated one.
- Each level's resolution is level 0's divided by its downsample (exactly 2
  per level). The thumbnail, overview and label carry their own.
- `XPosition`/`YPosition` (cm) give the stage position of the image's
  upper-left corner, except the overview's, which is its center (format
  note; the overview's and label's values differ from the pyramid's).

## inForm component exports

`*component_data.tif` is not a slide: it is a field (or a 2 × 2 or 3 × 3
block of fields) unmixed by inForm into stain or dye components.

- N **float32** 1-sample images (`SampleFormat` 3, `BitsPerSample` 32,
  `Photometric` 1, LZW), one per component, then the RGB thumbnail, then
  the reduced levels when the image is over 2K (the 3 × 3 export: 5,604 ×
  4,200, then 2,802 × 2,100 tiled, then 1,401 × 1,050 in strips). No
  overview or label.
- Components carry distinct `Name`s and `Color`s: `Eosin` / `Hematoxylin`
  for H&E; `PDL1 (Opal 520)`, `CD8 (Opal 540)`, `FoxP3 (Opal 570)`,
  `CD68 (Opal 620)`, `PD1 (Opal 650)`, `CK (Opal 690)`, `DAPI`,
  `Autofluorescence` for LuCa. `Autofluorescence` has color `0,0,0`.
- Values are unmixed signal, not counts: `SMaxSampleValue` 1.73–1.85 for
  H&E (optical density), 11–77 for LuCa.

## Before the QPTIFF reader (v0.89)

- **Brightfield scans opened as generic-TIFF, wrongly:** levels 0–4 only
  (the strip-stored coarsest level was missing), the thumbnail reported as
  a `label`, the coarsest level and the overview as untyped `associated`
  images, and the real label as a second `label`.
- **The fluorescence scan didn't open** ("unknown format": its levels are
  1-sample band images, which generic-TIFF doesn't group).
- **inForm exports didn't open** ("unknown format": every directory is
  float32 or strips, which generic-TIFF doesn't claim). The QPTIFF reader
  refuses them by name.

## Tile order in the file

Measured 2026-12-19 by sorting each level's stored tiles (`TileLocations`)
by offset (#66): every tiled level of the three scans, every band of LuCa,
is **row-major** (as are the CI crops, which `tests/` pins). The strip-stored coarsest level has no stored tiles
(`ErrTileNotStored`). The levels themselves are not stored one after
another: their data is interleaved through the file (see
[Container](#container)).

`Level.TileOrder` reports the order per level; `Level.TilesInFileOrder`
lists the stored tiles by offset, for reading a file front to back whatever
its order (#66).

## Oracles

- **tifffile** reads every sample (`series_qpi`) and decodes each tile or
  strip on its own, which is the pixel gate.
- **Bio-Formats** (black box): `P:\wsi_sample_files\LuCa-7color_Scan1.ome.tiff`
  is an OME-TIFF that Bio-Formats wrote from the LuCa scan. Its OME-XML
  shows Bio-Formats' reading: 5 channels `DAPI`, `FITC`, `CY3`,
  `Texas Red`, `CY5` (the per-directory `Name`s), colors from `Color`,
  `PhysicalSizeX` from `XResolution`, `NominalMagnification` 10 (the
  objective), and images `thumbnail`, `Overview`, `Label`. wsireader
  reads that OME-TIFF (#42 step 1), so the QPTIFF reader's LuCa planes can
  be compared with it pixel for pixel.
- **OpenSlide 4.0.1** (black box) reads both kinds as generic TIFF:
  HandEcompressed with levels 0–3 only (no strip level), LuCa as 21 levels
  (band 0's full-resolution image, then every band of each tiled reduced
  level as a level of its own).

**Gates the reader passed:** every tile of every band and level of the
three scans decodes identically to tifffile's decode of the same tile or
strip rows, and every associated image to tifffile's (31,013 hashes:
31,004 tiles and 9 associated images). LuCa's 22,460 tiles are identical to
wsireader's reading of Bio-Formats' OME-TIFF conversion. The four inForm
exports are refused. `formats/qptiff`'s tests pin sampled tiles of every
band against tifffile, and `tests/` snapshots band 0's sampled raw tiles.

**In CI**, on the two crops (see [Samples measured](#samples-measured)):
every tile of every band and level, and every associated image, is checked
against tifffile's hashes in `formats/qptiff/testdata` (78 tiles and 3
images for H&E, 230 tiles and 3 images for LuCa); every LuCa tile against
the OME-TIFF crop's; the H&E crop's stored JPEG tiles (component IDs R, G,
B) against the bytes at the ranges `TileLocation` reports; and `tests/`
snapshots every raw tile of band 0. Both crops are required public
fixtures, so CI fails rather than skips when they are missing.
