# QPTIFF (Akoya / PerkinElmer Vectra)

**Status: not yet read — discovery** (#13; plan:
[`docs/superpowers/plans/2026-12-19-qptiff-reader-plan.md`](../superpowers/plans/2026-12-19-qptiff-reader-plan.md)).
This page records what was *measured* on real files, which a reader will be
built on. Nothing here describes wsireader behavior yet, except the section
"What wsireader does today".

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
| `Responsivity` | band images of LuCa and the inForm exports, always empty; not in the format note |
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

## What wsireader does today

- **Brightfield scans open as generic-TIFF, wrongly:** levels 0–4 only (the
  strip-stored coarsest level is missing), the thumbnail reported as a
  `label`, the coarsest level and the overview as untyped `associated`
  images, and the real label as a second `label`.
- **The fluorescence scan doesn't open** ("unknown format": its levels are
  1-sample band images, which generic-TIFF doesn't group).
- **inForm exports don't open** ("unknown format": every directory is
  float32 or strips, which generic-TIFF doesn't claim).

## Oracles

- **tifffile** reads every sample (`series_qpi`) and decodes each tile or
  strip on its own, which is the pixel gate.
- **Bio-Formats** (black box): `P:\wsi_sample_files\LuCa-7color_Scan1.ome.tiff`
  is an OME-TIFF that Bio-Formats wrote from the LuCa scan. Its OME-XML
  shows Bio-Formats' reading: 5 channels `DAPI`, `FITC`, `CY3`,
  `Texas Red`, `CY5` (the per-directory `Name`s), colors from `Color`,
  `PhysicalSizeX` from `XResolution`, `NominalMagnification` 10 (the
  objective), and images `thumbnail`, `Overview`, `Label`. wsireader
  already reads that OME-TIFF (#42 step 1), so the QPTIFF reader's LuCa
  planes can be compared with it pixel for pixel.
