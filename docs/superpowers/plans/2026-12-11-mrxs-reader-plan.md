# MRXS (3DHISTECH MIRAX) reader — plan (#6)

Status: **reviewed 2026-12-11** (decisions in §9). Nothing is built yet;
Phase 0 is next.

## 1. Why, and what "support" means

MRXS (MIRAX) is the native format of 3DHISTECH Pannoramic scanners and the
most-requested missing format. Like BIF, the displayed slide is a *stitched*
result of overlapping camera photos, so most of the work is placement, not
decoding. wsireader already solved that class of problem for BIF (v0.46–v0.59),
and this plan reuses that machinery and its validation discipline.

**In scope (v1):**
- Brightfield slides, `CURRENT_SLIDE_VERSION` 1.9 through 2.3, tiles in JPEG,
  PNG or BMP.
- Opening a `.mrxs` file (its sibling data folder is found automatically).
- All pyramid levels, placed from the slide's camera positions: plain and
  DEFLATE-compressed position data (≥ 2.2), including positions flagged
  empty.
- `ReadRegion`, `ReadRegionScaled`, `ScaledStrips` and `StitchedTile`
  composite the stitched slide. `Level.Grid` / `Tile()` expose the stored
  images, with `Level.OverlapMode` set as for BIF.
- Associated images: label (`ScanDataLayer_SlideBarcode`), overview
  (`ScanDataLayer_SlideThumbnail`; OpenSlide calls it "macro"), and thumbnail
  (`ScanDataLayer_SlidePreview`).
- Metadata: MPP (`MICROMETER_PER_PIXEL_X/Y` of the level-0 section),
  objective magnification, scanner identity, and all `Slidedat.ini` keys as
  `mrxs.*` properties.
- `Validate`, capi/Python format string, docs, CHANGELOG.

**Out of scope for v1:**
- Fluorescence slides (multi-channel; samples `Mirax2-Fluorescence-1/2`).
  Opening one fails with a clear error rather than showing wrong colors.
- Writing MRXS.
- Exposing non-image layers beyond what positions and associated images
  need.

## 2. Ground rules

- **Clean-room, as for BIF.** OpenSlide (LGPL) is used as documentation and
  as a black-box oracle (its pixel output, read through the existing
  `openslidebench` shim or a WSL/Linux build), **never** as code to translate.
  OpenSlide's format page (CC BY-SA 4.0) is a description of facts we
  re-derive and verify on real files; we don't copy its text. Its ImHex
  patterns (`misc/imhex/mirax-*.hexpat`) are in the LGPL repo and are **not**
  read.
- **Measure, don't reason.** Every placement claim is settled by pixels
  (render, cross-correlate, diff against the oracle) before code is built on
  it. This was the recurring lesson of BIF: sign errors hid in every
  reasoned-only hypothesis.
- **Gate every level separately.** The BIF L5 bug survived because the
  whole-region gate only checked the levels that happened to be exact.
- **Strict reads.** Read what the format allows fully. Work around a writer's
  quirk only when the answer is unambiguous, and report it in `Validate`.
  Refuse when it's ambiguous (the DICOM rule from #28).

## 3. What we know (OpenSlide's format page, to be verified in Phase 0)

- **Files:** `X.mrxs` (small; the entry point) plus folder `X/` holding
  `Slidedat.ini`, an index file and several `Data*.dat` files. Detection: not
  a TIFF, `.mrxs` name, sibling folder with `Slidedat.ini`.
- **Images:** each camera photo is split into non-overlapping images;
  overlaps exist only between images of different photos. The images are
  packed into a few data files, located through the index.
- **Index:** 5-char version, `SLIDE_ID`, then unaligned little-endian 32-bit
  values and pointers. Two roots: hierarchical (one record per zoom level)
  and non-hierarchical (associated images, metadata). Each record is a linked
  list of pages: count + next pointer; the first page is empty.
  Hierarchical items are (image index = y·IMAGENUMBER_X + x, offset, length,
  file number); file numbers map to names via `[DATAFILE]`.
