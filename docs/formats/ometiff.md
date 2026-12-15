# OME-TIFF

The Open Microscopy Environment's TIFF dialect, written by Bio-Formats and most QuPath / OMERO / ImageJ exports. File extension `.ome.tiff` (or `.ome.tif`). Common in research microscopy and as an interchange format from clinical scanners.

## Format basics

- **TIFF dialect**: classic TIFF or BigTIFF (the latter is dominant for WSI).
- **Detection**: page 0 `ImageDescription`'s last 10 characters, after stripping trailing whitespace, end with `OME>` (i.e., the closing tag of the `<OME>` root element). Direct port of tifffile's `is_ome` predicate (`tifffile.py:10125-10129`).
- **Pyramid layout**: TIFF SubIFDs (tag 330) of the base page rather than top-level IFDs (the SVS / NDPI / Philips pattern). For each main-pyramid Image, the top-level IFD is L0; SubIFDs are L1..LN.
- **Multi-image**: a single OME-TIFF file can carry multiple main pyramids (e.g., `Leica-2.ome.tiff` carries 4). Bio-Formats writes them all; wsireader exposes them all via `s.Pyramids()`.
- **Compression**: JPEG only in our fixtures (the spec allows others; we error on non-JPEG).
- **Metadata**: an OME-XML document in page 0's `ImageDescription`, namespace `http://www.openmicroscopy.org/Schemas/OME/2016-06`. Each `<Image Name="...">` has a `<Pixels>` child carrying `PhysicalSizeX/Y` (µm), `SizeX/Y`, and `Type` (uint8 only supported).

## Specification grounding (normative)

