# Planes step 1: OME-TIFF 8-bit channels, Gray8, composite (#42)

Design: `docs/superpowers/specs/2026-12-14-planes-design.md` (step 1 of "Order
of work"). Step 0 shipped in v0.81.0. This step opens the first fluorescence
slide, LuCa-7color, and settles most of the plane API: steps 1–2 settle it,
and it should not change after them.

## Goal

LuCa-7color opens as one pyramid with five channel planes. Every plane reads
at every level as Gray8, its native format, and also as RGB8 or RGBA8 (gray
replicated). Channels combine into an RGB8 composite through display
settings. The C API (2.1) and Python expose the same. Brightfield output stays
byte-identical.

## Evidence (measured 2026-12-15 with tifffile 2026.12.12)

`P:\wsi_sample_files\LuCa-7color_Scan1.ome.tiff` (2.09 GB, CC BY 4.0):

| | |
|---|---|
| Image 0 | 24960 × 34560, `SizeC` 5, `SizeZ` 1, `SizeT` 1, uint8, `DimensionOrder` XYCZT, 0.498 µm/px, 10× |
| Channels | DAPI, FITC, CY3, Texas Red, CY5; `Color` signed 32-bit RGBA: 65535 (blue), 16711935 (green), −65281 (yellow), −8388353 (orange), −16776961 (red) |
| Storage | one top-level IFD per channel, 1 sample (MINISBLACK), LZW, predictor 1; levels 1–5 in SubIFDs |
| Levels 0–2 | 512 × 512 tiles |
| Levels 3–5 | stripped, **one row per strip** (level 3: 4,320 strips) |
| Associated | Images 1–3 (thumbnail 195 × 270, Overview 2090 × 4036, Label 522 × 450): RGB, **PlanarConfiguration 2**, LZW, one row per strip |
| `TiffData` | 16 elements |

Today the file is refused at open (`checkSinglePlane`, "5 channels stored as
separate planes").

## Decisions

From the design (Q1–Q6, 2026-12-14) and the user (2026-12-15):

1. **Native format.** A channel plane reads as Gray8 by default
   (`Plane.Format()`, already derived from the channel). Brightfield stays
   RGB8.
2. **Conversions** are lossless only: Gray8 → RGB8 / RGBA8 (replicate),
   RGB8 → RGBA8 (alpha 0xFF), and the 16-bit equivalents (Gray16 → RGB16).
   Refused with `decoder.ErrUnsupportedPixelFormat`: RGB → Gray, 16 → 8 bits.
3. **One rule, exported.** `decoder.CanConvert(from, to)` and
   `decoder.ResolveFrom(requested, native)` (zero → native) replace the
   RGB8-only `ResolveRGB8` logic, and `Plane.ResolveFormat(f)` gives the
   format a read of that plane returns. capi's own copy (`resolveFormat` in
   `capi/enums.go`) uses it.
4. **Out-of-image fill** (user): a single-sample plane fills with 0 (no
   signal); RGB planes keep white.
5. **Stripped OME levels** (user): read through `stripImage`, generalized to
   LZW / Deflate / uncompressed strips of 1 or 3 samples. Raw tiles are the
   crop **re-encoded losslessly as LZW** (the level reports LZW, like its
   tiled levels); `TileLocation` reports `ErrTileNotStored`.
6. **CI fixture** (user): a crop of LuCa-7color, every level cut from the real
   file, published in wsi-fixtures v12 (CC BY 4.0, attribution in its
   `.LICENSE`). Check first that a new corpus file can't break CI on `main`.
7. **Composite** as the design sketches it, with exact math (below);
   `Pyramid.RenderThumbnail` (and so `Slide.RenderThumbnail`) renders the
   composite with default settings when the pyramid has more than one
   channel. `WithSRGB` is a no-op on gray planes.
8. **C API 2.1**: additive (new calls and structs, no layout changes).

### Composite math (exact, so a Python reference can match it)

For each output pixel, visible channels in slice order:

- `x` = the channel plane's Gray8 value at that pixel (after the same
  `ReadRegionScaled` every read uses).
- `v = clamp((x − Start) / (End − Start), 0, 1)` in float64; when
  `End ≤ Start`, `v = 1` if `x ≥ End` else 0.
- per component `k` (R, G, B): `c = v × Color[k]`.
- `CombineAdd`: `acc[k] += c`; `CombineMax`: `acc[k] = max(acc[k], c)`;
  `acc` starts at 0.
- output `= uint8(min(255, floor(acc[k] + 0.5)))`.

Default settings (`DisplayDefaults`): `Color` from the file, else a fixed
palette by channel index (blue, green, red, cyan, magenta, yellow, white,
cycling); `Start`/`End` = the 0.1st / 99.9th percentile (nearest rank) of the
channel's coarsest level; `Min`/`Max` = the type range (0–255 for 8-bit);
`Visible` true; if `End ≤ Start`, `End = Start + 1`.

## API (Go)

```go
// decoder
func CanConvert(from, to PixelFormat) bool
func ResolveFrom(requested, native PixelFormat) (PixelFormat, error)
func ConvertInto(src, dst *Image) error // lossless widening per CanConvert

// wsireader
func (p *Plane) ResolveFormat(f decoder.PixelFormat) (decoder.PixelFormat, error)

type ChannelDisplay struct {
	Channel    int
	Color      RGB
	Start, End float64 // display window, in stored units
	Min, Max   float64 // data range (slider bounds)
	Visible    bool
}
type Combine int
const (
	CombineAdd Combine = iota // OMERO
	CombineMax                // "lighten", large_image
)
func (pyr *Pyramid) DisplayDefaults(z int) ([]ChannelDisplay, error)
func (pyr *Pyramid) RenderComposite(z int, src Region, out Size, d []ChannelDisplay, mode Combine) (*decoder.Image, error)
```

