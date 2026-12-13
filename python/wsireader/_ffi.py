"""ctypes binding to libwsireader, the wsireader C API (capi/wsireader.h).

Loads the bundled libwsireader.<so|dylib|dll>, declares the functions the
facade uses, and marshals buffers to Python bytes / numpy arrays. Pure Python,
so the wheel is Python-version agnostic.

C API conventions this module relies on:
  - every call returns an int status (0 = OK, negative = WR_ERR_*); the
    message is the calling thread's wr_last_error();
  - the library never allocates for the caller: outputs go into buffers we
    provide, and a too-small one fails with WR_ERR_BUFFER and the needed size;
  - pixel reads fill an wr_image; structs start with struct_size.
"""

import ctypes
import glob
import json
import os

import numpy as np

from . import WSIReaderError

# ---- constants (capi/wsireader.h; frozen) ------------------------------------
WR_OK = 0
WR_ERR_BUFFER = -4
WR_ERR_RANGE = -5
WR_ERR_UNSUPPORTED = -10
WR_ERR_SPARSE = -11
WR_ERR_NOT_STORED = -12
WR_DECODE_SRGB = 1 << 0
WR_PIXEL_RGB8 = 0
WR_PIXEL_RGBA8 = 1
_API_MAJOR = 1
_api_minor = 0  # the loaded library's minor version; set by _check_api()


# ---- structs ------------------------------------------------------------------
class _OpenOpts(ctypes.Structure):
    _fields_ = [
        ("struct_size", ctypes.c_uint32),
        ("tile_w", ctypes.c_int32),
        ("tile_h", ctypes.c_int32),
        ("memory_budget", ctypes.c_int64),
        ("backing", ctypes.c_int32),
        ("corrupt_tile_policy", ctypes.c_int32),
        ("ndpi_no_synthesized_label", ctypes.c_int32),
        ("dicom_series_uid", ctypes.c_char_p),  # API 1.2
    ]


class _DecodeOpts(ctypes.Structure):
    _fields_ = [
        ("struct_size", ctypes.c_uint32),
        ("pixel_format", ctypes.c_int32),
        ("flags", ctypes.c_uint32),
        ("scale", ctypes.c_int32),
        ("kernel", ctypes.c_int32),
    ]


class _Image(ctypes.Structure):
    _fields_ = [
        ("struct_size", ctypes.c_uint32),
        ("data", ctypes.c_void_p),
        ("capacity", ctypes.c_size_t),
        ("stride", ctypes.c_int32),
        ("width", ctypes.c_int32),
        ("height", ctypes.c_int32),
        ("pixel_format", ctypes.c_int32),
        ("color_managed", ctypes.c_int32),
    ]


class _LevelInfo(ctypes.Structure):
    _fields_ = [
        ("struct_size", ctypes.c_uint32),
        ("width", ctypes.c_int32),
        ("height", ctypes.c_int32),
        ("tile_w", ctypes.c_int32),
        ("tile_h", ctypes.c_int32),
        ("grid_w", ctypes.c_int32),
        ("grid_h", ctypes.c_int32),
        ("stitched_grid_w", ctypes.c_int32),
        ("stitched_grid_h", ctypes.c_int32),
        ("overlap_mode", ctypes.c_int32),
        ("tile_overlap_x", ctypes.c_int32),
        ("tile_overlap_y", ctypes.c_int32),
        ("compression", ctypes.c_int32),
        ("downsample", ctypes.c_double),
        ("mpp_x", ctypes.c_double),
        ("mpp_y", ctypes.c_double),
        ("focal_plane", ctypes.c_double),
        ("tile_max_bytes", ctypes.c_uint64),
    ]


class _TileLocation(ctypes.Structure):  # API 1.4
    _fields_ = [
        ("struct_size", ctypes.c_uint32),
        ("source", ctypes.c_int32),
        ("offset", ctypes.c_int64),
        ("length", ctypes.c_int64),
    ]


