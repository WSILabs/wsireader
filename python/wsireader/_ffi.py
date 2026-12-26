"""ctypes binding to libwsireader, the wsireader C API (capi/wsireader.h).

Loads the bundled libwsireader.<so|dylib|dll>, declares the functions the
facade uses, and marshals buffers to Python bytes / numpy arrays. Pure Python,
so the wheel is Python-version agnostic.

C API conventions this module relies on (API 2.x):
  - every call returns an int status (0 = OK, negative = WR_ERR_*); the
    message is the calling thread's wr_last_error();
  - handles: a slide (wr_open), its planes (wr_plane_get, wr_default_plane)
    and their levels (wr_level_get). Plane and level handles belong to the
    slide: nothing frees them, and after wr_close every call with one fails
    with WR_ERR_HANDLE;
  - the library never allocates for the caller: outputs go into buffers we
    provide, and a too-small one fails with WR_ERR_BUFFER and the needed size;
  - pixel reads fill a wr_pixels (samples x bits per pixel); structs start
    with struct_size.

Any 2.x library loads; the channel display calls (wr_display_defaults,
wr_render_composite) need 2.1 and raise WSIReaderError on a 2.0 library.
"""

import ctypes
import glob
import json
import operator
import os

import numpy as np

from . import WSIReaderError

# ---- constants (capi/wsireader.h; frozen) ------------------------------------
WR_OK = 0
WR_ERR_HANDLE = -2
WR_ERR_BUFFER = -4
WR_ERR_RANGE = -5
WR_ERR_UNSUPPORTED = -10
WR_ERR_SPARSE = -11
WR_ERR_NOT_STORED = -12
WR_DECODE_SRGB = 1 << 0
KERNELS = {"default": 0, "nearest": 1, "bilinear": 2, "lanczos": 3, "box": 4}  # WR_KERNEL_*
COMBINE = {"add": 0, "max": 1}  # WR_COMBINE_* (API 2.1)
_API_MAJOR = 2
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
        ("dicom_series_uid", ctypes.c_char_p),
    ]


class _DecodeOpts(ctypes.Structure):
    _fields_ = [
        ("struct_size", ctypes.c_uint32),
        ("samples", ctypes.c_int32),  # 0 with bits 0 = the source's native format
        ("bits", ctypes.c_int32),
        ("flags", ctypes.c_uint32),
        ("scale", ctypes.c_int32),
        ("kernel", ctypes.c_int32),
    ]


class _Pixels(ctypes.Structure):
    _fields_ = [
        ("struct_size", ctypes.c_uint32),
        ("data", ctypes.c_void_p),
        ("capacity", ctypes.c_size_t),
        ("stride", ctypes.c_int32),
        ("width", ctypes.c_int32),
        ("height", ctypes.c_int32),
        ("samples", ctypes.c_int32),
        ("bits", ctypes.c_int32),
        ("color_managed", ctypes.c_int32),
    ]


class _PlaneInfo(ctypes.Structure):
    _fields_ = [
        ("struct_size", ctypes.c_uint32),
        ("pyramid", ctypes.c_int32),
        ("c", ctypes.c_int32),
        ("z", ctypes.c_int32),
        ("samples", ctypes.c_int32),
        ("bits", ctypes.c_int32),
        ("level_count", ctypes.c_int32),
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
        ("tile_max_bytes", ctypes.c_uint64),
    ]


class _TileLocation(ctypes.Structure):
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
        ("color_source", ctypes.c_int32),
        ("icc_size", ctypes.c_uint64),
    ]


