"""Fluorescence channels (C API 2.1): gray plane reads, display defaults and
composites, on the LuCa-7color crop (5 channels, Gray8, 6 levels)."""
import ctypes
import os
import pathlib

import numpy as np
import pytest

from wsireader import ChannelDisplay, Slide, WSIReaderError, _ffi

LUCA = "ome-tiff/LuCa-7color_crop.ome.tiff"
NAMES = ["DAPI", "FITC", "CY3", "Texas Red", "CY5"]
COLORS = [(0, 0, 255), (0, 255, 0), (255, 255, 0), (255, 128, 0), (255, 0, 0)]


@pytest.fixture(scope="module")
def luca():
    roots = []
    if os.environ.get("WSIREADER_TESTDIR"):
        roots.append(pathlib.Path(os.environ["WSIREADER_TESTDIR"]))
    roots.append(pathlib.Path(__file__).resolve().parents[2] / "sample_files")
    path = next((r / LUCA for r in roots if (r / LUCA).is_file()), None)
    if path is None:
        pytest.skip(f"{LUCA} not present")
    with Slide(str(path)) as s:
        yield s


def _window(x, start, end):
    """The documented display window, in float64."""
    if end <= start:
        return (x >= end).astype(np.float64)
    return np.clip((x - start) / (end - start), 0.0, 1.0)


def _reference(planes, display, mode):
    """The documented composite: entries combined in display order in
    float64, then min(255, floor(acc + 0.5))."""
    acc = np.zeros(planes[0].shape + (3,), dtype=np.float64)
    for e in display:
        if not e.visible:
            continue
        v = _window(planes[e.channel].astype(np.float64), e.start, e.end)
        c = v[..., None] * np.array(e.color, dtype=np.float64)
        acc = acc + c if mode == "add" else np.maximum(acc, c)
    return np.minimum(255, np.floor(acc + 0.5)).astype(np.uint8)


def test_display_struct_layout():
    assert ctypes.sizeof(_ffi._ChannelDisplay) == 48
    assert _ffi._ChannelDisplay.visible.offset == 12
    assert _ffi._ChannelDisplay.start.offset == 16


def test_channels(luca):
    pyr = luca.pyramids[0]
    assert len(luca.pyramids) == 1
    assert [ch.name for ch in pyr.channels] == NAMES
    assert [ch.color for ch in pyr.channels] == COLORS
    assert all((ch.samples, ch.bits_stored) == (1, 8) for ch in pyr.channels)
    assert pyr.level_count == 6 and len(pyr.focal_planes) == 1
    assert luca.default is pyr.plane(0)
    for c in range(len(NAMES)):
        pl = pyr.plane(c)
        assert (pl.c, pl.z, pl.samples, pl.bits) == (c, 0, 1, 8)
        assert pl.channel is pyr.channels[c]
        assert [lv.size for lv in pl.levels] == [lv.size for lv in luca.default.levels]


def test_gray_reads(luca):
    pl = luca.pyramids[0].plane(1)
    lv = pl.levels[2]
    gray = lv.read_region(0, 0, 40, 30)
    assert gray.shape == (30, 40) and gray.dtype == np.uint8 and gray.any()
    rgba = lv.read_region(0, 0, 40, 30, rgba=True)
    assert rgba.shape == (30, 40, 4) and rgba.dtype == np.uint8
    assert all(np.array_equal(rgba[..., k], gray) for k in range(3))
    assert (rgba[..., 3] == 255).all()
    # RGB widens the same way (the C API's samples = 3).
    rgb = _ffi._pixels_call(_ffi._wr_read_region, (lv._lh, 0, 0, 40, 30), (3, 8),
                            pl._native, guess=(40, 30))
    assert rgb.shape == (30, 40, 3) and np.array_equal(rgb, rgba[..., :3])
    # srgb is a no-op on signal.
    assert np.array_equal(lv.read_region(0, 0, 40, 30, srgb=True), gray)
    # Outside the level is 0 (no signal), not white.
    w, h = lv.size
    edge = lv.read_region(w - 8, h - 8, 16, 16)
    assert edge.shape == (16, 16) and not edge[8:, :].any() and not edge[:, 8:].any()

    tw, th = lv.tile_size
    assert lv.decoded_tile(0, 0).shape == (th, tw)
    assert lv.decoded_tile(0, 0, rgba=True).shape == (th, tw, 4)
    assert lv.stitched_tile(0, 0).shape == (th, tw)

    W, H = pl.pyramid.size
    out = pl.read_region_scaled(0, 0, W, H, out_w=64, out_h=48)
    assert out.shape == (48, 64) and out.dtype == np.uint8
    assert pl.read_region_scaled(0, 0, W, H, out_w=64, out_h=48, rgba=True).shape == (48, 64, 4)