Distilled from the [OME-TIFF specification](https://ome-model.readthedocs.io/en/stable/ome-tiff/specification.html) and the [OME 2016-06 XSD](https://www.openmicroscopy.org/Schemas/OME/2016-06/ome.xsd) (© the Open Microscopy Environment, CC-BY 4.0). These are the spec rules the reader relies on; the writer side (wsitools `convert --to ome-tiff`) keeps a fuller normative excerpt at `wsitools/docs/references/ome-tiff-spec-notes.md`, which cites this reader as its round-trip reference.

- **Sub-resolution (pyramid) IFDs.** Sub-resolutions are referenced from the full-resolution IFD via the **SubIFDs tag (330)**, ordered **largest → smallest**. They must appear **neither** in the primary IFD chain **nor** in any OME-XML `<TiffData>` element — so a `<TiffData IFD=…>` index always counts only top-level IFDs, never sub-resolutions (this is what makes the multi-Z IFD addressing below well-defined). Each sub-resolution **should** set **bit 0 of NewSubFileType (254)** to 1 (full-res L0 = 0); sub-resolutions may use a different compression than the full-res plane. Our traversal reaches them via `tiff.Page.SubIFDOffsets()` and keys off SubIFD *presence* and order, not the NewSubFileType bit.
- **OME-XML storage.** The XML lives in **ImageDescription (270) of the first IFD**, UTF-8 encoded, trimmed-ending in `OME>` (the `is_ome` detection above). Writers prepend a recommended warning-comment preamble; it carries no semantics for reading.
- **Associated-image classification is a reader convention, not spec.** The OME-TIFF spec does **not** define `label` / `macro` / `thumbnail`. Treating an `<Image>` whose trimmed `Name` exactly matches one of those as an associated image — and any other Name (including empty) as a main pyramid, mapped to its top-level page **positionally by document order** — is the Bio-Formats convention, implemented in `series.go classifyImages`. It is correct only because writers keep `<Image>` order aligned with top-level IFD order.

## What's supported

| Capability | Status | Notes |
|---|---|---|
| Tiled pyramid levels | ✅ | Tile bytes are self-contained — OME doesn't carry shared JPEGTables on either of our fixtures, so no splice needed (verified per the v0.6 T5 audit) |
| OneFrame (non-tiled) levels | ✅ | Mixed tiled/non-tiled within a pyramid. L0/L1 typically tiled; L2+ typically OneFrame. A single-strip JPEG level goes through the shared `internal/oneframe` package (factored from NDPI in v0.6) |
| Non-tiled levels in several JPEG strips | ✅ since v0.78 (#60) | Bio-Formats' small levels in Leica-1/-2: planar, one 1-component JPEG per row per plane. Every strip is decoded and the level assembled (pixel-identical to tifffile on every such level); `Tile` re-encodes JPEG q95, `TileLocation` reports `ErrTileNotStored`. Upstream opentile reads strip 0 only — one row over gray — and so did wsireader before (deviation: `docs/deferred.md` §1a) |
| SubIFD-based pyramid traversal | ✅ via `internal/tiff.Page.SubIFDOffsets()` + `tiff.File.PageAtOffset()` (added in v0.6) |
| Multi-image files | ✅ | All main pyramids exposed via `s.Pyramids()`. Single-image files (Leica-1) return a one-element slice; multi-image files (Leica-2) return N |
| OME Image → TIFF directory | ✅ by `<TiffData IFD>` (#42) | Each Image is read from its lowest `<TiffData IFD>`, falling back to its position when no TiffData gives one. Upstream opentile maps by position, which is the same on every brightfield file we hold (IFD = position), but wrong once an Image takes several directories: LuCa-7color's five channel planes are IFDs 0–4, so its thumbnail is IFD 5, not 1 |
| Associated macro / label / thumbnail | ✅ | Single-strip raw bytes (no splice on our fixtures); multi-strip planar pages take strip 0 only matching upstream |
| BigTIFF | ✅ (both fixtures are BigTIFF) |
| OME-XML metadata | ✅ via `ometiff.MetadataOf(t)` — exposes PhysicalSize per Image |

## Edge tile semantics

Tiles (in tiled SubIFD pyramids) are stored at full `TileSize` regardless of position; right-edge and bottom-edge tiles include padding bytes in the unused region (the TIFF tile format stores them this way). The OneFrame fallback path operates on full-page frames, so the same padding semantics apply when synthetic tile boundaries don't align with the underlying frame. wsireader returns the bytes verbatim per the byte-passthrough invariant. Consumers should clip rendered output to the meaningful sub-rect:

```go
contentW := min(ts.W, sz.W - x*ts.W)
contentH := min(ts.H, sz.H - y*ts.H)
```

Matches upstream Python opentile. SZI/DZI is the exception — its readers return border-sized tiles per spec; see `docs/formats/szi.md`.

## Strip-based (non-tiled) levels — the OneFrame boundary

The reader dispatches **per page** on `TileWidth`: a page with `TileWidth` → `tiledImage`; a page without → `internal/oneframe.Image`. So a pyramid may mix tiled and strip-based levels, and strip-based levels read fine — within two boundaries worth knowing:

- **`internal/oneframe` is JPEG-only**, and serves a tile by decoding the **entire level** to a padded full-frame JPEG (cached per level) and lossless-cropping the tile out of it. That is cheap for small upper levels (the usual OneFrame case) but **decodes the whole frame to serve one tile** — expensive for a large strip-based *base* level. A strip-based level must be a single-strip JPEG; LZW/uncompressed/Deflate strip *levels* are not decodable through OneFrame (those codecs surface only as associated images — see below).
- **The OneFrame tile size is derived from the base page's `TileWidth`** (`defaultOneFrameTileSize`, mirroring upstream). Consequently a *mixed* file — **tiled base + strip-based JPEG SubIFD levels** — is readable, but a **pure strip-based OME (non-tiled base page) is rejected at `Open`** with *"first main pyramid base page has no TileWidth — cannot default OneFrame tile size"*. This is an intentional, pinned boundary, not a silent failure.

Both paths are covered end-to-end by a synthetic in-tree fixture in `ometiff_strip_oneframe_test.go` (`TestOMEStripBasedOneFrameLevel` for the mixed/readable case, `TestOMEStripOnlyBaseRejected` for the boundary).

**Bare (non-OME) strip-only TIFF** is a separate, deliberate non-goal: `internal/tiff.ClassifyPyramid` routes non-tiled IFDs to "Others" and requires at least one tiled level, so a plain strip-only TIFF returns `ErrUnsupportedFormat`. Strip IFDs are consumed only as *associated* images, never as pyramid levels. wsireader is a tile reader; reading strip-only TIFFs as pyramids is YAGNI.

## What's not supported

| Capability | Status | Why |
|---|---|---|
| Non-uint8 pixel types | ❌ errored | Our fixtures all use uint8. Higher bit-depth and float pixel types are valid OME-XML but beyond wsireader's tile-passthrough scope |
| Non-RGB photometric / non-JPEG compression | ❌ errored | The spec allows them; our fixtures don't exercise them |
| Per-image pyramid for macro/label | ❌ ignored | Macro pages have their own SubIFDs (the macro pyramid). We expose only macro L0 as the AssociatedImage, matching upstream |
| Multichannel (channels in separate directories), multi-Z, multi-T | ❌ refused (#42) | Open fails with an error wrapping `ErrUnsupportedFormat` that names what the image has ("5 channels stored as separate planes", "64 focal planes"). Channel planes are SizeC over the base directory's samples per pixel, not the `<Channel>` count: CMU-1-Small-Region.ome.tiff lists three 1-sample Channels for one interleaved RGB directory. Measured on LuCa-7color (5 channels) and retina_large (2 channels × 64 Z); both previously failed with unrelated errors. Fluorescence/Z support is in discovery (`docs/superpowers/plans/2026-12-11-fluorescence-zstack-plan.md`) |
| Multi-file OME sets (companion `.ome.tif` + UUID) | ❌ single-file only | OME allows a logical image split across files via the OME-XML root `UUID` plus `<TiffData><UUID FileName="…">` children and `BinaryOnly` / `MetadataFile` companions. wsireader reads a single self-contained `.ome.tiff`; it does not resolve cross-file `UUID FileName` references. (wsitools likewise emits single-file output only.) BigTIFF OME "should" use `.ome.tf2` / `.ome.tf8` / `.ome.btf` extensions but `.ome.tif(f)` is used regardless — we detect by content, not extension |

## Multi-dimensional reading (since v0.7)

> **Historical.** The v0.7 multi-dimensional API below (`Level.TileAt`,
> `Image.SizeZ/SizeC/…`) was removed from the public surface in v0.41, and
> multi-plane OME images are now refused at open (#42). Kept as a record of
> the OME plane-addressing notes, which still apply.

wsireader's v0.7 multi-dim closeout introduced cross-format
`Level.TileAt(TileCoord)` + `Image.SizeZ/SizeC/SizeT/ChannelName/
ZPlaneFocus`. OME's read-path implementation is partial:

- **`Image.SizeZ()`** reads `<Pixels SizeZ>` from the OME-XML — every Leica
  fixture reports `SizeZ() == 1` (no Z-stacks). A multi-Z OME slide
  would honestly surface `SizeZ() > 1` here.
- **`Image.SizeC()`** uses **`<Channel>` element count** as the
  discriminator (NOT `<Pixels SizeC>`). The latter describes
  per-pixel sample count (3 on RGB brightfield) — the wrong axis.
  Both Leica fixtures have `<Pixels SizeC=3>` but exactly one
  `<Channel>` element per `<Image>` → `SizeC() == 1` (single
  composite RGB channel per tile, the brightfield convention).
- **`Image.SizeT()`** reads `<Pixels SizeT>`; every Leica fixture is 1.
- **`Image.ChannelName(c)`** reads each `<Channel Name>` attribute.
  Every Leica fixture has empty channel names → `ChannelName(0) == ""`.
- **`Image.ZPlaneFocus(z)`** returns 0 for now (no `<Plane PositionZ>`
  parsing). When OME multi-Z reading lands, this hooks into the
  `<Plane>` element's PositionZ attribute.
- **`Level.TileAt(coord{Z, C, or T != 0})`** returns
  `ErrDimensionUnavailable` until the per-IFD reader is implemented.

### Future implementation strategy for multi-Z OME `TileAt`

A future format-package milestone implements the actual multi-Z
`TileAt` read path. The plan, sketched here so the future implementer
has a reference:

1. **Per-Image IFD ordering.** OME stores each (Z, C, T) plane as
   its own top-level IFD (or, for SubIFD-pyramid OMEs, as its own
   SubIFD). The **authoritative** plane→IFD map is the OME-XML
   `<TiffData>` element, whose `IFD` / `FirstZ` / `FirstC` / `FirstT`
   / `PlaneCount` attributes (all 0-indexed; `IFD` counts only the
   primary top-level chain — sub-resolutions are excluded per
   "Specification grounding" above) explicitly bind a plane range to
   an IFD range. When `<TiffData>` is absent or coarse (a single
   element covering all planes), fall back to computing the index
   from the `<Pixels DimensionOrder>` attribute. The standard
   orderings are XYZCT / XYZTC / XYCZT / XYCTZ / XYTZC / XYTCZ; for
   the most common (XYZCT):

   ```
   ifdIndex = T * (SizeC * SizeZ) + C * SizeZ + Z
   ```

2. **Resolve via SubIFD chain.** For SubIFD-pyramid OMEs (the
   common case), the multi-Z planes live as SubIFDs of each
   pyramid IFD, indexed identically. For top-level-IFD OMEs, walk
   `tf.Pages()` directly.

3. **`Level.TileAt(coord)`** drops the current
   `ErrDimensionUnavailable` branch; instead computes the IFD index,
   resolves the page (existing `tiff.Page.SubIFDOffsets` plumbing
   from v0.6 makes this cheap), and reads the tile.

4. **`Image.ZPlaneFocus(z)`** parses each `<Plane PositionZ>` from
   the OME-XML and returns the relative offset from `Plane[0]`
   (or, with metadata work, from the in-focus plane).

Coverage: real multi-Z OME fixtures from Leica / Hamamatsu / 3DHistech
research scanners. None in our local set; gated on a real fixture
surfacing.

## Parity

**Two parity references**, since opentile-py's last-wins loop drops 3 of 4 main pyramids in `Leica-2.ome.tiff`:

1. **Python opentile 0.20.0** (post-splice) covers Leica-1 and Leica-2's last main pyramid + macro. Verified byte-identical via `tests/oracle/parity_test.go` (compares against `s.Pyramids()[len-1]` to match Python's exposure).
2. **tifffile** (raw tile bytes) covers every Image's tiled levels — including the 3 Leica-2 pyramids opentile-py drops. Verified byte-identical via `tests/oracle/tifffile_test.go`.

OneFrame levels of the dropped Leica-2 pyramids have no straight-byte Python reference (would require PyTurboJPEG pad-extend-crop replication). Coverage there is via integration-fixture SHA snapshots in `TestSlideParity` plus transitive correctness from the shared `internal/oneframe` package validated against NDPI.

## Deviations from upstream Python opentile

| Deviation | Since | Opt-out | Reason |
|---|---|---|---|
| Multi-image pyramid exposure | v0.6 | Use `s.Default()` instead of `s.Pyramids()` to see only the first | Upstream's base `Tiler.__init__` loop assumes one main pyramid per file and silently overwrites `_level_series_index` on each match. For Leica-2 (4 main pyramids), only the last is exposed — an upstream oversight, not intent. We expose all of them via `s.Pyramids()`; `s.Default()` is pyramid 0's plane |
| Plane-0-only indexing on `PlanarConfiguration=2` | v0.6 | not opt-out-able | When OME pages use separate-plane storage (3 channels × grid entries in TileOffsets), Python opentile silently uses plane 0 only via flat `y*W + x` indexing. We mirror that for byte parity. The other planes are inaccessible through our public API |
| First-strip-only on multi-strip OneFrame | v0.6 | not opt-out-able | OME planar OneFrame pages can carry `rowsperstrip × samplesperpixel` strips (Leica-1 L2 has 7206). Python opentile's `_read_frame(0)` consumes only strip 0 (plane 0 row 0) and lets libjpeg-turbo's `TJERR_WARNING` recover from the truncated scan data. Our cgo wrapper distinguishes warning from fatal via `tjGetErrorCode` and matches Python's behavior |

## Cross-format Metadata mapping (v0.17)

OME-TIFF carries metadata in OME-XML inside the page-0 `ImageDescription`. Pre-v0.17 the cross-format `Metadata()` returned an empty struct; v0.17 wires it from the parsed OME-XML:

| OME-XML element | cross-format Metadata position |
|---|---|
| `<Pixels PhysicalSizeX>` / `<Pixels PhysicalSizeY>` | `MPP.X`/`MPP.Y`; `MPP.Symmetric()` non-zero when X == Y |
| `<Image Description>` element text | `ImageDescription` |
| `<AcquisitionDate>` element text | `AcquisitionDateTime` |
| `<Objective NominalMagnification>` | `Magnification` |
| `<Experimenter UserName>` (when present) | `Properties[PropertyUserName]` (Bio-Formats fixtures lack `<Experimenter>`, so absent today) |
| OME root `Creator` attribute | `Properties["ome.creator"]` AND `Metadata.Writer` (v0.20; promoted to typed) |
| OME root `UUID` attribute | `Properties["ome.uuid"]` |

Fixture-JSON note: T4 added populated values to `Leica-1` / `Leica-2` fixture metadata snapshots (Magnification 0 → 20/40).

`ometiff.MetadataOf(t)` continues to expose the typed `OMEMetadata` accessor.

## OME-XML writer attribution

OME-TIFF files are written by many sources (Bio-Formats conversions
from vendor formats, QuPath exports, OMERO pipelines, custom code).
wsireader captures the OME-XML root `Creator` attribute as
`Properties["ome.creator"]` (e.g., `"OME Bio-Formats 6.0.0-rc1"`)
to identify the WRITER. The cross-format `ScannerManufacturer`
field is populated separately from `<Microscope>` elements when
present and reflects the SCANNER OEM (which is distinct from the
writer software).

Consumers needing writer-vendor info should read `ome.creator`;
consumers needing scanner identity should read `ScannerManufacturer`.

This distinction (writer vs. scanner OEM) is intentional per the
v0.18 spec — see `docs/superpowers/specs/2026-05-09-wsireader-v18-svs-writer-detection-design.md`.

## Tile order in the file

Measured 2026-12-14 by sorting each level's stored tiles (`TileLocations`) by offset (#66).

- **Tiled levels** are row-major (CMU-1-Small-Region, Leica-1/-2 levels 0 and 1).
- **Built levels:** one-frame and strip levels store no tiles wsireader can point at (`ErrTileNotStored`), so they have no order.

`Level.TileOrder` reports the order per level; `Level.TilesInFileOrder` lists the stored tiles by offset, for reading a file front to back whatever its order (#66).

## Implementation references

- Our package: `formats/ometiff/`
- Public API: `s.Pyramids() []*Pyramid` + `s.Pyramid(i) (*Pyramid, error)` (the `Pyramid` type, added in v0.6; since v0.80.0 a container of planes); `s.Default()` is pyramid 0's plane (channel 0, nominal focal plane).
- Our metadata accessor: `ometiff.MetadataOf(wsireader.Tiler) (*OMEMetadata, bool)`.
- Shared OneFrame machinery: `internal/oneframe/`.
- Upstream Python: [`opentile/formats/ometiff/`](https://github.com/imi-bigpicture/opentile/tree/main/opentile/formats/ome).
- OME-XML schema reference: [openmicroscopy.org/Schemas/OME/2016-06](https://www.openmicroscopy.org/Schemas/OME/2016-06/).
- Bio-Formats (Java reference reader): [glencoesoftware/bioformats](https://github.com/ome/bioformats) — out of scope for direct comparison since it operates at decoded-pixel level.

## Known issues + history

- **PlanarConfiguration=2 indexing** (v0.6): tile-offset arrays carry plane_count × grid entries; relaxed our strict `len(offsets) == gx*gy` check to `>= gx*gy`.
- **Multi-strip OneFrame** (v0.6): added `oneframe.Options.FirstStripOnly` so OME can pass it without changing NDPI behavior (NDPI still errors on multi-strip).
- **`tjTransform` warning vs fatal** (v0.6): cgo wrapper now treats `TJERR_WARNING` as success when `*dst` is populated. NDPI parity preserved.
- **Tile size for OneFrame**: hard-coded to base page's TileWidth/TileLength, ignoring `cfg.TileSize`. Mirrors upstream's `Size(self._base_page.tilewidth, self._base_page.tilelength)` in `OmeTiffTiler.get_level`.

See [`docs/deferred.md`](../deferred.md) for the full reasoning + commit references.
