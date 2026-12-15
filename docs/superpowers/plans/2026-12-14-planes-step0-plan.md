# Planes step 0: the API break, brightfield only (#42)

Design: `docs/superpowers/specs/2026-12-14-planes-design.md` (all open
questions decided 2026-12-14). This plan covers **step 0 only**: the new
Slide → Pyramid → Plane → Level shape, pixel formats as samples × bits,
C API 2.0 and the Python Pyramid/Plane classes. No fluorescence, no Z, no
composite: every reader still reports one plane per pyramid, and **every
pixel and byte stays identical to v0.79.0**. It ships as its own release.

Branch `feat/42-step0`, worktree `../wsireader-step0`.

## Decisions made while planning

The design's code was marked "sketches, not final signatures". Where this
plan settles a sketch differently, it says why.

1. **Readers report planes, not a plane mapper.** The design sketched an
   internal `planeReader.Plane(pyramid, c, z) (id, err)`. Instead a
   reader's `Pyramids()` returns `[]Pyramid` whose `Planes` list holds each
   plane's levels, and a plane's internal image id is its position in the
   slide's flattened plane list (pyramid order, then plane order). The
   reader builds that list, so it controls the ids, and the `(image,
   level)` signatures stay as they are. With one plane per pyramid (all of
   step 0) the id equals today's pyramid index, so nothing in a reader's
   read path changes. Enumerating every plane up front costs nothing: XT375
   is 22 planes × 6 levels of metadata.
2. **`Pyramid.Planes` is exported.** Readers have to fill it, and it's a
   natural way to list what a pyramid holds. `Pyramid.Plane(c, z)` finds one.
3. **`Level.Plane()` is a method**, not the exported back-reference field
   the migration table sketched: readers can't set it and callers shouldn't.
4. **The pixel-format sentinel is `decoder.ErrUnsupportedPixelFormat`**, not
   `decoder.ErrUnsupportedFormat`: `wsireader.ErrUnsupportedFormat` already
   means "not a slide we can open", and two sentinels with one name in
   different packages invite the wrong `errors.Is`.
5. **Defaults are filled at navigation time.** A reader that leaves
   `Channels`/`FocalPlanes` empty gets one brightfield channel (`Samples` 3,
   `BitsStored` 8, `Component` -1) and one focal plane at offset 0;
   `NominalFocalPlane` 0. In step 0 no reader sets them.
