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
(resolutions). Today every pyramid has one RGB plane, and `s.default` is
pyramid 0's: `s.pyramids[i].plane()` reaches the others.

Decoded pixels are `numpy` arrays in the plane's native format: dtype `uint8`
for 8-bit samples and little-endian `uint16` for 16-bit ones, shaped `(H, W)`
for one sample per pixel and `(H, W, samples)` otherwise. Every plane today
is RGB, so reads return `(H, W, 3)` `uint8`, or `(H, W, 4)` with
`rgba=True`. Raw tiles are compressed `bytes`. Every error is a
`WSIReaderError`. Requires Python ≥ 3.10, `numpy`, and libwsireader API 2.x
(bundled in the wheels).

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
| `pyramids` | `list[Pyramid]` | The slide's pyramids; most slides have one. |
| `default` | `Plane` | Pyramid 0's plane of channel 0 at the nominal focal plane: a brightfield slide's plane. |
| `sources` | `list[str]` | The files `Level.tile_location` indexes, relative to the opened path. |
| `associated_images` | `Mapping[str, np.ndarray]` | Lazy `{name: decoded array}` (e.g. `"label"`, `"macro"`, `"thumbnail"`), as decoded. |
| `associated_info` | `dict[str, dict]` | Per name: `index`, `type`, `size`, `compression`, `color_source` (`"own"`/`"slide"`/`"none"`) and `icc_size`. |

| Method | Returns | Description |
|--------|---------|-------------|
| `pyramid(i)` | `Pyramid` | `pyramids[i]`; raises `WSIReaderError` out of range. |
| `thumbnail(width=None, height=None, srgb=False)` | `np.ndarray (H,W,3)` | Thumbnail of the default plane fit to the box (default width 1024). |
| `macro(width=None, height=None, srgb=False)` | `np.ndarray (H,W,3)` | Synthesized pseudo-macro at true physical size. |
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
| `level_count` | `int` | Levels per plane. |
| `size` | `tuple[int, int]` | `(width, height)` of level 0, shared by every plane. |

| Method | Returns | Description |
|--------|---------|-------------|
| `plane(c=0, z=None)` | `Plane` | The plane of channel `c` at focal plane `z` (default: the nominal one); raises `WSIReaderError` when the pyramid has no such plane. The same object every time. |

A `Channel` has `name` (`""` when the file gives none), `samples` (3 for
RGB, 1 for a fluorescence channel), `bits_stored`, `color` (`(r, g, b)` or
`None`), `component` and `properties`; a `FocalPlane` has `offset_microns`
(distance from the nominal plane).

### `Plane`

One channel at one focal plane, from `slide.default` or `pyramid.plane(c, z)`.

| Attribute | Type | Description |
|-----------|------|-------------|
| `pyramid` | `Pyramid` | The pyramid it belongs to. |
| `c`, `z` | `int` | Its channel and focal plane. |
| `channel`, `focal_plane` | `Channel`, `FocalPlane` | `pyramid.channels[c]`, `pyramid.focal_planes[z]`. |
| `samples`, `bits` | `int` | Native pixel format (3 and 8 for brightfield). |
| `levels` | `list[Level]` | Levels, finest first (`levels[0]` = full res). |

| Method | Returns | Description |
|--------|---------|-------------|
| `level(i)` | `Level` | `levels[i]`; raises `WSIReaderError` out of range. |
| `read_region_scaled(x, y, w, h, *, out_w, out_h, rgba=False, srgb=False, kernel="default")` | `np.ndarray (out_h,out_w,3\|4)` | A region in level-0 pixels, resampled from the best level. `kernel`: `"default"`, `"nearest"`, `"bilinear"`, `"lanczos"` or `"box"`. |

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
| `decoded_tile(x, y, rgba=False, srgb=False)` | `np.ndarray (H,W,3\|4)` | Decode one stored tile, at full tile size (edge tiles are not cropped). |
| `stitched_tile(x, y, rgba=False, srgb=False)` | `np.ndarray (H,W,3\|4)` | Display tile `(x, y)` of `stitched_grid`: overlapping frames composited (stitched BIF); `decoded_tile` elsewhere. |
| `read_region(x, y, w, h, rgba=False, srgb=False)` | `np.ndarray (h,w,3\|4)` | Decode an arbitrary region (this level's pixel space). |

`srgb=True` converts pyramid pixels from the slide's ICC profile to sRGB; a
slide without a profile is returned as decoded, and one whose profile can't
be applied raises `WSIReaderError` (see `Slide.check_srgb`).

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

### `WSIReaderError`

Exception raised for any binding error — open failures, out-of-range
pyramids/planes/levels/tiles/regions, unavailable codecs, or use of a
slide, or its planes and levels, after `close()`.

Full docstrings are available via `help(wsireader.Slide)` in a REPL.

## Building from source (development)

The binding is pure Python (ctypes + numpy) over **libwsireader**, the
wsireader C API in [`capi/`](../capi). `build_dev.sh` builds it into the
package as `wsireader/libwsireader.{so,dylib,dll}`. That needs Go 1.25+, a C
compiler, the codec libraries (jpeg-turbo, openjpeg, openjph, jpeg-xl, libavif,
libwebp) and lcms2. On macOS: `brew install jpeg-turbo openjpeg openjph jpeg-xl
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
