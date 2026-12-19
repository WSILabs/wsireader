# Hamamatsu NDPI

Hamamatsu's NanoZoomer scanner output. File extension `.ndpi`. Common in pathology research and Asian/European clinical environments.

## Format basics

- **TIFF dialect**: classic TIFF magic (42), but with a Hamamatsu-specific 64-bit-offset extension that lets files exceed 4 GB without committing to BigTIFF magic. Detection sniffs tag 65420 (NDPI FileFormat) in the first IFD and dispatches a custom IFD walker.
- **Pyramid layout**: top-level IFDs. Pages alternate by `Magnification` (tag 65421, IEEE-754 single-precision); positive magnifications are pyramid levels, `Magnification == -1.0` is the overview, `-2.0` is the Map page.
- **Compression**: JPEG only.
- **Pyramid level shapes**: each level is a single big JPEG ("OneFrame") OR a stripped JPEG with restart markers driving strip boundaries (the McuStarts table at tag 65426 lists per-strip RST offsets).

## What's supported

| Capability | Status | Notes |
|---|---|---|
| Striped pyramid levels | ✅ | Per-frame assembly from RST-bounded stripes; tile output via libjpeg-turbo MCU-aligned crop |
| OneFrame pyramid levels | ✅ | Single big JPEG per page, virtualized into tile cells via `internal/oneframe` (factored in v0.6 from `formats/ndpi/oneframe.go`) |
| Edge-tile out-of-bounds fill | ✅ | DCT-domain white fill via libjpeg-turbo CUSTOMFILTER, matching Python's `__need_fill_background` gate exactly (L12 fix in v0.4) |
| 64-bit offset extension | ✅ | Files >4 GB (`Hamamatsu-1.ndpi` exercises this) |
| Associated overview | ✅ | The `Magnification == -1.0` page; cropped + pixel-equivalent re-encode |
| Associated label (synthesized) | ✅ deviation | Cropped from the left 30% of overview — Go-side extension. Disable with `wsireader.WithNDPISynthesizedLabel(false)` |
| Associated Map pages | ✅ deviation | The `Magnification == -2.0` page (single-channel grayscale uncompressed strip) surfaced as `AssociatedImage` with `Type() == "map"`. Go-side extension; Python opentile filters them out |
| Format-specific metadata | ✅ via `ndpi.MetadataOf(t)` — source-lens magnification, focal offset, scanner serial, FileFormat version, AuthCode |

## Edge tile semantics

NDPI's "tiles" are JPEG restart-marker-delimited frames within a single per-page JPEG strip; every frame decodes to full `TileSize` regardless of position. Right-edge and bottom-edge frames include padding bytes in the unused region (the JPEG encoder writes the page this way — wsireader does not add the padding). wsireader returns the bytes verbatim per the byte-passthrough invariant. Consumers should clip rendered output to the meaningful sub-rect:

```go
contentW := min(ts.W, sz.W - x*ts.W)
contentH := min(ts.H, sz.H - y*ts.H)
```

Matches upstream Python opentile. SZI/DZI is the exception — its readers return border-sized tiles per spec; see `docs/formats/szi.md`.

## Raw tile speed

NDPI stores no tiles. A stripped level is one JPEG whose restart intervals
are strips, 8 rows tall and as wide as 4096 pixels. wsireader assembles the
strips covering a tile into a frame (as wide as the larger of a strip and a
tile) and crops the tile out of it losslessly. Measured strip widths at level
0: CMU-1 2048, OS-2 4096, Hamamatsu-1 3840. So at the default tile size a
level-0 frame holds 4 to 8 tiles, and more at smaller tile sizes.

libjpeg-turbo's crop (`tjTransform`) decodes its whole input, so cropping
each tile separately decodes its frame once per tile. Instead, when a frame
holds more than one tile, wsireader decodes the frame's DCT coefficients
once, keeps them in a per-slide cache, and crops each tile from them
(`internal/jpegturbo` `Frame`):