class _AssociatedInfo(ctypes.Structure):
    _fields_ = [
        ("struct_size", ctypes.c_uint32),
        ("type", ctypes.c_char * 32),
        ("width", ctypes.c_int32),
        ("height", ctypes.c_int32),
        ("compression", ctypes.c_int32),
        # API 1.2; an older library leaves them 0 (WR_COLOR_SOURCE_UNKNOWN).
        ("color_source", ctypes.c_int32),
        ("icc_size", ctypes.c_uint64),
    ]


# ---- loading --------------------------------------------------------------------
def _load():
    here = os.path.dirname(os.path.abspath(__file__))
    hits = [h for h in sorted(glob.glob(os.path.join(here, "libwsireader.*")))
            if os.path.splitext(h)[1].lower() in (".so", ".dylib", ".dll")]
    if not hits:
        raise WSIReaderError(
            "wsireader native library not found; run python/build_dev.sh (dev) "
            "or install a wheel"
        )
    return ctypes.CDLL(hits[0])


_lib = _load()

_i32p = ctypes.POINTER(ctypes.c_int32)
_sizep = ctypes.POINTER(ctypes.c_size_t)
_u64 = ctypes.c_uint64
_i32 = ctypes.c_int32
_i64 = ctypes.c_int64


def _decl(name, *argtypes):
    fn = getattr(_lib, name)
    fn.restype = ctypes.c_int
    fn.argtypes = list(argtypes)
    return fn


_wr_api_version = _decl("wr_api_version", _i32p, _i32p)
_wr_last_error = _decl("wr_last_error", ctypes.c_char_p, ctypes.c_size_t, _sizep)
_wr_open = _decl("wr_open", ctypes.c_char_p, ctypes.c_void_p, ctypes.POINTER(_u64))
_wr_close = _decl("wr_close", _u64)
_wr_metadata_json = _decl("wr_metadata_json", _u64, ctypes.c_char_p, ctypes.c_size_t, _sizep)
_wr_level_info_get = _decl("wr_level_info_get", _u64, _i32, _i32, ctypes.POINTER(_LevelInfo))
_wr_associated_info_get = _decl("wr_associated_info_get", _u64, _i32, ctypes.POINTER(_AssociatedInfo))
_wr_tiff_tags_json = _decl("wr_tiff_tags_json", _u64, _i32, _i32, ctypes.c_char_p, ctypes.c_size_t, _sizep)
_wr_tile_raw = _decl("wr_tile_raw", _u64, _i32, _i32, _i32, _i32, ctypes.c_char_p, ctypes.c_size_t, _sizep)
_img_args = (ctypes.POINTER(_DecodeOpts), ctypes.POINTER(_Image))
_wr_tile_decoded = _decl("wr_tile_decoded", _u64, _i32, _i32, _i32, _i32, *_img_args)
_wr_read_region = _decl("wr_read_region", _u64, _i32, _i32, _i64, _i64, _i32, _i32, *_img_args)
_wr_thumbnail = _decl("wr_thumbnail", _u64, _i32, _i32, *_img_args)
_wr_macro = _decl("wr_macro", _u64, _i32, _i32, *_img_args)
_wr_associated_decode = _decl("wr_associated_decode", _u64, _i32, *_img_args)
_wr_color_management_available = _decl("wr_color_management_available", _i32p)
# API 1.1; missing from an older library.
_wr_srgb_check = _decl("wr_srgb_check", _u64) if hasattr(_lib, "wr_srgb_check") else None
# API 1.2; missing from an older library. An older library also converts
# associated images with the slide's profile, so associated srgb needs 1.2.
_wr_associated_srgb_check = (_decl("wr_associated_srgb_check", _u64, _i32)
                             if hasattr(_lib, "wr_associated_srgb_check") else None)