class _ChannelDisplay(ctypes.Structure):  # API 2.1; 48 bytes
    _fields_ = [
        ("struct_size", ctypes.c_uint32),
        ("channel", ctypes.c_int32),
        ("color_rgb", ctypes.c_uint8 * 3),
        ("visible", ctypes.c_int32),
        ("start", ctypes.c_double),
        ("end", ctypes.c_double),
        ("min", ctypes.c_double),
        ("max", ctypes.c_double),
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


def _check_api():
    # Before any other declaration: a 1.x library lacks wr_plane_get & co.,
    # and its per-level calls take different arguments.
    global _api_minor
    major, minor = _i32(), _i32()
    _wr_api_version(ctypes.byref(major), ctypes.byref(minor))
    if major.value != _API_MAJOR:
        raise WSIReaderError(
            f"wsireader needs libwsireader API {_API_MAJOR}.x, found {major.value}.{minor.value}"
        )
    _api_minor = minor.value


_check_api()

_bytes_out = (ctypes.c_char_p, ctypes.c_size_t, _sizep)
_px_args = (ctypes.POINTER(_DecodeOpts), ctypes.POINTER(_Pixels))

_wr_last_error = _decl("wr_last_error", *_bytes_out)
_wr_open = _decl("wr_open", ctypes.c_char_p, ctypes.c_void_p, ctypes.POINTER(_u64))
_wr_close = _decl("wr_close", _u64)
_wr_dicom_list_series = _decl("wr_dicom_list_series", ctypes.c_char_p, *_bytes_out)
_wr_metadata_json = _decl("wr_metadata_json", _u64, *_bytes_out)
_wr_color_management_available = _decl("wr_color_management_available", _i32p)
_wr_srgb_check = _decl("wr_srgb_check", _u64)
# navigation
_wr_plane_get = _decl("wr_plane_get", _u64, _i32, _i32, _i32, ctypes.POINTER(_u64))
_wr_default_plane = _decl("wr_default_plane", _u64, ctypes.POINTER(_u64))
_wr_plane_info_get = _decl("wr_plane_info_get", _u64, ctypes.POINTER(_PlaneInfo))
_wr_level_get = _decl("wr_level_get", _u64, _i32, ctypes.POINTER(_u64))
_wr_level_info_get = _decl("wr_level_info_get", _u64, ctypes.POINTER(_LevelInfo))
_wr_tiff_tags_json = _decl("wr_tiff_tags_json", _u64, *_bytes_out)
# per-level reads (wr_level) and scaled reads (wr_plane)
_wr_tile_raw = _decl("wr_tile_raw", _u64, _i32, _i32, *_bytes_out)
_wr_tile_location_get = _decl("wr_tile_location_get", _u64, _i32, _i32,
                              ctypes.POINTER(_TileLocation))
_wr_tile_prefix = _decl("wr_tile_prefix", _u64, *_bytes_out)
_wr_tile_decoded = _decl("wr_tile_decoded", _u64, _i32, _i32, *_px_args)
_wr_tile_stitched = _decl("wr_tile_stitched", _u64, _i32, _i32, *_px_args)
_wr_read_region = _decl("wr_read_region", _u64, _i64, _i64, _i32, _i32, *_px_args)
_wr_read_region_scaled = _decl("wr_read_region_scaled", _u64, _i64, _i64, _i64, _i64,
                               _i32, _i32, *_px_args)
# slide-level
_wr_source_count = _decl("wr_source_count", _u64, _i32p)
_wr_source_path = _decl("wr_source_path", _u64, _i32, *_bytes_out)
_wr_thumbnail = _decl("wr_thumbnail", _u64, _i32, _i32, *_px_args)
_wr_macro = _decl("wr_macro", _u64, _i32, _i32, *_px_args)
_wr_associated_info_get = _decl("wr_associated_info_get", _u64, _i32, ctypes.POINTER(_AssociatedInfo))
_wr_associated_decode = _decl("wr_associated_decode", _u64, _i32, *_px_args)
_wr_associated_srgb_check = _decl("wr_associated_srgb_check", _u64, _i32)
# channels (API 2.1; a 2.0 library lacks them, see _require)
_wr_display_defaults = _wr_render_composite = None
if _api_minor >= 1:
    _wr_display_defaults = _decl("wr_display_defaults", _u64, _i32, _i32,
                                 ctypes.POINTER(_ChannelDisplay), _i32, _i32p)
    _wr_render_composite = _decl("wr_render_composite", _u64, _i32, _i32,
                                 _i64, _i64, _i64, _i64, _i32, _i32,
                                 ctypes.POINTER(_ChannelDisplay), _i32, _i32,
                                 ctypes.POINTER(_Pixels))

# JPEG splice and JPEG XL reconstruction (API 2.8)
_wr_jpeg_splice = _wr_jpeg_unsplice = _wr_jpeg_referenced_tables = None
_wr_jpegxl_reconstruct = _wr_jpegxl_has_reconstruction = _wr_jpegxl_add_digest = None
if _api_minor >= 8:
    _two_in = (ctypes.c_char_p, ctypes.c_size_t, ctypes.c_char_p, ctypes.c_size_t)
    _wr_jpeg_splice = _decl("wr_jpeg_splice", *_two_in, *_bytes_out)
    _wr_jpeg_unsplice = _decl("wr_jpeg_unsplice", *_two_in, *_bytes_out)
    _wr_jpeg_referenced_tables = _decl("wr_jpeg_referenced_tables", *_two_in, *_bytes_out)
    _wr_jpegxl_reconstruct = _decl("wr_jpegxl_reconstruct", ctypes.c_char_p, ctypes.c_size_t, _i32, _i32,
                                   *_bytes_out)
    _wr_jpegxl_has_reconstruction = _decl("wr_jpegxl_has_reconstruction", ctypes.c_char_p, ctypes.c_size_t, _i32p)
    _wr_jpegxl_add_digest = _decl("wr_jpegxl_add_digest", *_two_in, *_bytes_out)


def _require(minor, what):
    """Fail clearly when the loaded library predates API 2.<minor>."""
    if _api_minor < minor:
        raise WSIReaderError(
            f"wsireader: {what} needs libwsireader API {_API_MAJOR}.{minor} or later, "
            f"found {_API_MAJOR}.{_api_minor}")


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


def _format(rgba, native):
    """(samples, bits) to ask for: RGBA (4 x 8), or (0, 0) = the source's
    native format native (RGB, 3 x 8, for brightfield; gray, 1 x 8 or 1 x 16,
    for a fluorescence channel, which RGBA widens by replicating the value).
    RGBA of a 16-bit source fails here, clearly: there is no 16-bit RGBA,
    and 16 bits don't narrow to 8."""
    if not rgba:
        return (0, 0)
    if native[1] != 8:
        raise WSIReaderError(
            f"wsireader: rgba=True reads 8-bit RGBA, and this plane is {native[1]}-bit "
            "(no 16-bit RGBA exists, and 16 bits don't narrow to 8): read it without rgba, "
            "as uint16")
    return (4, 8)


def _decode_opts(fmt, srgb=False, kernel=0):
    o = _DecodeOpts()
    o.struct_size = ctypes.sizeof(_DecodeOpts)
    o.samples, o.bits = fmt
    o.flags = WR_DECODE_SRGB if srgb else 0
    o.kernel = kernel
    return o


def _dtype(bits):
    if bits == 8:
        return np.dtype(np.uint8)
    if bits == 16:
        return np.dtype("<u2")  # wr_pixels' 16-bit samples are little-endian
    raise WSIReaderError(f"wsireader: unsupported bits per sample {bits}")


def _pixels_call(fn, args, fmt, native, guess=None, srgb=False, kernel=0, decode_opts=True):
    """Call a wr_pixels-filling function; return a numpy array.

    fmt is the (samples, bits) asked for, (0, 0) for the source's native
    format native. The array is (H, W) for one sample per pixel and
    (H, W, samples) otherwise; dtype uint8 for 8 bits, little-endian uint16
    for 16.

    guess is an upper bound (w, h) on the output size. With it the pixels
    decode straight into a numpy buffer in one call; otherwise (or if the
    guess is too small) a size query or WR_ERR_BUFFER gives the exact size.

    fn takes (*args, opts, px), or (*args, px) with decode_opts=False (then
    fmt must be (0, 0) and srgb, kernel are unused).
    """
    tail = (ctypes.byref(_decode_opts(fmt, srgb, kernel)),) if decode_opts else ()
    px = _Pixels()
    px.struct_size = ctypes.sizeof(_Pixels)
    if guess is None or guess[0] <= 0 or guess[1] <= 0:
        rc = fn(*args, *tail, ctypes.byref(px))  # data = NULL: size query
        if rc != WR_OK:
            _raise(rc, fn.__name__)
        guess = (px.width, px.height)
        samples, bits = px.samples, px.bits
    else:
        samples, bits = fmt if fmt != (0, 0) else native
    for _ in range(2):
        w, h = guess
        arr = np.empty(max(w * h * samples * bits // 8, 1), dtype=np.uint8)
        px.data = arr.ctypes.data
        px.capacity = arr.nbytes
        px.stride = 0  # tight rows
        rc = fn(*args, *tail, ctypes.byref(px))
        if rc == WR_OK:
            ow, oh, samples = px.width, px.height, px.samples
            need = ow * oh * samples * px.bits // 8
            shape = (oh, ow) if samples == 1 else (oh, ow, samples)
            out = arr[:need].view(_dtype(px.bits)).reshape(shape)
            return out if need == arr.nbytes else out.copy()
        if rc != WR_ERR_BUFFER:
            _raise(rc, fn.__name__)
        guess = (px.width, px.height)
        samples, bits = px.samples, px.bits
    _raise(rc, fn.__name__)


# ---- slides -----------------------------------------------------------------------
def open_slide(path, series_uid=None):
    """Open path; series_uid picks a DICOM series."""
    opts = None
    if series_uid:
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
    raw = _bytes_call(_wr_dicom_list_series, (os.fspath(path).encode("utf-8"),), as_string=True)
    return json.loads(raw.decode("utf-8"))["series"]


def close_slide(handle):
    if handle:
        _wr_close(handle)


def metadata(handle):
    """The slide's metadata document (see capi/json.go: format, mpp,
    magnification, properties, levels, pyramids with their channels, focal
    planes and levels, associated images)."""
    raw = _bytes_call(_wr_metadata_json, (handle,), as_string=True)
    return json.loads(raw.decode("utf-8"))


def color_management_available():
    out = _i32()
    rc = _wr_color_management_available(ctypes.byref(out))
    if rc != WR_OK:
        _raise(rc, "wr_color_management_available")
    return bool(out.value)


def check_srgb(handle):
    rc = _wr_srgb_check(handle)
    if rc != WR_OK:
        _raise(rc, "wr_srgb_check")


def sources(handle):
    n = _i32()
    rc = _wr_source_count(handle, ctypes.byref(n))
    if rc != WR_OK:
        _raise(rc, "wr_source_count")
    return [_bytes_call(_wr_source_path, (handle, i), as_string=True).decode("utf-8")
            for i in range(n.value)]


# ---- navigation -------------------------------------------------------------------
def plane_get(handle, pyramid, c, z):
    """Handle of the plane (c, z) of pyramid; the same handle every time."""
    out = _u64()
    rc = _wr_plane_get(handle, pyramid, c, z, ctypes.byref(out))
    if rc != WR_OK:
        _raise(rc, "wr_plane_get")
    return out.value


def default_plane(handle):
    out = _u64()
    rc = _wr_default_plane(handle, ctypes.byref(out))
    if rc != WR_OK:
        _raise(rc, "wr_default_plane")
    return out.value


def plane_info(plane):
    info = _PlaneInfo()
    info.struct_size = ctypes.sizeof(_PlaneInfo)
    rc = _wr_plane_info_get(plane, ctypes.byref(info))
    if rc != WR_OK:
        _raise(rc, "wr_plane_info_get")
    return info


def level_get(plane, level):
    out = _u64()
    rc = _wr_level_get(plane, level, ctypes.byref(out))
    if rc != WR_OK:
        _raise(rc, "wr_level_get")
    return out.value


def level_info(level):
    info = _LevelInfo()
    info.struct_size = ctypes.sizeof(_LevelInfo)
    rc = _wr_level_info_get(level, ctypes.byref(info))
    if rc != WR_OK:
        _raise(rc, "wr_level_info_get")
    return info


def tiff_tags(level):
    """Raw TIFF tags of a level, or None for non-TIFF formats and levels
    without tags."""
    n = ctypes.c_size_t()
    rc = _wr_tiff_tags_json(level, None, 0, ctypes.byref(n))
    if rc == WR_ERR_UNSUPPORTED:
        return None
    if rc != WR_OK:
        _raise(rc, "tiff tags")
    raw = _bytes_call(_wr_tiff_tags_json, (level,), guess=n.value + 1, as_string=True)
    return json.loads(raw.decode("utf-8")) or None


# ---- level reads (level handles; native is the plane's (samples, bits)) ------------
def tile(level, x, y):
    guess = int(level_info(level).tile_max_bytes)
    return _bytes_call(_wr_tile_raw, (level, x, y), guess=guess)


def tile_location(level, x, y):
    """(source, offset, length) of a stored tile, or None when wsireader builds
    the tile or the cell is empty."""
    loc = _TileLocation(struct_size=ctypes.sizeof(_TileLocation))
    rc = _wr_tile_location_get(level, x, y, ctypes.byref(loc))
    if rc in (WR_ERR_NOT_STORED, WR_ERR_SPARSE):
        return None
    if rc != WR_OK:
        _raise(rc, "wr_tile_location_get")
    return (loc.source, loc.offset, loc.length)


def tile_prefix(level):
    return _bytes_call(_wr_tile_prefix, (level,))


def decoded_tile(level, x, y, native, rgba=False, srgb=False):
    fmt = _format(rgba, native)
    info = level_info(level)
    return _pixels_call(_wr_tile_decoded, (level, x, y), fmt, native,
                        guess=(info.tile_w, info.tile_h), srgb=srgb)


def stitched_tile(level, x, y, native, rgba=False, srgb=False):
    fmt = _format(rgba, native)
    info = level_info(level)
    return _pixels_call(_wr_tile_stitched, (level, x, y), fmt, native,
                        guess=(info.tile_w, info.tile_h), srgb=srgb)


def read_region(level, x, y, w, h, native, rgba=False, srgb=False):
    return _pixels_call(_wr_read_region, (level, x, y, w, h), _format(rgba, native), native,
                        guess=(w, h), srgb=srgb)


def read_region_scaled(plane, x, y, w, h, out_w, out_h, native, rgba=False, srgb=False,
                       kernel="default"):
    if kernel not in KERNELS:
        raise WSIReaderError(
            f"wsireader: unknown kernel {kernel!r} (one of {', '.join(KERNELS)})")
    return _pixels_call(_wr_read_region_scaled, (plane, x, y, w, h, out_w, out_h),
                        _format(rgba, native), native, guess=(out_w, out_h), srgb=srgb,
                        kernel=KERNELS[kernel])


# ---- channels: display settings and composites (API 2.1) ----------------------------
_RGB8 = (3, 8)  # native format of composites, thumbnails and associated images


def combine_code(mode):
    """The WR_COMBINE_* code of mode ("add" or "max"); ValueError otherwise."""
    if mode not in COMBINE:
        raise ValueError(f"wsireader: unknown mode {mode!r} (one of {', '.join(COMBINE)})")
    return COMBINE[mode]


def display_defaults(handle, pyramid, z):
    """The default wr_channel_display of each channel of focal plane z, in
    channel order."""
    _require(1, "display_defaults")
    n = _i32()
    rc = _wr_display_defaults(handle, pyramid, z, None, 0, ctypes.byref(n))  # size query
    if rc != WR_OK:
        _raise(rc, "wr_display_defaults")
    for _ in range(2):
        arr = (_ChannelDisplay * max(n.value, 1))()
        for e in arr:
            e.struct_size = ctypes.sizeof(_ChannelDisplay)
        rc = _wr_display_defaults(handle, pyramid, z, arr, len(arr), ctypes.byref(n))
        if rc == WR_OK:
            return list(arr[: n.value])
        if rc != WR_ERR_BUFFER:
            break
    _raise(rc, "wr_display_defaults")


def _display_array(display):
    """display (objects with channel, color, visible, start, end, min, max)
    as a wr_channel_display array."""
    arr = (_ChannelDisplay * max(len(display), 1))()
    for e, d in zip(arr, display):
        color = tuple(int(v) for v in d.color)
        if len(color) != 3 or not all(0 <= v <= 255 for v in color):
            raise ValueError(f"wsireader: color must be (r, g, b) in 0..255, got {d.color!r}")
        e.struct_size = ctypes.sizeof(_ChannelDisplay)
        e.channel = d.channel
        e.color_rgb[:] = color
        e.visible = 1 if d.visible else 0
        e.start, e.end, e.min, e.max = d.start, d.end, d.min, d.max
    return arr


def render_composite(handle, pyramid, z, x, y, w, h, out_w, out_h, display, mode):
    """RGB (out_h, out_w, 3) uint8 composite of the level-0 region (x, y, w, h)."""
    _require(1, "render_composite")
    code = combine_code(mode)
    arr = _display_array(display)
    return _pixels_call(_wr_render_composite,
                        (handle, pyramid, z, x, y, w, h, out_w, out_h, arr, len(display), code),
                        (0, 0), _RGB8, guess=(out_w, out_h), decode_opts=False)


# ---- slide-level images -------------------------------------------------------------
def thumbnail(handle, max_w, max_h, native, base, srgb=False):
    """Thumbnail of the slide; native is its (samples, bits), RGB for a
    composite (see wr_thumbnail), and base the level-0 (width, height)."""
    # Upper bound on the fitted size, so the decode goes straight into the
    # array. With one axis given, the other follows level 0's aspect ratio
    # (+2 covers rounding); a too-small guess just costs a retry.
    guess = (max_w, max_h)
    bw, bh = base
    if (max_w <= 0 or max_h <= 0) and bw > 0 and bh > 0:
        if max_w > 0:
            guess = (max_w, max_w * bh // bw + 2)
        elif max_h > 0:
            guess = (max_h * bw // bh + 2, max_h)
    return _pixels_call(_wr_thumbnail, (handle, max_w, max_h), (0, 0), native,
                        guess=guess, srgb=srgb)


def macro(handle, max_w, max_h, native=_RGB8, srgb=False):
    """The pseudo-macro; native is its (samples, bits): RGB at the default
    plane's bit depth (see wr_macro)."""
    # The macro canvas has its own aspect ratio; with one axis given, ask.
    guess = (max_w, max_h) if max_w > 0 and max_h > 0 else None
    return _pixels_call(_wr_macro, (handle, max_w, max_h), (0, 0), native,
                        guess=guess, srgb=srgb)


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


def associated(handle, name, rgba=False, srgb=False):
    """Decode the first associated image whose type is name. srgb converts
    only an image an ICC profile describes (see wr_associated_info.color_source)."""
    i, info = _associated_index(handle, name)
    return _pixels_call(_wr_associated_decode, (handle, i), _format(rgba, _RGB8), _RGB8,
                        guess=(info.width, info.height), srgb=srgb)


def check_associated_srgb(handle, name):
    i, _ = _associated_index(handle, name)
    rc = _wr_associated_srgb_check(handle, i)
    if rc != WR_OK:
        _raise(rc, "wr_associated_srgb_check")


# ---- JPEG splice and JPEG XL reconstruction (API 2.8) ---------------------------
def jpeg_splice(prefix, body):
    _require(8, "jpeg_splice")
    prefix, body = bytes(prefix), bytes(body)
    return _bytes_call(_wr_jpeg_splice, (prefix, len(prefix), body, len(body)),
                       guess=len(prefix) + len(body))


def jpeg_unsplice(prefix, jpeg):
    _require(8, "jpeg_unsplice")
    prefix, jpeg = bytes(prefix), bytes(jpeg)
    return _bytes_call(_wr_jpeg_unsplice, (prefix, len(prefix), jpeg, len(jpeg)), guess=len(jpeg))


def jpeg_referenced_tables(prefix, tile):
    _require(8, "jpeg_referenced_tables")
    prefix, tile = bytes(prefix), bytes(tile)
    return _bytes_call(_wr_jpeg_referenced_tables, (prefix, len(prefix), tile, len(tile)),
                       guess=len(prefix) + 1)


def jpegxl_reconstruct(src, width, height):
    _require(8, "jpegxl_reconstruct")
    width, height = operator.index(width), operator.index(height)
    if not (1 <= width <= 65535 and 1 <= height <= 65535):
        raise ValueError(f"width and height must be 1 to 65535, not {width} and {height}")
    src = bytes(src)
    # Each size query reconstructs: guess generously (a JPEG is typically
    # 1.2 to 2 times its JPEG XL).
    return _bytes_call(_wr_jpegxl_reconstruct, (src, len(src), width, height),
                       guess=4 * len(src) + 65536)


def jpegxl_add_digest(jxl, jpeg):
    _require(8, "jpegxl_add_digest")
    jxl, jpeg = bytes(jxl), bytes(jpeg)
    return _bytes_call(_wr_jpegxl_add_digest, (jxl, len(jxl), jpeg, len(jpeg)), guess=len(jxl) + 65)


def jpegxl_has_reconstruction(src):
    _require(8, "jpegxl_has_reconstruction")
    src = bytes(src)
    out = _i32()
    rc = _wr_jpegxl_has_reconstruction(src, len(src), ctypes.byref(out))
    if rc != WR_OK:
        _raise(rc, "jpegxl_has_reconstruction")
    return out.value != 0
