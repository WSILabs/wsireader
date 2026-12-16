# Planes step 2: OME-TIFF 16-bit channels, Gray16 (#42)

Design: `docs/superpowers/specs/2026-12-14-planes-design.md` (step 2 of "Order
of work"). Step 1 (8-bit channels, Gray8, composite, C API 2.1) is merged.
Steps 1–2 settle the plane API; after this step it should not change.

## Goal

XT375 opens as one pyramid with 22 Gray16 channel planes. Every plane reads at
every level as Gray16, bit-exact against tifffile, and as RGB16 (gray
replicated). Scaled reads, strips and thumbnails resample 16-bit samples.
Composites take 16-bit channels with windows in stored units. The C API and
Python return 16-bit pixels. Brightfield and the 8-bit channels of step 1 stay
byte-identical.

## Evidence (measured 2026-12-15 with tifffile 2026.12.12)

`sample_files/ome-tiff/XT375.ome.tif` (682 MB, Zenodo 19355873, CC BY 4.0,
written by `palom 2025.7.1`):

| | |
|---|---|
| Image | 5712 × 4779, `SizeC` 22, `SizeZ` 1, `SizeT` 1, `uint16`, `DimensionOrder` XYCZT, 0.65 µm/px |
| Channels | named (DNA1, AF1_1, CD45, Ki67, …), **no `Color`** (the palette applies) |
| Storage | BigTIFF, **little-endian**; one top-level IFD per channel (1 sample, BlackIsZero, SampleFormat 1, 16 bits), Deflate, predictor 1; levels 1–3 in SubIFDs |
| Tiles | 1024 × 1024 at **every** level (level 3: 714 × 598, one partial tile); no stripped levels |
| `TiffData` | one element: `IFD="0" PlaneCount="22"` |
| Associated | none |
| Signal | all 16 bits used (max 65,074) but faint: the 99.9th percentile is 406–16,095 across channels |

Today XT375 is refused at open ("16-bit channels (uint16): not yet supported,
#42 step 2").

## Decisions

From the design and the user (2026-12-15):

1. **Native format.** A 16-bit channel plane reads as Gray16 (little-endian
   uint16 in memory) by default.
2. **Conversions** stay lossless: Gray16 → RGB16 (replicate); 16 → 8 bits is
   refused (the composite is the way to 8-bit display pixels).
3. **Resampling** computes 16-bit samples wide and clamps to 65,535.
4. **Display defaults for 16-bit channels** (user): `Start`/`End` are the
   0.1st / 99.9th percentiles (nearest rank) of the coarsest level, as for
   8-bit; **`Min`/`Max` are that level's actual minimum and maximum** (8-bit
   channels keep the type range 0–255).
5. **Big-endian 16-bit data** (user): refused at open until a sample exists.
6. **No sample, so refused:** 16-bit with Predictor 2, and 16-bit stripped
   levels. Each refusal names what is missing.
7. **CI fixture** (user): a crop of XT375, every level cut from the real file,
   published in wsi-fixtures v13 (CC BY 4.0, attribution in its `.LICENSE`).
8. **Composite math** is unchanged (`v = clamp((x − Start)/(End − Start), 0,
   1)`, …), with `x` a 16-bit value; it runs per pixel (no 65,536-entry
   table per channel), with the same operations in the same order.

## Tasks

Same execution as step 1: implementer subagents per task on `feat/42-step2`
(worktree `../wsireader-step2`), a review, then a controller checkpoint.

- **U1 resampling** (parallel, own files): `resample` (every kernel) and
  `internal/boxhalve` take Gray16 and RGB16; computation wide, clamped;
  8-bit output byte-identical (the existing golden hashes); 16-bit checked
  against a plain float64 reference and Gray16 == channel R of RGB16.
- **U2 read path:** Gray16 through every read (tiles, Into, regions, stitched,
  scaled, strips, thumbnails, fills of 0); `ConvertInto` Gray16 → RGB16;
  the scratch pools and caches keyed by format; anything still assuming one
  byte per sample. Predictor 2 on 16-bit stays refused.
- **U3 composite:** 16-bit channels in `RenderComposite` (per-pixel math);
  `DisplayDefaults` for 16-bit (65,536-bin histogram, data-range Min/Max);
  composite thumbnails of 16-bit pyramids; `CheckComposite` accepts Gray16.
- **U4 OME:** accept uint16 channel directories (BitsPerSample 16,
  SampleFormat 1, BlackIsZero); `BitsStored` from `SignificantBits` when
  given, else 16; refuse big-endian files with 16-bit channels, 16-bit
  Predictor 2 and 16-bit stripped levels, each with a clear message.
- **U5 bindings:** C API Gray16 through `wr_pixels` (bits 16) and composites
  of 16-bit pyramids; Python returns `(H, W)` `uint16` arrays; tests.
- **U6 XT375 crop** (parallel, wsi-fixtures repo): same structure as the
  source, pixel-identical at every level, sidecars, script, manifest v13.
- **U7 gates:** every plane and level of XT375 (local) and the crop (CI)
  bit-exact against tifffile; 16-bit composites against a NumPy reference at
  exact level sizes, add and max; synthetic refusals (big-endian, Predictor
  2, stripped 16-bit); brightfield and LuCa unchanged (every read hashed on
  all local samples).
- **U8 docs:** CHANGELOG, README, `docs/formats/ometiff.md`, the design
  doc's status, capi and Python READMEs.