# API 1.2; missing from an older library.
_wr_dicom_list_series = (
    _decl("wr_dicom_list_series", ctypes.c_char_p, ctypes.c_char_p, ctypes.c_size_t, _sizep)
    if hasattr(_lib, "wr_dicom_list_series") else None
)
# API 1.4 (tile locations); missing from an older library.
if hasattr(_lib, "wr_tile_location_get"):
    _wr_tile_location_get = _decl("wr_tile_location_get", _u64, _i32, _i32, _i32, _i32,
                                  ctypes.POINTER(_TileLocation))
    _wr_tile_prefix = _decl("wr_tile_prefix", _u64, _i32, _i32, ctypes.c_char_p, ctypes.c_size_t, _sizep)
    _wr_source_count = _decl("wr_source_count", _u64, _i32p)
    _wr_source_path = _decl("wr_source_path", _u64, _i32, ctypes.c_char_p, ctypes.c_size_t, _sizep)
else:
    _wr_tile_location_get = _wr_tile_prefix = _wr_source_count = _wr_source_path = None


def _check_api():
    global _api_minor
    major, minor = _i32(), _i32()
    _wr_api_version(ctypes.byref(major), ctypes.byref(minor))
    if major.value != _API_MAJOR:
        raise WSIReaderError(
            f"wsireader needs libwsireader API {_API_MAJOR}.x, found {major.value}.{minor.value}"
        )
    _api_minor = minor.value


_check_api()


# ---- errors and buffers ---------------------------------------------------------
def _last_error():
    n = ctypes.c_size_t()
    _wr_last_error(None, 0, ctypes.byref(n))
    buf = ctypes.create_string_buffer(n.value + 1)
    _wr_last_error(buf, len(buf), ctypes.byref(n))
    return buf.value.decode("utf-8", "replace")


def _raise(rc, what):
    msg = _last_error() or f"wsireader: {what} failed"
    raise WSIReaderError(msg)


def _bytes_call(fn, args, guess=0, as_string=False):
    """Call a (dst, capacity, out_len) function; return the output bytes.

    Tries a guessed capacity first, then retries once with the reported size,
    so the common case is one call.
    """
    n = ctypes.c_size_t()
    extra = 1 if as_string else 0
    cap = guess
    if cap <= 0:
        rc = fn(*args, None, 0, ctypes.byref(n))
        if rc != WR_OK:
            _raise(rc, fn.__name__)
        cap = n.value + extra
    for _ in range(2):
        buf = ctypes.create_string_buffer(max(cap, 1))
        rc = fn(*args, buf, cap, ctypes.byref(n))
        if rc == WR_OK:
            return buf.raw[: n.value]
        if rc != WR_ERR_BUFFER:
            _raise(rc, fn.__name__)
        cap = n.value + extra
    _raise(rc, fn.__name__)


def _decode_opts(rgba, srgb=False):
    o = _DecodeOpts()
    o.struct_size = ctypes.sizeof(_DecodeOpts)
    o.pixel_format = WR_PIXEL_RGBA8 if rgba else WR_PIXEL_RGB8
    o.flags = WR_DECODE_SRGB if srgb else 0
    return o


def _image_call(fn, args, rgba, guess=None, srgb=False):
    """Call an wr_image-filling function; return an (H, W, bands) uint8 array.

    guess is an upper bound (w, h) on the output size. With it the pixels
    decode straight into a numpy buffer in one call; otherwise (or if the
    guess is too small) a size query or WR_ERR_BUFFER gives the exact size.
    """
    bands = 4 if rgba else 3
    opts = _decode_opts(rgba, srgb)
    img = _Image()
    img.struct_size = ctypes.sizeof(_Image)
    if guess is None or guess[0] <= 0 or guess[1] <= 0:
        rc = fn(*args, ctypes.byref(opts), ctypes.byref(img))  # data = NULL: size query
        if rc != WR_OK:
            _raise(rc, fn.__name__)
        guess = (img.width, img.height)
    for _ in range(2):
        w, h = guess
        arr = np.empty(max(w * h * bands, 1), dtype=np.uint8)
        img.data = arr.ctypes.data
        img.capacity = arr.nbytes
        img.stride = 0  # tight rows
        rc = fn(*args, ctypes.byref(opts), ctypes.byref(img))
        if rc == WR_OK:
            ow, oh = img.width, img.height
            out = arr[: ow * oh * bands].reshape((oh, ow, bands))
            return out if out.size == arr.size else out.copy()
        if rc != WR_ERR_BUFFER:
            _raise(rc, fn.__name__)
        guess = (img.width, img.height)
        img.stride = 0
    _raise(rc, fn.__name__)


