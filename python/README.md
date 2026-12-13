# wsireader (Python)

numpy-first Python bindings for [wsireader](https://github.com/WSILabs/wsireader),
a whole-slide-image tile reader.

```python
from wsireader import Slide

with Slide("slide.svs") as s:
    print(s.format, s.mpp, s.magnification)
    region = s.levels[0].read_region(0, 0, 1024, 1024)   # -> numpy (H, W, 3) uint8
    raw = s.levels[0].tile(0, 0)                          # -> bytes (compressed)
    label = s.associated_images["label"]                 # -> numpy
    thumb = s.thumbnail(width=1024)                       # -> numpy
```

Decoded pixels are `numpy` `uint8` arrays shaped `(H, W, 3)` (RGB) or
`(H, W, 4)` when you pass `rgba=True`; raw tiles are compressed `bytes`. Every
error is an `WSIReaderError`. Requires Python ≥ 3.10 and `numpy`.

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
| `levels` | `list[Level]` | Pyramid levels, finest first (`levels[0]` = full res). |
| `associated_images` | `Mapping[str, np.ndarray]` | Lazy `{name: decoded array}` (e.g. `"label"`, `"macro"`, `"thumbnail"`), as decoded. |
| `associated_info` | `dict[str, dict]` | Per name: `index`, `type`, `size`, `compression`, and (libwsireader API 1.2+) `color_source` (`"own"`/`"slide"`/`"none"`) and `icc_size`. |

| Method | Returns | Description |
|--------|---------|-------------|
| `thumbnail(width=None, height=None)` | `np.ndarray (H,W,3)` | Whole-slide thumbnail fit to the box (default width 1024). |
| `macro(width=None, height=None)` | `np.ndarray (H,W,3)` | Synthesized pseudo-macro at true physical size. |
| `associated_image(name, rgba=False, srgb=False)` | `np.ndarray (H,W,3\|4)` | Decode an associated image. `srgb=True` converts an image with its own ICC profile (e.g. a DICOM label), or with the slide's one built from the pyramid (an Aperio SVS thumbnail); others are returned as decoded; needs libwsireader API 1.2. |
| `check_associated_srgb(name)` | `None` | Raises `WSIReaderError` if `associated_image(name, srgb=True)` would. |
| `close()` | `None` | Release the handle (also on context exit / GC). |

### `Level`

A pyramid level, from `slide.levels[i]` (not constructed directly).

| Attribute | Type | Description |
|-----------|------|-------------|
| `index` | `int` | Level index (`0` = full resolution). |
| `size` | `tuple[int, int]` | `(width, height)` in pixels. |
| `tile_size` | `tuple[int, int]` | `(tile_width, tile_height)`. |
| `grid` | `tuple[int, int]` | `(columns, rows)` of the tile grid. |
| `downsample` | `float` | Linear downsample vs. level 0. |
| `overlapping` | `bool` | Tiles overlap (use `read_region`, not tile assembly). |
| `tiff_tags` | `list[dict] \| None` | Raw TIFF tags, or `None`. |

| Method | Returns | Description |
|--------|---------|-------------|
| `tile(x, y)` | `bytes` | Raw compressed tile bitstream — no decode. |
| `decoded_tile(x, y, rgba=False)` | `np.ndarray (H,W,3\|4)` | Decode one tile. Edge tiles may be smaller than `tile_size`. |
| `read_region(x, y, w, h, rgba=False)` | `np.ndarray (h,w,3\|4)` | Decode an arbitrary region (this level's pixel space). |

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
folder holds), among others. Both functions need libwsireader API 1.2 or
later; an older library raises `WSIReaderError`. `open` isn't in `__all__`,
so `from wsireader import *` doesn't shadow the builtin.

### `WSIReaderError`

Exception raised for any binding error — open failures, out-of-range
tiles/regions, unavailable codecs, or use of a slide after `close()`.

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
The tests need a slide: set `WSIREADER_TESTDIR`, or put one under the repo's
`sample_files/`; `test_parity.py` also needs Go on `PATH`.

CI runs this suite on every pull request (Linux dev build), and the `Wheels`
workflow runs it against each installed wheel on all five platforms.

Wheels bundle the libwsireader release build (`capi/scripts/build-release.sh`,
the same library as the GitHub release archives): all six codecs and lcms2 are
linked in statically, it depends only on the OS, and its third-party notices
ship in `wsireader/licenses/`.
