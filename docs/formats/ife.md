# Iris File Extension (IFE)

The IrisDigitalPathology project's bleeding-edge non-TIFF WSI container, designed for low-overhead pathology tile serving. File extension `.iris`. Format version 1.0; spec authored 2024–2025 by Iris Digital Pathology and shipped as the public v1.0 reference encoder/decoder in [`IrisDigitalPathology/Iris-File-Extension`](https://github.com/IrisDigitalPathology/Iris-File-Extension) (MIT). The format spec itself is CC BY-ND 4.0.

**v0.8 is the first non-TIFF format wsireader reads.** It's also the first format wsireader ships with no Python analog at all — there's no tifffile-equivalent or upstream-opentile-equivalent for cross-validation; correctness rests on sample-tile SHA fixtures + synthetic-IFE-writer unit tests + per-fixture geometry pinning.

## Format basics

- **Container**: not TIFF. Custom binary layout — fixed-size FILE_HEADER (38 B) at offset 0, chained TILE_TABLE (44 B) → LAYER_EXTENTS (16-B header + 12-B entries) → TILE_OFFSETS (16-B header + 8-B entries). Tile bytes laid out contiguously between the structures and EOF.
- **Endianness**: little-endian on disk regardless of host.
- **Detection**: first 4 bytes equal `0x49726973` ("Iris" as LE-uint32). On disk: `0x73 0x69 0x72 0x49`. Implemented via `Factory.SupportsRaw(io.ReaderAt, int64) bool` — runs *before* `tiff.Open` in `wsireader.Open`'s dispatch loop, so IFE files never get parsed as TIFF.
- **Layer ordering**: file stores layers **coarsest-first** (`scales` strictly increasing; first entry is the smallest, last entry is native). wsireader's API exposes them **native-first** (`Levels()[0]` = highest resolution); the reader inverts the slice at parse time and never re-exposes the file's storage order. This reversed numbering (Iris "layer 0" = lowest resolution) is why the METADATA header's `magnification` / `micronsPerPixel` are scale-relative rather than absolute — see [Resolution convention](#resolution-convention--header-values-are-scale-relative-v0541-81).
- **Tile size**: hard-coded at 256×256 pixels per spec (not configurable per-file in v1.0). Image pixel dimensions at layer L: `(x_tiles[L] * 256, y_tiles[L] * 256)`. Right/bottom edge tiles may carry partial content but always full 256×256 framing.
- **Compression**: per-file (not per-tile). TILE_TABLE.encoding byte selects from JPEG (2), AVIF (3), or the Iris-proprietary codec (1); UNDEFINED (0) and unknown values are rejected at Open time. Tile bytes are **self-contained** — each is a complete JPEG / AVIF / IRIS bytestream. No JPEGTables splice (unlike SVS / BIF).
- **Sparse tiles**: a TILE_OFFSETS entry whose 40-bit offset field equals `NULL_TILE` (`0xFFFFFFFFFF`) indicates an absent tile — no compressed bytes on disk at that grid cell. wsireader returns `(nil, ErrSparseTile)` wrapped in `TileError` so consumers can distinguish "no data here" from "I/O error" or "out of bounds." The cervix fixture has zero sparse tiles; synthetic tests cover the path.

## Fixture inventory

| File | Bytes | Encoding | Layers | Native dims (px) | Source |
|---|---:|---|---:|---|---|
| `cervix_2x_jpeg.iris` | 2.16 GB | JPEG | 9 | 126,976 × 88,576 | [Iris S3 public bucket](https://irisdigitalpathology.s3.us-east-2.amazonaws.com/example-slides/cervix_2x_jpeg.iris) |

Cervix's finest layer (126,976 × 88,576) **is** the 40× reference: the embedded Aperio metadata (`tiff.ImageDescription`) reports native `126940x88416` at `aperio.MPP = 0.262968` (≈ the finest layer modulo 256-tile padding), so there is no further downsample relative to the source SVS — despite the `_2x` filename. (An earlier note here claimed cervix was a 2× downsample of a 253,952 × 177,152 original; that is not supported by the file's own metadata.) The public corpus also includes `425248_JPEG.iris` / `425248_AVIF.iris` (same slide, 4-layer ×1/4/16/64 ladder, **no** resolution metadata); locally-encoded fixtures via the user's separate Iris benchmarking workspace can be added later if needed.

