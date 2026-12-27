# wsireader

> ⚠️ **Status: pre-1.0, under rapid active development.** The public API is not yet stable and may change between releases — pin a version and check the [CHANGELOG](./CHANGELOG.md) before upgrading.

[![License: PolyForm Noncommercial 1.0.0](https://img.shields.io/badge/License-PolyForm_Noncommercial_1.0.0-orange.svg)](./LICENSE)
[![Go Reference](https://pkg.go.dev/badge/github.com/wsilabs/wsireader.svg)](https://pkg.go.dev/github.com/wsilabs/wsireader)
[![CI](https://github.com/WSILabs/wsireader/actions/workflows/ci.yml/badge.svg)](https://github.com/WSILabs/wsireader/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/wsilabs/wsireader)](https://goreportcard.com/report/github.com/wsilabs/wsireader)
[![Release](https://img.shields.io/github/v/tag/WSILabs/wsireader?label=release&sort=semver)](https://github.com/WSILabs/wsireader/releases)
[![Go 1.23+](https://img.shields.io/github/go-mod/go-version/WSILabs/wsireader)](./go.mod)

> **Formerly opentile-go.** wsireader continues `github.com/wsilabs/opentile-go` from v0.68.0 under a new name; see the [migration guide](./docs/migrations/2026-12-10-opentile-go-to-wsireader.md). Issue references written `opentile-go#N` point to the old project's tracker.

**wsireader reads whole-slide pathology images in Go** — extracting raw compressed tiles *and* decoding pixel regions from **14 WSI formats**, with pure-Go raw-tile reads and a single cgo dependency for codec decode.

It began as a Go port of the Python [opentile](https://github.com/imi-bigpicture/opentile) library — staying byte-identical on the four formats opentile covers (SVS, NDPI, Philips, OME-TIFF) — and is now a **superset**: it adds openslide-style decoded-region reading and nine more formats than upstream.

Runs on Linux, macOS, and **Windows** (x86-64, all codecs) — see [Building on Windows](./docs/windows-dev.md) for the Windows toolchain setup.

**What it does:**

- **Raw tile extraction** — `level.Tile(x, y)` returns the compressed bitstream exactly as stored on disk. Pure Go, no cgo — the zero-copy fast path for tile servers and transcoders.
- **Decoded pixels** — `ReadRegion` (arbitrary regions), `DecodedTile` (single tiles), `StitchedTile` (clean display tiles for rendering, with caller-chosen size), `ReadRegionScaled` (downsampled output), `RenderThumbnail` (whole-slide thumbnail/overview), and `RenderMacro` (synthesized macro at true physical scale) return `*decoder.Image`, via cgo codec decoders (JPEG, JPEG 2000, HTJ2K, WebP, AVIF, JPEG XL).
- **Scaled strips / DZI** — `ScaledStrips`, a libvips-style whole-slide region iterator with **byte-bounded** peak memory, for Deep Zoom / tile-pyramid generation.
- **Fluorescence channels and focal planes** — 8- and 16-bit channels (OME-TIFF, Leica SCN, DICOM, QPTIFF) read as grayscale planes (Gray8, Gray16), OME-TIFF Z-stacks as one plane per (channel, focal plane), with RGB composites (`RenderComposite`) and composite thumbnails; see [Fluorescence channels](#fluorescence-channels).
- **14 formats, auto-detected** — Aperio SVS, Hamamatsu NDPI, Philips TIFF, OME-TIFF, Ventana BIF, Leica SCN, generic tiled TIFF, COG-WSI, [Iris IFE](https://github.com/IrisDigitalPathology/Iris-File-Extension), [SZI](https://github.com/smartinmedia/SZI-Format), multi-file **DICOM WSI**, **bare DZI**, 3DHISTECH **MIRAX** (`.mrxs`), and Akoya (PerkinElmer) **QPTIFF** (`.qptiff`).
- **Associated images & metadata** — label / overview / thumbnail / macro, MPP, magnification, vendor properties, and raw per-level / per-image **TIFF-tag** access.
- **Built for throughput** — mmap-backed reads, pool-friendly zero-alloc `TileInto`, concurrent-safe hot path; decoded-region throughput **3–14× openslide** on the in-repo benchmark ([Performance](#performance)).

```go
import (
    "github.com/wsilabs/wsireader"
    _ "github.com/wsilabs/wsireader/formats/all"
)

t, err := wsireader.OpenFile("slide.svs")
if err != nil { /* ... */ }
defer t.Close()

base, _ := t.Default().Level(0) // the slide's main plane, full resolution
tile, err := base.Tile(0, 0)    // raw compressed JPEG / JP2K / etc. bytes
```

`Tile(x, y)` returns the raw compressed bitstream exactly as stored on disk — pure Go, no cgo, zero-copy. Hand it to any JPEG / JPEG 2000 / etc. decoder downstream, or let wsireader decode for you — see [decoded pixel regions](#reading-pixel-regions-and-scaled-strips) below.

**Decoded pixels (shipped).** For decoded regions instead of raw bytes — `level.ReadRegion`, `level.DecodedTile`, `plane.ReadRegionScaled`, `plane.ScaledStrips`, all returning `*decoder.Image` — also register the codec decoders, the same side-effect-import pattern as `formats/all`:

```go
import (
    "github.com/wsilabs/wsireader"
    _ "github.com/wsilabs/wsireader/formats/all" // register format readers
    _ "github.com/wsilabs/wsireader/decoder/all" // register codec decoders (enables decode)
)
```

See [Reading pixel regions and scaled strips](#reading-pixel-regions-and-scaled-strips) for the API, and [`decoder/`](./decoder/) / [`resample/`](./resample/) for the codec and resampling layers.

## Supported formats

| Format | Extension | Levels | Associated | Compression | Parity bar | Detail |
|---|---|---|---|---|---|---|
| **Aperio SVS** | `.svs` | tiled | label, overview, thumbnail | JPEG, JP2K (passthrough) | byte-parity vs. Python opentile | [docs/formats/svs.md](./docs/formats/svs.md) |
| **Hamamatsu NDPI** | `.ndpi` | tiled (stripped + OneFrame) | overview, synthesized label\*, Map\* | JPEG | byte-parity vs. Python opentile | [docs/formats/ndpi.md](./docs/formats/ndpi.md) |
| **Philips TIFF** | `.tiff` | tiled, with sparse-tile fill | label, overview, thumbnail | JPEG | byte-parity vs. Python opentile | [docs/formats/philipstiff.md](./docs/formats/philipstiff.md) |
| **OME-TIFF** | `.ome.tiff` | tiled (SubIFD) + OneFrame + strips; 8- and 16-bit fluorescence channels and focal planes (Z, gray or RGB) as planes | overview, label, thumbnail | JPEG, LZW, Deflate (uint8; uint16 channels) | byte-parity vs. Python opentile + tifffile; channels pixel-exact vs. tifffile | [docs/formats/ometiff.md](./docs/formats/ometiff.md) |
| **Ventana BIF** | `.bif` | tiled, row-major (`<Frame>`-declared) storage, with overlap metadata\* + ScanWhitePoint blank-tile fill | overview, synthesized label\*, probability\*, thumbnail | JPEG | tifffile (DP 200) + sampled-tile SHAs (both fixtures) | [docs/formats/bif.md](./docs/formats/bif.md) |
| **Iris IFE\*** | `.iris` | tiled (256×256, native-first inversion) with sparse-tile sentinel | label, overview, thumbnail, macro, map, probability + free-form titles + ICC profile + free-form attribute map | JPEG, AVIF (passthrough), Iris-proprietary (passthrough) | sampled-tile SHAs + synthetic-writer + per-fixture geometry pin | [docs/formats/ife.md](./docs/formats/ife.md) |
| **Generic TIFF\*** | `.tiff`, `.tif` | tiled pyramidal (≥1 level, geometric scale chain) | classifier-assigned: label, overview, thumbnail, or `"associated"` fallback | JPEG, JP2K, LZW, Deflate, None, WebP, JPEG XL, AVIF, HTJ2K (all passthrough) | sampled-tile SHAs + per-fixture geometry pin + cross-backing parity | [docs/formats/generictiff.md](./docs/formats/generictiff.md) |
| **Leica SCN\*** | `.scn` | tiled BigTIFF; multi-region "discontinuous scanning"; fluorescence channels as Gray8 planes | classifier-assigned: overview per auxiliary `<image>` | JPEG | sampled-tile SHAs + per-fixture geometry pin + bio-formats CLI parity oracle; channels pixel-exact vs. tifffile | [docs/formats/leicascn.md](./docs/formats/leicascn.md) |
| **Smart Zoom Image (SZI)\*** | `.szi` | ZIP-wrapped Microsoft Deep Zoom pyramid; per-level dim halving; sparse images not supported per spec | label, overview (from `macro.jpg`), thumbnail | JPEG / PNG (all passthrough) | sampled-tile SHAs + per-fixture geometry pin | [docs/formats/szi.md](./docs/formats/szi.md) |
| **DZI (bare Deep Zoom Image)\*** | `.dzi` (or directory) | filesystem Deep Zoom pyramid; `Overlap=0` only; `OpenFile` only — the `.dzi` manifest or a directory containing exactly one | none | JPEG / PNG (all passthrough) | sampled-tile SHAs + per-fixture geometry pin | [docs/formats/dzi.md](./docs/formats/dzi.md) |
| **COG-WSI\*** | `.tiff` | strict GDAL Cloud Optimized GeoTIFF + WSI private tags (65080-87) + COG_WSI_VERSION ghost-area marker | label, overview (from `macro` or `overview` WSIImageType), thumbnail | source-format preserving (JPEG, JP2K, LZW, …) | per-fixture geometry pin + cross-fixture parity vs source format + ErrNotConformantCOGWSI spec validation | [docs/formats/cogwsi.md](./docs/formats/cogwsi.md) |
| **DICOM WSI\*** | `.dcm` (or directory) | multi-file directory series (TILED_FULL + TILED_SPARSE); first multi-file format; `OpenFile` only — accepts a directory or any one `.dcm`; fluorescence series as one Gray8/Gray16 plane per optical path | label, overview, thumbnail (from `ImageType` LABEL/OVERVIEW/THUMBNAIL) | JPEG Baseline, JPEG 2000, HTJ2K, JPEG XL + uncompressed (pure-Go `WSILabs/dicom` parser; no new cgo) | sampled-tile SHAs + per-fixture geometry pin; verified on Leica GT450 / 3DHISTECH / Grundium | [docs/formats/dicom.md](./docs/formats/dicom.md) |
| **3DHISTECH MIRAX\*** | `.mrxs` | overlapping camera images stitched from measured camera positions (like BIF); brightfield only; `OpenFile` only — the `.mrxs` file, with its sibling data folder | label, overview, thumbnail | JPEG / PNG (all passthrough) | level 0 bit-exact vs. OpenSlide; every level registered vs. OpenSlide (≤0.6 px) and its neighbor | [docs/formats/mrxs.md](./docs/formats/mrxs.md) |
| **Akoya / PerkinElmer QPTIFF\*** | `.qptiff` | tiled, plus a strip-stored coarsest level that wsireader assembles; brightfield RGB, or multiplex fluorescence bands as one Gray8 plane each | thumbnail, overview, label | JPEG, LZW, uncompressed (tiled levels passthrough) | every tile of every band and level pixel-exact vs. tifffile; fluorescence bands vs. Bio-Formats' OME-TIFF conversion | [docs/formats/qptiff.md](./docs/formats/qptiff.md) |

\* Marks Go-side extensions beyond upstream Python opentile; see [Deviations](#deviations-from-upstream-python-opentile) below.

**Detection** is automatic. `wsireader.OpenFile` first offers the path to the formats read from a path (DICOM, bare DZI, MIRAX), then asks each format registered for bytes whether it claims the file, in registration order, and opens the first that does. The generic-TIFF reader is a fallback: it is asked only when no other format claims the file. `wsireader.Open`, given an `io.ReaderAt`, skips the path formats. A file nobody claims fails with `wsireader.ErrUnknownFormat`. Format packages register at import time via `_ "github.com/wsilabs/wsireader/formats/all"`, and `wsireader.Formats()` lists what a build can open, in that order, marking the path-only formats and the fallback.

**Format coverage**: wsireader ports the four TIFF formats Python opentile 0.20.0 supports for tile extraction. 3DHistech TIFF (the fifth upstream format) is parked at [#2](https://github.com/WSILabs/wsireader/issues/2). Ventana BIF — the first beyond upstream's coverage — landed in v0.7. Iris IFE — the first non-TIFF format — landed in v0.8. Generic TIFF — a catch-all reader for tiled pyramidal TIFFs without vendor metadata — landed in v0.10. Leica SCN — the legacy SCN400/SCN400F format, including the first multi-channel fluorescence support — landed in v0.11. Smart Zoom Image (SZI) — a ZIP-wrapped Microsoft Deep Zoom pyramid backed by a shared `internal/dzi/` core — landed in v0.16. DICOM WSI — the first multi-file format, reading VL Whole Slide Microscopy Image series via `OpenFile` on a directory or any `.dcm` — landed in v0.32. Bare DZI — the filesystem sibling of SZI, reading a `.dzi` manifest + `_files/` tile tree via `OpenFile`, reusing `internal/dzi` — landed in v0.52. 3DHISTECH MIRAX — a `.mrxs` file plus a folder of index and data files, stitched from camera positions — landed in v0.72. Akoya (PerkinElmer) QPTIFF — Vectra whole-slide scans, brightfield or multiplex fluorescence, in a TIFF whose directories describe themselves in XML — landed in v0.90. Sakura SVSlide is parked at [#3](https://github.com/WSILabs/wsireader/issues/3).

## Prerequisites

- **Go 1.23+** (uses `iter.Seq2`).
- **libjpeg-turbo 2.1+** — JPEG decode + tile-domain ops (NDPI edge-tile fill, Philips sparse-tile fill, OME OneFrame). macOS: `brew install jpeg-turbo`; Debian / Ubuntu: `apt-get install libturbojpeg0-dev`.
- **Optional codec libraries**, each disableable with a `no<codec>` build tag if you don't have it: OpenJPEG / JPEG 2000 (`nojp2k`), libjxl 0.11 or later (`nojxl`; an older libjxl, such as Ubuntu 24.04's 0.7, fails to compile with a message saying so; rebuilding a JPEG from JPEG XL needs 0.13), libwebp (`nowebp`), libavif (`noavif`), openjph / HTJ2K (`nohtj2k`). libjpeg-turbo is the only codec linked under every cgo build.
- **lcms2 (optional)** — ICC → sRGB color management (`wsireader.WithSRGB`, `Slide.ToSRGB`), linked through `decoder/all`; disable with `nolcms2`. macOS: `brew install little-cms2`; Debian / Ubuntu: `apt-get install liblcms2-dev`. `wsireader.ColorManagementAvailable()` reports whether a build has it. The slide's profile describes the pyramid (tiles, regions, `RenderThumbnail`, the tissue of `RenderMacro`); associated images use only a profile of their own (DICOM instances), via `Slide.DecodeAssociated` / `Slide.AssociatedColor`, and are otherwise left unconverted (opentile-go#147).
- **`pkg-config`** to resolve the above at build time.

wsireader uses **cgo for codec decode** — `internal/jpegturbo/` wraps libjpeg-turbo (incl. its `tjTransform` lossless DCT-domain crops); the `decoder/*` packages link the other codec libraries above. **Raw-tile reads (`level.Tile`) are pure Go for most formats**, but a few build their tiles with a lossless libjpeg-turbo crop and so need cgo even for raw bytes: NDPI stripped and one-frame levels, the NDPI label, Philips sparse (blank) tiles, and OME-TIFF one-frame levels. Building without cgo (`-tags nocgo` or `CGO_ENABLED=0`) is supported. Every other raw-tile read and all metadata work. Those crop paths and every decode path (decoded tiles, regions, thumbnails, and JPEG / JPEG 2000 / other codec associated images; pure-Go PNG, LZW and uncompressed ones still decode) return an error matching `wsireader.ErrCGORequired`, the same value as `decoder.ErrCodecUnavailable`:

```go
if errors.Is(err, wsireader.ErrCGORequired) {
    // this build lacks the codec; fall back or report
}
```

## Install

```sh
go get github.com/wsilabs/wsireader
```

Pin to v0.5.1 or later (v0.5.0 shipped with a wrong module path; see [CHANGELOG](./CHANGELOG.md)).

## Python bindings

A numpy-first Python binding lives in [`python/`](./python/) (`import wsireader`) —
a ctypes wrapper over a cgo `c-shared` build of this library:

```python
from wsireader import Slide

with Slide("slide.svs") as s:
    region = s.default.levels[0].read_region(0, 0, 1024, 1024)  # numpy (H, W, 3) uint8
    raw    = s.default.levels[0].tile(0, 0)                      # bytes (compressed)
    label  = s.associated_images["label"]               # numpy
```

See [`python/README.md`](./python/README.md) for the API reference and build
instructions. (Self-contained wheels are in progress; for now build from source.)

## API

### Opening a slide

```go
t, err := wsireader.OpenFile("slide.tiff")
if errors.Is(err, wsireader.ErrUnsupportedFormat) {
    // Not a slide this build reads: ErrUnknownFormat when no format claims
    // the file, otherwise a format that recognized it and refused it.
} else if err != nil { /* an I/O error */ }
defer t.Close()

fmt.Println("format:", t.Format())                 // "svs", "ndpi", "philips-tiff", "ome-tiff", "bif", "ife", "generic-tiff", "leica-scn", "szi", "cog-wsi", "dicom", "dzi", "mrxs", "qptiff"
fmt.Println("levels:", len(t.Default().Levels))
```

Pass options to override defaults:

```go
t, err := wsireader.OpenFile("slide.ndpi",
    wsireader.WithTileSize(1024, 1024),                     // virtual tile size for OneFrame levels
    wsireader.WithNDPISynthesizedLabel(false),              // disable the v0.2 NDPI label synthesis
)
```

For an `io.ReaderAt` source (S3, in-memory, etc.) instead of a filename:

```go
t, err := wsireader.Open(reader, size, opts...)
```

### Slide, pyramid, plane, level

A slide holds one or more **pyramids** (an imaged area; OME-TIFF can
carry several). A pyramid holds one or more **planes**, one per (channel,
focal plane) pair, all with the same **levels**. Brightfield slides have
one plane per pyramid, and fluorescence slides one per channel (see
[Fluorescence channels](#fluorescence-channels)); `t.Default()` is the
shortcut to pyramid 0, channel 0, nominal focal plane:

```go
p := t.Default()        // *wsireader.Plane
lvl, _ := p.Level(2)    // *wsireader.Level
fmt.Println(p.Format()) // decoder.RGB8: the plane's native pixels
```

### Reading tiles

```go
base, _ := t.Default().Level(0)

// Per-tile metadata.
fmt.Printf("base: %v tiles of %v pixels, compression %s, mpp %v\n",
    base.Grid, base.TileSize, base.Compression, base.MPP)

// Get one tile's raw compressed bytes.
tile, err := base.Tile(0, 0)
```

Stream a tile via `io.ReadCloser`:

```go
rc, err := base.TileReader(0, 0)
defer rc.Close()
io.Copy(dst, rc)
```

Iterate every tile in row-major order:

```go
for pos, res := range base.Tiles(ctx) {
    if res.Err != nil { /* ... */ }
    process(pos.X, pos.Y, res.Bytes)
}
```

### Multi-image files

OME-TIFF can carry multiple main pyramids in a single file. `s.Pyramids()` returns them all; `s.Default()` is the first pyramid's main plane, for callers that don't need to distinguish.

```go
for _, pyr := range t.Pyramids() {
    p, _ := pyr.Plane(0, pyr.NominalFocalPlane)
    l0, _ := p.Level(0)
    fmt.Printf("Pyramid %d (%q): %d levels, %v µm/px\n",
        pyr.Index, pyr.Name, pyr.LevelCount(), l0.MPP)
    tile, _ := l0.Tile(0, 0)
    _ = tile
}
```

For SVS, NDPI, and Philips, `Pyramids()` always returns a one-element slice.

### Reading pixel regions and scaled strips

The `Tile*` methods above return one tile's *compressed* bytes. For
*decoded* pixels — arbitrary regions, downsampled output, or whole-slide
streaming (DZI conversion, tile servers, region extract) — use the
region/strip API. All of these return `*decoder.Image` (`Width`,
`Height`, `Stride`, `Format`, `Pix []byte`).

```go
// A decoded pixel region at a given level (level coords).
base, _ := t.Default().Level(0)
img, err := base.ReadRegion(wsireader.Region{
    Origin: wsireader.Point{X: x, Y: y},
    Size:   wsireader.Size{W: w, H: h},
})

// An L0 region scaled to an explicit output size. IDCT-time downscale
// + resample under the hood.
p := t.Default()
region, err := p.ReadRegionScaled(
    wsireader.Region{Size: p.Levels[0].Size}, // full L0 extent
    wsireader.Size{W: 1024, H: 1024},
)

// A whole-slide thumbnail/overview, rendered from the pyramid (a thin,
// aspect-preserving convenience over ReadRegionScaled). A zero axis is
// unconstrained, so one Size expresses fit-box / fit-width / fit-height:
thumb, err := t.RenderThumbnail(wsireader.Size{W: 256, H: 256}) // fit inside 256×256
_, _ = t.RenderThumbnail(wsireader.Size{W: 512})                // fit-width:  width 512, height from aspect
_, _ = t.RenderThumbnail(wsireader.Size{H: 512})                // fit-height: height 512, width from aspect
```

`RenderThumbnail` always renders from the image pyramid (for BIF it is
correctly stitched) and never upscales past L0. It is **not** the
embedded thumbnail/overview — for the scanner's own associated images,
use `s.AssociatedImages()`.

```go
// A synthesized macro: the tissue composited at its TRUE physical size
// (via MPP, or 10/objective-mag) and centered on a slide-shaped canvas —
// a macro-style orientation image for slides that don't embed one.
macro, err := s.RenderMacro(wsireader.Size{W: 600}) // 600×300 slide canvas
```

For whole-slide scaled output that is too large to hold in memory at
once — DZI/deep-zoom builders, libvips-style pipelines — iterate it in
horizontal **strips**. `ScaledStrips` runs parallel decode workers + a
bounded internal cache + lookahead prefetch; you pull one strip at a
time:

```go
p := t.Default()
l0 := p.Levels[0]
it := p.ScaledStrips(
    wsireader.Region{Size: l0.Size},          // L0 region (here: whole slide)
    l0.Size,                                 // output size (here: native res)
    256,                                     // strip height in output rows
    // opts: WithStripWorkers, WithStripLookahead, WithStripKernel,
    // WithStripIDCTScale, WithStripContext
)
defer it.Close() // mandatory — reaps the worker goroutines

for {
    strip, err := it.Next()
    if err == io.EOF {
        break
    }
    if err != nil { /* ... */ }
    consume(strip) // strip is one *decoder.Image band, outSize.W wide
}
```

Peak memory for the strip path is **bounded and independent of slide
width** — see [Performance → Memory](#performance) below for the budget
knob and tuning.

### Display tiles for rendering (`StitchedTile`)

For a tile-server / GPU viewer, render display tiles with `StitchedTile` over
`StitchedGrid()` instead of `DecodedTile` over `Grid`. `StitchedTile` returns
clean, **non-overlapping** display tiles — a true partition of the level's
`Size` — composited from the stitched image with a per-source-tile
decode-once cache. For the non-overlapping formats it is exactly `DecodedTile`,
so a viewer treats every format uniformly.

```go
l, _ := t.Default().Level(0)
grid := l.StitchedGrid() // == ceil(Size/TileSize)
dst := decoder.NewImage(l.TileSize.W, l.TileSize.H)
for ty := 0; ty < grid.H; ty++ {
    for tx := 0; tx < grid.W; tx++ {
        _ = l.StitchedTileInto(tx, ty, dst) // dst reused; white-filled per call
        upload(dst)
    }
}
```

**Overlapping levels (the `opentile-go#71` contract).** For stitched BIF the raw tiles
overlap, so `Level.Grid` does **not** tile `Size` and `Level.Overlapping ==
true`. Gate any verbatim per-tile copy (faithful transcode) on `!Overlapping`,
and route pixel reassembly through `StitchedTile` / `ReadRegion`. `Overlapping`
is also `true` for MIRAX levels and every level of a multi-region Leica SCN
(#152), whose `Grid` indexes the stored tiles (`OverlapStitched`), and for
bare DZI and SZI levels whose tiles carry an overlap border
(`OverlapBordered`).

**Scanned regions (#145).** `Pyramid.Regions` lists the areas the scanner
imaged, as rectangles in level-0 pixels. Every pyramid has at least one: a
slide scanned as one area, or a format that records no regions, has one
covering level 0. A multi-region Leica SCN reports its main scans, and a BIF
its scanned areas of interest; the rest of level 0 was never imaged, and
region reads return background there. At another level, scale each axis by
that level's `Size` over level 0's (`Downsample` is the width's ratio only)
and the edges land within about a pixel.

**Caller-chosen display tile size (non-square tiles).** On overlapping levels
the display tile size is `dst`'s own dimensions, so a viewer can render
uniform/square tiles even though legacy BIF stores **non-square 1024×1360**
tiles. Pair a square `dst` with `StitchedGridFor(tile)`:

```go
disp := wsireader.Size{W: 512, H: 512}   // square, independent of stored TileSize
grid := l.StitchedGridFor(disp)         // == ceil(Size/512)
dst := decoder.NewImage(disp.W, disp.H)
_ = l.StitchedTileInto(tx, ty, dst)     // 512×512 display tile == ReadRegion of that rect
```

### Fluorescence channels

An OME-TIFF whose 8- or 16-bit channels are stored as separate grayscale
images (LuCa-7color, 8-bit; XT375, 16-bit) opens as one pyramid with one
plane per channel, as do fluorescence Leica SCN, DICOM and QPTIFF slides. An
OME-TIFF Z-stack has one plane per (channel, focal plane); see
[Focal planes](#focal-planes).

```go
s, err := wsireader.OpenFile("LuCa-7color_Scan1.ome.tiff")
if err != nil { /* ... */ }
defer s.Close()

pyr, _ := s.Pyramid(0)
for c, ch := range pyr.Channels {
    fmt.Println(c, ch.Name, ch.Color) // 0 DAPI &{0 0 255}, 1 FITC &{0 255 0}, …
}
```

A channel is a plane, and reads of it return its native format: Gray8 (one
byte per pixel) for an 8-bit channel, Gray16 (one little-endian `uint16`
per pixel, in the file's units) for a 16-bit one. Gray8 widens to RGB8 or
RGBA8 on request and Gray16 to RGB16, but RGB never narrows to gray, and 16
bits never narrow to 8: the composite below is the way to 8-bit display
pixels. Scaled reads resample 16-bit samples, computed wide and clamped to
65,535. Pixels outside the image read 0 (no signal), and `WithSRGB` does
nothing on a channel.

```go
z := pyr.NominalFocalPlane
fitc, _ := pyr.Plane(1, z)
lvl, _ := fitc.Level(0)
r := wsireader.Region{
    Origin: wsireader.Point{X: 10000, Y: 12000},
    Size:   wsireader.Size{W: 512, H: 512},
}
gray, _ := lvl.ReadRegion(r)                                    // decoder.Gray8
rgb, _ := lvl.ReadRegion(r, wsireader.WithFormat(decoder.RGB8)) // gray replicated
```

To see the channels together, render a **composite**. Each visible channel
maps linearly through its display window (`Start` to `End`) onto its color,
and the colors combine per pixel: `CombineAdd` adds them (saturating at
255, as OMERO does) and `CombineMax` takes the largest. The exact math is
in the `RenderComposite` doc comment. Windows are in stored units: 0–255
for an 8-bit channel, 0–65,535 for a 16-bit one. `DisplayDefaults` gives
the file's colors (or a fixed palette) and windows from the data, the 0.1st
to 99.9th percentile of each channel's coarsest level. Its data range
(`Min`, `Max`, the bounds of a window slider) is 0–255 for an 8-bit
channel, and the coarsest level's actual minimum and maximum for a 16-bit
one, whose signal rarely spans the type. For a constant channel `End =
Start + 1` can sit one above `Max`, so a slider should allow for it.

```go
d, _ := pyr.DisplayDefaults(z)
whole := wsireader.Region{Size: pyr.Size()} // level-0 coordinates
out := wsireader.Size{W: 1024, H: 1418}
comp, _ := pyr.RenderComposite(z, whole, out, d, wsireader.CombineAdd) // RGB8

// A custom display: change the defaults, or build the entries yourself.
d[1].Start, d[1].End = 5, 60               // FITC's display window
d[3].Visible = false                       // hide Texas Red
d[4].Color = wsireader.RGB{R: 255, B: 255} // show CY5 in magenta
comp, _ = pyr.RenderComposite(z, whole, out, d, wsireader.CombineMax)
```

**Thumbnails** of a fluorescence slide are the default composite (RGB8,
8- or 16-bit channels alike), so a gallery needs no special case. It
combines as `pyr.ThumbnailCombine()` says: `CombineAdd` for up to 7
channels, `CombineMax` for more, since adding many channels saturates (a
22-channel panel added is almost all white). One channel alone is a plane
thumbnail:

```go
thumb, _ := s.RenderThumbnail(wsireader.Size{W: 512, H: 512})          // RGB8 composite
dapi, _ := s.Default().RenderThumbnail(wsireader.Size{W: 512, H: 512}) // Gray8, channel 0 (Gray16 if 16-bit)
```

The C API (2.1: `wr_display_defaults`, `wr_render_composite`) and the
Python binding (`Pyramid.display_defaults`, `Pyramid.render_composite`)
expose the same calls, and return 16-bit channel pixels as little-endian
16-bit samples (`uint16` arrays in Python).

#### Focal planes

An OME-TIFF stored as one image per (channel, focal plane) opens with a
plane for each pair (#42 step 5; the sample is retina_large, a confocal
stack of 2 channels × 64 planes 0.2 µm apart). `FocalPlanes[z]` gives each
plane's offset in µm from the nominal plane. OME marks no plane in focus,
so the nominal plane is the middle one: `s.Default()`, the thumbnail and
`DisplayDefaults(pyr.NominalFocalPlane)` start there. A composite combines
the channels of one focal plane. A positive offset is farther from the
glass, toward the coverslip. DICOM states that direction; OME gives Z none,
so for OME-TIFF a higher Z index is assumed to be farther from the glass, as
Bio-Formats does when it converts between DICOM and OME
([details](./docs/formats/ometiff.md#focal-planes), #104).

A brightfield OME-TIFF Z-stack, one RGB image per focal plane, opens the
same way with one RGB plane per focal plane (#122; the sample is
Bio-Formats' OME-TIFF of the DICOM Z-stack below). `PhysicalSizeZ` gives
the spacing. Bio-Formats writes none when it converts DICOM: an OME-TIFF
Z-stack without one opens with `Pyramid.FocalPlaneSpacingUnknown` set and
every offset 0, so tell its planes apart by `Z` (#125).

A DICOM Z-stack (#85; the sample is a 3DHISTECH brightfield scan of 5
planes 1 µm apart) is read the same way, with the middle plane nominal and
offsets growing toward the coverslip. 3DHISTECH also stores an
extended-depth-of-field (EDF) image of each level, combined from the
planes: it opens as pyramid 0, what `s.Default()` shows, with
`ExtendedDepthOfField` set, and the Z-stack as pyramid 1. How the EDF image
was made is in `EDFFocalPlanes` and `EDFFocalPlaneSpacingMicrons` (#96;
DICOM Number of / Distance Between Focal Planes; 0 when not recorded).

```go
edf, _ := s.Pyramid(0) // edf.ExtendedDepthOfField == true
// edf.EDFFocalPlanes == 5, edf.EDFFocalPlaneSpacingMicrons == 1: combined, not stored
stack, _ := s.Pyramid(1)
for z, fp := range stack.FocalPlanes {
    plane, _ := stack.Plane(0, z) // RGB8, like the EDF image
    fmt.Printf("z=%d %+.0f µm, %d levels\n", z, fp.OffsetMicrons, len(plane.Levels)) // z=0 -2 µm …
}
```

```go
pyr, _ := s.Pyramid(0)
for z, fp := range pyr.FocalPlanes {
    fmt.Printf("z=%d %+.1f µm\n", z, fp.OffsetMicrons) // z=0 -6.2 µm … z=63 +6.4 µm
}
for z := range pyr.FocalPlanes { // focus through the stack
    green, _ := pyr.Plane(1, z)
    img, _ := green.ReadRegionScaled(whole, wsireader.Size{W: 512, H: 392}) // Gray8
    _ = img
}
d, _ := pyr.DisplayDefaults(40) // windows from focal plane 40
comp, _ := pyr.RenderComposite(40, whole, out, d, wsireader.CombineAdd)
```

### Associated images

`s.AssociatedImages()` returns label / overview / thumbnail / map images where the format provides them:

```go
for _, a := range t.AssociatedImages() {
    // Raw: compressed bytes as stored on disk.
    b, err := a.Bytes()
    if err != nil { continue }
    fmt.Printf("%s: %v, %s, %d bytes\n", a.Type(), a.Size(), a.Compression(), len(b))

    // Decoded: faithful RGB(A) pixels (needs `_ "…/decoder/all"`).
    img, err := a.Decode(decoder.DecodeOptions{}) // or {Format: decoder.RGBA8}
    // img is *decoder.Image{Width, Height, Stride, Format, Pix}
}
```

- `a.Bytes()` returns the compressed bytes in whatever codec the source carries (JPEG, LZW, …). For multi-strip **LZW** labels this is a re-encoded stream — use `Decode` if you need pixels.
- `a.Decode(opts)` returns faithfully-decoded pixels for **any** codec (JPEG / JP2K / HTJ2K / WebP / AVIF / JPEG XL / LZW incl. Predictor=2 / Deflate / uncompressed), owning all codec / strip / predictor handling. Returns `decoder.ErrCodecUnavailable` when the codec isn't compiled in (e.g. JP2K under `nojp2k`).
- `a.Type()` returns an `AssociatedType` — `"label"`, `"overview"`, `"thumbnail"`, `"macro"` (IFE), `"map"` (NDPI/IFE), `"probability"` (BIF/IFE), or `"associated"`. Use typed constants `wsireader.AssociatedLabel`, `AssociatedOverview`, `AssociatedThumbnail`, `AssociatedMap`, `AssociatedProbability`, `AssociatedMacro`, `AssociatedGeneric` rather than string literals.
- `a.Encoding()` returns the **on-disk encoded strips + TIFF tags** so a consumer can re-emit the associated image into a fresh standalone single-IFD TIFF with **no re-encode** — byte-identical strip bytes plus the `Compression` / `Predictor` / `JPEGTables` / `RowsPerStrip` / `Samples` / `Photometric` tags needed to write a conforming IFD. `ok=false` for associated images with no faithful single-IFD strip form — self-contained JPEGs (use `Bytes()`), DICOM frames, planar (PlanarConfiguration 2) OME and generic-TIFF pages, tiled, and synthesized labels.

### Display rotation

`Metadata.SlideRotation` is the turn, in degrees clockwise, that shows the
slide landscape with its label on the left, as Aperio stores it.
`Metadata.LabelRotation` is the turn that makes the label's text upright.
Each carries its `Source`:
- `RotationSourceFile` when it's what the slide's file records;
- `RotationSourceConvention` when it's the format's usual layout, which can
  be wrong for a given slide;
- `RotationSourceNone` (and 0) when nothing is known (the format says
  nothing, or there's no label).

They're advisory (#37): wsireader never turns pixels, sizes or coordinates.

- **MIRAX:** the slide is stored portrait.
  - **Slide:** its `VIMSLIDE_SLIDE_ROTATION` when present, else 90 by
    convention. 360 is 0, so Mirax2.2-4, which records 360, stays portrait.
  - **Label:** 180 by convention. That's right for 4 of the 5 sample labels,
    so a text-orientation detector knows better.
- **Other formats:** 0, `RotationSourceNone`.

```go
md := s.Metadata()
if md.SlideRotation.Source != wsireader.RotationSourceNone {
    view.Rotate(md.SlideRotation.Degrees) // 90 for a MIRAX slide without the key
}
```

### Format-specific metadata

Cross-format fields (manufacturer, scanner serial, acquisition datetime, magnification) are surfaced via `t.Metadata()`. Format-specific fields are accessible by type-asserting through a per-format helper:

```go
import (
    svs "github.com/wsilabs/wsireader/formats/svs"
    ndpi "github.com/wsilabs/wsireader/formats/ndpi"
    philips "github.com/wsilabs/wsireader/formats/philips"
    ome "github.com/wsilabs/wsireader/formats/ome"
)

if md, ok := svs.MetadataOf(t); ok {
    fmt.Println("MPP (SVS):", md.MPP, "µm/px")
}
if md, ok := ndpi.MetadataOf(t); ok {
    fmt.Println("source lens (NDPI):", md.SourceLens, "x")
}
if md, ok := philips.MetadataOf(t); ok {
    fmt.Println("PixelSpacing (Philips):", md.PixelSpacing, "mm")
}
if md, ok := ome.MetadataOf(t); ok {
    fmt.Println("OME images:", len(md.Images))
}
```

`MetadataOf` walks any number of wrapper Tilers (e.g., `*fileCloser` from `OpenFile`) before asserting on the concrete type, so the helper works regardless of how the Tiler was obtained.

### Raw TIFF tags

For TIFF-based formats, raw tags — including vendor/private tags not surfaced
as typed `Metadata` fields — are available per IFD, anchored to the level or
associated image you already hold:

```go
base, _ := slide.Default().Level(0)
tags, ok := base.TIFFTags()                  // level-0 IFD tags
if ok {
    if tag, ok := tags.Tag(65420); ok {      // a vendor/private tag by number
        s, _ := tag.ASCII()
        _ = s
    }
}
a.TIFFTags()                                  // an associated image's tags
slide.TIFFDirectories()                       // every IFD incl. orphans (Map/hidden)
```

`TIFFTag` carries `Number`, best-effort `Name`, `Type`, `Count`, verbatim
`Raw` bytes, and typed getters (`ASCII`/`Uints`/`Rationals`). Non-TIFF
formats (IFE, SZI) return `ok=false`. Pixel-pointer tags
(`StripOffsets`/`TileOffsets`/…) are excluded. Implemented for all
TIFF-based formats (SVS, NDPI, Philips, OME-TIFF, BIF, generic-TIFF,
Leica-SCN, COG-WSI).

### Validating a slide

`wsireader.ValidateFile` checks whether a WSI file is structurally well-formed
without decoding any pixels:

```go
rep, err := wsireader.ValidateFile("slide.svs")
if err != nil { /* unreadable input */ }
if !rep.OK() {
    for _, f := range rep.Findings {
        fmt.Printf("%s [%s] %s (x%d)\n", f.Severity, f.Code, f.Message, f.Count)
    }
}
```

"OK" means well-formed per wsireader's reader — **not** that pixels are correct
or the file is fully spec-conformant. See [`docs/validate.md`](./docs/validate.md)
for the full check catalog, the four fences, and entry-point details.

### Concurrency

`Level.Tile`, `Level.TileInto`, `Level.TileAt`, and `Level.TileReader` are safe to call concurrently from multiple goroutines. SVS / Philips / OME tiled / BIF / IFE have no internal locks on the tile hot path. NDPI's stripped reader takes a per-page mutex on its assembled-frame cache; concurrent reads of *different* pages run in parallel, concurrent reads of the *same* page serialize. OME OneFrame is similar.

All internal caches (parsed IFDs, per-tile offset / length tables, metadata) are populated at `Open()` time and then immutable — no locks on the tile hot path. Format packages with shared lazy caches use `sync.Once` and produce byte-deterministic output regardless of which goroutine populates them first.

`Close()` must not race with in-flight tile reads — drain before closing. Under the v0.9 default mmap backing, this is non-negotiable: closing unmaps the file, and subsequent reads through the mapping raise SIGBUS.

### Performance

wsireader's tile reads are designed for high-RPS HTTP serving and per-frame desktop viewers. See [`docs/perf.md`](./docs/perf.md) for the full guide. Quick summary:

- **`OpenFile` is mmap-backed by default** since v0.9. Tile reads become userspace memcpy; no `pread(2)` syscall per call. Opt out via `wsireader.WithBacking(wsireader.BackingPread)`.
- **Use `Level.TileInto(x, y, dst) (int, error)`** with a `sync.Pool` of `[]byte` buffers sized to `Level.TileMaxSize()` for zero-allocation tile reads. Cervix serial: 152 ns/op, 0 allocs (vs v0.8's 22µs).
- **`level.Warm() error`** pre-warms the page cache for predictable warm-cache latency.
- **Bandwidth deduplication (v0.13):** `Level.TilePrefix()` returns the constant JPEG prefix; `Level.TileBodyInto(x, y, dst)` returns on-disk bytes without the prefix. Client-server consumers can send the prefix once per session and body bytes per tile. `wsireader.SpliceJPEGTile(prefix, body)` reconstitutes a complete JPEG on the client side. Savings are fixture-author-dependent — see [`docs/perf.md`](./docs/perf.md) for details.
- **Reversible JPEG XL archives (#156):**
  - **Recompress:** `wsireader.ReferencedJPEGTables(prefix, body)` keeps only the tables a tile uses. Splice that into the tile before recompressing it with JPEG reconstruction data; libjxl can't keep that data for Philips or ImageScope tiles spliced with all their tables.
  - **Restore:** `jpegxl.ReconstructJPEG(jxl, width, height)` rebuilds the JPEG; the size is the stored tile's, known apart from the JPEG XL file, and bounds what libjxl allocates. `wsireader.UnspliceJPEGTile(prefix, jpeg)` then takes the tables back out, giving the stored tile.
  - **Versions:** `ReconstructJPEG` needs libjxl 0.13 or later. libjxl 0.11 and 0.12 rebuild some JPEGs wrongly with no error (a 4:4:4 JPEG that libjxl 0.13 recompressed with its defaults, which leave adaptive LF smoothing on), so with an older libjxl it returns an error wrapping `decoder.ErrCodecUnavailable` instead (#166). Decoding to pixels works from 0.11. The release libraries and wheels link 0.13. Recompressing with smoothing off (`JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS` = 0, or `cjxl --jpeg_reconstruction_lfs=0`) keeps a file rebuildable by other readers on an older libjxl.
  - **Digest:** record one with `jpegxl.AddJPEGDigest`. `ReconstructJPEG` checks it and fails rather than return a JPEG other than the one it names. It guards against accidental damage, not tampering.
  - **Elsewhere:** the C API (2.8) and Python have the same calls.

### Memory (ScaledStrips / DZI path)

The `ScaledStrips` decode path keeps a bounded internal cache of decoded
source tiles. Since **v0.30** that cache is **byte-bounded**, so peak
memory is flat regardless of slide width — a 19-gigapixel NDPI slide and
a 2-gigapixel one peak at roughly the same level.

- **`wsireader.WithMemoryBudget(bytes)`** — per-`Slide` budget for the
  read-path cache. Default **1 GiB**. Also settable without recompiling
  via the **`WSIREADER_READ_MEMORY_BUDGET`** env var (bytes); the option
  wins over the env var, which wins over the default.
- **Set `GOMEMLIMIT`** for the tightest peak. The budget bounds the
  *live* working set; Go's GC headroom (`GOGC=100`) lets the heap grow
  ~2× live before collecting. A `GOMEMLIMIT` (e.g. `2GiB`) clamps that
  headroom — and when set, wsireader's default budget auto-shrinks to
  ≤ half of it. wsireader never *sets* `GOMEMLIMIT` itself.
- **Keep the DZI tile size at 256** (the default) for the lowest peak.
  Larger tiles (512/1024) need a proportionally larger full-width output
  strip buffer, which the cache budget does not cover.

Measured peak RSS on the widest test slide (Hamamatsu, 188k×101k px),
worst case (no consumer backpressure):

| Config | peak RSS |
|---|---|
| 256 tile + `GOMEMLIMIT=2GiB` (recommended) | ~2.1 GB |
| 256 tile, no env | ~3.3 GB |
| 1024 tile, no env (heaviest) | ~5.8 GB |

Even on a hypothetical maximum-size 2″×1″ 40× slide the recommended
config stays ~2.3 GB; the absolute ceiling across all configs is ~7 GB.
The peak is a fixed ceiling, not the unbounded climb of pre-v0.30. See
[`docs/perf.md`](./docs/perf.md) for the full breakdown.

### Benchmarks & comparison

The repo carries a standing cross-format benchmark suite (`bench/`):

- **`go test ./bench/ -bench BenchmarkRead`** — per-format throughput for
  `Tile` (compressed), `DecodedTile`, and `ReadRegion`, single and
  parallel, reporting `Mpix/s` + `allocs/op`. The profiling / A/B
  instrument (`benchstat`-friendly).
- **`make bench-all`** — a local per-format throughput regression gate.
- **`make bench-compare`** — an on-demand competitive report against
  [openslide](https://openslide.org/) (decoded `read_region`) and Python
  opentile (compressed `get_tile`). Requires libopenslide + a
  python-opentile interpreter.

On the in-repo benchmark (one fixture per format, bounded interior grid,
v0.34.1, 10-core Apple Silicon), wsireader's **decoded-region
throughput is 3–14× openslide** (e.g. generic-TIFF 14.3×, Philips 11.1×,
SVS 9.5×, NDPI 3.2×). Raw compressed-tile fetch is ≈parity with Python
opentile — both return the same compressed bytes, so it's an mmap-slice
on both sides. These are single-machine, single-run figures; run `make
bench-compare` for current numbers on your hardware, and see
[`docs/perf.md`](./docs/perf.md#measured-competitive-numbers-v0341) for
the full table, methodology, and caveats (region alignment, single
machine, the multi-region SCN bounds offset).

## Deviations from upstream Python opentile

wsireader aims for byte-parity with Python opentile 0.20.0. A small number of deviations exist where matching upstream would encode an upstream oversight or where wsireader provides a strictly more useful affordance:

| Deviation | Format | Since | Opt-out / API | Why |
|---|---|---|---|---|
| Synthesized label | NDPI | v0.2 | `WithNDPISynthesizedLabel(false)` | Upstream doesn't surface NDPI labels at all; we crop the left 30% of the overview to provide an Aperio-style label affordance. |
| Map pages exposed | NDPI | v0.4 | not opt-out-able (silent absence) | tifffile already classifies them as `series.name == 'Map'`; surfacing matches the underlying TIFF carrying. |
| Multi-image OME pyramids | OME | v0.6 | use `s.Default()` instead of `s.Pyramids()` for first-pyramid-only behavior | Upstream's base Tiler loop silently drops 3 of 4 main pyramids in multi-image files via an unintentional last-wins assignment. We expose all of them via `s.Pyramids()`. |
| Probability map exposed as `type="probability"` | BIF | v0.7 | iterate `s.AssociatedImages()` and skip the type | Upstream doesn't read BIF; openslide drops the probability map. We surface it for downstream tools that want it. |
| `Level.TileOverlap` field | BIF + all | v0.7 | non-BIF formats return `Point{}` (zero) — no caller change needed | BIF level-0 stores tiles with horizontal overlap; consumer needs the value to position raw tile bytes correctly. |
| Non-strict `ScannerModel` acceptance | BIF | v0.7 | not opt-out-able | The BIF spec mandates rejecting any slide whose `ScannerModel != "VENTANA DP 200"`; we accept any iScan-tagged TIFF (BigTIFF or classic, per opentile-go#37) and route via `HasPrefix("VENTANA DP")` so legacy iScan slides aren't worse-than-openslide. |
| Multi-dimensional WSI API (v0.7 `TileCoord` + `Level.TileAt`, replaced in v0.81.0 by Pyramid → Plane → Level) | All formats | v0.7 | — | Fluorescence and focal-plane viewers need channel and focal-plane addressing. Planes, one per (channel, focal plane), replaced the unused v0.7 `TileCoord`; there is no time axis (#42). |
| Non-TIFF dispatch path (`FormatFactory.SupportsRaw` + `OpenRaw` + `RawUnsupported` base) | All formats | v0.8 | additive — TIFF factories embed `RawUnsupported` and inherit defaults | Iris IFE is the first non-TIFF format wsireader reads. Table-driven dispatch lets each format own its detection; future non-TIFF formats drop in additively. |
| `TILE_TABLE.x_extent` / `y_extent` ignored | IFE | v0.8 | not opt-out-able | The IFE v1.0 spec doc claims these fields carry image pixel dims, but the cervix fixture stores tile counts (matching `LAYER_EXTENTS.x_tiles`). Reader derives image dims from `LAYER_EXTENTS × 256` instead — unambiguous either way. |
| Default mmap-backed `OpenFile` | All formats | v0.9 | `WithBacking(BackingPread)` | Universal perf win on the hot path (8–145× speedup; cervix serial Tile dropped from 22µs to 0.75µs). Auto-fallback to pread on mmap failure; SIGBUS on file truncation documented in the OpenFile docstring. |
| `Level.TileInto` + `Level.TileMaxSize` interface evolution | All formats | v0.9 | additive — existing `Tile()` unchanged | Pool-friendly tile-read API. With `sync.Pool` of `[]byte` buffers sized to `TileMaxSize()`, the caller does zero allocations per tile on every TIFF format and IFE. NDPI / OME OneFrame still allocate internal scratch. |
| `Level.Warm()` interface evolution | All formats | v0.9 | additive — hint operation, callers can ignore | Page-cache pre-warm for predictable warm-cache latency. Useful for slide-server pre-warm at startup. |
| Generic-TIFF reader for non-vendor tiled pyramidal TIFFs | Generic TIFF | v0.10 | not opt-out-able once registered; any TIFF that no vendor factory claims AND that passes the validator routes here | Real-world WSI authoring outside Aperio / Hamamatsu / Philips is common (Grundium, Roche legacy iScan, vendor-stripped derivatives, libtiff-encoded research outputs). A catch-all reader makes wsireader consume any structurally valid pyramid TIFF without per-vendor reverse-engineering. |
| `"associated"` AssociatedImage Type value addition | Generic TIFF | v0.10 | iterate `s.AssociatedImages()` and skip the type | Generic TIFFs may carry non-pyramid IFDs the heuristic classifier can't confidently match to label / macro / thumbnail; surfacing them as `"associated"` lets the consumer access Bytes() / Size() without a wrong-but-plausible type label. |
| Leica SCN reader for legacy SCN400 / SCN400F output | Leica SCN | v0.11 | not opt-out-able once registered | First real-fixture multi-region "discontinuous scanning" reader. Architecturally valuable beyond just SCN coverage. |
| `Level.TilePrefix` / `TileBodyInto` / `TileBodyMaxSize` + `wsireader.SpliceJPEGTile` interface evolution | All formats (JPEG splice formats benefit) | v0.13 | additive — existing `Tile()` / `TileInto()` unchanged | Bandwidth-deduplication API for client-server consumers: send the per-level prefix once, send per-tile body bytes per request, reconstitute on client. Savings fixture-author-dependent (only slides with shared JPEGTables benefit). |
| Smart Zoom Image (SZI) reader | Smart Zoom Image | v0.16 | not opt-out-able once registered | First ZIP-backed format wsireader reads; first format to surface `CompressionPNG`. Spec-mandated uncompressed-stored ZIP entries preserve the v0.9 mmap-aliased fast path. Backed by a new shared `internal/dzi/` core designed for additive bare-DZI support in v0.17+. |
| COG-WSI reader + integer-multiple pyramid ratio acceptance | COG-WSI + generic-TIFF | v0.19 | not opt-out-able once registered | First spec-validated COG-profile reader wsireader ships; pairs WSI-domain private tags 65080-87 + `COG_WSI_VERSION` ghost-area marker with the GDAL Cloud Optimized GeoTIFF base structure. Closes Issues [opentile-go#5](https://github.com/wsilabs/opentile-go/issues/5) + [opentile-go#6](https://github.com/wsilabs/opentile-go/issues/6). Generic-TIFF standalone benefit: relaxed strict-drift check now accepts clean integer-multiple pyramid ratios (Aperio / Grundium SVS-style 4×/2×/2× chains). |

Full reasoning + per-deviation commit references are in [`docs/deferred.md`](./docs/deferred.md).

## Testing

```sh
make test     # go test ./... -race -count=1
make vet      # go vet ./...
make cover    # ≥80% per package; needs WSIREADER_TESTDIR
make parity   # batched parity oracle vs Python opentile 0.20.0 + tifffile
make bench    # NDPI per-tile throughput regression gate
```

Integration tests and the parity oracle require real slide files at `$WSIREADER_TESTDIR`. Fixture JSONs (committed) are at `tests/fixtures/`. Slides themselves are not redistributable and are gitignored.

```sh
WSIREADER_TESTDIR="$PWD/sample_files" go test ./tests/... -v
```

For parity testing against Python opentile + tifffile, set the Python interpreter and run with the `parity` build tag:

```sh
pip install -r tests/oracle/requirements.txt
WSIREADER_ORACLE_PYTHON=$(which python) \
WSIREADER_TESTDIR="$PWD/sample_files" \
  go test ./tests/oracle/... -tags parity -v
```

The default run samples ~100 tile positions per level per slide. A persistent stdin / stdout protocol keeps one Python subprocess resident per slide; full sweep on the v0.6 13-slide oracle slate completes in under 10 seconds.

## License + attribution

Copyright 2026 Toby C. Cornish. Source-available under the
[PolyForm Noncommercial License 1.0.0](./LICENSE): free for any noncommercial use,
including by universities, charities, public research and health organizations, and
government, however they are funded. Commercial use needs a separate license. See
[WSILabs licensing](https://github.com/WSILabs/.github/blob/main/LICENSING.md) for what counts as
commercial and how to get a license.

Versions up to v0.65.0, released as opentile-go, were licensed under the Apache License 2.0 and keep that license.

wsireader began as a Go port of the Python [opentile](https://github.com/imi-bigpicture/opentile)
library (Copyright 2021–2024 Sectra AB) and includes material derived from it, used under
the Apache License 2.0 ([third_party/opentile/LICENSE](./third_party/opentile/LICENSE)).
Parts of several readers are derived from [tifffile](https://github.com/cgohlke/tifffile)
(Copyright 2008–2026 Christoph Gohlke), used under the BSD 3-Clause License
([third_party/tifffile/LICENSE](./third_party/tifffile/LICENSE)). See [NOTICE](./NOTICE)
for attribution. Not affiliated with or endorsed by Sectra AB or the BigPicture project.