- **Byte-identical** to `tjTransform`: the crop takes the same steps through
  the libjpeg API (copy the critical parameters, write the coefficients and
  the saved markers, copy the region's blocks). Checked on every raw tile of
  7 NDPI files at three tile sizes, and on every iMCU-aligned region of test
  JPEGs in each subsampling.
- **Falls back** to `tjTransform` for tiles that cross the image edge (white
  fill), frames that hold one tile, and any failure, so errors are the same
  as before.
- **Cache:** 1/16 of the Slide's read memory budget (`WithMemoryBudget`,
  default 1 GiB → 64 MiB). A decoded frame takes about 6 bytes per pixel
  (10.5 MiB for 3840×480). Concurrent requests for one frame share one
  decode, and a frame in use is never freed.

Hamamatsu-1, level 0, 480-px tiles, on a 16-thread machine:

| Access pattern | Before | After |
|---|---|---|
| One worker walking rows | 56 tiles/s | 280 tiles/s |
| 8 concurrent requests for one frame | p50 24.6 ms | p50 20.7 ms |
| 16 workers panning like viewers, 64 MiB cache | 501 tiles/s | 614 tiles/s |
| Same, 1 GiB cache | | about 1,370 tiles/s |
| 16 workers, random tiles (no locality) | ≈476 tiles/s | ≈456 tiles/s |

With no locality, frames are decoded and kept but never reused, so random
access is about 4% slower. Decoded-pixel reads (`DecodedTile`, `ReadRegion`,
`ScaledStrips`) do not use this path: they decode each strip once already
(the v0.27 pixel cache).

## What's not supported

None of the 22 NDPI files measured for #94 (4 scanner models; the 4 public ones in `sample_files/ndpi` and 18 local-only) hits any unsupported path: each stores one level page per size, every one at focal offset 0. Documented limitations:

| Capability | Status |
|---|---|
| Focal planes (Z-stacks) | ❌ **Refused at open** (#94) until a sample shows how they are stored (#12). tifffile makes level pages of one shape and encoding (its page hash) a Z axis, with ZOffsetFromSlideCenter (65424, nm) as each plane's offset; this reader would read each one as another level. So when two or more pages with `Magnification` > 0 share a size (at least wherever tifffile would build a Z axis), open fails with an error wrapping `ErrUnsupportedFormat` that names the size and each page's offset, whether or not the offsets differ. A nonzero offset on its own isn't refused. Hamamatsu's viewer is reported to take the plane with the smallest \|ZOffsetFromSlideCenter\| as the base plane; unmeasured |
| Multi-T NDPI files | ❌ — no sample |

## Parity

**Byte-identical to Python opentile 0.20.0** on every sampled tile + every associated image (except synthesized label and Map page — see Deviations below), across our 3 fixtures. Verified by `tests/oracle/parity_test.go`.

## Deviations from upstream Python opentile

| Deviation | Since | Opt-out | Reason |
|---|---|---|---|
| Synthesized label cropped from overview | v0.2 | `wsireader.WithNDPISynthesizedLabel(false)` | Upstream's `NdpiTiler.labels` returns empty — Python opentile does not surface NDPI labels at all. Aperio-style label affordance is more useful for downstream consumers. (L14 in `docs/deferred.md`) |
| Map pages exposed as `AssociatedImage` | v0.4 | not opt-out-able | tifffile already classifies `series.name == 'Map'`; surfacing matches what the underlying TIFF carries. Upstream chose not to. (R13 in `docs/deferred.md`) |

## Cross-format Metadata mapping (v0.17)

NDPI's pixel-size lives on the per-axis TIFF resolution tags — and on every fixture we have, X and Y differ by a few parts in 10⁴. v0.17 surfaces both axes faithfully and leaves `MPP.Symmetric()` zero per Q2 (smart-MPP-only-when-X==Y):

| NDPI source | cross-format Metadata position |
|---|---|
| `XResolution` / `YResolution` + `ResolutionUnit` (centimeters → 10000/value µm/px) | `MPP.X`/`MPP.Y`; `MPP.Symmetric()` = 0 when asymmetric |
| `Magnification` tag (65421) on the level-0 page | `Magnification` |
| `SourceLens` tag (65421) | `Properties["hamamatsu.SourceLens"]` |
| `Reference` tag (65442) | `Properties["hamamatsu.Reference"]` (when present) |
| `ZOffsetFromSlideCenter` tag (65424, focal offset) | `Properties["hamamatsu.FocalOffsetMM"]` (when nonzero) |
| `XOffsetFromSlideCenter` / `YOffsetFromSlideCenter` tags (65422 / 65423, SLONG nm) | `Properties["hamamatsu.XOffsetFromSlideCenter"]` / `["hamamatsu.YOffsetFromSlideCenter"]` in nm, written even when 0 and omitted only when the tag is absent; also `ndpi.Metadata.X/YOffsetFromSlideCenterNM` + `HasSlideCenterOffset` (opentile-go#142). Places NDPA annotations (nm from slide center): `px = (x_nm − XOffset) / (MPP.X·1000) + width/2`, likewise for y. |
| — | NDPI has no `ImageDescription` tag and no operator/user field; `ImageDescription` and `Properties[PropertyUserName]` remain empty |
| TIFF `Model` tag (e.g. `NanoZoomer`) | `Metadata.Writer` (v0.20) |
| `FileFormat` tag (65420) on the first page | `Properties["hamamatsu.FileFormat"]`, `ndpi.Metadata.FileFormat` (#11) |
| `AuthCode` tag (65428, or 65429) on level 0 | `Properties["hamamatsu.AuthCode"]` (decimal), `ndpi.Metadata.AuthCode` + `AuthCodeTag` (#9). Other levels' codes: `Slide.TIFFDirectories()` |

`ndpi.MetadataOf(t)` continues to expose the raw NDPI scanner / source-lens fields.

## Vendor tags by page type (measured)

Measured on 20 NanoZoomer files from 4 scanner models (TIFF `Model`
`NanoZoomer`, `C12000-02`, `C13220`, `C16300-21MDEU`), 0.1–3.7 GB, by
walking every IFD (#11). Newer models add many more vendor tags (65433,
65439–65497); the table lists the ones every file has.

| Page | Compression | Vendor tags on every file |
|---|---|---|
| Level with a McuStarts table | 7 (JPEG) | 65420–65426, **65428** |
| Level without one (CMU-1's smallest, a one-frame JPEG) | 7 (JPEG) | 65420–65425 |
| Overview (`Magnification` −1) | 7 (JPEG) | 65420–65423 |
| Map (`Magnification` −2; absent on CMU-1) | **1 (uncompressed)** | 65420–65423 |

- **65420 (FileFormat)** is 1 on every page of every file, the only version
  Hamamatsu documents. Another value is read the same way, and `Validate`
  reports `unverified-version` (Warning).
- **65428 (AuthCode)** is on every level that has 65426 and on nothing
  else. It is an opaque LONG, different on each level, and not the JPEG
  restart interval. 65429, reported as a fallback, is on no file. A McuStarts level
  without either one gets a `missing-metadata` warning from `Validate`.
  The reader never needs either tag.
- **65432 (McuStartsHighBytes)** and **65324/65325** are on no file here: all
  are under 4 GB (#10).

## Tile order in the file

Measured 2026-12-14 by sorting each level's stored tiles (`TileLocations`) by offset (#66).

- **No order:** wsireader builds every NDPI tile from strips or frames, so no tile has a stored byte range. `TileOrder` and `TilesInFileOrder` return `ErrTileNotStored`.

`Level.TileOrder` reports the order per level; `Level.TilesInFileOrder` lists the stored tiles by offset, for reading a file front to back whatever its order (#66).

## Implementation references

- Our package: `formats/ndpi/`
- Our metadata accessor: `ndpi.MetadataOf(wsireader.Tiler) (*Metadata, bool)`.
- Shared OneFrame machinery: `internal/oneframe/` (factored from NDPI in v0.6 to support OME-TIFF).
- Upstream Python: [`opentile/formats/ndpi/`](https://github.com/imi-bigpicture/opentile/tree/main/opentile/formats/ndpi).
- The `__need_fill_background` gate ported from PyTurboJPEG (`turbojpeg.py:839-863`); see `formats/ndpi/stripped.go`.

## Known issues + history

- **L12** (closed v0.4): pre-v0.4 dispatched plain `Crop` first and silently returned mid-gray OOB fills (DC=0) on edge tiles where `Crop` succeeded despite extending past the image. Fix: dispatch geometry-first against image size, matching Python's gate exactly.
- **L17** (closed v0.4): pre-v0.4 floored label `cropH` to a whole-MCU multiple, dropping the last partial-MCU row. Now passes the full image height; `TJXOPT_PERFECT` accepts the partial last MCU row when the crop ends at the image edge.

See [`docs/deferred.md`](../deferred.md) for the full reasoning + commit references.