## What's supported

| Capability | Status | Notes |
|---|---|---|
| Magic-byte detection (non-TIFF) | ✅ via `Factory.SupportsRaw` — first non-TIFF format wsireader has shipped |
| FILE_HEADER + TILE_TABLE + LAYER_EXTENTS + TILE_OFFSETS parsing | ✅ | Pure stdlib `encoding/binary`; T1–T4 gate-verified against cervix |
| Layer-ordering inversion at parse time | ✅ | Reader builds file-order + API-order extent slices + a `layerCumulative` prefix-sum array; never exposes coarsest-first ordering across the public API |
| 9 pyramid levels exposed native-first | ✅ | All cervix levels pin against `tests/parity/ife_geometry_test.go` |
| Per-tile `ReadAt` lookup via 40+24-bit (offset, size) | ✅ | `Tile(col, row)` does prefix-sum lookup → tileOffsets[idx] → ReadAt; no decode |
| Sparse tiles via `ErrSparseTile` sentinel | ✅ | New v0.8 sentinel in `errors.go`; cervix has zero sparse entries — synthetic tests exercise the path |
| `TileReader` streaming | ✅ via `io.NewSectionReader` |
| `Tiles` iterator (row-major, serial) | ✅ |
| Three encoding values exposed via `Compression()` | ✅ | JPEG → `CompressionJPEG`; AVIF → `CompressionAVIF` (new); IRIS → `CompressionIRIS` (new) |
| METADATA block parsing | ✅ since v0.8 metadata closeout | `Tiler.Metadata().Magnification` / `.MPP` are the **full-resolution L0** values derived from the scale-relative header per the [resolution convention](#resolution-convention--header-values-are-scale-relative-v0541-81). `ife.MetadataOf(tiler)` exposes `MagnificationFromHeader` (raw coefficient), `MPPFromHeader` (raw scale-1 MPP), `CodecMajor/Minor/Build`, `AttributesFormat`, `AttributesVersion`, and the free-form `Attributes map[string]string` |
| ATTRIBUTES (free-form key/value map) | ✅ FREE_TEXT (format=1) only | DICOM attributes (format=2) explicitly rejected — no fixture exercises that path. Cervix carries 24 entries (`aperio.*` / `tiff.*` from a re-encoded GT450 SVS); IFE doesn't reserve attribute keys, so vendors set freely |
| ICC profile passthrough | ✅ | `Tiler.ICCProfile()` returns the raw bytes. Cervix carries a 13,113,264-byte profile (`Segue_v1`) whose block records a 16-bit-truncated length; see [truncated ICC length](#truncated-icc-profile-length-121) |
| Associated images (IMAGE_ARRAY) | ✅ | `s.AssociatedImages()` returns label / overview / thumbnail / macro / map / probability with normalized type names (v0.15+). Unknown titles surface lowercased. Per-image `Compression()` follows the spec's **`IMAGE_ENCODING` enum** (distinct from the tile `ENCODING` enum where 1=IRIS): PNG (encoding=1) → `CompressionPNG`, JPEG (2) → `CompressionJPEG`, AVIF (3) → `CompressionAVIF`. PNG associated images decode via the standard library (`internal/assocdecode`, pure-Go — so they decode even under `nocgo`), so `Decode()` works for all three encodings (opentile-go#74). Cervix has one 1920×1337 JPEG thumbnail |
| Synthetic-writer test harness | ✅ in `formats/ife/synthetic_test.go` + `formats/ife/metadata_test.go` — covers layer inversion, sparse tiles, IRIS / AVIF encodings, iterator order, error paths, and full METADATA round-trip with attributes / images / ICC |

## Edge tile semantics

The IFE spec mandates fixed-size tiles (256×256 native; 256×256-after-inversion when reads invert the slide-relative orientation). Right-edge and bottom-edge tiles whose origin + TileSize would extend beyond the level's `Size()` include padding bytes in the unused region — the IFE encoder writes them this way per the spec. wsireader returns the bytes verbatim per the byte-passthrough invariant. Consumers should clip rendered output to the meaningful sub-rect:

```go
contentW := min(ts.W, sz.W - x*ts.W)
contentH := min(ts.H, sz.H - y*ts.H)
```

SZI/DZI is the exception — its readers return border-sized tiles per spec; see `docs/formats/szi.md`.

## What's not supported

| Capability | Status | Why |
|---|---|---|
| ANNOTATIONS block parsing | ❌ deferred — L25 | IFE v1.0 defines polygon / rectangle / ellipse / freehand annotations + grouping metadata. v0.8 validates the offset is in-bounds but doesn't parse contents. Cervix carries `annotations_offset == NULL_OFFSET` |
| DICOM-format attributes (`AttributesFormat=2`) | ❌ explicitly rejected | The IFE spec defines a DICOM-style key/value scheme as a sibling to FREE_TEXT (format=1). No fixture has exercised it; rejected at Open time so a future fixture surfaces the gap rather than silently mis-parsing |
| Cipher block | ❌ ignored | Reserved for future Iris-Codec features; the reader expects `cipher_offset == NULL_OFFSET` (0xFFFFFFFFFFFFFFFF) and ignores the contents otherwise |
| AVIF tile decode | ❌ — consumer's call (L24) | wsireader is a byte-passthrough library; linking libavif would expand the cgo footprint past `internal/jpegturbo/` and break the byte-passthrough contract. Consumer either ships libavif or `golang.org/x/image/avif` (when stdlib gains it) |
| Iris-proprietary codec decode | ❌ — consumer's call (L24) | Same as AVIF: passthrough only. wsireader reports `CompressionIRIS` so consumers know they need an Iris codec; `Tile()` returns the raw bytes. Consumers that don't ship a codec typically 501 the request |
| Spec v2.0 fields | ❌ — error | v2.0 isn't out yet; the reader rejects `extension_major != 1` rather than silently misparsing future-format files |
| Cross-tool parity vs `tile_server_iris` | ❌ deferred — L23 | Would require a runner that shells out to the Iris HTTP server, similar shape to v0.7's openslide oracle but cross-language. Not load-bearing while the v0.8 sample-tile SHA fixtures + synthetic tests pass |

## v0.15 note: `"overview"` and `"macro"` are distinct in IFE

The Iris IFE spec defines `LABEL_OVERVIEW` and `LABEL_MACRO` as separate type values. wsireader's IFE reader preserves this distinction: an IFE file may carry both. **This is the only wsireader format where `"macro"` is a valid Type() value.** Other formats (SVS, NDPI, Philips, OME-TIFF, BIF, generic-TIFF, Leica SCN) all use `"overview"` for the wide-field slide image (per the DICOM PS3.3 convention).

Additionally, the `AssociatedImage.Kind()` method was renamed to `Type()` (DICOM ImageType convention) in v0.15, but the associated-image type values themselves are unchanged.

## Parity / correctness

IFE has **no Python or external-binary parity oracle**. v0.7's tifffile and Python-opentile oracles can't read IFE; openslide doesn't either. Coverage in v0.8 is layered:

1. **Sample-tile SHA fixtures** — `tests/fixtures/cervix_2x_jpeg.ife.json` (13.7 KB) committed via `TestGenerateFixtures`. `TestSlideParity` walks every level, samples ~10 tile positions per level via the seeded RNG harness, and SHA256-compares against the committed values. Locks in wsireader's own output across regressions.
2. **Synthetic-IFE-writer unit tests** — `formats/ife/synthetic_test.go::synthBuilder` hand-rolls IFE byte buffers for known 1- to 3-layer fake slides with arbitrary recognizable tile bytes (`"NATIVE_LAYER_TILE_0_0"`, etc.). Drives the reader and asserts metadata + tile bytes match what the writer put in. Catches reader bugs without depending on the real fixture.
3. **Per-fixture geometry pinning** — `tests/parity/ife_geometry_test.go` asserts every level's Size + TileSize + Grid + the L0 tile's encoding-magic prefix (`ff d8` for JPEG cervix). No build tag; runs in `make test` whenever `WSIREADER_TESTDIR` is set.

The first cross-tool divergence we hit (wsireader produces byte X, consumer Y observes byte Z) will be debugged from scratch. Acceptable risk for a bleeding-edge format; flagged in `CHANGELOG.md`'s [0.8.0] notes section.

## Deviations from upstream

The IFE v1.0 spec is the only upstream — there's no second implementation to deviate from in the way SVS / NDPI / Philips / OME / BIF deviate from Python opentile. **Two observed file-vs-spec mismatches** captured in `docs/deferred.md` §1a:

| Deviation | Since | Opt-out | Reason |
|---|---|---|---|
| `TILE_TABLE.x_extent` / `y_extent` ignored for level dimensions | v0.8 | not opt-out-able | Spec doc claims these are "image width/height in pixels at top resolution layer." The cervix fixture stores `x_extent=496, y_extent=345`: the **coarsest (scale 1) layer's size in pixels**, not the finest layer's, and not tile counts. Its finest layer is 496 × 346 tiles, and every layer's grid fits 496 × 345 × its scale (e.g. 248 × 173 tiles at scale 128). The scaled-up size is accurate only to ±256 px at the finest layer (345 × 256 = 88,320 rows against 346 tiles, from a 126,940 × 88,416 source scan), so the reader uses the extents only when they're a valid finest-layer pixel size, else `LAYER_EXTENTS.x_tiles × 256`. Whether the spec or the files are what's intended is an open question for Iris |
| <a id="truncated-icc-profile-length-121"></a>Truncated `ICC_PROFILE` length recovered from the profile header (opentile-go#121) | unreleased | not opt-out-able | The spec's `ENTRY_NUMBER` is u32, but Iris encoders before [`c7e3070`](https://github.com/IrisDigitalPathology/Iris-File-Extension/commit/c7e3070) (2026-08-08) stored it with a 16-bit write, so a profile of 64 KiB or more records `size mod 65536` while the whole profile is on disk. Cervix records 6,064 for its 13,113,264-byte `Segue_v1` profile (`0x17B0` vs `0x00C817B0`). Read at the stored length, lcms2 can't link the truncated profile. `readICCProfile` uses the profile's own size field instead, but only when the bytes carry the ICC `acsp` signature, the declared size exceeds the stored one by a non-zero multiple of 65,536, and the declared size fits in the file. Spec-correct files read exactly as before. Iris's fix covers new files only: their reference reader still trusts the stored length, and the public cervix file predates the fix. Cost on cervix: about 12 ms more at open and 13 MB resident |

**Architectural deviation** also captured in §1a: `FormatFactory.SupportsRaw` + `OpenRaw` non-TIFF dispatch path. Backward-compatible via embedded `RawUnsupported` defaults; no caller-visible breakage on the existing five TIFF formats.

## Cross-format Metadata mapping (v0.17)

IFE's METADATA segment carries IFE-spec-canonical attributes. v0.17 surfaces them:

| IFE METADATA source | cross-format Metadata position |
|---|---|
| `micronsPerPixel` (MPP **at scale 1**) ÷ max_scale | `MPP.X`/`MPP.Y` (full-resolution L0); `MPP.Symmetric()` non-zero when X == Y (IFE is always isotropic). Raw header value in `ife.Metadata.MPPFromHeader` |
| `magnification` (a **coefficient**) × max_scale | `Magnification` (full-resolution L0). Raw header coefficient in `ife.Metadata.MagnificationFromHeader` |
| `description` block | `ImageDescription` |
| every spec-defined attribute | `Properties["iris.<key>"]` (24 attributes on the cervix fixture: e.g., `iris.aperio.AppMag`, `iris.tiff.ImageDescription`, etc.) |
| `CodecMajor.CodecMinor.CodecBuild` from FILE_HEADER → `"iris/<ver>"` | `Metadata.Writer` (v0.20). ImageDescription (when present) preserves source-scanner attribution, NOT the IFE writer. |

### Resolution convention — header values are scale-relative (v0.54.1, opentile-go#81)

Iris numbers layers in **reverse** (layer 0 = lowest resolution; see *Layer ordering* above) and the METADATA header stores **scale-relative** quantities, not absolute full-resolution values:

- **`magnification` is a coefficient**, not the objective magnification: `physical_mag(layer) = layer.scale × magnification`. The full-resolution magnification is therefore `magnification × max_scale`.
- **`micronsPerPixel` is the MPP at scale 1** (the coarsest layer). MPP scales as `1/scale`, so the full-resolution MPP is `micronsPerPixel / max_scale`.

`max_scale` is the **finest** layer's `scale` (the largest value in `LAYER_EXTENTS`, = `api[0].Scale` in wsireader's native-first order). The reader derives `Metadata.Magnification` and `Metadata.MPP` from these formulas at Open time; the verbatim header values stay available in `ife.Metadata.MagnificationFromHeader` (the coefficient) and `ife.Metadata.MPPFromHeader` (the lowest-resolution-layer MPP).

These formulas are the exact inverse of what the **Iris-Codec encoder** writes (`Iris-Codec/src/IrisCodecEncoder.cpp`, `READ_OPENSLIDE_METADATA`; `front().downsample == max_scale`):

```cpp
metadata.micronsPerPixel = openslide_MPP_X         * front().downsample;  // = MPP_finest × max_scale
metadata.magnification   = openslide_objective_power / front().downsample; // = objective / max_scale
```

i.e. the encoder stores MPP-multiplied-up-to-the-lowest-res-layer and objective-divided-down-to-a-coefficient, so wsireader divides / multiplies by `max_scale` to recover the full-resolution L0 values. (Field semantics also documented in `Iris-Headers/include/IrisCodecTypes.hpp`.) **Note:** the public reference `425248_JPEG.iris` leaves both header fields `0.0` (unset) — it carries no resolution metadata — so the numeric round-trip is verified against the encoder source, not that file.

**The reader applies the convention only — no per-vendor override.** Earlier drafts (v0.54.0 / first-cut v0.54.1) special-cased `aperio.AppMag` / `aperio.MPP` to "correct" a header that disagreed with the convention. That was removed: the convention *is* the spec, and a header that disagrees with it is a bug in the **file**, not something the reader should paper over.

The local `cervix_2x_jpeg.iris` fixture (codec `2025.2.0`, from Iris's public S3 bucket) shipped exactly such a bug: its header `magnification = 0.625` / `micronsPerPixel = 16.835` were computed for a 4-layer ×1/4/16/64 pyramid (`max_scale = 64` → `0.625 × 64 = 40×`, `16.835 / 64 = 0.263 µm/px`), but the file carries a 9-layer ×1…×256 ladder (`max_scale = 256`), so the convention at its real `max_scale = 256` would give an impossible `160×`. Rather than special-case it in the reader, we **fix the file's header** to be conformant with [`cmd/ifefixheader`](../../cmd/ifefixheader):

```sh
# after downloading cervix_2x_jpeg.iris from the S3 bucket (ships the stale header):
go run ./cmd/ifefixheader -appmag 40 -mpp 0.262968 sample_files/ife/cervix_2x_jpeg.iris
```

This reads `max_scale` from the file's own `LAYER_EXTENTS` and writes `magnification = 40 / 256 = 0.15625`, `micronsPerPixel = 0.262968 × 256 = 67.32`. The convention then recovers `Magnification = 40`, `MPP = 0.262968` with no override, and `MagnificationFromHeader = 0.15625` / `MPPFromHeader = 67.32` hold the conformant raw header.

The cervix fixture's encoder doesn't write `ScannerManufacturer/Model/Serial` METADATA fields, so those cross-format positions remain empty for it. Per Q4 Option B, the format-specific `ife.Metadata.MicronsPerPixel` was retired (the cross-format `MPP.X`/`MPP.Y` fields cover it); `ife.MetadataOf(t)` continues to expose IFE-specific structural fields.

## Tile order in the file

Measured 2026-12-14 by sorting each level's stored tiles (`TileLocations`) by offset (#66).

- **cervix_2x_jpeg.iris** is written row by row, but shuffled within each row on the large levels (it looks like a parallel encoder's completion order). Levels 6 to 8 are exactly row-major.

`Level.TileOrder` reports the order per level; `Level.TilesInFileOrder` lists the stored tiles by offset, for reading a file front to back whatever its order (#66).

## Implementation references

- Our package: `formats/ife/`.
- Public surface: `Factory` (exported via `formats/all`), `MagicBytes` constant, `NullTile` constant, `TileSidePixels` constant. Internal types (`FileHeader`, `TileTable`, `LayerExtent`, `TileEntry`) exported for advanced consumers but the Tiler / Level interfaces are the supported entry points.
- Spec doc: [`sample_files/ife/ife-format-spec-for-opentile-go.md`](../../sample_files/ife/ife-format-spec-for-opentile-go.md) — the project-internal byte-layout reference distilled from upstream (extracted 2026-04-28).
- Design doc: [`docs/superpowers/specs/2026-04-29-wsireader-ife-design.md`](../superpowers/specs/2026-04-29-wsireader-ife-design.md) — eight sealed decisions including the §3 dispatch refactor + §6 layer ordering + §7 parity strategy.
- Plan doc: [`docs/superpowers/plans/2026-04-29-wsireader-v08-ife.md`](../superpowers/plans/2026-04-29-wsireader-v08-ife.md) — 19 tasks across 5 batches.
- Upstream Iris-File-Extension: [github.com/IrisDigitalPathology/Iris-File-Extension](https://github.com/IrisDigitalPathology/Iris-File-Extension) (MIT). Headers in [Iris-Headers](https://github.com/IrisDigitalPathology/Iris-Headers).
- IFE v1.0 spec — bundled in the upstream repo's `docs/`. Spec text is CC BY-ND 4.0; wsireader's reader is a clean-room port of the byte layout, not a derivative of the spec prose.

## Known issues + history

- **TILE_TABLE x_extent / y_extent** (T3 gate, v0.8): the cervix values are the coarsest (scale 1) layer's size in pixels, not the finest layer's (corrected 2026-12-28; first recorded as tile counts, because 496 matches the finest layer's 496 columns at max_scale 256, but its 346 rows don't match 345). Reader ignores them unless they're a valid finest-layer pixel size; `LAYER_EXTENTS` is canonical.
- **Header magnification/MPP are scale-relative** (opentile-go#81): the METADATA `magnification` is a coefficient (`objective = magnification × max_scale`) and `micronsPerPixel` is anchored at the lowest-resolution layer (`MPP_finest = micronsPerPixel / max_scale`) — confirmed against the Iris-Codec **encoder source** (`Iris-Codec/src/IrisCodecEncoder.cpp`), which writes `micronsPerPixel = MPP_finest × max_scale` and `magnification = objective / max_scale`. Evolution of the fix: v0.54.0 mis-framed it as "an encoder stamped a downsampled level's value" and special-cased `aperio.*`; v0.54.1 read the convention but kept the `aperio.*` override for the one non-conformant fixture; the override was then **removed** — the convention is the spec, and the cervix fixture's stale header is corrected at the source with `cmd/ifefixheader` instead. The public `425248` references carry no resolution metadata at all (header `0.0`/unset). See [Resolution convention](#resolution-convention--header-values-are-scale-relative-v0541-81).
- **Self-contained tile bytes** (T8 implementation, v0.8): each tile is a complete JPEG / AVIF / IRIS bytestream. No JPEGTables splice — distinct from SVS / BIF abbreviated-scan pattern. Surfaced during smoke testing when the cervix tile bytes started with full `ff d8 ff e0 ... JFIF` prefixes rather than the SVS-style truncated SOS.

See [`docs/deferred.md`](../deferred.md) §8b (v0.8 retirement audit) for the full mid-task discovery log + per-task gate outcomes.
