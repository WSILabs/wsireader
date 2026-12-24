# Leica SCN

Leica's WSI format for the SCN400 / SCN400F brightfield + fluorescence scanner family. File extension `.scn`. **Scanner production discontinued ~2015** — this is a legacy-format reader covering existing slides; new SCN files in the wild are rare. The format is undocumented publicly; both bio-formats and openslide ship readers and our implementation cross-references both.

**v0.11 is the third wsireader format beyond upstream Python opentile's coverage** (after BIF in v0.7 and IFE in v0.8). Upstream doesn't read SCN.

## Format basics

- **TIFF dialect**: BigTIFF only (verified across all 3 fixtures; the SCN XML schema URN appears to assume BigTIFF).
- **Detection**: BigTIFF + IFD 0's ImageDescription contains the SCN schema URN `http://www.leica-microsystems.com/scn/2010/10/01`. Cheap substring search; full XML parse happens at `Open` time. Sealed at v0.11 design Q1.
- **Mental model**: a SCN file is **one slide, discontinuously sampled**. The scanner scans only the rectangles containing tissue (not the whole slide bounding box like SVS does). Multiple `<image>` elements share one slide-level coordinate system via `<view offsetX/Y>` attributes. Whitespace between scan rectangles isn't stored at all. A slide of several regions opens as one pyramid whose levels are stitched (`OverlapStitched`, #152): region reads place each region at its own offset, and the gaps read as background (white). See [Multi-region slides](#multi-region-slides-152).
- **XML mapping**: IFD 0's ImageDescription carries the SCN XML. `<scn>/<collection>` defines slide physical extents (in nm); each `<image>` has `<pixels>/<dimension r="N" c="C" ifd="K">` entries mapping (resolution × channel) → TIFF IFD index, plus `<view>` (slide-physical offset/size) and `<scanSettings>/<objective>` + `<illuminationSource>` metadata. **Without the XML the file is a pile of unlabeled IFDs.**
- **Auxiliary vs main classification (sealed Q2)**: an `<image>` is auxiliary iff its `<view>` covers the entire `<collection>` (offset 0,0 + dims match). Otherwise it's a main scan. Magnification is metadata only — geometric matters. Mirrors openslide's `is_macro` check at `src/openslide-vendor-leica.c:469` and bio-formats's classification.
- **Multi-channel**: fluorescence main scans carry `<dimension c="N">` attributes mapping each (resolution, channel) pair to its own IFD. Since #42 step 3 each channel is a Gray8 plane of the pyramid (see [Fluorescence channels](#fluorescence-channels-42-step-3)).
- **Compression**: JPEG (tag 7) on every pyramid IFD across all 3 fixtures. Our reader assumes JPEG-only; non-JPEG SCN files would error.
- **JPEG splice**: pyramid + auxiliary IFDs that carry shared `JPEGTables` (tag 347) get the v0.9 in-place splice template applied per tile (`internal/jpeg.BuildSplicePrefix` + `InsertPrefixInPlace`). No APP14 — SCN tiles are standard YCbCr JPEG, not Aperio's Adobe-marker variant.

## Fixture inventory

| File | Bytes | Layout | `<image>` count | SizeC | Headline coverage |
|---|---:|---|---:|---:|---|
| `Leica-1.scn` | 278 MB | 1 macro + 1 main scan (5-level pyramid) | 2 | 1 | Single-region brightfield; sanity case |
| `Leica-2.scn` | 2.1 GB | 1 macro + **4 main scans** (each 6-level pyramid) | 5 | 1 | **Multi-region "discontinuous scanning"** — one slide with 4 disjoint tissue rectangles |
| `Leica-Fluorescence-1.scn` | 21 MB | 2 auxiliaries (1 brightfield + 1 fluorescence whole-slide) + 1 fluorescence main (4-level × 3-channel) | 3 | 3 | **First real fixture exercising `Image.SizeC() > 1`** in wsireader |

**Permanent fixture limitation.** SCN scanner production stopped ~2015. Additional fixtures are hard to come by — these 3 (downloaded from openslide-testdata 2026-05-01) are likely our complete coverage forever. We supplement with bio-formats CLI parity (`tests/oracle/leicascn_bf_test.go`) to cover the long tail of real-world SCN files that may exist outside our slate. Real-world divergences will be debugged from-scratch when reported.