# ---- slides -----------------------------------------------------------------------
def open_slide(path, series_uid=None):
    """Open path; series_uid picks a DICOM series (needs API 1.2)."""
    opts = None
    if series_uid:
        if _api_minor < 2:
            raise WSIReaderError(
                f"wsireader: series_uid needs libwsireader API 1.2 or later, found 1.{_api_minor}"
            )
        uid = series_uid.encode("utf-8")
        opts = _OpenOpts()
        opts.struct_size = ctypes.sizeof(_OpenOpts)
        opts.dicom_series_uid = uid  # uid stays referenced until wr_open returns
    h = _u64()
    rc = _wr_open(os.fspath(path).encode("utf-8"),
                  ctypes.byref(opts) if opts is not None else None, ctypes.byref(h))
    if rc != WR_OK:
        _raise(rc, "open")
    return h.value


def dicom_list_series(path):
    """The DICOM WSM series under path (see wr_dicom_list_series): a list of
    dicts, sorted by series_uid."""
    if _wr_dicom_list_series is None:
        raise WSIReaderError(
            f"wsireader: dicom_list_series needs libwsireader API 1.2 or later, found 1.{_api_minor}"
        )
    raw = _bytes_call(_wr_dicom_list_series, (os.fspath(path).encode("utf-8"),), as_string=True)
    return json.loads(raw.decode("utf-8"))["series"]


def close_slide(handle):
    if handle:
        _wr_close(handle)


def metadata(handle):
    """The slide's metadata document (see capi/json.go; a superset of the
    keys the facade reads: format, mpp, magnification, properties, levels,
    associated)."""
    raw = _bytes_call(_wr_metadata_json, (handle,), as_string=True)
    return json.loads(raw.decode("utf-8"))


def _level_info(handle, level):
    info = _LevelInfo()
    info.struct_size = ctypes.sizeof(_LevelInfo)
    rc = _wr_level_info_get(handle, 0, level, ctypes.byref(info))
    if rc != WR_OK:
        _raise(rc, "level info")
    return info


def color_management_available():
    out = _i32()
    rc = _wr_color_management_available(ctypes.byref(out))
    if rc != WR_OK:
        _raise(rc, "wr_color_management_available")
    return bool(out.value)


def check_srgb(handle):
    if _wr_srgb_check is None:
        raise WSIReaderError("wsireader: check_srgb needs libwsireader API 1.1 or later")
    rc = _wr_srgb_check(handle)
    if rc != WR_OK:
        _raise(rc, "wr_srgb_check")


def tile(handle, level, x, y):
    guess = int(_level_info(handle, level).tile_max_bytes)
    return _bytes_call(_wr_tile_raw, (handle, 0, level, x, y), guess=guess)


def _need_locations():
    if _wr_tile_location_get is None:
        raise WSIReaderError("wsireader: tile locations need libwsireader API 1.4 or later")


def tile_location(handle, level, x, y):
    """(source, offset, length) of a stored tile, or None when wsireader builds
    the tile or the cell is empty."""
    _need_locations()
    loc = _TileLocation(struct_size=ctypes.sizeof(_TileLocation))
    rc = _wr_tile_location_get(handle, 0, level, x, y, ctypes.byref(loc))
    if rc in (WR_ERR_NOT_STORED, WR_ERR_SPARSE):
        return None
    if rc != WR_OK:
        _raise(rc, "wr_tile_location_get")
    return (loc.source, loc.offset, loc.length)


