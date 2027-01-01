# libwsireader: the wsireader C API

`capi/` builds **libwsireader**, a C library over wsireader for every non-Go
consumer: the Python binding (`python/`) and native desktop apps. The public
header is [`wsireader.h`](wsireader.h). The design and its conventions are in
[`docs/superpowers/specs/2026-11-23-capi-design.md`](../docs/superpowers/specs/2026-11-23-capi-design.md);
API 2.0's model, 2.1's channel display and composites, and 2.2's
extended-depth-of-field flag are in
[`docs/superpowers/specs/2026-12-14-planes-design.md`](../docs/superpowers/specs/2026-12-14-planes-design.md).

This is a separate Go module, so its cgo dependency never reaches users of
the Go library. It always builds against the working tree (`replace ../`).
ICC → sRGB (`WR_DECODE_SRGB`) is the Go library's own color management
(`wsireader.Slide.ToSRGB`, lcms2 via `decoder/all`); `-tags nolcms2` leaves it out.
A slide whose profile can't be applied fails `WR_DECODE_SRGB` calls with
`WR_ERR_UNSUPPORTED`; `wr_srgb_check` reports that once per slide.
The slide's profile describes the pyramid (tiles, regions, `wr_thumbnail`, the
tissue of `wr_macro`). Associated images follow their own profile
instead: `wr_associated_info.color_source` says whether an image has one
(`WR_COLOR_SOURCE_OWN`, e.g. a DICOM label), was built from the pyramid and so
takes the slide's (`WR_COLOR_SOURCE_SLIDE`, an Aperio SVS thumbnail, since
wsireader v0.76.0), or has none (`WR_COLOR_SOURCE_NONE`, returned unconverted
under `WR_DECODE_SRGB`); `wr_associated_icc_profile` and
`wr_associated_srgb_check` mirror `wr_icc_profile` and `wr_srgb_check` per image.

## Layout

| File | Role |
|---|---|
| `wsireader.h` | public header, hand-written (Go's generated one isn't MSVC-compatible) |
| `libwsireader.def` | Windows export list for an MSVC import library, generated from the header |
| `capi.go` | `//export` functions, buffer conventions |
| `handles.go` | the handle table behind `wr_slide`, `wr_plane` and `wr_level` |
| `json.go`, `enums.go`, `errmap.go`, `version.go` | metadata/TIFF-tag/DICOM-series JSON, frozen enum codes and pixel formats, Go error → status code mapping, version and codec probes |
| `internal.h` | frozen struct layouts (API 2.0, 2.1 for `wr_channel_display`, 2.7 for `wr_region_info`) and the struct-growth rules |
| `errors.c` | per-thread last error |
| `header_test.go`, `handles_test.go`, `json_test.go`, `pixels_test.go`, `channels_test.go`, `gray16_test.go` | header ↔ `//export` sync, frozen constants and struct layouts, `.def` freshness; handle semantics (same handle on repeat, invalid after close, close drains calls); JSON schemas; pixel formats; display defaults, composites, thumbnails, macros and gray reads (8- and 16-bit) against the Go library (on samples under `$WSIREADER_TESTDIR`) |
| `testcalls.go` | helpers for those tests, which can't use cgo themselves (not exported to C) |
| `test/smoke.c`, `test/threads.c`, `test/dlopen.c` | C tests against a built library and a real slide (`smoke <slide> [dicom-folder]`; with `$WSIREADER_TESTDIR` set, also the channel calls on `ome-tiff/LuCa-7color_crop.ome.tiff` and the 16-bit reads on `ome-tiff/XT375_crop.ome.tif`); run-time loading (`dlopen`) |

## API 2.0: pyramids, planes and levels

A slide holds **pyramids** (imaged areas: most slides one, multi-image
OME-TIFF several). A pyramid holds **planes**, one per channel (`c`) and focal
plane (`z`), which share one level geometry; a plane holds **levels**
(resolutions). Reads go through `wr_plane` and `wr_level` handles:

```c
wr_slide s;
if (wr_open("CMU-1.svs", NULL, &s) != WR_OK) { /* wr_last_error */ }

wr_plane pl;  wr_default_plane(s, &pl);        /* pyramid 0, channel 0, nominal z */
wr_level lv;  wr_level_get(pl, 0, &lv);        /* full resolution */

wr_decode_opts o = {sizeof o};                 /* samples = bits = 0: native (RGB, 3 x 8) */
wr_pixels px = {sizeof px};                    /* data == NULL: size query */
wr_read_region(lv, 1000, 1000, 512, 512, &o, &px);
px.capacity = (size_t)px.stride * (px.height - 1) + (size_t)px.width * px.samples * px.bits / 8;
px.data = malloc(px.capacity);
wr_read_region(lv, 1000, 1000, 512, 512, &o, &px);

wr_read_region_scaled(pl, 0, 0, w0, h0, 512, 384, &o, &px); /* level-0 coordinates */
wr_close(s);                                   /* pl and lv become invalid */
```