- **Data files:** 5-char version, `SLIDE_ID`, 3-char file number, 256 bytes of
  padding. In newer slides the ID and number are UTF-16LE truncated to their
  low bytes.
- **Pyramid:** level n+1 = each level-n image downsampled by 2, tiled 2×2.
  Overlaps are baked in, so high levels embed overlaps of non-integral
  width. **This is BIF's reduced-level structure**, which wsireader handles
  with the `subtileLayout` model (v0.56.0).
- **Positions:** one 9-byte entry per *camera position* (not per image):
  flag, X, Y (int32 LE, may be negative). Flag = has images (≥ 1.9). From
  2.2 the data is DEFLATE-compressed under
  `StitchingIntensityLayer.StitchingIntensityLevel`, sometimes with a second
  4-byte-per-position blob.

**Not described, to be measured:** image size per level, how a photo divides
into images (an "image divisions" factor), the full `Slidedat.ini` key set,
how quick-saved slides differ ("multiple positions per image", "multiple
images per position"), and what "overlaps resolved" changes in an export.

## 4. Test data (openslide-testdata `Mirax/`)

| File | Size | Version | Notes | License |
|---|---|---|---|---|
| CMU-1-Saved-1_16 | 3.6 MB | 1.9 | quick save at 1/16, *multiple positions per image* | CC0 |
| CMU-1-Saved-1_2 | 144 MB | 1.9 | quick save at 1/2, *multiple images per position* | CC0 |
| CMU-1 | 539 MB | 1.9 | brightfield JPEG | CC0 |
| CMU-2 | 1.22 GB | 1.9 | brightfield JPEG | CC0 |
| CMU-3 | 650 MB | 1.9 | brightfield JPEG | CC0 |
| CMU-1-Exported | 2.02 GB | 2.3 | *overlaps resolved* export | CC0 |
| Mirax2.2-1/2/3 | 2.4–2.8 GB | 2.2 | HPS stain, JPEG; compressed positions | "distributable", credit Yves Sucaet |
| Mirax2.2-4-BMP / -PNG | ~1 GB | 2.2 | BMP and PNG tiles | same |
| Mirax2-Fluorescence-1/2 | 40–61 MB | 2 | fluorescence, 3 channels | same |

- **CI:** CMU-1-Saved-1_16 (3.6 MB, CC0) goes into wsi-fixtures (v10), so a
  real MRXS slide runs on every platform. If it proves too unusual to be
  representative, add CMU-1-Saved-1_2 (144 MB) or a small CC0 crop.
- **Local:** CMU-1/2/3 (1.9), CMU-1-Exported (2.3), and Mirax2.2-1 plus
  -4-BMP/-PNG (2.2, compressed positions, non-JPEG tiles). About 9 GB in
  total. The "distributable" files stay local unless their terms are confirmed
  to allow redistribution in wsi-fixtures.

## 5. Design sketch

New package `formats/mrxs`, alongside the BIF reader:

- `ini.go`: `Slidedat.ini` parser. INI with sections; values exposed as
  `mrxs.<SECTION>.<KEY>` properties. Encoding is checked in Phase 0
  (BOM/UTF-16?).
- `index.go`: index file → per-level image records and non-hierarchical
  records (pages walked with bounds and cycle checks).
- `datafile.go`: data files opened once, image bytes read with `ReadAt` (as
  DICOM does since #21); header validated against `SLIDE_ID`.
- `positions.go`: camera positions, raw or DEFLATE, plus the flag.
- `layout.go`: image placement. Level 0: image (x, y) sits at its photo's
  camera position plus its offset within the photo. Level n: BIF's subtile
  model (`regionLayout` + `subtileLayout`), so `ReadRegion`, `StitchedTile`
  and `ScaledStrips` composite without format-specific code in the root.
- `associated.go`, `metadata.go`, `validate.go`, `factory.go`; root:
  `FormatMRXS`, `OpenFile` dispatch for `.mrxs`, capi/Python strings.

**Raw-tile API (decided):** follow the BIF precedent. `Level.Grid` and
`Tile(x, y)` address the stored images (raw bytes, JPEG/PNG/BMP),
`OverlapMode` says the grid doesn't tile `Level.Size`, and consumers use the
region API for display.

## 6. Validation gates

1. **Container:** every image record of every level resolves to bytes that
   decode at the expected size; associated images decode; data-file headers
   match `SLIDE_ID`.
2. **Placement, level 0:** seam continuity (pixel MAD across each image
   boundary) beats a ±1 px shift in each direction, so placement is
   pixel-exact, not just close.
3. **Oracle:** `ReadRegion` vs OpenSlide `read_region` at sample regions on
   every level: mean difference at JPEG-noise level, plus cross-correlation
   peak at zero offset (no shift).
4. **Cross-level registration on every level:** level k vs level 0
   downsampled 2^k, including the deep levels with non-integral overlaps.
5. **Regression:** the existing suite, and `TestSlideParity` snapshots for
   the CI fixture.

## 7. Phases (each ends with a checkpoint review)

| Phase | Work | Exit |
|---|---|---|
| **0. Survey** | Download the samples; dump `Slidedat.ini`, walk the index, decode positions; answer §3's open questions and the fluorescence/quick-save questions. | `docs/formats/mrxs.md` "measured" section; scope confirmed |
| **1. Container** | ini, index, data files, positions, associated images, metadata; Open/detect. | Gate 1 on every sample |
| **2. Level 0 placement** | Camera positions → image placement; stitched `ReadRegion`. | Gates 2 and 3 at level 0 |
| **3. All levels** | Subtile model for levels ≥ 1, `ScaledStrips`, `StitchedTile`. | Gates 3 and 4 on every level of every sample |
| **4. Integration** | Format enum, capi/Python, `Validate`, docs, CHANGELOG, parity snapshots, bench. | `make test` green on 3 platforms |
| **5. CI fixture** | wsi-fixtures v10 with CMU-1-Saved-1_16; required-fixture list updated. | MRXS runs in CI |

## 8. Risks

- **Undocumented geometry** (image divisions, per-level image size, quick-save
  variants) is the main unknown. Phase 0 exists to retire it before code.
- **Version spread** (1.9, 2, 2.2, 2.3): position encoding changes at 2.2,
  data-file header encoding in newer files. The samples cover each.
- **Oracle availability:** OpenSlide isn't installed on the Windows dev
  machine. Plan: `openslide-python` + `openslide-bin` (official Windows
  builds via pip) in an isolated virtualenv, driven by a small script that
  dumps regions; WSL Ubuntu only if that fails. Needed from Phase 2 on.
- **Performance:** many small images per region and overlap compositing.
  Reuse the strip/tile caches; measure against OpenSlide with the bench
  suite in Phase 4.
- **Fluorescence** may not fit the RGB model; v1 can refuse it with a clear
  error if Phase 0 says so.

## 9. Review decisions (2026-12-11)

1. **Fluorescence is out of scope for v1**; such slides fail to open with a
   clear error.
2. **Raw-tile API follows BIF:** `Tile()` returns the stored images; display
   goes through the region API.
3. ~~CMU-1-Saved-1_16 (3.6 MB, CC0) is the CI fixture.~~ Superseded by 6.
4. **OpenSlide as oracle runs on this machine**: Windows pip build first,
   WSL if needed.

### After Phase 0 (2026-12-11)

5. **Level size matches OpenSlide's canvas**, not the content hull (unlike
   BIF), so annotations from OpenSlide-based tools line up; the content
   region is reported separately, like OpenSlide's bounds. For full scans
   the canvas is `cols × (frame − overlap) + overlap` (exact on both
   samples); quick saves still need their rule worked out.
6. **CI fixture: CMU-1-Saved-1_2** (144 MB, CC0, the near-normal case)
   instead of the 1/16 save alone. A search for smaller openly licensed MRXS
   found none better (Zenodo: one 24 GB CC-BY archive, one 617 MB multiplex
   IHC example, one CC BY-NC set). Proposed: ship the 1/16 save (3.6 MB)
   too, for the multi-position-per-image variant.