def tile_prefix(handle, level):
    _need_locations()
    return _bytes_call(_wr_tile_prefix, (handle, 0, level))


def sources(handle):
    _need_locations()
    n = _i32()
    rc = _wr_source_count(handle, ctypes.byref(n))
    if rc != WR_OK:
        _raise(rc, "wr_source_count")
    return [_bytes_call(_wr_source_path, (handle, i), as_string=True).decode("utf-8")
            for i in range(n.value)]


def decoded_tile(handle, level, x, y, rgba=False, srgb=False):
    info = _level_info(handle, level)
    return _image_call(_wr_tile_decoded, (handle, 0, level, x, y), rgba,
                       guess=(info.tile_w, info.tile_h), srgb=srgb)


def read_region(handle, level, x, y, w, h, rgba=False, srgb=False):
    return _image_call(_wr_read_region, (handle, 0, level, x, y, w, h), rgba,
                       guess=(w, h), srgb=srgb)


def thumbnail(handle, max_w, max_h, srgb=False):
    # Upper bound on the fitted size, so the decode goes straight into the
    # array. With one axis given, the other follows level 0's aspect ratio
    # (+2 covers rounding); a too-small guess just costs a retry.
    guess = (max_w, max_h)
    if max_w <= 0 or max_h <= 0:
        l0 = _level_info(handle, 0)
        if l0.width > 0 and l0.height > 0:
            if max_w > 0:
                guess = (max_w, max_w * l0.height // l0.width + 2)
            elif max_h > 0:
                guess = (max_h * l0.width // l0.height + 2, max_h)
    return _image_call(_wr_thumbnail, (handle, max_w, max_h), False, guess=guess, srgb=srgb)


def macro(handle, max_w, max_h, srgb=False):
    # The macro canvas has its own aspect ratio; with one axis given, ask.
    guess = (max_w, max_h) if max_w > 0 and max_h > 0 else None
    return _image_call(_wr_macro, (handle, max_w, max_h), False, guess=guess, srgb=srgb)


def _associated_index(handle, name):
    """Index and info of the first associated image whose type is name."""
    i = 0
    while True:
        info = _AssociatedInfo()
        info.struct_size = ctypes.sizeof(_AssociatedInfo)
        rc = _wr_associated_info_get(handle, i, ctypes.byref(info))
        if rc == WR_ERR_RANGE:
            raise WSIReaderError(f"wsireader: no associated image named {name}")
        if rc != WR_OK:
            _raise(rc, "associated info")
        if info.type.decode("utf-8", "replace") == name:
            return i, info
        i += 1


def _need_associated_srgb():
    if _wr_associated_srgb_check is None:
        raise WSIReaderError("wsireader: srgb on associated images needs libwsireader API 1.2 or later")


def associated(handle, name, rgba=False, srgb=False):
    """Decode the first associated image whose type is name. srgb converts
    only an image with its own ICC profile (API 1.2)."""
    if srgb:
        _need_associated_srgb()
    i, info = _associated_index(handle, name)
    return _image_call(_wr_associated_decode, (handle, i), rgba,
                       guess=(info.width, info.height), srgb=srgb)


def check_associated_srgb(handle, name):
    _need_associated_srgb()
    i, _ = _associated_index(handle, name)
    rc = _wr_associated_srgb_check(handle, i)
    if rc != WR_OK:
        _raise(rc, "wr_associated_srgb_check")


def tiff_tags(handle, level):
    """Raw TIFF tags for a level of the main pyramid, or None for non-TIFF
    formats and levels without tags."""
    n = ctypes.c_size_t()
    rc = _wr_tiff_tags_json(handle, 0, level, None, 0, ctypes.byref(n))
    if rc == WR_ERR_UNSUPPORTED:
        return None
    if rc != WR_OK:
        _raise(rc, "tiff tags")
    raw = _bytes_call(_wr_tiff_tags_json, (handle, 0, level), guess=n.value + 1, as_string=True)
    return json.loads(raw.decode("utf-8")) or None