def test_display_defaults(luca):
    pyr = luca.pyramids[0]
    d = pyr.display_defaults()
    assert d == pyr.display_defaults(z=0)
    assert len(d) == len(pyr.channels)
    for c, e in enumerate(d):
        assert isinstance(e, ChannelDisplay)
        assert e.channel == c and e.color == COLORS[c] and e.visible is True
        assert (e.min, e.max) == (0.0, 255.0)
        assert 0 <= e.start < e.end <= 256
        # start, end: the 0.1st / 99.9th percentiles (nearest rank) of the
        # channel's coarsest level.
        coarse = pyr.plane(c).levels[-1]
        x = np.sort(coarse.read_region(0, 0, *coarse.size), axis=None)
        lo, hi = x[(x.size + 999) // 1000 - 1], x[(999 * x.size + 999) // 1000 - 1]
        assert e.start == lo and e.end == (hi if hi > lo else lo + 1)


def test_display_defaults_brightfield(slide_path):
    with Slide(slide_path) as s:
        with pytest.raises(WSIReaderError):
            s.pyramids[0].display_defaults()  # RGB has no display window


CUSTOM = [
    ChannelDisplay(channel=3, color=(255, 0, 255), start=10, end=40),
    ChannelDisplay(channel=0, color=(0, 128, 255), start=5.5, end=100.25),
    ChannelDisplay(channel=1, color=(255, 255, 255), start=0, end=255, visible=False),
    ChannelDisplay(channel=2, color=(40, 200, 0), start=30, end=30),  # end <= start: a threshold
    ChannelDisplay(channel=0, color=(90, 0, 0), start=200, end=20),  # inverted; channel 0 again
]


@pytest.mark.parametrize("mode", ["add", "max"])
@pytest.mark.parametrize("custom", [False, True], ids=["defaults", "custom"])
def test_composite_matches_reference(luca, mode, custom):
    """src = all of level 0, out = level k's size: each channel read is level
    k exactly, so the composite is the documented math on those pixels."""
    pyr = luca.pyramids[0]
    k = 3
    w, h = pyr.plane(0).levels[k].size
    planes = [pyr.plane(c).levels[k].read_region(0, 0, w, h) for c in range(len(pyr.channels))]
    # The precondition: the scaled read at a level's size is that level.
    assert np.array_equal(pyr.plane(2).read_region_scaled(0, 0, *pyr.size, out_w=w, out_h=h),
                          planes[2])
    display = CUSTOM if custom else pyr.display_defaults()
    got = pyr.render_composite(0, 0, *pyr.size, out_w=w, out_h=h,
                               display=None if not custom and mode == "add" else display,
                               mode=mode)
    assert got.shape == (h, w, 3) and got.dtype == np.uint8
    want = _reference(planes, display, mode)
    assert np.array_equal(got, want), np.abs(got.astype(int) - want).max()
    assert got.any()


def test_composite_shape_and_region(luca):
    pyr = luca.pyramids[0]
    out = pyr.render_composite(100, 200, 800, 600, out_w=64, out_h=48)
    assert out.shape == (48, 64, 3) and out.dtype == np.uint8
    # No visible entry renders black.
    hidden = [ChannelDisplay(0, (255, 255, 255), 0, 255, visible=False)]
    for d in ([], hidden):
        assert not pyr.render_composite(0, 0, 64, 64, out_w=8, out_h=8, display=d).any()


def test_composite_errors(luca):
    pyr = luca.pyramids[0]
    W, H = pyr.size
    for mode in ("sum", "ADD", None):
        with pytest.raises(ValueError):
            pyr.render_composite(0, 0, W, H, out_w=8, out_h=8, mode=mode)
    with pytest.raises(ValueError):
        pyr.render_composite(0, 0, W, H, out_w=8, out_h=8,
                             display=[ChannelDisplay(0, (256, 0, 0), 0, 255)])
    with pytest.raises(WSIReaderError):
        pyr.render_composite(0, 0, W, H, out_w=8, out_h=8,
                             display=[ChannelDisplay(5, (255, 0, 0), 0, 255)])
    with pytest.raises(WSIReaderError):
        pyr.render_composite(0, 0, W, H, out_w=8, out_h=8, z=1)
    with pytest.raises(WSIReaderError):
        pyr.display_defaults(z=1)
    with pytest.raises(WSIReaderError):
        pyr.render_composite(0, 0, W, H, out_w=0, out_h=8)
    with pytest.raises(TypeError):
        pyr.render_composite(0, 0, W, H, 8, 8)  # the output size is keyword-only


def test_needs_api_2_1(luca, monkeypatch):
    """A 2.0 library still loads; the 2.1 calls then fail clearly."""
    monkeypatch.setattr(_ffi, "_api_minor", 0)
    pyr = luca.pyramids[0]
    with pytest.raises(WSIReaderError, match=r"API 2\.1 or later, found 2\.0"):
        pyr.display_defaults()
    with pytest.raises(WSIReaderError, match=r"API 2\.1 or later, found 2\.0"):
        pyr.render_composite(0, 0, 64, 64, out_w=8, out_h=8, display=[])


def test_thumbnail(luca):
    """The slide thumbnail is the default composite, RGB."""
    pyr = luca.pyramids[0]
    t = luca.thumbnail(width=128)
    W, H = pyr.size
    assert t.dtype == np.uint8 and t.ndim == 3 and t.shape[1:] == (128, 3)
    assert abs(t.shape[0] - 128 * H / W) <= 1
    want = pyr.render_composite(0, 0, W, H, out_w=128, out_h=t.shape[0])
    assert np.array_equal(t, want)
