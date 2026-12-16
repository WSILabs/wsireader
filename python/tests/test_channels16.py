"""16-bit fluorescence channels (#42 step 2) on the XT375 crop: 22 channels,
each a 16-bit gray plane, 4 levels (1200 x 1304 ... 150 x 163), 1024-px
tiles."""
import hashlib
import os
import pathlib

import numpy as np
import pytest

from wsireader import Slide, WSIReaderError, _ffi

XT375 = "ome-tiff/XT375_crop.ome.tif"
SIZES = [(1200, 1304), (600, 652), (300, 326), (150, 163)]

# SHA-256 of whole levels as little-endian uint16, computed once with
# tifffile 2026.12.12 (series 0, level, channel).
PINNED = {
    (3, 0): "8593fd9fcdf72fdbc18c6cb0855a99b6122f85c5fc8664e05f15d191fd236e8c",
    (3, 3): "9210110aa8d8a9e6eb1cdf59108e0550cc734413622796ea7a3d73ca829dff6f",
    (3, 21): "26bdad33fa94b816b8edfebd9b4c131b7fe60c3f3c012d8e126d87d5f293eaa9",
    (2, 5): "33499960a24b2fa3b32b34ee6287c95990ea87317c88226dc7223a585d029469",
}


@pytest.fixture(scope="module")
def xt375():
    roots = []
    if os.environ.get("WSIREADER_TESTDIR"):
        roots.append(pathlib.Path(os.environ["WSIREADER_TESTDIR"]))
    roots.append(pathlib.Path(__file__).resolve().parents[2] / "sample_files")
    path = next((r / XT375 for r in roots if (r / XT375).is_file()), None)
    if path is None:
        pytest.skip(f"{XT375} not present")
    with Slide(str(path)) as s:
        yield s


def _sha(a):
    return hashlib.sha256(np.ascontiguousarray(a).astype("<u2").tobytes()).hexdigest()


def test_channels(xt375):
    pyr = xt375.pyramids[0]
    assert len(xt375.pyramids) == 1 and len(pyr.channels) == 22
    assert [ch.name for ch in pyr.channels[:3]] == ["DNA1", "AF1_1", "CD45"]
    assert all((ch.samples, ch.bits_stored, ch.color) == (1, 16, None) for ch in pyr.channels)
    for c in range(len(pyr.channels)):
        pl = pyr.plane(c)
        assert (pl.c, pl.samples, pl.bits) == (c, 1, 16)
        assert [lv.size for lv in pl.levels] == SIZES


@pytest.mark.parametrize("level,c", sorted(PINNED))
def test_levels_match_tifffile(xt375, level, c):
    lv = xt375.pyramids[0].plane(c).levels[level]
    w, h = lv.size
    a = lv.read_region(0, 0, w, h)
    assert a.shape == (h, w) and a.dtype == np.dtype("<u2")
    assert _sha(a) == PINNED[(level, c)]


def test_tiles_assemble_to_region(xt375):
    lv = xt375.pyramids[0].plane(5).levels[0]
    (w, h), (tw, th), (gw, gh) = lv.size, lv.tile_size, lv.grid
    canvas = np.zeros((gh * th, gw * tw), dtype=np.uint16)
    for ty in range(gh):
        for tx in range(gw):
            t = lv.decoded_tile(tx, ty)
            assert t.shape == (th, tw) and t.dtype == np.uint16
            assert np.array_equal(lv.stitched_tile(tx, ty), t)
            canvas[ty * th:(ty + 1) * th, tx * tw:(tx + 1) * tw] = t
    region = lv.read_region(0, 0, w, h)
    assert np.array_equal(canvas[:h, :w], region)
    # Outside the level is 0 (no signal).
    edge = lv.read_region(w - 8, h - 8, 16, 16)
    assert edge.dtype == np.uint16 and np.array_equal(edge[:8, :8], region[-8:, -8:])
    assert not edge[8:, :].any() and not edge[:, 8:].any()
    # srgb is a no-op on signal.
    assert np.array_equal(lv.read_region(0, 0, 64, 48, srgb=True), region[:48, :64])


def test_scaled(xt375):
    pyr = xt375.pyramids[0]
    pl = pyr.plane(3)
    W, H = pyr.size
    # The scaled read at a level's exact size is that level.
    w, h = pl.levels[3].size
    out = pl.read_region_scaled(0, 0, W, H, out_w=w, out_h=h)
    assert out.shape == (h, w) and out.dtype == np.uint16
    assert _sha(out) == PINNED[(3, 3)]
    small = pl.read_region_scaled(0, 0, W, H, out_w=64, out_h=48, kernel="box")
    assert small.shape == (48, 64) and small.dtype == np.uint16 and small.any()


def test_rgb16(xt375):
    """The C API also reads a 16-bit plane as RGB16, gray replicated."""
    lv = xt375.pyramids[0].plane(0).levels[2]
    gray = lv.read_region(0, 0, 40, 30)
    rgb = _ffi._pixels_call(_ffi._wr_read_region, (lv._lh, 0, 0, 40, 30), (3, 16),
                            lv.plane._native, guess=(40, 30))
    assert rgb.shape == (30, 40, 3) and rgb.dtype == np.uint16
    assert all(np.array_equal(rgb[..., k], gray) for k in range(3))


def test_refusals(xt375):
    pl = xt375.pyramids[0].plane(0)
    lv = pl.levels[3]
    W, H = xt375.pyramids[0].size
    for read in (lambda: lv.read_region(0, 0, 8, 8, rgba=True),
                 lambda: lv.decoded_tile(0, 0, rgba=True),
                 lambda: lv.stitched_tile(0, 0, rgba=True),
                 lambda: pl.read_region_scaled(0, 0, W, H, out_w=8, out_h=8, rgba=True)):
        with pytest.raises(WSIReaderError, match="16-bit"):
            read()
    # 16 bits don't narrow to 8, and there's no 4 x 16: the library refuses.
    for fmt in ((1, 8), (3, 8), (4, 8), (4, 16)):
        for guess in (None, (8, 8)):
            with pytest.raises(WSIReaderError, match="unsupported pixel format"):
                _ffi._pixels_call(_ffi._wr_read_region, (lv._lh, 0, 0, 8, 8), fmt,
                                  pl._native, guess=guess)


def test_macro(xt375):
    """The macro is RGB at the default plane's bit depth: uint16 here."""
    m = xt375.macro(width=128)
    assert m.dtype == np.uint16 and m.ndim == 3 and m.shape[1:] == (128, 3)
    assert np.array_equal(m[..., 0], m[..., 1]) and np.array_equal(m[..., 0], m[..., 2])
    assert m.any()
