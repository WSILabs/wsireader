# #42 step 4: DICOM, one plane per optical path

Design: `docs/superpowers/specs/2026-12-14-planes-design.md` (order of work,
step 4). Branch `feat/42-step4`, stacked on `feat/42-step3`.

## Evidence (measured 2026-12-16)

Every IDC fluorescence series stores **one instance per (level, optical
path)**, all sharing one Pyramid UID. Headers (pydicom):

| Series | Instances | Levels | Bits (alloc/stored) | Transfer syntax | Names |
|---|---|---|---|---|---|
| IDC-HTAN-OHSU (wsi-fixtures v11) | 60 = 12 paths × 5 | 3582×1932 … 223×120 | 8/8 | explicit VR LE (native) | `OpticalPathDescription`: NUCLEI, CD45, … |
| IDC-HTAN-WUSTL (smallest) | 27 = 27 × 1 | 84×54 | 16/16 | native | CD11b, SMA, … |
| htan_hms (2 coarsest levels of a 53 GB series, local) | 72 = 36 × 2 | 1169×1698, 585×849 | 16/16 | native | DNA, CD163, …; `IlluminationWaveLength` 395/485/555/651 |
| htan_tnp_sardana (2 coarsest levels of 43 GB, local) | 80 = 40 × 2 | 1634×1695, 817×848 | 16/16 | JPEG 2000 lossless (1.2.840.10008.1.2.4.90) | DNA, PCNA, …; wavelengths |

- All MONOCHROME2, 1 sample, PixelRepresentation 0 (unsigned), one focal
  plane, `NumberOfOpticalPaths` 1 per instance, TILED_FULL.
- No display colors: no palette, no ICC, no color code in any path.
- Illumination type code: **DCM 111743 "Epifluorescence illumination"** on
  every MONOCHROME2 instance; DCM 111744 "Brightfield illumination" on every
  RGB/YBR instance (all local DICOM samples).
- Optical Path Identifiers are strings `"0"`…`"39"`. wsidicom 0.38 lists
  them in file order and opens only OHSU's level 0.
- Tile sizes vary by level (OHSU: 1024×1024, then 966×1024, …) but are the
  same for every path at a level.
- The JPEG 2000 decoder is 3-component only; a 1-component codestream
  fails.

## Decisions (user, 2026-12-16)

- **Channel order:** numeric by Optical Path Identifier when every ID is a
  non-negative integer, else by the string.
- **Fluorescence = channel planes, whatever the count:** a series whose
  every optical path is Epifluorescence (DCM 111743) opens as one Gray8 or
  Gray16 plane per path, even with one path (fixes #41 for fluorescence).
  Brightfield gray (MONOCHROME2 without that code) stays RGB as today.
- **CI fixtures (wsi-fixtures v14):** IDC-HTAN-WUSTL (0.5 MB) and the
  coarsest level of the Sardana series (32 MB, 40 paths, 16-bit JPEG 2000).
- Colors: none in the files, so the default palette by channel index
  (design decision; unchanged).

## Units

1. **JPEG 2000 gray.** A 1-component codestream decodes to Gray8
   (precision ≤ 8) or Gray16 (9–16), unsigned; Gray8 widens to RGB8/RGBA8,
   Gray16 to RGB16. Signed or > 16-bit refused. `Dst` checked as in the
   JPEG decoder (format, size, stride). 3-component output unchanged.
2. **Instance fields.** Pixel Representation; per optical path: identifier,
   description, illumination type code, illumination wavelength.
3. **Assembly.** Fluorescence series → group VOLUME levels by optical path;
   every path must have the same level sizes and tile sizes; paths ordered
   as decided; one plane per path. Refused (wrapping
   `ErrUnsupportedFormat`, naming what is missing): several paths in one
   instance, focal planes, paths with different geometry, mixed bit
   depths, signed samples, non-MONOCHROME2 or > 1 sample on a fluorescence
   path, a series mixing fluorescence and brightfield paths.
4. **Tiler.** Engines `[plane][level]`; raw tiles, locations, warm,
   iterators per plane. Brightfield unchanged.
5. **Native decode.** Channel planes: Gray8 (8-bit) and Gray16 (16-bit
   little-endian, `BitsStored` ≤ 16); widened as `CanConvert` allows.
   Brightfield RGB/MONOCHROME2 decode unchanged.
6. **Channels.** Name = `OpticalPathDescription` (else the identifier);
   `BitsStored`; Properties `dicom.optical_path_id`,
   `dicom.illumination_wavelength_nm`.
7. **Tests.** wsidicom gate on every tile of every path and level (OHSU,
   WUSTL, HMS, Sardana, local); composites vs NumPy; pinned tests on the CI
   fixtures; synthetic refusal files (pydicom); capi and Python reads.
8. **wsi-fixtures v14** (WUSTL + Sardana coarsest level), then the CI list.
9. **Docs:** CHANGELOG, `docs/formats/dicom.md`, design doc, migration.
