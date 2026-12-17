# Migrating to planes (v0.81.0, #42 step 0)

v0.81.0 changes how a slide is navigated, so that fluorescence channels and
focal planes can come next without a second API break. It is a **breaking
release with identical output**: every tile, region, scaled read, strip and
associated image is byte-for-byte what v0.80.0 returned (checked by hashing
every read on 147 local samples). Only the way you reach a level, and the
way pixel formats are named, changed.

The new shape is **Slide → Pyramid → Plane → Level**:

- A **pyramid** is one imaged area at several resolutions (DICOM's meaning
  of the word). Most slides have one; multi-image OME-TIFF can have several.
- A **plane** is one (channel, focal plane) pair of a pyramid. Every plane
  of a pyramid has the same levels. Brightfield slides have one plane per
  pyramid; in v0.81.0 every reader reports exactly one.
- A **level** is one resolution of a plane, with the same reads as before.

`Slide.Default()` is the shortcut most code wants: pyramid 0, channel 0,
the nominal focal plane.

Design: `docs/superpowers/specs/2026-12-14-planes-design.md`. Plan:
`docs/superpowers/plans/2026-12-14-planes-step0-plan.md`.

## Go

| v0.80.0 | v0.81.0 |
|---|---|
| `s.Level(i)` | `s.Default().Level(i)` |
| `s.Levels()` (`[]*Level`) | `s.Default().Levels` (`[]Level`; take `&p.Levels[i]` or use `p.Level(i)` for a stable `*Level`) |
| `s.Pyramid(i)` (returns nil when out of range) | `pyr, err := s.Pyramid(i)` (`ErrPyramidOutOfRange`) |
| `pyr.Levels`, `pyr.Level(i)` | on the plane: `p, _ := pyr.Plane(0, pyr.NominalFocalPlane)`, then `p.Levels` / `p.Level(i)`; `pyr.LevelCount()` for the count |
| `pyr.ReadRegionScaled`, `ReadRegionScaledInto`, `ScaledStrips`, `BestLevelForDownsample` | the same methods on `*Plane` (`s.Default().ReadRegionScaled(…)`) |
| `pyr.RenderThumbnail`, `pyr.ThumbnailSize` | unchanged (they render the pyramid's main plane); also on `*Plane` |
| a `*wsireader.Pyramid` passed around to read from | a `*wsireader.Plane` |
| `Level.PyramidIndex` | `l.Plane().Pyramid().Index` |
| `Level.FocalPlane` (always 0) | `l.Plane().FocalPlane.OffsetMicrons` |
| `TileCoord`, `Level.TileAt`, `ErrDimensionUnavailable` (unused) | removed; channels and focal planes are planes: `pyr.Plane(c, z)` |
| `decoder.PixelFormatRGB` / `PixelFormatRGBA` | `decoder.RGB8` / `decoder.RGBA8` |
| `decoder.ErrUnsupportedFormat` | `decoder.ErrUnsupportedPixelFormat` |
| `switch f { case decoder.PixelFormatRGB: … }` on an `int` | `decoder.PixelFormat` is `struct{Samples, Bits uint8}`; compare with `==` or use `f.BytesPerPixel()` |

New in v0.81.0: `Channel`, `FocalPlane`, `RGB`, `Plane`;
`Pyramid.Channels`, `FocalPlanes`, `NominalFocalPlane`, `Planes`,
`Plane(c, z)`, `LevelCount()`, `Size()`; `Plane.Format()`, `C`, `Z`,
`Channel`, `FocalPlane`, `Pyramid()`; `Level.Plane()`; `decoder.Gray8`,
`Gray16`, `RGB16`, `decoder.Resolve`, `decoder.ResolveRGB8`;
`ErrPyramidOutOfRange`, `ErrPlaneOutOfRange`.

### Pixel formats

- The zero `decoder.PixelFormat` means "the plane's native format"
  (`Plane.Format()`), which is RGB8 for every slide today. A read with no
  `WithFormat`, or a `decoder.Image` destination with a zero `Format`, gets
  RGB8 exactly as before. A decoded image never carries the zero value.
- Asking for a format the plane can't produce fails before decoding with an
  error wrapping `decoder.ErrUnsupportedPixelFormat`. Today every plane
  produces RGB8 and RGBA8 only. An unknown format value used to fall
  through to RGB in some paths; it now fails.
- `Gray8`, `Gray16` and `RGB16` are declared so the type is final; no
  reader produces them yet. 16-bit planes will never be scaled to 8 bits by
  a read: the coming composite renderer is the way to 8-bit display pixels.

### Mechanical rewrite

Most brightfield code ports with a few substitutions; review the diff, since
`s.Levels()` returned `[]*Level` and `Plane.Levels` is `[]Level`:

```sh
grep -rl 'wsireader' --include='*.go' . | xargs sed -i -E \
  -e 's/decoder\.PixelFormatRGBA\b/decoder.RGBA8/g' \
  -e 's/decoder\.PixelFormatRGB\b/decoder.RGB8/g' \
  -e 's/decoder\.ErrUnsupportedFormat\b/decoder.ErrUnsupportedPixelFormat/g' \
  -e 's/\b(s|slide|t)\.Level\(/\1.Default().Level(/g'
```

## C (API 2.0)

`wr_api_version` reports 2.0. Every struct's layout changed, so rebuild
against the new `wsireader.h`; a 1.x `struct_size` is rejected with
`WR_ERR_ARG`.

| API 1.5 | API 2.0 |
|---|---|
| `(wr_slide s, int32_t pyramid, int32_t level, …)` on `wr_tile_raw`, `wr_tile_decoded`, `wr_tile_stitched`, `wr_read_region`, `wr_tile_location_get`, `wr_tile_prefix`, `wr_tiff_tags_json`, `wr_level_info_get` | `(wr_level lv, …)` |
| `wr_read_region_scaled(s, pyramid, …)` | `wr_read_region_scaled(wr_plane pl, …)` |
| — | `wr_default_plane(s, &pl)`, `wr_plane_get(s, pyramid, c, z, &pl)`, `wr_level_get(pl, level, &lv)` |
| `wr_pyramid_info.level_count` | also `channel_count`, `focal_plane_count`, `nominal_focal_plane`, `width`, `height` |
| — | `wr_channel_info_get`, `wr_focal_plane_info_get`, `wr_plane_info_get` |
| `wr_image` | `wr_pixels` |
| `pixel_format` (`WR_PIXEL_RGB8` 0, `WR_PIXEL_RGBA8` 1) in `wr_image` and `wr_decode_opts` | `samples`, `bits`: RGB8 is 3, 8; RGBA8 is 4, 8; 0, 0 in `wr_decode_opts` means native. Bytes per pixel = samples × bits / 8 |
| `wr_level_info.focal_plane` | `wr_focal_plane_info_get(s, pyramid, z, &fi)` |
| metadata JSON `api_version` `[1,5]`, `pyramids[].levels[].focal_plane` | `[2,0]`; `focal_plane` removed; `pyramids[]` gains `channels`, `focal_planes`, `nominal_focal_plane` |

Plane and level handles belong to their slide: there is no free function,
and they stop working when the slide is closed (`WR_ERR_HANDLE`).
`wr_close` waits for calls in flight on any of the slide's handles. Looking
the same plane or level up again returns the same handle, so caching them
is optional. Status codes and every other enum are unchanged.

A typical brightfield port:

```c
wr_plane pl;  wr_default_plane(s, &pl);
wr_level lv;  wr_level_get(pl, level, &lv);
wr_pixels px = { .struct_size = sizeof px };
wr_read_region(lv, x, y, w, h, &opts, &px);
```

## Python

The binding needs libwsireader 2.x and refuses any other major version.

| v0.80.0 | v0.81.0 |
|---|---|
| `slide.levels[i]` | `slide.default.levels[i]` |
| — | `slide.pyramids`, `slide.pyramid(i)`; `Pyramid.plane(c=0, z=None)` (z defaults to the nominal plane), `channels`, `focal_planes`, `nominal_focal_plane`, `level_count`, `size` |
| — | `Plane`: `c`, `z`, `channel`, `focal_plane`, `samples`, `bits`, `levels`, `level(i)`, `read_region_scaled(x, y, w, h, *, out_w, out_h, rgba=False, srgb=False, kernel="default")` |
| — | `Level.plane`, `Level.stitched_grid`, `Level.stitched_tile(x, y, rgba, srgb)` |

Arrays keep their shapes and dtypes for brightfield (`uint8`, `(H, W, 3)` or
`(H, W, 4)`). They follow the plane's samples and bits: `(H, W)` for one
sample, `uint16` (little-endian) for 16-bit, once readers produce them.
Planes and levels belong to their slide; after `close()` they raise.

## After step 1

#42 step 1 (fluorescence OME-TIFF channels, Gray8, composites; C API 2.1)
adds to this API and breaks nothing for brightfield: every brightfield read
returns the same bytes as before. What is new to plan for:

- **Channel planes read as Gray8 by default.** An OME-TIFF whose 8-bit
  channels are separate images now opens, with one plane per channel, and
  its planes' native format is `decoder.Gray8`. `s.Default()` is channel 0.
  Code that assumes every plane is RGB should check `p.Format()` or ask for
  `WithFormat(decoder.RGB8)`, which replicates the gray. RGB never converts
  to gray. Pixels outside a gray plane read 0, not white.
- **Thumbnails of such slides are composites.** `Slide.RenderThumbnail` and
  `Pyramid.RenderThumbnail` return RGB8, the channels combined with
  `DisplayDefaults`; `Plane.RenderThumbnail` still renders one plane.
- **C:** API 2.1 is additive (no struct changes). `wr_thumbnail` of a
  fluorescence slide is the RGB composite, a channel plane reads through
  `wr_pixels` as `samples` 1, `bits` 8, and `WR_DECODE_SRGB` is a no-op on
  gray planes.
- **Python:** channel planes read as `(H, W)` `uint8` arrays.

See the CHANGELOG and the README's "Fluorescence channels".

## After step 2

#42 step 2 (16-bit OME-TIFF channels, Gray16; still C API 2.1) adds to
this API and breaks nothing. What is new to plan for:

- **Channel planes may be Gray16.** A 16-bit channel's native format is
  `decoder.Gray16`, one little-endian `uint16` per pixel. Code that assumes
  a channel plane is Gray8 should check `p.Format()`. Gray16 widens only to
  RGB16; asking for any 8-bit format fails with
  `decoder.ErrUnsupportedPixelFormat`. For 8-bit display pixels, render a
  composite.
- **Display windows are in stored units,** up to 65,535 for a 16-bit
  channel. `DisplayDefaults` gives a 16-bit channel's `Min`/`Max` as the
  coarsest level's actual minimum and maximum, not 0 and 65,535.
- **Composite thumbnails of more than 7 channels** combine with
  `CombineMax` (`Pyramid.ThumbnailCombine`).
- **C:** a 16-bit plane reads through `wr_pixels` as `samples` 1, `bits`
  16, or as RGB `3 × 16`; 8-bit requests fail with `WR_ERR_UNSUPPORTED`.
  `wr_macro` is `3 × 16` on a 16-bit slide.
- **Python:** 16-bit planes read as `(H, W)` `uint16` arrays, and
  `rgba=True` on one raises `WSIReaderError`.

## After step 3

#42 step 3 (Leica SCN fluorescence; no API change) changes what one kind of
slide opens as:

- **A fluorescence Leica SCN opens as channel planes.** It used to be one
  RGB plane, channel 0's gray copied into R, G and B. Now `s.Default()` is
  channel 0 as Gray8, so a read with no format returns one byte per pixel,
  and the slide's thumbnail is the composite. Ask for `decoder.RGB8` to
  get the old pixels of channel 0; its raw tiles are the same bytes.
  Brightfield SCN is unchanged.
- **The JPEG codec gives Gray8** from a grayscale JPEG and refuses it from a
  color one, with `decoder.ErrUnsupportedPixelFormat`.

## After step 4

#42 step 4 (DICOM fluorescence; no API change) opens series that used to be
refused:

- **A fluorescence DICOM series opens as channel planes,** one Gray8 or
  Gray16 plane per optical path, ordered by Optical Path Identifier. Series
  of several paths failed to open before. A **single-path** one opened as an
  RGB plane (8-bit gray in R, G and B; 16-bit didn't decode) and is now a
  Gray8 or Gray16 plane: ask for `decoder.RGB8` to get the old 8-bit pixels.
  16-bit planes need the 16-bit handling of step 2 (or a composite).
- **`dicom.SeriesInfo.LevelCount` counts levels** (distinct VOLUME sizes),
  not VOLUME instances, and the series a folder opens is the one with the
  most levels.
- **DICOM refusals reach `OpenFile`'s caller** with their message (still
  wrapping `ErrUnsupportedFormat`) instead of "unknown format".
- **Channel colors are nil** on DICOM (the files give none);
  `DisplayDefaults` fills in the palette. Names come from the Optical Path
  Description.
- **The JPEG 2000 codec gives Gray8 or Gray16** from a 1-component
  codestream, which used to fail.

## After step 5

#42 step 5 (OME-TIFF focal planes; no API change) opens files that used to
be refused:

- **An OME-TIFF Z-stack opens with one plane per (channel, focal plane).**
  `len(pyr.FocalPlanes)` can now be above 1 and `pyr.NominalFocalPlane`
  above 0: code that took channel `c` as `pyr.Plane(c, 0)` should pass
  `pyr.NominalFocalPlane` (or iterate the focal planes). The nominal plane
  is the middle one; offsets are signed.
- **Palette channel planes** (an intensity-ramp ColorMap) read as Gray8.
- **A channel or Z pyramid stored only in strips** gets tiles of
  `WithTileSize`, else 512 × 512.
- **Assembled strip levels** live in a cache bounded by 1/4 of
  `WithMemoryBudget`; reads are unchanged.
- **One refusal message changed:** "planes of different bit depths"
  (was "channels of different bit depths").