- **Navigation.** `wr_pyramid_info_get(s, pyramid, ...)` gives `level_count`,
  `channel_count`, `focal_plane_count`, `nominal_focal_plane` and the level-0
  `width`/`height`. `wr_channel_info_get(s, pyramid, c, ...)` gives a
  channel's `name` (UTF-8, at most 63 bytes, cut at a character boundary;
  `wr_metadata_json` has it in full), `samples`, `bits_stored`, `has_color` +
  `color_rgb`, and `component`. `wr_focal_plane_info_get(s, pyramid, z, ...)`
  gives `offset_microns`. `wr_plane_get(s, pyramid, c, z, &pl)`
  (`WR_ERR_RANGE` when the pyramid stores no such plane) and
  `wr_default_plane(s, &pl)` return plane handles; `wr_plane_info_get` gives
  the plane's `pyramid`, `c`, `z`, native `samples`/`bits` and `level_count`;
  `wr_level_get(pl, level, &lv)` returns a level handle and
  `wr_level_info_get(lv, ...)` describes it. A brightfield slide has one RGB
  plane per pyramid: channel 0 at focal plane 0. A fluorescence OME-TIFF
  whose 8- or 16-bit channels are stored as separate images, a
  fluorescence Leica SCN, or a fluorescence DICOM series (one plane per
  optical path) has one gray plane per channel (see API 2.1 and
  [16-bit channels](#16-bit-channels) below). An OME-TIFF Z-stack has one
  per (channel, focal plane): `wr_focal_plane_info_get` gives each focal
  plane's `offset_microns` from the nominal plane, which is the middle one
  (OME marks none in focus; #42 step 5).
- **Handles.** Plane and level handles belong to their slide: there is no
  function to free them; they stay valid until `wr_close` of the slide, which
  waits for calls in flight through them, and any use after that returns
  `WR_ERR_HANDLE`. Asking for the same plane or level again returns the same
  handle, so repeated lookups cost nothing. Handle values are never reused,
  and a handle of one kind passed where another is expected is
  `WR_ERR_HANDLE`.
- **Per-level calls take a `wr_level`:** `wr_tile_raw`, `wr_tile_location_get`,
  `wr_tile_prefix`, `wr_tile_decoded`, `wr_tile_stitched`, `wr_read_region`,
  `wr_tiff_tags_json`. `wr_read_region_scaled` takes a `wr_plane`. Slide-level
  calls (`wr_thumbnail`, `wr_macro`, metadata, ICC, sources, associated images,
  DICOM listing, and 2.1's `wr_display_defaults` and `wr_render_composite`)
  keep their `wr_slide`.
- **Pixels.** The output struct is `wr_pixels`; its format is `samples` ×
  `bits` (bits per sample; 16-bit samples are little-endian), and it takes
  `stride * (height - 1) + width * samples * bits / 8` bytes.
  `wr_decode_opts.samples`/`bits` ask for a format: both 0 (the default) is
  the source's native format (`wr_plane_info`; RGB for `wr_macro` and
  associated images), setting only one is `WR_ERR_ARG`, and a format the
  source can't produce is `WR_ERR_UNSUPPORTED`, for a size query too.
  Formats only widen, without loss: an RGB plane (3 × 8) also reads as RGBA
  (4 × 8, alpha 0xFF); a gray channel plane (1 × 8) also reads as RGB or
  RGBA, the gray value replicated; a 16-bit one (1 × 16) as RGB 3 × 16 (see
  [16-bit channels](#16-bit-channels)). RGB never reads as gray, nor 16 bits
  as 8. Out-of-image pixels are white on an RGB plane and 0 (no signal) on a
  gray one.
- **Metadata JSON** (`wr_metadata_json`, `"api_version": [2, minor]`): each
  `pyramids[]` entry gains `channels` (`name`, `samples`, `bits_stored`,
  `color` as `[r, g, b]` or `null`, `component`, `properties`),
  `focal_planes` (`offset_microns`) and `nominal_focal_plane`. Its `levels`
  are those of its plane of channel 0 at the nominal focal plane (every plane
  of a pyramid shares them), and no longer carry `focal_plane`. The top-level
  `levels` are the default plane's.
- **Structs.** `struct_size` versioning continues, but 2.0 reset the
  minimum sizes to the 2.0 layouts: a 1.x caller's structs are refused with
  `WR_ERR_ARG`. Check `wr_api_version`'s major before using the library.

### Porting from API 1.x

| API 1.x | API 2.0 |
|---|---|
| `wr_*(s, pyramid, level, ...)` per-level calls | `wr_*(lv, ...)`, with `wr_plane_get(s, pyramid, 0, nominal_focal_plane, &pl)` (or `wr_default_plane`) and `wr_level_get(pl, level, &lv)` |
| `wr_read_region_scaled(s, pyramid, ...)` | `wr_read_region_scaled(pl, ...)` |
| `wr_level_info_get(s, pyramid, level, &li)` | `wr_level_info_get(lv, &li)`; `li.focal_plane` is gone (`wr_focal_plane_info_get`) |
| `wr_pyramid_info.level_count` | unchanged, plus channel/focal-plane counts, nominal plane, level-0 size |
| `wr_image` | `wr_pixels` |
| `pixel_format` = `WR_PIXEL_RGB8` / `WR_PIXEL_RGBA8` | `samples, bits` = `3, 8` / `4, 8` (`0, 0` = native) |
| bytes per pixel 3 or 4 | `samples * bits / 8` |
| metadata JSON `pyramids[].levels[].focal_plane` | `pyramids[].focal_planes[]`, `nominal_focal_plane` |

## API 2.1: channel display and composites

A fluorescence pyramid holds one gray plane per channel: 1 × 8, or 1 × 16
for 16-bit channels (see [16-bit channels](#16-bit-channels)). Reading a
channel plane is an ordinary read: `wr_plane_get(s, pyramid, c, z, &pl)`,
then `wr_read_region` / `wr_read_region_scaled` return `samples` 1 (or RGB /
RGBA with the value replicated, if asked). To see the channels together,
2.1 adds a composite: each visible channel's samples go through a linear
display window onto a color, and the colors combine per pixel.

- **`wr_channel_display`** (48 bytes; `struct_size` first): `channel`,
  `color_rgb[3]`, `visible` (`int32_t`, nonzero = shown), the window
  `start`/`end` in stored units (0–255 for 8-bit samples, 0–65,535 for
  16-bit), and the data range `min`/`max` (slider bounds; the render
  doesn't use them). Its minimum `struct_size` is its 2.1 size. In an
  array, set `struct_size` in every element.
- **`wr_display_defaults(s, pyramid, z, out, cap, &count)`**: one entry per
  channel, in channel order. `color_rgb` is the file's channel color, else a
  palette by channel index (blue, green, red, cyan, magenta, yellow, white);
  `start`/`end` are the 0.1st / 99.9th percentiles of the channel's coarsest
  level; `min`/`max` are 0 / 255 for an 8-bit channel and that level's
  actual minimum / maximum for a 16-bit one; `visible` 1. A constant
  channel's `end` (`start + 1`) can be one above `max` (an 8-bit channel
  constant at 255 gets `end` 256); rendering is unaffected, but a slider
  over `[min, max]` should allow for it. `out == NULL` is a size query
  (`count` = the channel count); `cap < count` is `WR_ERR_BUFFER` with
  `count` set, the same convention as the byte outputs. A brightfield
  pyramid (RGB, no display window) is `WR_ERR_UNSUPPORTED`.
- **`wr_render_composite(s, pyramid, z, x, y, w, h, out_w, out_h, d, n,
  mode, &px)`**: the level-0 region resampled to `out_w` × `out_h`, RGB 3 × 8,
  with the size query and capacity rules of `wr_read_region_scaled`.
  `mode` is `WR_COMBINE_ADD` (add per component, saturating at 255: OMERO)
  or `WR_COMBINE_MAX` (the largest per component: "lighten"); anything else
  is `WR_ERR_ARG`. The exact math is in the header and in the Go
  `Pyramid.RenderComposite`, and the output is byte-identical to it. An
  out-of-range channel or `z` is `WR_ERR_RANGE`, a visible channel that isn't
  gray (1 × 8 or 1 × 16) `WR_ERR_UNSUPPORTED`; no visible entry renders
  black.
- **`wr_thumbnail`** of a fluorescence slide is the composite of pyramid 0's
  channels with `wr_display_defaults`, RGB (also readable as RGBA). It
  combines with `WR_COMBINE_ADD` for up to 7 channels and `WR_COMBINE_MAX`
  for more, since adding many channels saturates (the Go
  `Pyramid.ThumbnailCombine`). A 2.0 library refuses such slides at open.
  Brightfield thumbnails are unchanged.
- **`WR_DECODE_SRGB`** is a no-op on gray planes (read in any format) and on
  composites: their samples are signal, not colors the slide's ICC profile
  describes (`color_managed` = 0, no failure).

```c
wr_pyramid_info pi = {sizeof pi};
wr_pyramid_info_get(s, 0, &pi);
int32_t n = 0;
wr_display_defaults(s, 0, pi.nominal_focal_plane, NULL, 0, &n);   /* size query */
wr_channel_display* cd = calloc(n, sizeof *cd);
for (int32_t i = 0; i < n; i++) cd[i].struct_size = sizeof *cd;
wr_display_defaults(s, 0, pi.nominal_focal_plane, cd, n, &n);
cd[1].end = 60;                                                   /* brighten channel 1 */
cd[3].visible = 0;                                                /* hide channel 3 */

wr_pixels px = {sizeof px};                                       /* size query: 3 x 8 */
wr_render_composite(s, 0, pi.nominal_focal_plane, 0, 0, pi.width, pi.height,
                    1024, 768, cd, n, WR_COMBINE_ADD, &px);
px.capacity = (size_t)px.stride * px.height;
px.data = malloc(px.capacity);
wr_render_composite(s, 0, pi.nominal_focal_plane, 0, 0, pi.width, pi.height,
                    1024, 768, cd, n, WR_COMBINE_ADD, &px);
```

## API 2.2: extended-depth-of-field pyramids

`wr_pyramid_info` gains `extended_depth_of_field` (appended; a 2.0 or 2.1
caller's smaller `struct_size` doesn't receive it), and the metadata JSON's
pyramids gain `"extended_depth_of_field"`. It is 1 for an image the scanner
combined from several focal planes. A DICOM series may store one beside a
Z-stack of the same slide (3DHISTECH, #85): the EDF image is then pyramid
0, the one `wr_default_plane` and `wr_thumbnail` use, and the Z-stack is
pyramid 1, with one plane per focal plane (`wr_plane_get(s, 1, 0, z)`)
and `wr_focal_plane_info_get` giving each plane's offset from the nominal
(middle) plane, growing toward the coverslip. The two pyramids have the
same level sizes, so a viewer tells them apart by this flag.

`volume_level_count` in `wr_dicom_list_series` counts the levels of every
pyramid of a series: an EDF pyramid and a Z-stack of 10 levels each count
20.

## API 2.3: advisory display rotation

`wr_slide_info` gains `slide_rotation`, `slide_rotation_source`,
`label_rotation` and `label_rotation_source`. They are appended, so a
2.0–2.2 caller's smaller `struct_size` doesn't receive them. The metadata
JSON gains `"slide_rotation"` and `"label_rotation"`, each
`{"degrees": 90, "source": "convention"}`.

- **Degrees:** 0, 90, 180 or 270, clockwise.
- **Source:** a `WR_ROTATION_SOURCE_*` value:
  - `FILE`: what the slide's file records;
  - `CONVENTION`: the format's usual layout, which can be wrong for a given
    slide;
  - `NONE` (and 0): nothing is known (the format says nothing, or the slide
    has no label).
- **What they're for:**
  - `slide_rotation` shows the slide landscape with its label on the left,
    as Aperio stores it;
  - `label_rotation` makes the label's text upright.

They're advisory (#37): wsireader never turns pixels, sizes or coordinates.

- **MIRAX:** the slide is stored portrait.
  - **Slide:** its `VIMSLIDE_SLIDE_ROTATION` when present, else 90 by
    convention. 360 is 0, so Mirax2.2-4, which records 360, stays portrait.
  - **Label:** 180 by convention, wrong for some slides (Mirax2.2-4's label
    is stored upright).
- **Other formats:** 0, `WR_ROTATION_SOURCE_NONE`.

```c
wr_slide_info si = {sizeof si};
wr_slide_info_get(s, &si);
if (si.slide_rotation_source != WR_ROTATION_SOURCE_NONE)
    view_rotate(si.slide_rotation);   /* 90 for a MIRAX slide without the key */
```

## API 2.4: how an EDF image was made

`wr_pyramid_info` gains `edf_focal_planes` and
`edf_focal_plane_spacing_microns`. They are appended, so a 2.0–2.3 caller's
smaller `struct_size` doesn't receive them. The metadata JSON's pyramids
gain `"edf_focal_planes"` and `"edf_focal_plane_spacing_microns"`.

For an extended-depth-of-field pyramid, they give the number of focal
planes the scanner combined into it and the distance between them in
microns (#96). These planes were combined, not stored: `focal_plane_count`
counts the planes a pyramid stores, and is 1 for an EDF pyramid.

- **DICOM:** Number of Focal Planes (0048,0013) and Distance Between Focal
  Planes (0048,0014). PS3.3 C.8.12.4 requires both when Extended Depth of
  Field is YES, so a writer copying the image as EDF needs them. The
  3DHISTECH Z-stack's EDF image: 5 planes, 1 µm apart.
- **0** when the pyramid isn't EDF, when the file doesn't record a value, or
  when its levels record different ones.
- **Other formats:** 0.

## API 2.5: QPTIFF

`WR_FORMAT_QPTIFF` (14) is a PerkinElmer (now Akoya) Vectra QPTIFF scan
(#13); the metadata JSON's `"format"` is `"qptiff"`. No layout changes.

- **Brightfield:** one RGB plane.
- **Fluorescence:** one gray plane per band (`wr_plane_get(s, 0, c, 0)`),
  with the band's name and color in `wr_channel_info`, and its exposure
  time in µs as the channel's `qptiff.exposure_time` property in the
  metadata JSON. `wr_render_composite` and `wr_thumbnail` show the bands
  together, as for OME-TIFF channels.
- **The coarsest level is stored in strips:** wsireader cuts it into tiles,
  so `wr_tile_raw` returns a re-encoded tile and `wr_tile_location_get`
  gives `WR_ERR_NOT_STORED`.
- **inForm component exports** (unmixed float32 components in the same
  container) don't open: `WR_ERR_FORMAT`.

## API 2.6: focal-plane spacing unknown

`wr_pyramid_info` gains `focal_plane_spacing_unknown`, appended, so a
2.0–2.5 caller's smaller `struct_size` doesn't receive it. The metadata
JSON's pyramids gain `"focal_plane_spacing_unknown"` (a boolean, so the
JSON never needs a NaN).

It is 1 when the file gives the focal planes' order but not their spacing
(#125). Every `wr_focal_plane_info.offset_microns` is then 0 and means
nothing: tell the planes apart by `z`, and don't use the offsets as
distances. A writer that needs the spacing (DICOM's Spacing Between
Slices) must refuse or ask for it.

- **OME-TIFF:** a Z-stack without `PhysicalSizeZ`, which the schema makes
  optional. Bio-Formats writes none when it converts a DICOM Z-stack. A
  `PhysicalSizeZ` the file gives but that can't be used (0, negative, a unit
  wsireader can't convert) is still refused.
- **0** when the spacing is known, and for a pyramid with one focal plane.
- **Other formats:** 0; a DICOM Z-stack without spacing is refused.

## API 2.7: scanned regions

`wr_pyramid_info` gains `region_count` (at least 1), and
`wr_region_info_get(s, pyramid, r, out)` gives region `r` as `x`, `y`,
`width` and `height` in level-0 pixels (`wr_region_info`, a new struct of
20 bytes, frozen at 2.7). `reserved0` names the 4 bytes of tail padding the
2.6 layout had, so `region_count` starts at 2.6's size (56); `reserved1`
leaves 2.7 without tail padding, so a later field can follow at its size
(64). Both are always 0. The metadata JSON's pyramids gain `"regions"`, a
list of `{"x", "y", "width", "height"}` (#145).

- **Several regions:** a multi-region Leica SCN (its main scans) or a BIF
  with several scanned areas of interest. The rest of level 0 was never
  imaged, and region reads return background there.
- **One region covering level 0:** a slide scanned as one area, and every
  format that records no regions.
- **At another level,** scale each axis by that level's size over level 0's
  (`wr_level_info` width and height), not by `downsample`, which is the
  width's ratio: the edges then land within about a pixel.

## API 2.8: JPEG splice and JPEG XL reconstruction

Six byte functions for reversible JPEG XL archives, taking no handle
(#156): recompress a stored JPEG tile as JPEG XL with JPEG reconstruction
data, and later get the stored tile back byte for byte. Outputs use the
usual size query.

- **`wr_jpeg_splice(prefix, body)`:** a stored tile with its level's
  `wr_tile_prefix` spliced in before its first FF DA. This is the operation
  `wr_tile_prefix` describes, so `wr_tile_raw` is
  `wr_jpeg_splice(prefix, located bytes)`.
- **`wr_jpeg_unsplice(prefix, jpeg)`:** the reverse, byte for byte.
  `WR_ERR_CORRUPT` unless `prefix` sits right before `jpeg`'s first SOS,
  and when two bodies splice to `jpeg`: a prefix starting with a DA byte
  can do that, a prefix of marker segments can't.
- **`wr_jpeg_referenced_tables(prefix, tile)`:**
  - **Result:** `prefix` with only the DQT and DHT tables the tile's frame
    and scans use and the tile doesn't define before its frame header.
    Other segments, such as Aperio's Adobe APP14, stay.
  - **Why:** libjxl can't keep reconstruction data for a JPEG that defines
    an unused quantization table differing from the used one. Philips TIFF
    and ImageScope SVS tables do.
  - **Measured:** on the local samples, the full splice of their tiles
    failed to recompress with reconstruction data, and the referenced
    splice reconstructed byte for byte (1,052 tiles of 263 JPEG levels).
  - **Restoring:** `tile` may be the stored tile or the JPEG spliced from
    it, with the same result. So to restore, compute the tables again from
    the reconstructed JPEG and `wr_jpeg_unsplice` them.
- **`wr_jpegxl_reconstruct(src, width, height)`:** the JPEG a JPEG XL
  codestream was recompressed from, from its JPEG reconstruction data (a
  `jbrd` box).
  - **Expected size:** `width` × `height` is the JPEG's size, known apart
    from `src`: the stored tile's (DZI and SZI edge tiles are smaller than
    the level's tile size) or one recorded when archiving, never the JPEG
    XL header's. A codestream declaring another, or reconstruction data
    declaring more marker bytes than the JPEG may hold (16 bytes per
    pixel, plus 16 per input byte, plus 1 MiB), is refused before libjxl
    runs: libjxl allocates for what a file declares, partly outside its
    memory budget. A width or height outside 1 to 65535 is `WR_ERR_ARG`.
  - **No reconstruction data:** `WR_ERR_UNSUPPORTED`; the library never
    decodes and re-encodes instead.
  - **Other errors:** `WR_ERR_UNSUPPORTED` for a JPEG past the limit,
    `WR_ERR_CODEC` in a build without JPEG XL or with a libjxl older than
    0.13, and `WR_ERR_CORRUPT` for a damaged codestream, another size, or
    a digest mismatch.
  - **Versions:** needs libjxl 0.13 or later. libjxl 0.11 and 0.12 rebuild
    some JPEGs wrongly with no error, so with one of them it's
    `WR_ERR_CODEC` (#166). The release libraries link libjxl 0.13.
  - **Digest:** a container with a JPEG digest (`wr_jpegxl_add_digest`) is
    checked against it, and a JPEG other than the one it names is
    `WR_ERR_CORRUPT`. The digest guards against accidental damage, not
    tampering: it isn't keyed, and a container whose digest was taken out
    reconstructs unchecked.
  - **Sizes:** each size query reconstructs, so pass a buffer of a few
    times `src_len` first. On the local samples a JPEG was typically 1.2 to
    2 times its JPEG XL, and up to 35 times for a near-blank tile.
- **`wr_jpegxl_add_digest(jxl, jpeg)`:** `jxl` with a 65-byte `uuid` box
  before its codestream recording the length and SHA-256 of `jpeg`, the
  JPEG it was recompressed from; JPEG XL readers skip it. Its layout:
  size 65 (4 bytes, big-endian), `uuid`, the UUID
  `b22143d6-8b31-4365-b84e-72841a5354c0`, version 1 (1 byte), the JPEG's
  length (8 bytes, big-endian) and its SHA-256 (32 bytes). A container with
  a digest of `jpeg` already comes back unchanged; one with a digest of
  another JPEG is `WR_ERR_CORRUPT`, one without reconstruction data
  `WR_ERR_UNSUPPORTED`.
- **`wr_jpegxl_has_reconstruction(src, &out)`:** 1 when `src` carries the
  reconstruction data libjxl looks for (one `jbrd` box before the
  codestream ends, with `ftyp` second), from the boxes alone. Tells "no
  reconstruction data" apart from a refusal, before reconstructing. A
  `jbrd` box placed inside the first frame also gives 1, though libjxl
  doesn't use it; libjxl's encoder never puts it there.

A NULL input with a nonzero length is `WR_ERR_ARG`.

## API 2.9: tile_max_bytes without reading the file

`wr_level_info_get` no longer indexes a DICOM level whose instance has no
offset table to fill `tile_max_bytes` (#213). Indexing reads every frame's
8-byte item header: 0.6 s for a level of 116,000 frames from the disk
cache, several seconds cold. Such a level reports `tile_max_bytes` as 0
(unknown) until its first tile read indexes it, and from then on its bound.
Every other level reports it as before.

- **`wr_level_tile_max_bytes(level, &out)`:** the bound, indexing the
  level if it has to. Call it only when a buffer must be sized before any
  tile is read.
- **Otherwise:** `wr_tile_raw`'s size query sizes each read, and a viewer
  listing levels at open pays nothing.

## API 2.10: DICOM indexes outlive the slide

A DICOM level indexed on its first tile read keeps its index after
`wr_close` (#220). The library holds it in a cache shared by the process, so
opening the same file again reads back three of its item headers rather than
every frame's, and the level's `tile_max_bytes` is known at open. On a WG-26 Pramana series (9 levels,
116,000 frames at level 0), the first tile of every level took 830 ms with
the file in the OS file cache, and 0.5 ms in total when the series was
opened again.

- **Reuse:** an index is used only for the same file. Its path, size and
  modification time, SOP Instance UID and transfer syntax must match, and
  the item headers of its first, middle and last frames are read back first.
  Otherwise the level is indexed again.
- **Memory:** 4 bytes per frame, 0.5 MB for 116,000 frames, within a limit
  of 64 MiB by default. The least recently used indexes go first.
- **Controls:** `wr_dicom_index_cache_memory_set(bytes)` sets the limit (0
  turns the cache off, a negative value restores the default);
  `wr_dicom_index_cache_memory_get(&bytes)` reads it; and
  `wr_dicom_index_cache_clear()` empties the cache. The
  `WSIREADER_DICOM_INDEX_CACHE_MEMORY` environment variable (bytes) sets the
  default.
- **On disk (off by default):** `wr_dicom_index_cache_dir_set(dir)` also
  writes each index to `dir`, one file per instance, so other processes
  that use the folder skip the walk too. A viewer can index slides ahead of
  time, and the next session opens them indexed.
  - **The folder:** `wr_dicom_index_cache_default_dir` gives the per-user
    one, `<user cache folder>/wsireader/dicom-index` (`%LocalAppData%` on
    Windows). Give the cache a folder of its own: it deletes only its own
    files, but counts and evicts them as if it owned the folder. NULL or
    `""` turns it off; `wr_dicom_index_cache_dir_get` reads it.
  - **Entries:** checked as in memory, deleted when they fail, and kept
    when the slide can't be read just now. They hold 4 bytes per frame and
    no path or UID in readable form, only a hash of them with the file's
    size and time; someone who knows a slide's path can still tell it was
    cached.
  - **Limit:** `wr_dicom_index_cache_disk_set(bytes)`, 256 MiB by default,
    least recently used deleted first; `wr_dicom_index_cache_disk_get`
    reads it. `wr_dicom_index_cache_clear` empties the folder too.
  - **Environment:** `WSIREADER_DICOM_INDEX_CACHE_DIR` and
    `WSIREADER_DICOM_INDEX_CACHE_DISK` set the defaults.
  - **Measured** on the same series: a second process opened it with every
    level indexed, its first tiles in 0 ms in total; reading the 9 entries
    (622 KB) added a few ms to the open.

## API 2.11: is a level indexed?

`wr_level_index_state(level, &state)` says whether a level's tile positions
are known, reading nothing (#220). It gives a `WR_INDEX_*` value:

| State | Meaning |
|---|---|
| `WR_INDEX_NOT_NEEDED` | The file gives them: every level of every format but DICOM, and DICOM levels with an offset table or native (uncompressed) Pixel Data. |
| `WR_INDEX_BUILT` | Indexed by an earlier read of this slide, or from the frame-index cache at `wr_open`. |
| `WR_INDEX_NEEDED` | The first tile read or `wr_level_tile_max_bytes` indexes it first; also while that runs. |
| `WR_INDEX_FAILED` | Indexing ran and failed: the file is damaged, or couldn't be read at that moment (a network drive's hiccup). Reads of the frames it covers fail until the slide is opened again. |

A viewer that indexes slides ahead of time skips the levels that aren't
`WR_INDEX_NEEDED`, indexes the others, and can show its progress from the
states.

**Stopping partway:** `wr_level_index(level, &cancel)` indexes a level that
needs it, checking `cancel` as it reads, about every 2 ms; any other level
returns at once. Another thread sets `cancel` nonzero to stop it: when the
user starts viewing tiles, or before `wr_close`, which waits for calls in
flight. A stopped walk returns `WR_ERR_CANCELLED` (-13) and leaves the level
`WR_INDEX_NEEDED`; the next tile read or `wr_level_index` starts over, except
that the files of a concatenation already walked keep their index (#220).
`NULL` indexes without a flag, as `wr_level_tile_max_bytes` does.

## 16-bit channels

A fluorescence OME-TIFF whose channels are 16-bit (`uint16`, e.g. a CyCIF
scan) has one 16-bit gray plane per channel: `wr_plane_info` gives `samples`
1, `bits` 16, and `wr_channel_info.bits_stored` (and `bits_stored` in
`wr_metadata_json`) the significant bits, 16 unless the file says fewer.
The API is unchanged; only the pixel format differs.

- **Native reads** (`wr_tile_decoded`, `wr_tile_stitched`, `wr_read_region`,
  `wr_read_region_scaled`) return `samples` 1, `bits` 16: one little-endian
  `uint16` per pixel, in the file's units. `stride` is in bytes, at least
  `2 * width` (the tight default), so a buffer takes
  `stride * (height - 1) + 2 * width` bytes. Size queries report that
  layout. Out-of-image pixels are 0.
- **RGB16:** `samples = 3, bits = 16` returns the gray value replicated
  (`stride` at least `6 * width`).
- **Refused** with `WR_ERR_UNSUPPORTED`, for a size query too: any 8-bit
  request (16 bits never narrow to 8) and `4 × 16` (there is no 16-bit RGBA).
- **Scaled reads** resample the 16-bit samples, computed wide and clamped
  to 65,535.
- **`wr_macro`** is RGB at the default plane's bit depth: 3 × 16 on such a
  slide (the gray tissue replicated, background 0), so a `3 × 8` request
  fails. **`wr_thumbnail`** is the slide's 8-bit RGB composite, as for 8-bit
  channels; display defaults and composites of 16-bit channels are the Go
  library's, passed through unchanged, with windows in stored 16-bit units.
  `wr_display_defaults` gives `min`/`max` as the coarsest level's actual
  minimum and maximum, since 16-bit signal rarely spans 0–65,535.
- **`WR_DECODE_SRGB`** is a no-op, as on every gray plane.

```c
wr_plane pl;  wr_plane_get(s, 0, c, 0, &pl);
wr_plane_info pli = {sizeof pli};
wr_plane_info_get(pl, &pli);                        /* samples 1, bits 16 */
wr_level lv;  wr_level_get(pl, 0, &lv);
wr_pixels px = {sizeof px};
wr_read_region(lv, 0, 0, 512, 512, NULL, &px);      /* size query: stride 1024 */
px.capacity = (size_t)px.stride * px.height;
px.data = malloc(px.capacity);
wr_read_region(lv, 0, 0, 512, 512, NULL, &px);
uint16_t v = (uint16_t)(px.data[0] | px.data[1] << 8);  /* little-endian */
```

## DICOM series

A folder of `.dcm` files can hold several slides, one DICOM series each.
`wr_dicom_list_series(path, dst, capacity, out_len)` lists them without
opening anything: a JSON object `{"api_version": [2, minor], "series": [...]}`
with each series' UIDs, container / specimen identifiers, accession number,
series description and number, instance and VOLUME-level counts, roles, an
`open_path` and a `dominant` flag (the series `wr_open(folder)` picks). To
open one, set `wr_open_opts.dicom_series_uid`; NULL or `""` keeps the default.
A non-DICOM path gives `WR_ERR_FORMAT`, a series that isn't there (or a `.dcm`
of another series) `WR_ERR_RANGE`. An opened DICOM slide's `wr_metadata_json`
`properties` include `dicom.series_count`. Schema and rules:
[`docs/formats/dicom.md`](../docs/formats/dicom.md#listing-and-choosing-a-series).

## BMP tiles

`WR_COMPRESSION_BMP` (12, since API 1.5) is a level or associated image stored
as an uncompressed Windows bitmap: MIRAX slides written with `IMAGE_FORMAT =
BMP24` (#40). `wr_tile_raw` returns the BMP file; decoded reads work in every
build.

## Tile locations

For serving stored tiles straight from object storage with one range read.
`wr_tile_location_get(lv, x, y, &loc)` fills a `wr_tile_location` with
`source`, `offset` and `length`: the tile's stored bytes are `length` bytes at
`offset` of file `wr_source_path(s, source, ...)` (`wr_source_count` gives the
number of files). Paths are relative to the path given to `wr_open` (its
folder, when that is a file), with forward slashes.

When `wr_tile_prefix(lv, ...)` returns bytes (shared JPEG tables: SVS JPEG,
generic TIFF, legacy BIF, Philips), splice them in before the body's first SOS
marker (`FF DA`) to get exactly `wr_tile_raw`; otherwise the bytes are the
tile. Tiles wsireader builds (every NDPI level, blank fills, one-frame
OME-TIFF levels, levels assembled from strips: OME-TIFF, QPTIFF) and bare DZI
give `WR_ERR_NOT_STORED` (-12); empty cells `WR_ERR_SPARSE`.

## Dev build

Needs cgo, the codec libraries the Go library uses, and lcms2 (`pkg-config lcms2`).

```sh
make capi                                  # sync tests + build/libwsireader.{so,dylib,dll}
make capi-smoke SLIDE=path/to/slide.svs    # + C smoke and close-race tests
```

This dev build links codecs and lcms2 dynamically.

## Release builds

Each `v*` release of wsireader has a libwsireader archive per platform
attached, plus a `SHA256SUMS` file:

| Archive | Library |
|---|---|
| `libwsireader-<v>-linux-x86_64.tar.gz`, `-linux-aarch64` | `lib/libwsireader.so` (glibc ≥ 2.28, manylinux_2_28) |
| `libwsireader-<v>-macos-arm64.tar.gz`, `-macos-x86_64` | `lib/libwsireader.dylib` (install name `@rpath/libwsireader.dylib`; macOS ≥ 11.0 arm64, ≥ 10.13 x86_64) |
| `libwsireader-<v>-windows-x86_64.zip` | `bin/libwsireader.dll`, `lib/libwsireader.lib` (MSVC import library), `lib/libwsireader.def` |

Each has `include/wsireader.h`, `LICENSE`, `NOTICE`, this README and
`licenses/` (notices for every statically linked library). The libraries are
self-contained. The six codecs and lcms2 are linked in statically, and each
library depends only on the OS. AVIF decodes through dav1d; no AV1 encoder
is linked in. Dependencies:
- Linux: libc, libm, libpthread, libdl, librt, libstdc++, libgcc_s.
- macOS: `/usr/lib` and system frameworks.
- Windows: DLLs in `System32` only, with the MinGW C/C++ runtime linked in, so
  an MSVC program links `libwsireader.lib` and ships `libwsireader.dll` beside it.

The `libwsireader` workflow (`.github/workflows/libwsireader.yml`) builds them
with `scripts/build-release.sh`. That script runs the Go tests, builds
against the vcpkg static triplets through `pkg-config --static`
(`tools/pkgconfig-static`), and fails unless every `libwsireader.def` function
is exported, only OS libraries are linked, and no AV1 encoder is linked in.
The workflow then runs `test/smoke.c` and `test/threads.c` against the
packaged library; on Windows the smoke test is compiled by MSVC and run with
nothing but the DLL and `System32` on `PATH`. The same workflow builds and
tests (without attaching anything) on pull requests that touch `capi/` or its
build inputs.

To attach archives to an existing release, run the workflow by hand with
`release_tag` set. To build locally, install the codecs with
`vcpkg install --triplet <triplet> --x-feature=capi
--overlay-triplets=.github/vcpkg-triplets` and run
`capi/scripts/build-release.sh <version> <platform> vcpkg_installed/<triplet> dist`.

## Changing the API

1. Edit `wsireader.h` and the matching `//export` function. Append to structs;
   never reorder or remove fields, and never renumber constants.
2. Bump `WR_API_VERSION_MINOR` (additive) in both `wsireader.h` and `version.go`.
   A field appended to a struct must start past its frozen layout's size
   (`internal.h`). A new struct gets a frozen copy (`wr__<name>_v2_<minor>`),
   a `WR__SAME_PREFIX` assertion and a minimum `struct_size` in `capi.go`;
   `header_test.go` checks all three.
3. Run `go test -run TestDefFile -update .` to regenerate `libwsireader.def`,
   then `go test .`.

A breaking change bumps `WR_API_VERSION_MAJOR` and may reset the frozen
layouts, as 2.0 did.
