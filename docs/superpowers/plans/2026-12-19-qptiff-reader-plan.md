# QPTIFF (Akoya / PerkinElmer Vectra) reader — plan (#13)

Status: **draft, awaiting review.** Phase 0 (measuring the samples) is done:
[`docs/formats/qptiff.md`](../../formats/qptiff.md). Nothing is built yet.

## 1. Why, and what "support" means

QPTIFF is the whole-slide format of PerkinElmer's (now Akoya's) Vectra and
Vectra Polaris scanners, brightfield and multiplex fluorescence. inForm, the
vendor's unmixing software, writes its component exports in the same
container. Today wsireader opens brightfield scans as generic-TIFF with the
coarsest level missing and the associated images misnamed, and doesn't open
inForm exports at all.

**Proposed scope (v1): whole-slide scans.**
- Detection by the `Software` tag (`PerkinElmer-QPI`), registered before
  generic-TIFF. Classic TIFF and BigTIFF (the LuCa scan is BigTIFF).
- Brightfield (N = 1, RGB): one pyramid, one RGB8 plane. JPEG or LZW tiles.
- Fluorescence (N > 1, 1-sample band images): one pyramid, one Gray8 plane
  per band, named and colored from each directory's `Name` and `Color`
  (LuCa: `DAPI`, `FITC`, `CY3`, `Texas Red`, `CY5`), as Bio-Formats does.
  They match `ScanProfile`'s `ScanBands` one for one. Issue #13 warns that
  names can repeat across bands; no sample does, so the reader takes them
  as stored until a file shows otherwise.
- Every level, including the strip-stored coarsest one.
- Associated images: thumbnail, overview and label, by `ImageType`.
- Metadata: level-0 MPP from `XResolution` (the calibrated value, as the
  format note says; ScanProfile's nominal `PixelSizeMicrons` goes into
  properties), magnification (§7), scanner software (`AcquisitionSoftware`),
  acquisition date (`DateTime`), and every ImageDescription element of the
  first directory as `qptiff.*` properties.
- Format enum `FormatQPTIFF` ("qptiff"), C API 2.5 `WR_FORMAT_QPTIFF` (14),
  Python, `Validate`, docs, CHANGELOG.

**inForm component exports** (float32) are the open question in §7.

**Out of scope:** writing QPTIFF; `DescriptionVersion` 3–4 files beyond
what the structural checks below accept (no sample).

## 2. Ground rules

- **Clean-room.** Build from the format note, the files and tifffile (BSD,
  may be read). Bio-Formats is a black-box oracle only. Issue #13 says its
  notes were cross-checked by decompiling the vendor reader: they are hints,
  used only where the note and the files confirm them.
- **Measure, don't reason** (every claim in `docs/formats/qptiff.md` is
  measured).
- **Strict reads.** Every directory's `ImageType` must agree with the
  position rule; a file where they disagree is refused, since the reader
  would be guessing. A `DescriptionVersion` other than 2 opens if the
  structure checks pass, with a `Validate` warning
  (`CheckUnverifiedVersion`, the NDPI `FileFormat` precedent).

## 3. Design sketch

- **`formats/qptiff`**, a TIFF reader on `internal/tiff`. Classify
  directories by `ImageType`, check them against the position rule, and
  group the pyramid images into N bands × L levels.
- **Tiled levels** read their tiles directly (raw tiles are the stored
  bytes; `TileLocation` works).
- **The strip-stored coarsest level** reuses the OME-TIFF reader's strip
  assembly (`formats/ometiff/stripimage.go`: chunky JPEG strips and LZW
  strips are both handled there), moved to an internal package so both
  readers share it, with its byte-bounded cache. Its raw tiles are
  re-encoded as OME's are; `TileLocation` returns `ErrTileNotStored`.
- **Fluorescence planes** follow the OME-TIFF channel model (#42 step 1):
  Gray8 planes, `DisplayDefaults` and composites unchanged.
- **Associated images** decode through `internal/tiffstrip` (LZW strips).

## 4. Validation gates

1. **Every tile of every plane and level** decodes identically to
   tifffile's decode of the same tile or strip (all samples, all levels).
2. **Associated images** identical to tifffile.
3. **LuCa cross-check:** the QPTIFF reader's LuCa planes equal wsireader's
   reading of Bio-Formats' OME-TIFF conversion
   (`P:\wsi_sample_files\LuCa-7color_Scan1.ome.tiff`), pixel for pixel.
4. **Hash gate:** every other local sample reads byte-identically before and
   after (the strip-assembly move and the new registration touch shared
   code); QPTIFF files change from generic-TIFF to qptiff.
5. **Refusals:** synthetic files for an `ImageType`/position mismatch and a
   wrong level size are refused with a clear error.

## 5. Phases (each ends with a checkpoint review)

| Phase | Work | Exit |
|---|---|---|
| **0. Survey** | Download the samples, measure every directory. | `docs/formats/qptiff.md`; scope confirmed (this PR) |
| **1. Shared strip levels** | Move OME's strip assembly to an internal package. | Hash gate: OME byte-identical |
| **2. Brightfield** | Detection, classification, levels, associated images, metadata, format enum, C API 2.5, Python. | Gates 1–2 on both H&E scans |
| **3. Fluorescence** | Band planes, names, colors. | Gates 1–3 on LuCa |
| **4. Integration** | `Validate`, docs, CHANGELOG, parity snapshots, hash gate, independent review. | Gates 4–5; `make test` green |
| **5. CI fixture** | Crops of the H&E JPEG and LuCa scans (raw tiles copied) into wsi-fixtures v17; required-fixture list. | QPTIFF runs in CI |

## 6. Risks

- **Only `DescriptionVersion` 2 and one scanner (Vectra Polaris 1.0)** in
  the samples. Newer PhenoImager files may differ; the structural checks
  refuse what doesn't fit rather than guessing.
- **Large uncompressed-equivalent levels:** the gates decode tile by tile,
  never a whole level (a 30,720 × 26,640 RGB level is 2.4 GB).

## 7. Open decisions

1. **inForm component exports (float32).** wsireader's planes are 8- or
   16-bit integers. Options:
   - **(a) Scans now, components as a follow-up step** (recommended): v1
     refuses component exports with a clear error; a later step adds a
     float32 pixel format (Go, C API, Python, composites, resampling), as
     16-bit was its own step of #42.
   - (b) Both in v1: a larger first release.
   - (c) Refuse components indefinitely (they are analysis output, not
     slides).
2. **`Metadata.Magnification`.** The LuCa scan used a 10x objective
   (`Objective`), recorded as a 20x scan resolution (`ScanResolution`
   `Magnification`), at 0.5 µm per pixel; the H&E scans say 20 in both.
   - **(a) The scan resolution's `Magnification`** (recommended): it agrees
     with the pixel size, which is what a viewer uses magnification for;
     the objective goes into properties.
   - (b) The objective, as Bio-Formats reports it (and as wsireader reports
     the OME-TIFF it wrote): 10 for LuCa.