## Tasks

Execution follows CLAUDE.md: a fresh implementer subagent per task, in order
on branch `feat/42-step1` (worktree `../wsireader-step1`), a review after
each batch, and a controller checkpoint between batches.

### Batch 1: formats (core)

- **T1 decoder rules.** `CanConvert`, `ResolveFrom`, `ConvertInto` (Gray8 →
  RGB8/RGBA8, RGB8 → RGBA8, Gray16 → RGB16, identity). `ResolveRGB8(r)` stays
  as `ResolveFrom(r, RGB8)`. The raw codecs (lzw, none, deflate) decode
  verbatim into a caller-sized `Dst` in its own format (the stored layout)
  and no longer insist on RGB. Unit tests for every pair.
- **T2 read path.** Every read resolves the zero format to its plane's
  native format (`newDecodeConfig` takes the plane's native format;
  `checkRead` and `prepareInto` are per plane); `Plane.ResolveFormat`; the
  raw-codec path decodes into the plane's stored layout (the #69
  `storedRawFormat` becomes the plane's native format) and widens with
  `ConvertInto`; `undoPredictor` uses the stored samples per pixel;
  `copyImageInto` handles every pair; region, scaled, strip and stitched
  reads fill 0 for single-sample planes and white otherwise; capi's
  `resolveFormat` calls `Plane.ResolveFormat`. Brightfield output unchanged.
- **T3 resampling.** `resample` (all kernels) and `internal/boxhalve` handle
  1, 3 and 4 samples of 8 bits; RGB/RGBA output byte-identical (existing
  tests and an equivalence test against today's code on RGB inputs).

### Batch 2: OME-TIFF

- **T4 planar associated images.** `internal/tiffstrip` gains
  PlanarConfiguration 2 (each sample plane's strips in turn); OME (and any
  other reader passing it) supplies it. Test on LuCa's thumbnail, Overview
  and Label against tifffile.
- **T5 OME channels.** Parse `TiffData` fully (`FirstC`, `FirstZ`, `FirstT`,
  `IFD`, `PlaneCount`) and `<Channel>` (`Name`, `Color`, `SamplesPerPixel`).
  An Image whose channels are separate 1-sample 8-bit directories, with
  `SizeZ` = `SizeT` = 1, becomes one pyramid: `Channels` (name, color,
  Samples 1, BitsStored 8), one focal plane, one plane per channel holding
  that channel's IFD and SubIFD levels. Still refused, with messages naming
  the step that brings them: `SizeZ` > 1 (step 5), `SizeT` > 1 (never: no T
  axis), more than 8 bits (step 2).
- **T6 stripped levels.** Generalize `stripImage` to LZW / Deflate /
  uncompressed strips of 1 or 3 samples, any rows per strip, predictor 1 or
  2: assemble once (Gray8 or RGB8), serve virtual tiles at the pyramid's
  tile size, fill 0 beyond the image for gray, re-encode raw tiles as LZW
  (`internal/tifflzw` writer), report `CompressionLZW`, `TileLocation` →
  `ErrTileNotStored`. Existing JPEG strip levels (Leica) unchanged.

### Batch 3: composite and bindings

- **T7 composite.** `ChannelDisplay`, `Combine`, `DisplayDefaults`,
  `RenderComposite` (math above; channels read with `ReadRegionScaled`,
  in parallel), `Pyramid.RenderThumbnail` / `Slide.RenderThumbnail` on
  multichannel pyramids. Tests: math unit tests, isolation (plane A then B
  through the same caches, `-race`).
- **T8 C API 2.1.** `wr_channel_display`, `WR_COMBINE_ADD` / `_MAX`,
  `wr_display_defaults`, `wr_render_composite` (RGB8 `wr_pixels`, size query
  like the other pixel calls); `wr_api_version` 2.1; header test, `.def`,
  README, smoke test; Gray8 reads through `wr_pixels` (samples 1).
- **T9 Python.** `Pyramid.display_defaults(z=None)` (list of
  `ChannelDisplay`), `Pyramid.render_composite(x, y, w, h, *, out_w, out_h,
  display=None, mode="add", z=None)` → `(out_h, out_w, 3)` uint8; Gray8 reads
  are `(H, W)` uint8 (step 0 already shapes by samples); tests.

### Batch 4: fixture, gates, docs

- **T10 LuCa crop.** A script (kept in wsi-fixtures `scripts/`) cuts the same
  region from every level of the real file, keeping its structure (5 LZW
  channels, 512-px tiles where the original tiles, one-row strips where it
  strips, SubIFDs, the original OME-XML adjusted for the crop, the three
  planar RGB associated images). Sidecars `.LICENSE` (CC BY 4.0,
  attribution) and `.PROVENANCE`. Checked against the original with
  tifffile, level by level. Published as wsi-fixtures v12 after confirming
  CI on `main` tolerates it; `tests/public_fixtures_test.go` lists it.
- **T11 gates.**
  - Every plane, every level of LuCa (local) and the crop (CI): Gray8 tiles
    equal tifffile's, exactly.
  - Composite: equals a Python reference (the math above, numpy float64,
    channels added in order) from tifffile's planes, at a scale that maps
    to a level exactly (no resampling), for add and max.
  - Refusals: XT375 (16-bit) and retina_large (Z) still refuse clearly;
    Gray8 → RGB8 works; RGB → Gray refused.
  - Brightfield: every read hashed on all local samples, `main` vs branch,
    identical.
- **T12 docs.** `docs/formats/ometiff.md`, README (channels and composite),
  CHANGELOG, capi README, the design doc (decisions 4–8, final API), the
  migration guide (additive notes).