6. **`Level.FocalPlane` goes** (it moves to `Plane.FocalPlane.OffsetMicrons`).
   Every reader sets it to 0 today (checked: NDPI's level `FocalPlane()`
   returns 0; the page's Z offset, tag 65424, is only in `ndpi.Metadata`).
7. **`Pyramid.RenderThumbnail` / `ThumbnailSize` stay**, rendering the
   nominal plane of channel 0 (the design's "a one-plane pyramid renders
   that plane"; step 1 makes it the composite). `Slide.RenderThumbnail`
   stays, through `Default()`.
8. **New sentinels:** `ErrPyramidOutOfRange`, `ErrPlaneOutOfRange`.
   `ErrImageIndexOutOfRange` stays (readers use it internally).
9. **C handles share the slide's handle table**; a plane or level handle
   holds a reference to its slide entry, so `wr_close` drains calls on it too
   and makes it invalid afterward (`WR_ERR_HANDLE`, the existing "unknown or
   closed handle" code; the design's `WR_ERR_CLOSED` would be a second code
   for the same thing).

## Not in step 0

Composite rendering (`DisplayDefaults`, `RenderComposite`, `Combine`,
`wr_display_defaults`, `wr_render_composite`), `ReadPlanes`, Gray/16-bit
decoding and resampling, any reader reporting more than one plane, DICOM
grouping by Pyramid UID. The pixel-format constants for Gray8/Gray16/RGB16
are declared now (so the type is final) but no reader produces them, and
asking for them on an RGB8 plane fails.

## Tasks

Each task leaves `go build ./...` and `go vet ./...` clean and its tests
green. Tasks run in order; they touch the same files.

### Task 0: byte-identity baseline

A throwaway tool (scratchpad module with a `replace` onto a worktree)
hashes, for every local fixture: every raw tile of every level, decoded
tiles (corners + a sample), `ReadRegion` at the four corners of each level,
`ReadRegionScaled` thumbnails (RGB and RGBA, with and without sRGB),
`ScaledStrips` output at two scales, stitched tiles on overlapping levels,
tile locations, and every associated image's `Bytes` and `Decode`. Run it on
`main` (v0.79.0) now; a ported copy runs on the branch at the end. Not
committed.

### Task 1: `decoder.PixelFormat` = samples × bits

- `type PixelFormat struct{ Samples, Bits uint8 }`, the zero value meaning
  "the plane's native format"; `Gray8`, `Gray16`, `RGB8`, `RGB16`, `RGBA8`;
  methods `BytesPerPixel()`, `IsZero()`, `String()`.
- `PixelFormatRGB` → `RGB8`, `PixelFormatRGBA` → `RGBA8` everywhere.
- Codecs treat a zero `DecodeOptions.Format` as RGB8 (helper
  `decoder.Resolve(f, native)`); a decoded `Image.Format` is never zero.
- Anything but zero/RGB8/RGBA8 asked of today's readers and codecs fails
  with `decoder.ErrUnsupportedPixelFormat`.
- Gate: everything green, byte-identical.

### Task 2: the model

- `Channel`, `RGB`, `FocalPlane`; `Pyramid` as the container (`Name`,
  `Index`, `Channels`, `FocalPlanes`, `NominalFocalPlane`, `Planes`,
  `Plane(c, z)`, `LevelCount()`, `Size()`, `RenderThumbnail`,
  `ThumbnailSize`); `Plane` (`C`, `Z`, `Channel`, `FocalPlane`, `Levels`,
  `Pyramid()`, `Level(i)`, `Format()`, `BestLevelForDownsample`,
  `ReadRegionScaled(Into)`, `ScaledStrips`, `RenderThumbnail`,
  `ThumbnailSize`).
- `Slide.Pyramid(i) (*Pyramid, error)`, `Slide.Default() *Plane`;
  `Slide.Levels()` / `Slide.Level(i)` removed.
- `Level.PyramidIndex` and `Level.FocalPlane` removed; `Level.Plane()`
  added; level reads use the plane's id.
- `TileCoord`, `ErrDimensionUnavailable` and the readers' `TileAt` methods
  removed; internal uses get their own errors.
- All 13 readers build `Pyramid{…, Planes: []Plane{{Levels: …}}}`.
- Port every caller in the module (root tests, `formats/*` tests, `tests/`,
  `bench/`, `cmd/`, `wsireadertest/`).
- Tests for the new navigation: defaults, `Plane(c, z)` range errors,
  pointer identity, `Level.Plane()`, `Default()` on multi-pyramid OME.
- Gate: `go test -race ./...` green; parity snapshots unchanged.

### Task 3: C API 2.0

- `WR_API_VERSION` 2.0; `wr_plane`/`wr_level` handles from `wr_plane_get`
  / `wr_level_get`; level functions take a `wr_level`, scaled reads a
  `wr_plane`.
- `wr_image` → `wr_pixels`; `pixel_format` → `samples` + `bits` in it and
  in `wr_decode_opts`; `WR_PIXEL_*` removed.
- `wr_pyramid_info` gains `channel_count`, `focal_plane_count`,
  `nominal_focal_plane`; new `wr_channel_info_get`,
  `wr_focal_plane_info_get`, `wr_plane_info_get`; `wr_level_info` loses
  `focal_plane`.
- Frozen minimum struct sizes reset to the 2.0 layouts; `.def`, header
  test, metadata JSON, C smoke/threads/dlopen tests updated.
- Gate: capi tests and the C tests pass; same pixels as task 0.

### Task 4: Python

- `Pyramid` and `Plane` classes; `Slide.pyramids`, `Slide.default`;
  `Slide.levels` removed; `Level` reached through a plane.
- Port the pytest suite; add tests for navigation.
- Gate: pytest green on the dev build.

### Task 5: docs and release prep

- Migration guide `docs/migrations/2026-12-14-planes-step0.md` (Go, C,
  Python tables from the design, plus what changed from it here).
- README, `capi/README.md`, `python/README.md`, format docs that show
  `s.Levels()`/`s.Level(i)`/`s.Pyramid(i)`.
- CHANGELOG `[Unreleased]` (breaking); a note for openscope-qt (C API 2.0)
  and wsitools (Go) of what they must change, posted to #42.
- Byte-identity run against task 0's hashes on every local fixture.