## SCN structure (canonical)

A `Leica-2.scn` walkthrough makes the file structure concrete:

```
collection sizeX=26.5mm sizeY=76.7mm
├─ <image>  AUXILIARY (whole-slide macro, 0.6× magnification)
│  └─ 3 IFDs:  IFD0 1616×4668  IFD1 404×1167  IFD2 101×291 (lowest-res)
│                                                            ↑ surfaced as
│                                                              AssociatedImage(macro)
│
├─ <image>  MAIN SCAN at slide offset (10.3, 18.6) mm, 40× magnification
│  └─ 6 IFDs:  IFD3 39168×26048  ... IFD8 38×25
│
├─ <image>  MAIN SCAN at slide offset (10.4, 12.5) mm
│  └─ 6 IFDs:  IFD9 39360×23360  ... IFD14 38×22
│
├─ <image>  MAIN SCAN at slide offset (9.0, 34.6) mm
│  └─ 6 IFDs:  IFD15 ... IFD20
│
└─ <image>  MAIN SCAN at slide offset (9.0, 40.8) mm
   └─ 6 IFDs:  IFD21 ... IFD26
```

The 4 main scans are 4 vertically-stacked tissue regions on one slide. SCN stores only the rectangles containing tissue; the whitespace between them isn't in the file. Our reader composites the 4 mains into a single pyramid: region reads draw each at its offset and the gaps as background, and the raw tile grid stacks the 4 regions' tiles (see [Multi-region slides](#multi-region-slides-152)).

## What's supported

| Capability | Status | Notes |
|---|---|---|
| BigTIFF detection + SCN XML parse | ✅ | `formats/leicascn/scnxml.go`; ParseDescription is exercised on golden XML strings (in `formats/leicascn/testdata/`) without requiring fixture files |
| Auxiliary/main classification | ✅ | View-extent matching (sealed Q2). Magnification is metadata; not part of the role decision |
| Single-region pyramid | ✅ | Leica-1, Leica-Fluorescence-1 |
| Multi-region composite pyramid | ✅ | Leica-2; sealed Q4. Stitched since #152: each region at its exact offset in region reads, its tiles served byte for byte on a grid of stacked bands — see [Multi-region slides](#multi-region-slides-152) |
| Gaps between regions | ✅ | Background (white) in region reads (`ReadRegion`, `ReadRegionScaled`, `ScaledStrips`, `StitchedTile`, thumbnails); no tile is synthesized for them. Sealed Q6's blank tile is left only for a cell of a single-region level that its region doesn't cover: synthesized white JPEG, cached per slide, at most 4096 × 4096 pixels |
| Multi-channel fluorescence | ✅ (#42 step 3) | One Gray8 plane per channel, each read from its own JPEG directories; names, colors and filter settings from `<channelSettings>`. Pixel-exact vs. tifffile on Leica-Fluorescence-1. See [Fluorescence channels](#fluorescence-channels-42-step-3) |
| Auxiliary `<image>` → AssociatedImage | ✅ | Sealed Q8. Each auxiliary surfaces its lowest-resolution IFD as a single AssociatedImage with `Type() == "overview"`; multiple auxiliaries (Fluorescence has 2) surfaced in XML order |
| Synthesized `label` | ✅ | #8. `Type() == "label"`: the **bottom 1/3** of the brightfield collection photo at its **largest** stored size (1616×4668 → 1616×1556 on every sample), decoded from its tiles. Measured on Leica-1, -2, -3 and -Fluorescence-1: the label covers the bottom 26–30% of the photo (not the top, as for BIF); the XML has no label region. Pixel-domain crop, so `Compression()` is `none` and `Encoding()`/`TIFFTags()`/`IFDOffset()` report false. Leica-1/-2 are bit-identical to the bottom rows of OpenSlide's `macro` image. The text may be upside down as photographed (Leica-1); orientation is left to the caller. A fluorescence collection photo yields no label. `overview` stays the full photo (smallest size, 101×291) |
| Overview decode size | ✅ | The stored overview tile is padded to 512×512; `Decode` returns only the 101×291 image. `Bytes()` is still the stored JPEG tile |
| Format-specific metadata via `leicascn.MetadataOf` | ✅ | CollectionUUID, Barcode, Auxiliaries (per-aux illumination + objective), Regions (per-main offset/size in nm + objective + illumination), Channels (per-channel filter + exposure metadata for fluorescence) |
| ICC profile passthrough | ✅ | `Tiler.ICCProfile()` reads tag 34675 from level-0 IFD verbatim |
| JPEG splice via shared JPEGTables | ✅ | v0.9 in-place splice template; zero-alloc TileInto |
| `WarmLevel(i)` page-cache pre-warm | ✅ | Standard v0.9 pattern |
| Cross-backing parity (mmap default vs pread) | ✅ | `tests/parity/leicascn_geometry_test.go::TestSCNOpenFileBackingsByteIdentical` |

## Fluorescence channels (#42 step 3)

Measured on Leica-Fluorescence-1 (the only fluorescence SCN we hold; openslide-testdata, "distributable", credit Yves Sucaet): the main scan stores each (level, channel) as its own tiled JPEG directory of **one 8-bit gray sample** (PhotometricInterpretation 1, no JPEGTables, 512 × 512 tiles), 4 levels × 3 channels = 12 directories. `<channelSettings>` names the channels (`405|Empty`, `L5|Empty`, `TX2|Empty`) and gives each a display color (`rgb="#0000ff"`, `#00ff00`, `#ff0000`).

- **Planes.** The pyramid has one plane per channel, natively Gray8: `pyr.Plane(c, 0)` is channel `c`, and `s.Default()` is channel 0. Before step 3 the slide opened as one RGB plane, channel 0's gray copied into R, G and B. A fluorescence scan with a **single** channel still opens that way: no sample has one, so it is left as it was.
- **Channels.** `Pyramid.Channels[c]` carries the name, the color, `Samples` 1, `BitsStored` 8, and the filter settings as `Properties`: `leica.excitation_filter`, `leica.dichromatic_mirror`, `leica.suppression_filter`, `leica.exposure_time` and `leica.ccd_gain`. Exposure and gain are the XML's values verbatim; no document gives the exposure's unit.
- **Raw tiles** are each channel's stored JPEG. `Tile`, `TileLocation`, `TilesInFileOrder` and `TIFFDirectories` are per plane; each channel's directory is a `DirLevel` of its plane.
- **Decoding.** The JPEG codec decodes a 1-component JPEG to Gray8 (its component as stored); a color JPEG refuses Gray8. Every tile of every channel and level (432) and every whole-level read (12) matches tifffile bit for bit; composites match a NumPy reference (`scn_channels_test.go`, local only).
- **Composites** (`Pyramid.RenderComposite`, `DisplayDefaults`) and the composite thumbnail work as for OME-TIFF channels. The three default colors are pure blue, green and red, so add and max give the same default composite.
- **Refused at open** until a sample shows them, each wrapping `ErrUnsupportedFormat` and naming what is missing: channels in several regions (their gaps would need a gray fill), a `<dimension z>` on any main scan (focal planes), and a channel directory that isn't one 8-bit BlackIsZero sample in JPEG. A (level, channel) the XML doesn't list fails with `ErrUnsupportedSCN`; it used to fall back to IFD 0, the collection photo, though nothing read it.
- **CI** covers this path with tiny synthetic files (`formats/leicascn/testdata/make_channel_scn.py`): a two-channel scan, plus each refusal. Leica-Fluorescence-1 isn't in wsi-fixtures. The same script writes `regions.scn`, three brightfield regions placed off the tile grid, for the multi-region tests (`stitched_test.go`).

## Edge tile semantics

Tiles within each region are stored at full `TileSize` regardless of position; right-edge and bottom-edge tiles include padding bytes in the unused region (the TIFF tile format stores them this way). For multi-region SCN files, each band of the stitched grid is one region's own tile grid, so the per-region tile padding semantics are unchanged; region reads draw only each region's pixels, never the padding. wsireader returns the bytes verbatim per the byte-passthrough invariant. Consumers of single-region raw tiles should clip rendered output to the meaningful sub-rect:

```go
contentW := min(ts.W, sz.W - x*ts.W)
contentH := min(ts.H, sz.H - y*ts.H)
```

SZI/DZI is the exception — its readers return border-sized tiles per spec; see `docs/formats/szi.md`.

## Empty tiles

A tile within a region whose offset and byte count are both 0 is empty (#138): the raw reads and the location return `ErrSparseTile`, and region reads fill the tile with background (white on brightfield, 0 on a fluorescence channel). A byte count of 0 at another offset is `ErrCorruptTile`. The details are in [generictiff.md](generictiff.md#empty-tiles).

On a multi-region (stitched) level, a cell of a band past its region's width holds no tile: every raw read and `TileLocation` return `ErrSparseTile` (as MRXS does for its empty cells). The gaps between regions aren't cells of the grid at all; region reads fill them with background.

## What's not supported

| Capability | Status | Tracking |
|---|---|---|
| Multi-Z stack | ❌ — no fixture in slate; XML carries `spacingZ` + `<dimension z="N">` but our 3 fixtures are z=0 | `docs/deferred.md` §2 L30 — fixture-driven |
| AOI-cropped Tile variant | ❌ — out of scope; consumers re-tile the composite if needed | `docs/deferred.md` §2 L31 — YAGNI |
| Mismatched-objective regions | ❌ — `ErrUnsupportedSCN` if main scans have different objective magnification, illumination, or pyramid depth | `docs/deferred.md` §2 L32 — fixture-driven |
| Byte-equality oracle vs bio-formats | ❌ — permanent | `docs/deferred.md` §2 L33 — bio-formats decode + re-encode differs from our passthrough by design |
| Real-world SCN files outside the 3-fixture slate | ⚠️ — debug-from-scratch | `docs/deferred.md` §2 L34 — permanent (production discontinued) |

## Multi-region slides (#152)

A slide of several main scans (Leica-2: four) opens as one pyramid, and every level is **stitched**, as BIF and MRXS levels are (`OverlapMode == OverlapStitched`, `Overlapping == true`, `TileOverlap` zero). A slide of one region is unchanged: the region's own grid, no layout.

- **Size** is the union of the regions: their `<view>` rectangles in nm, at the level's resolution (the finest of the regions'), rounded. Leica-2: 44956 × 139277 at level 0.
- **Placement.** Each region is drawn at its `<view offsetX/Y>` relative to the union's top-left, at the level's resolution, rounded (`ComposePyramid`): Leica-2's region 0 at y = 24427, 6107, 1527, 382, 95 and 23 at levels 0 to 5. Only the region's pixels are drawn (`<dimension sizeX/sizeY>`), not the padding of its last column and row of tiles. Where two regions overlap, the first in the XML is drawn. The region API (`ReadRegion`, `ReadRegionScaled`, `ScaledStrips`, `StitchedTile`, thumbnails) composites this way through the reader's layout; the gaps read as background.
- **Raw tiles.** `Grid` is an index of the stored tiles, not a partition of `Size`: it stacks the regions' own tile grids, one band of rows per region in region order — as wide as the widest region, as tall as all the bands (Leica-2 level 0: 77 × (51 + 46 + 46 + 51) = 77 × 194). Cell (x, y) of band r is region r's tile (x, y − band start), byte for byte, with the splice prefix as before; a cell past region r's width holds no tile (`ErrSparseTile`). `TileLocation`, `TilesInFileOrder` and `TileOrder` follow the same grid. Use the region API for pixels.
- **Validate** doesn't hold a stitched grid to covering `ceil(Size / TileSize)`.
- **Regions (#145).** `Pyramid.Regions` lists the main scans in XML order, each where level 0 draws it: its offset and its `<dimension>` at level 0 (Leica-2: (5382, 24427) 39168 × 26048, (5596, 0) 39360 × 23360, (214, 88388) 39360 × 23360 and (0, 113229) 39168 × 26048). They match OpenSlide's `openslide.region[i]` less its `openslide.bounds-x/y` within a pixel. At another level, scaling each axis by the level's `Size` over level 0's puts every region within 1 px of where the level draws it. `Downsample` alone, the width's ratio, puts them up to 3.3 px off at levels 4 and 5, where the height's ratio differs (1039.4 against 1021.7 at level 5). A slide of one region reports one region covering level 0.

Before #152, each region's offset was snapped down to the level's tile grid, at every level. At level k the snap was up to one tile *of that level*, so regions moved further as the levels got coarser, until they collided: on Leica-2, region 0 was 363 px too high at level 0, and at levels 4 and 5 all four regions landed at (0, 0), where the first one won and the level showed region 0 and its tile's padding. The cells between regions were synthesized white tiles.

## Parity

Two layered oracles cover v0.11 SCN correctness:

1. **Sample-tile SHA256 fixtures** (`tests/integration_test.go::TestSlideParity`) — all 3 fixtures. Records per-tile SHA256 hashes in `tests/fixtures/Leica-{1,2,Fluorescence-1}.scn.json`. Catches regressions in our own output. Leica-1 (278 MB) and Leica-2 (2.1 GB) are sampled-mode (corner + center probes); Leica-Fluorescence-1 (21 MB) is full-walk channel-0 only. Channel 1 / 2 distinct-bytes coverage lives in the geometry test below.

2. **Geometry pinning + cross-backing parity** (`tests/parity/leicascn_geometry_test.go`) — all 3 fixtures, no build tag, runs in `make test`. Pins per-level Size / TileSize / Grid / Compression, AssociatedImage types + sizes, Image.SizeC + ChannelName, distinct-bytes-per-channel sanity (3 distinct hashes for Fluorescence), Metadata fields (ScannerModel, Barcode, Regions count, per-Auxiliary IlluminationSource), and tile-byte equality across mmap / pread backings.

3. **Bio-formats CLI parity** (`tests/oracle/leicascn_bf_test.go`, build tag `bfparity`) — all 3 fixtures. Per sealed Q9: structural-equivalence parity, NOT byte-equality. Compares wsireader's IFD-to-image-pyramid mapping against `/opt/bftools/showinf` output. Single-region files: per-level (Width, Height) must appear in bio-formats's series list. Multi-region files: bio-formats series count must equal `regionCount × levels + auxCount × auxDepth(3)`. Confirms our reader sees the same file structure as the de-facto reference reader.

Tile byte-equality oracle vs bio-formats is **not feasible** — bio-formats decodes + re-encodes JPEG; our raw passthrough won't match.

## Deviations from upstream Python opentile

Upstream Python opentile doesn't read SCN, so every v0.11 behavior in this package is technically a deviation. The interesting one — captured in [`docs/deferred.md` §1a](../deferred.md#1a-deviations-from-upstream-python-opentile) — is:

| Deviation | Since | Opt-out | Reason |
|---|---|---|---|
| Leica SCN reader for legacy SCN400 / SCN400F output | v0.11 | not opt-out-able once registered | First real-fixture exercise of `Image.SizeC() > 1` in wsireader (Leica-Fluorescence-1's separated-channel data); also the first multi-region "discontinuous scanning" reader. Architecturally valuable beyond just SCN coverage |

## v0.15 — Type() rename + value alignment

Leica SCN's auxiliary `<image>` elements now emit `Type() == "overview"` (was `"macro"` pre-v0.15), aligning with the v0.15 Q5 seal: every wsireader format except Iris IFE emits `"overview"` for the wide-field slide image (matching DICOM PS3.3 + upstream Python opentile).

Additionally, the `AssociatedImage.Kind()` method was renamed to `Type()` (DICOM ImageType convention).

**Consumer migration:** where you reference `Type()` for Leica SCN auxiliary images, replace `case "macro":` with `case "overview":`. Update any references to `AssociatedImage.Kind()` → `AssociatedImage.Type()`.

## Cross-format Metadata mapping (v0.17)

Pre-v0.17 `leicascn.Tiler.Metadata()` returned an empty struct. v0.17 (T6) wires it from the parsed SCN-XML:

| SCN-XML source | cross-format Metadata position |
|---|---|
| `<view sizeX>` / `<view sizeY>` (slide-physical extent in nm) ÷ `<pixels sizeX>` / `<pixels sizeY>` (level-0 pixel extent), nm → µm | `MPP.X`/`MPP.Y`; `MPP.Symmetric()` non-zero when X == Y (all 3 fixtures symmetric) |
| objective magnification element | `Magnification` (already populated since v0.11) |
| `Leica` (constant) / `<scanSettings><scannerSettings>` model | `ScannerManufacturer` / `ScannerModel` (already populated since v0.11) |
| full SCN-XML document | `ImageDescription` |
| `<barcode>` text | `Properties["leica.barcode"]` |
| `<collection name>` / `<collection uuid>` | `Properties["leica.collection.name"]` / `Properties["leica.collection.uuid"]` |
| `<illuminationSource>` | `Properties["leica.illumination_source"]` |
| classified region count | `Properties["leica.region_count"]` |
| primary image's `<device version>` | `Metadata.Writer` (v0.20) |

For multi-region SCN files, the cross-format Metadata reflects region 0; `leicascn.MetadataOf(t)` exposes the full per-region detail.

## Tile order in the file

Measured 2026-12-14 by sorting each level's stored tiles (`TileLocations`) by offset (#66).

- **Row-major:** Leica-1 and Leica-Fluorescence-1 are row-major. Leica-2's stacked grid is row-major at every level (measured 2026-12-23, #152): each region's tiles are row-major, and the bands are in region order, which is the order of their directories in the file.

`Level.TileOrder` reports the order per level; `Level.TilesInFileOrder` lists the stored tiles by offset, for reading a file front to back whatever its order (#66).

## Implementation references

- Our package: `formats/leicascn/`
- Public API: `leicascn.New() wsireader.FormatFactory`; read through `wsireader.Slide` → `Pyramid` → `Plane` → `Level`. A fluorescence slide's channels are the pyramid's planes (#42 step 3).
- Our metadata accessor: `leicascn.MetadataOf(wsireader.Tiler) (*Metadata, bool)` — exposes CollectionUUID, Barcode, Auxiliaries, Regions, Channels in addition to the embedded `wsireader.Metadata` cross-format fields.
- XML schema parser: `formats/leicascn/scnxml.go`. Hand-rolled walker over `xml.Decoder` tokens (mirrors `internal/bifxml/`). Schema URN: `http://www.leica-microsystems.com/scn/2010/10/01`.
- Multi-region compositor: `formats/leicascn/classify.go::ComposePyramid` — value-in / value-out helper enforcing the v0.11 sealed Q5 invariants (matching depth + illumination + objective + ±2% per-level resolution similarity).
- Per-region Level: `formats/leicascn/tiled_region.go`. Per-channel offsets/counts/JPEGTables/splice prefix.
- Composite Level: `formats/leicascn/tiled.go`. A single region's grid (with the cached blank tile for any cell past it), or the stacked bands of a multi-region level.
- Multi-region layout: `formats/leicascn/stitched.go`. `stitchedTiler` adds the compositing layout (each stored tile placed at its region's offset, sized to the region's content) that the region API uses; single-region slides don't have it.
- Blank-tile generator: `formats/leicascn/blanktile.go`, for single-region levels only. Same shape as `formats/bif/blanktile.go` (#118): a white JPEG encoded from a uniform image (no raster), cached per slide by (w, h), built when first needed.
- v0.11 SCN design: [`docs/superpowers/specs/2026-05-06-wsireader-v11-leica-scn-design.md`](../superpowers/specs/2026-05-06-wsireader-v11-leica-scn-design.md).
- v0.11 SCN plan: [`docs/superpowers/plans/2026-05-06-wsireader-v11-leica-scn.md`](../superpowers/plans/2026-05-06-wsireader-v11-leica-scn.md).
- openslide reader (LGPL 2.1, read-for-understanding only): `openslide/openslide` `src/openslide-vendor-leica.c`.
- bio-formats reader (BSD-2-Clause, read-for-understanding only): `ome/bioformats` `components/formats-bsd/src/loci/formats/in/LeicaSCNReader.java`.

## Known issues + history

- **Multi-region offsets were tile-snapped** (rounded down to the level's tile grid) from v0.11 until #152, which made multi-region levels stitched; see [Multi-region slides](#multi-region-slides-152).
- **Two auxiliary `<image>` elements with `Type() == "overview"`** are allowed (Leica-Fluorescence-1's brightfield + fluorescence whole-slide pair). Consumers can disambiguate via `leicascn.MetadataOf(tiler).Auxiliaries[i].IlluminationSource`. This differs from openslide which actively rejects files with >1 macro at line 524.
- **scn_620 orphan IFD silently drops** — this is a generictiff issue not SCN-specific, documented in `docs/formats/generictiff.md`. SCN's classifier doesn't have orphan-IFDs (each `<image>` is fully accounted for via the XML).

See [`docs/deferred.md`](../deferred.md) §8e for the full v0.11 retirement audit.
