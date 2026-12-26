# wsireader (Python)

numpy-first Python bindings for [wsireader](https://github.com/WSILabs/wsireader),
a whole-slide-image tile reader.

```python
from wsireader import Slide

with Slide("slide.svs") as s:
    print(s.format, s.mpp, s.magnification)
    level = s.default.levels[0]                          # full resolution
    region = level.read_region(0, 0, 1024, 1024)         # -> numpy (H, W, 3) uint8
    raw = level.tile(0, 0)                               # -> bytes (compressed)
    overview = s.default.read_region_scaled(0, 0, *level.size, out_w=512, out_h=384)
    label = s.associated_images["label"]                 # -> numpy
    thumb = s.thumbnail(width=1024)                      # -> numpy
```

A slide holds **pyramids** (imaged areas: most slides have one, multi-image
OME-TIFF several). A pyramid holds **planes**, one per channel `c` and focal
plane `z`, which share one level geometry; a plane holds **levels**
(resolutions). A brightfield pyramid has one RGB plane, and `s.default` is
pyramid 0's: `s.pyramids[i].plane()` reaches the others. A fluorescence
pyramid has one gray plane per channel (see
[Channels and composites](#channels-and-composites)), and a Z-stack
(OME-TIFF, DICOM) one per (channel, focal plane): `pyr.plane(c, z)`, with
`pyr.focal_planes[z].offset_microns` from the nominal plane, the middle one
(neither format marks one in focus). A DICOM series that also stores an
extended-depth-of-field image of the stack opens it as pyramid 0
(`extended_depth_of_field`), and the Z-stack as pyramid 1.

Decoded pixels are `numpy` arrays in the plane's native format: dtype `uint8`
for 8-bit samples and little-endian `uint16` for 16-bit ones, shaped `(H, W)`
for one sample per pixel and `(H, W, samples)` otherwise. Brightfield reads
return `(H, W, 3)` `uint8` and fluorescence channel reads `(H, W)` `uint8`,
or `uint16` for a 16-bit channel; `rgba=True` gives `(H, W, 4)` `uint8` for
8-bit planes (a gray value replicated, alpha 255) and raises
`WSIReaderError` on a 16-bit one (see [16-bit channels](#16-bit-channels)).
Raw tiles are compressed `bytes`. Every error is a `WSIReaderError`.
Requires Python ≥ 3.10, `numpy`, and libwsireader API 2.x (bundled in the
wheels); `display_defaults` and `render_composite` need 2.1 and raise
`WSIReaderError` on a 2.0 library.

Moving from the binding for libwsireader 1.x: `s.levels` is now
`s.default.levels`, and `s.levels[i]` is `s.default.levels[i]` (or
`s.default.level(i)`); everything else on `Slide` and `Level` is unchanged.

## API reference

### `Slide(path, series_uid=None)`

Open a whole-slide image. Use as a context manager so the native handle is
always released. `path` is a filesystem path (or, for multi-file formats like
DICOM, a directory or member file). `series_uid` picks a DICOM series by its
Series Instance UID (see [DICOM series](#dicom-series)); by default a folder
opens its dominant series and a `.dcm` file its own.
`wsireader.open(path, series_uid=None)` does the same.

| Attribute | Type | Description |
|-----------|------|-------------|
| `format` | `str` | Detected format id (`"svs"`, `"ndpi"`, …). |
| `mpp` | `tuple[float, float] \| None` | Microns-per-pixel `(x, y)` at level 0. |
| `magnification` | `float \| None` | Objective magnification (e.g. `40.0`). |
| `properties` | `dict[str, str]` | Format/vendor metadata key/value pairs. |
| `slide_rotation` | `Rotation` | Advisory turn (`degrees` clockwise, `source` `"file"`/`"convention"`/`"none"`) meant to show the slide landscape with its label on the left; a `"file"` value is what the file records. MIRAX: its `VIMSLIDE_SLIDE_ROTATION` (360 is 0), else 90 by convention. Never applied to pixels. `Rotation()` (0, `"none"`) for other formats and libraries older than API 2.3. |
| `label_rotation` | `Rotation` | Advisory turn that makes the label's text upright. MIRAX: 180 by convention, wrong for some slides. `Rotation()` otherwise. |
| `pyramids` | `list[Pyramid]` | The slide's pyramids; most slides have one. |
| `default` | `Plane` | Pyramid 0's plane of channel 0 at the nominal focal plane: a brightfield slide's plane. |
| `sources` | `list[str]` | The files `Level.tile_location` indexes, relative to the opened path. |
| `associated_images` | `Mapping[str, np.ndarray]` | Lazy `{name: decoded array}` (e.g. `"label"`, `"macro"`, `"thumbnail"`), as decoded. |
| `associated_info` | `dict[str, dict]` | Per name: `index`, `type`, `size`, `compression`, `color_source` (`"own"`/`"slide"`/`"none"`) and `icc_size`. |

| Method | Returns | Description |
|--------|---------|-------------|
| `pyramid(i)` | `Pyramid` | `pyramids[i]`; raises `WSIReaderError` out of range. |
| `thumbnail(width=None, height=None, srgb=False)` | `np.ndarray (H,W,3)` | Thumbnail fit to the box (default width 1024): the default plane, or for fluorescence the composite of pyramid 0's channels with `display_defaults()`, `mode="add"` for up to 7 channels and `mode="max"` for more. |
| `macro(width=None, height=None, srgb=False)` | `np.ndarray (H,W,3)` | Synthesized pseudo-macro at true physical size; `uint16` when the default plane is 16-bit. |
| `associated_image(name, rgba=False, srgb=False)` | `np.ndarray (H,W,3\|4)` | Decode an associated image. `srgb=True` converts an image with its own ICC profile (e.g. a DICOM label), or with the slide's one built from the pyramid (an Aperio SVS thumbnail); others are returned as decoded. |
| `check_srgb()` | `None` | Raises `WSIReaderError` if `srgb=True` reads of the slide would. |
| `check_associated_srgb(name)` | `None` | Raises `WSIReaderError` if `associated_image(name, srgb=True)` would. |
| `close()` | `None` | Release the handle (also on context exit / GC). Its planes and levels then raise `WSIReaderError`. |

### `Pyramid`

One imaged area, from `slide.pyramids[i]` or `slide.pyramid(i)` (not
constructed directly).

| Attribute | Type | Description |
|-----------|------|-------------|
| `index` | `int` | Position in `slide.pyramids`. |
| `name` | `str` | The pyramid's name (OME-TIFF `<Image Name>`); `""` for single-image formats. |
| `channels` | `list[Channel]` | Channels, indexed by `Plane.c`; one RGB channel for brightfield. |
| `focal_planes` | `list[FocalPlane]` | Focal planes, indexed by `Plane.z`; one, at offset 0, without Z. |
| `nominal_focal_plane` | `int` | Index of the nominal (in-focus) focal plane. |
| `extended_depth_of_field` | `bool` | An extended-depth-of-field image, combined by the scanner from several focal planes. A DICOM series may store one beside a Z-stack of the same slide: it is then pyramid 0, the Z-stack pyramid 1. `False` from a library older than API 2.2. |
| `edf_focal_planes` | `int` | How an EDF image was made: the number of focal planes the scanner combined (DICOM Number of Focal Planes); combined, not stored. `0` when not EDF, not recorded, or from a library older than API 2.4. |
| `edf_focal_plane_spacing_microns` | `float` | The distance between those planes in µm (DICOM Distance Between Focal Planes); `0.0` when unknown, as above. |
| `focal_plane_spacing_unknown` | `bool` | `True` when the file gives the focal planes' order but not their spacing (an OME-TIFF Z-stack without `PhysicalSizeZ`): every offset is then `0.0` and means nothing; tell planes apart by `z`. `False` when known, with one focal plane, or from a library older than API 2.6. |
| `regions` | `list[Region]` | The areas the scanner imaged, in the file's order: at least one. One covering level 0 for a pyramid scanned as one area, for formats that record no regions, and from a library older than API 2.7. Leica SCN (main scans) and BIF (scanned areas of interest) can report several; the rest of level 0 was then never imaged, and region reads return background there. |
| `level_count` | `int` | Levels per plane. |
| `size` | `tuple[int, int]` | `(width, height)` of level 0, shared by every plane. |

| Method | Returns | Description |
|--------|---------|-------------|
| `plane(c=0, z=None)` | `Plane` | The plane of channel `c` at focal plane `z` (default: the nominal one); raises `WSIReaderError` when the pyramid has no such plane. The same object every time. |
| `display_defaults(z=None)` | `list[ChannelDisplay]` | Default display settings, one per channel; fluorescence only. See [Channels and composites](#channels-and-composites). |
| `render_composite(x, y, w, h, *, out_w, out_h, display=None, mode="add", z=None)` | `np.ndarray (out_h,out_w,3)` | The channels combined into RGB `uint8`: a region in level-0 pixels, resampled from the best level. |

A `Channel` has `name` (`""` when the file gives none), `samples` (3 for
RGB, 1 for a fluorescence channel), `bits_stored` (significant bits: 8, or
up to 16 for a 16-bit channel), `color` (`(r, g, b)` or `None`), `component`
and `properties`; a `FocalPlane` has `offset_microns`
(distance from the nominal plane). A `Region` has `x`, `y`, `width` and
`height` in level-0 pixels; at another level, scale each axis by that
level's size over level 0's (not by the downsample alone, the width's
ratio), and its edges land within about a pixel.

### `Plane`

One channel at one focal plane, from `slide.default` or `pyramid.plane(c, z)`.

| Attribute | Type | Description |
|-----------|------|-------------|
| `pyramid` | `Pyramid` | The pyramid it belongs to. |
| `c`, `z` | `int` | Its channel and focal plane. |
| `channel`, `focal_plane` | `Channel`, `FocalPlane` | `pyramid.channels[c]`, `pyramid.focal_planes[z]`. |
| `samples`, `bits` | `int` | Native pixel format (3 and 8 for brightfield, 1 and 8 or 16 for a fluorescence channel). |
| `levels` | `list[Level]` | Levels, finest first (`levels[0]` = full res). |

| Method | Returns | Description |
|--------|---------|-------------|
| `level(i)` | `Level` | `levels[i]`; raises `WSIReaderError` out of range. |
| `read_region_scaled(x, y, w, h, *, out_w, out_h, rgba=False, srgb=False, kernel="default")` | `np.ndarray (out_h,out_w[,3\|4])` | A region in level-0 pixels, resampled from the best level. `kernel`: `"default"`, `"nearest"`, `"bilinear"`, `"lanczos"` or `"box"`. |

### `Level`

One resolution of a plane, from `plane.levels[i]` (not constructed directly).

| Attribute | Type | Description |
|-----------|------|-------------|
| `plane` | `Plane` | The plane it belongs to. |
| `index` | `int` | Level index (`0` = full resolution). |
| `size` | `tuple[int, int]` | `(width, height)` in pixels. |
| `tile_size` | `tuple[int, int]` | `(tile_width, tile_height)`. |
| `grid` | `tuple[int, int]` | `(columns, rows)` of the tile grid. |
| `stitched_grid` | `tuple[int, int]` | `(columns, rows)` of the display grid `stitched_tile` reads. |
| `downsample` | `float` | Linear downsample vs. level 0. |
| `overlapping` | `bool` | Tiles overlap (use `read_region` or `stitched_tile`, not tile assembly). |
| `tiff_tags` | `list[dict] \| None` | Raw TIFF tags, or `None`. |

| Method | Returns | Description |
|--------|---------|-------------|
| `tile(x, y)` | `bytes` | Raw compressed tile bitstream — no decode. |
| `tile_location(x, y)` | `tuple[int, int, int] \| None` | `(source, offset, length)` of the tile's stored bytes in `slide.sources[source]`, or `None` when wsireader builds the tile (NDPI, blank fills, bare DZI) or the cell is empty. |
| `tile_prefix()` | `bytes` | Shared JPEG tables to splice in before the first SOS marker of located bytes; `b""` when tiles are self-contained. |
| `decoded_tile(x, y, rgba=False, srgb=False)` | `np.ndarray (H,W[,3\|4])` | Decode one stored tile, at full tile size (edge tiles are not cropped). |
| `stitched_tile(x, y, rgba=False, srgb=False)` | `np.ndarray (H,W[,3\|4])` | Display tile `(x, y)` of `stitched_grid`: overlapping frames composited (stitched BIF); `decoded_tile` elsewhere. |
| `read_region(x, y, w, h, rgba=False, srgb=False)` | `np.ndarray (h,w[,3\|4])` | Decode an arbitrary region (this level's pixel space); outside the level is white (0 on a fluorescence channel). |

Shapes: `(H, W, 3)` for brightfield, `(H, W)` for a fluorescence channel
(`uint16` when it is 16-bit), `(H, W, 4)` for an 8-bit plane with
`rgba=True`.

`srgb=True` converts pyramid pixels from the slide's ICC profile to sRGB; a
slide without a profile is returned as decoded, and one whose profile can't
be applied raises `WSIReaderError` (see `Slide.check_srgb`). On a
fluorescence channel or a composite it does nothing: those samples are
signal, not colors.

### Channels and composites

A fluorescence pyramid (OME-TIFF with one gray image per channel, e.g. a
multiplex immunofluorescence scan) has a `Channel` per fluorophore, with its
`name` and `color` from the file, and a gray `(H, W)` plane for each
(`uint8`, or `uint16` for 16-bit channels; see
[16-bit channels](#16-bit-channels)).
`render_composite` combines them into an RGB image the way a viewer shows
them:

```python
import wsireader

with wsireader.Slide("LuCa-7color.ome.tiff") as s:
    pyr = s.pyramids[0]
    for ch in pyr.channels:
        print(ch.name, ch.color)                       # DAPI (0, 0, 255), FITC (0, 255, 0), ...

    dapi = pyr.plane(c=0).levels[0].read_region(0, 0, 512, 512)   # (512, 512) uint8

    d = pyr.display_defaults()                         # one ChannelDisplay per channel
    d[1].end = 60                                      # brighten FITC
    d[3].visible = False                               # hide Texas Red
    w, h = pyr.size
    rgb = pyr.render_composite(0, 0, w, h, out_w=1024, out_h=1024 * h // w,
                               display=d)              # (out_h, 1024, 3) uint8
    peak = pyr.render_composite(0, 0, w, h, out_w=1024, out_h=1024 * h // w,
                                mode="max")            # defaults, "lighten"
```

A `ChannelDisplay` has `channel` (index into `pyr.channels`), `color`
(`(r, g, b)`, each 0–255), the display window `start`, `end` (in stored
units, 0–255 for 8 bits, 0–65,535 for 16), `min`, `max` (the data range,
the bounds of a window slider; the render doesn't use them) and `visible`.
Build your own (`ChannelDisplay(channel=2, color=(255, 0, 255), start=10,
end=80)`), or edit the defaults: the file's color (else a palette by index:
blue, green, red, cyan, magenta, yellow, white), a window from the 0.1st to
the 99.9th percentile of the channel's coarsest level, `min`, `max` = 0,
255 for an 8-bit channel and that level's actual minimum and maximum for a
16-bit one, visible. For a constant channel `end = start + 1`, which can be
one above `max` (an 8-bit channel constant at 255 gets `end` 256);
rendering is unaffected, but a slider over `[min, max]` should allow for
it.

`render_composite(x, y, w, h, *, out_w, out_h, display=None, mode="add",
z=None)` reads each visible entry's channel over the level-0 region as
`Plane.read_region_scaled` does (Lanczos; 0 outside the image). Then per
pixel and component `k`, in `display` order and in float64:

```
v   = clip((x - start) / (end - start), 0, 1)   # end <= start: v = 1 if x >= end else 0
c   = v * color[k]
acc = acc + c          # mode="add" (OMERO); mode="max": acc = max(acc, c) ("lighten")
out = min(255, floor(acc + 0.5))
```

`display=None` uses `display_defaults(z)`; an entry may repeat a channel, and
no visible entry renders black. `z` defaults to the nominal focal plane. A
`mode` other than `"add"` or `"max"`, or a color outside 0–255, raises
`ValueError`; a channel or `z` out of range, a non-positive size, or a
brightfield pyramid (RGB has no display window) raises `WSIReaderError`.
`Slide.thumbnail` of a fluorescence slide is this composite of pyramid 0
with the defaults, `mode="add"` for up to 7 channels and `mode="max"` for
more (adding many channels saturates: a 22-channel panel added is almost
all white).

### 16-bit channels

Some fluorescence OME-TIFFs store 16-bit channels (e.g. CyCIF scans). Their
planes have `samples == 1` and `bits == 16`, and every read returns the
samples in the file's units as `(H, W)` arrays of dtype `uint16`
(little-endian, `<u2`):

```python
with wsireader.Slide("XT375.ome.tif") as s:
    pyr = s.pyramids[0]
    print(pyr.channels[0].name, pyr.channels[0].bits_stored)      # DNA1 16
    lv = pyr.plane(c=0).levels[0]
    dna = lv.read_region(0, 0, 512, 512)                          # (512, 512) uint16
    tile = lv.decoded_tile(0, 0)                                  # (1024, 1024) uint16
    small = pyr.plane(c=0).read_region_scaled(0, 0, *pyr.size, out_w=256, out_h=214)
```

`read_region`, `decoded_tile`, `stitched_tile` and `read_region_scaled` all
return `uint16`; scaled reads resample the 16-bit values (computed wide,
clamped to 65,535), and pixels outside the image are 0. `Channel.bits_stored`
gives the significant bits (16 unless the file says fewer). `rgba=True`
raises `WSIReaderError` on a 16-bit plane: there is no 16-bit RGBA, and 16
bits don't narrow to 8. For RGB, replicate the gray plane yourself
(`np.repeat(a[..., None], 3, axis=2)`). `srgb=True` does nothing, as on every
fluorescence channel. `Slide.macro` of such a slide is `(H, W, 3)` `uint16`
(the default plane's gray replicated); `Slide.thumbnail` is the 8-bit
composite, as for 8-bit channels. `display_defaults` and `render_composite`
take 16-bit channels: windows are in stored 16-bit units, and the default
`min`, `max` are the coarsest level's actual minimum and maximum, since
16-bit signal rarely spans 0–65,535.

### DICOM series

A folder of `.dcm` files can hold several slides, one DICOM series each.
`wsireader.dicom_list_series(path)` lists them without opening any, as a
list of dicts sorted by `series_uid`:

```python
import wsireader

for s in wsireader.dicom_list_series("case_folder"):
    print(s["container_identifier"], s["series_uid"], s["dominant"])
    with wsireader.open("case_folder", series_uid=s["series_uid"]) as slide:
        ...
```

Each dict has `series_uid`, `study_uid`, `frame_of_reference_uid`,
`container_identifier` (the slide ID), `specimen_identifiers` (list),
`accession_number`, `series_description`, `series_number` (int or `None`),
`instance_count`, `volume_level_count`, `roles` (`"VOLUME"`, `"LABEL"`,
`"OVERVIEW"`, `"THUMBNAIL"`, in that order), `open_path` (a file that opens
this series), `dominant` (the series `Slide(folder)` opens), `manufacturer`,
`model` and `magnification` (float or `None`). Missing strings are `""`.
`path` may also be one `.dcm` file, which lists its own series.

Opening a UID that isn't in the folder, a `.dcm` of another series, or a
non-DICOM path with `series_uid` raises `WSIReaderError`. An opened DICOM
slide's `properties` include `dicom.SeriesInstanceUID`,
`dicom.ContainerIdentifier` and `dicom.series_count` (how many series the
folder holds), among others. `open` isn't in `__all__`, so
`from wsireader import *` doesn't shadow the builtin.

### JPEG tiles and JPEG XL reconstruction

For reversible JPEG XL archives (library API 2.8): recompress a stored JPEG
tile as JPEG XL with JPEG reconstruction data, and later get the stored tile
back byte for byte.

libjxl 0.11 and 0.12 rebuild another JPEG, with no error, from a 4:4:4 JPEG
that libjxl 0.13 recompressed with its defaults, which leave adaptive LF
smoothing on. Recompressed with smoothing off (libjxl 0.13's
`JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS` = 0, or `cjxl
--jpeg_reconstruction_lfs=0`; encoders before 0.13 always turn it off), a
JPEG comes back byte for byte on every libjxl. The wheels link libjxl 0.13.
Also add a JPEG digest when archiving (`jpegxl_add_digest`): reconstruction
checks it and raises `WSIReaderError` rather than return a JPEG other than
the one it names, whatever the cause. The digest guards against that and
accidental damage, not tampering: it isn't keyed, and a container whose
digest was taken out reconstructs unchecked.

| Function | Returns | Description |
|----------|---------|-------------|
| `jpeg_splice(prefix, body)` | `bytes` | The stored tile `body` with `prefix` (a level's `tile_prefix()`) spliced in before its first SOS; with the full prefix, `tile(x, y)`. |
| `jpeg_unsplice(prefix, jpeg)` | `bytes` | Undoes `jpeg_splice`, byte for byte. |
| `jpeg_referenced_tables(prefix, tile)` | `bytes` | `prefix` with only the JPEG tables the tile uses. Splice this before recompressing: libjxl can't keep reconstruction data for Philips or ImageScope tiles spliced with all their tables. `tile` may be the stored tile or the JPEG spliced from it. |
| `jpegxl_reconstruct(src, width, height)` | `bytes` | The JPEG a JPEG XL codestream was recompressed from. `width` and `height` are its expected size, known apart from `src`: the stored tile's (DZI and SZI edge tiles are smaller than the level's tile size) or one recorded when archiving, never the JPEG XL header's. Another size is refused before decoding. Raises `WSIReaderError` when there's no reconstruction data (it never re-encodes) or the JPEG isn't the one the container's digest names, and `ValueError` for a size outside 1 to 65535. |
| `jpegxl_add_digest(jxl, jpeg)` | `bytes` | `jxl` with a 65-byte box recording the length and SHA-256 of `jpeg`, the JPEG it was recompressed from, which `jpegxl_reconstruct` checks. |
| `jpegxl_has_reconstruction(src)` | `bool` | Whether `src` carries the reconstruction data libjxl looks for (one `jbrd` box before the codestream ends); reads only the container's boxes. |

```python
body = ...                                            # a stored tile
ref = wsireader.jpeg_referenced_tables(level.tile_prefix(), body)
jpg = wsireader.jpeg_splice(ref, body)                # recompress jpg as JPEG XL
jxl = wsireader.jpegxl_add_digest(jxl, jpg)
# ... later:
jpg = wsireader.jpegxl_reconstruct(jxl, *level.tile_size)
ref = wsireader.jpeg_referenced_tables(level.tile_prefix(), jpg)
assert wsireader.jpeg_unsplice(ref, jpg) == body
```

### `WSIReaderError`

Exception raised for any binding error — open failures, out-of-range
pyramids/planes/levels/tiles/regions, unavailable codecs, or use of a
slide, or its planes and levels, after `close()`.

Full docstrings are available via `help(wsireader.Slide)` in a REPL.

## Building from source (development)

The binding is pure Python (ctypes + numpy) over **libwsireader**, the
wsireader C API in [`capi/`](../capi). `build_dev.sh` builds it into the
package as `wsireader/libwsireader.{so,dylib,dll}`. That needs Go 1.25+, a C
compiler, the codec libraries (jpeg-turbo, openjpeg, openjph, jpeg-xl 0.11 or
later, libavif, libwebp) and lcms2. On macOS: `brew install jpeg-turbo openjpeg openjph jpeg-xl
libavif webp little-cms2 pkg-config`.

```sh
cd python && ./build_dev.sh && pip install -e . && pytest
```

Without openjph (e.g. Linux distro packages), build with `GOFLAGS=-tags=nohtj2k`.
On Windows, run it from Git Bash after `source scripts/devenv.sh`
([`docs/windows-dev.md`](../docs/windows-dev.md)). That dev library loads
the MinGW runtime DLLs (`libstdc++-6`, `libgcc_s_seh-1`, `libwinpthread-1`)
from winlibs' `mingw64/bin`, which Python doesn't search on `PATH`: call
`os.add_dll_directory()` on it before `import wsireader` (for pytest, from a
`sitecustomize.py` on `PYTHONPATH`). Wheels link the runtime in statically.
The tests need a slide: set `WSIREADER_TESTDIR`, or put one under the repo's
`sample_files/`; `test_parity.py` also needs Go on `PATH`.

CI runs this suite on every pull request (Linux dev build), and the `Wheels`
workflow runs it against each installed wheel on all five platforms.

Wheels bundle the libwsireader release build (`capi/scripts/build-release.sh`,
the same library as the GitHub release archives): all six codecs and lcms2 are
linked in statically, it depends only on the OS, and its third-party notices
ship in `wsireader/licenses/`.
