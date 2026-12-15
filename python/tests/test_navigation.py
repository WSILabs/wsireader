"""Slide -> Pyramid -> Plane -> Level navigation (C API 2.0 handles), pixel
array shapes and dtypes, and use after close."""
import ctypes
import os
import pathlib

import numpy as np
import pytest

from wsireader import Channel, FocalPlane, Level, Plane, Pyramid, Slide, WSIReaderError, _ffi


def _find(rel):
    roots = []
    if os.environ.get("WSIREADER_TESTDIR"):
        roots.append(pathlib.Path(os.environ["WSIREADER_TESTDIR"]))
    roots.append(pathlib.Path(__file__).resolve().parents[2] / "sample_files")
    for root in roots:
        if (root / rel).is_file():
            return str(root / rel)
    return None


def test_brightfield_navigation(slide_path):
    with Slide(slide_path) as s:
        assert len(s.pyramids) >= 1
        pyr = s.pyramids[0]
        assert isinstance(pyr, Pyramid) and pyr.index == 0 and s.pyramid(0) is pyr
        assert isinstance(pyr.name, str)
        # Every reader reports one RGB channel and one focal plane today.
        assert pyr.channels == [Channel(name="", samples=3, bits_stored=8, color=None, component=-1)]
        assert pyr.focal_planes == [FocalPlane(0.0)]
        assert pyr.nominal_focal_plane == 0

        d = s.default
        assert isinstance(d, Plane)
        assert d is pyr.plane() is pyr.plane(0) is pyr.plane(0, 0) is pyr.plane(c=0, z=0)
        assert d.pyramid is pyr and (d.c, d.z) == (0, 0)
        assert (d.samples, d.bits) == (3, 8)
        assert d.channel is pyr.channels[0] and d.focal_plane is pyr.focal_planes[0]
        assert len(d.levels) == pyr.level_count >= 1
        assert pyr.size == d.levels[0].size
        for i, lv in enumerate(d.levels):
            assert isinstance(lv, Level)
            assert lv.index == i and lv.plane is d and d.level(i) is lv
        assert d.levels[0].downsample == 1.0


def test_levels_match_level_info(slide_path):
    """The facade's level geometry (from the metadata JSON) is what the level
    handles report, and each level has its own handle."""
    with Slide(slide_path) as s:
        d = s.default
        info = _ffi.plane_info(d._ph)
        assert (info.pyramid, info.c, info.z, info.level_count) == (0, 0, 0, len(d.levels))
        assert len({lv._lh for lv in d.levels} | {d._ph, s._h}) == len(d.levels) + 2
        for lv in d.levels:
            li = _ffi.level_info(lv._lh)
            assert lv.size == (li.width, li.height)
            assert lv.tile_size == (li.tile_w, li.tile_h)
            assert lv.grid == (li.grid_w, li.grid_h)
            assert lv.stitched_grid == (li.stitched_grid_w, li.stitched_grid_h)
            assert lv.downsample == li.downsample
            assert _ffi.level_get(d._ph, lv.index) == lv._lh  # same handle on repeat


def test_navigation_errors(slide_path):
    with Slide(slide_path) as s:
        n = len(s.pyramids)
        for i in (n, -1):
            with pytest.raises(WSIReaderError, match="pyramid index out of range"):
                s.pyramid(i)
        pyr = s.pyramids[0]
        for c, z in ((1, 0), (0, 1), (-1, 0), (0, -1)):
            with pytest.raises(WSIReaderError):
                pyr.plane(c, z)
        d = s.default
        for i in (len(d.levels), -1):
            with pytest.raises(WSIReaderError, match="level index out of range"):
                d.level(i)
        with pytest.raises(WSIReaderError, match="unknown kernel"):
            d.read_region_scaled(0, 0, 8, 8, out_w=4, out_h=4, kernel="cubic")
        with pytest.raises(WSIReaderError):
            d.read_region_scaled(0, 0, 0, 8, out_w=4, out_h=4)  # sizes must be positive
        with pytest.raises(TypeError):
            d.read_region_scaled(0, 0, 8, 8, 4, 4)  # the output size is keyword-only


def test_use_after_close(slide_path):
    s = Slide(slide_path)
    pyr, d = s.pyramids[0], s.default
    lv = d.levels[0]
    lh, ph = lv._lh, d._ph
    s.close()
    s.close()  # idempotent
    calls = [
        lambda: lv.tile(0, 0),
        lambda: lv.decoded_tile(0, 0),
        lambda: lv.stitched_tile(0, 0),
        lambda: lv.read_region(0, 0, 8, 8),
        lambda: lv.tile_location(0, 0),
        lambda: lv.tile_prefix(),
        lambda: lv.tiff_tags,
        lambda: d.read_region_scaled(0, 0, 8, 8, out_w=4, out_h=4),
        lambda: pyr.plane(),
        lambda: s.thumbnail(width=64),
        lambda: s.sources,
    ]
    for call in calls:
        with pytest.raises(WSIReaderError, match="slide is closed"):
            call()
    # The library itself refuses the dead handles (WR_ERR_HANDLE), so a
    # stale handle can't reach another slide's data.
    n = ctypes.c_size_t()
    assert _ffi._wr_tile_raw(lh, 0, 0, None, 0, ctypes.byref(n)) == _ffi.WR_ERR_HANDLE
    with pytest.raises(WSIReaderError):
        _ffi.level_info(lh)
    with pytest.raises(WSIReaderError):
        _ffi.plane_info(ph)
    # Navigation that needs no library call still works.
    assert d.levels[0] is lv and s.default is d and s.pyramids[0] is pyr


def test_shapes_and_dtypes(slide_path):
    with Slide(slide_path) as s:
        d = s.default
        lv = d.levels[0]
        rgb = lv.read_region(0, 0, 40, 30)
        assert rgb.shape == (30, 40, 3) and rgb.dtype == np.uint8
        rgba = lv.read_region(0, 0, 40, 30, rgba=True)
        assert rgba.shape == (30, 40, 4) and rgba.dtype == np.uint8
        assert np.array_equal(rgba[..., :3], rgb) and (rgba[..., 3] == 255).all()
        tw, th = lv.tile_size
        assert lv.decoded_tile(0, 0).shape == (th, tw, 3)
        assert lv.decoded_tile(0, 0, rgba=True).shape == (th, tw, 4)
        if not lv.overlapping:
            assert np.array_equal(lv.stitched_tile(0, 0), lv.decoded_tile(0, 0))

        w, h = d.pyramid.size
        for kernel in ("default", "nearest", "bilinear", "lanczos", "box"):
            out = d.read_region_scaled(0, 0, w, h, out_w=64, out_h=48, kernel=kernel)
            assert out.shape == (48, 64, 3) and out.dtype == np.uint8
        out4 = d.read_region_scaled(0, 0, w, h, out_w=64, out_h=48, rgba=True)
        assert out4.shape == (48, 64, 4)
        assert np.array_equal(out4[..., :3], d.read_region_scaled(0, 0, w, h, out_w=64, out_h=48))


def _fake_reader(width, height, samples, bits, data):
    """A stand-in for a wr_pixels-filling C function, in a format no reader
    produces yet (gray, 16-bit)."""
    def fake(*args):
        px = args[-1]._obj  # ctypes.byref(px)
        row = width * samples * bits // 8
        px.width, px.height, px.samples, px.bits = width, height, samples, bits
        px.stride = row
        if not px.data:
            return _ffi.WR_OK
        if px.capacity < row * height:
            return _ffi.WR_ERR_BUFFER
        ctypes.memmove(px.data, data, row * height)
        return _ffi.WR_OK
    return fake


@pytest.mark.parametrize("samples,bits,shape,dtype", [
    (1, 8, (2, 3), np.uint8),
    (1, 16, (2, 3), np.dtype("<u2")),
    (3, 8, (2, 3, 3), np.uint8),
    (3, 16, (2, 3, 3), np.dtype("<u2")),
    (4, 8, (2, 3, 4), np.uint8),
])
@pytest.mark.parametrize("guess", [(3, 2), (1, 1), None])  # exact, too small, size query
def test_pixel_format_to_array(samples, bits, shape, dtype, guess):
    want = (np.arange(int(np.prod(shape)), dtype=np.uint32) * 4099 % (1 << bits)).astype(dtype)
    want = want.reshape(shape)
    data = want.astype(np.dtype(dtype).newbyteorder("<")).tobytes()
    got = _ffi._pixels_call(_fake_reader(3, 2, samples, bits, data), (), (0, 0),
                            (samples, bits), guess=guess)
    assert got.shape == shape and got.dtype == np.dtype(dtype)
    if bits == 16:
        assert got.dtype.byteorder in ("<", "=") and got.dtype.itemsize == 2
    assert np.array_equal(got, want)


def test_multi_pyramid():
    """Leica-2.ome.tiff: four main images, each its own pyramid with its own
    plane and levels (local-only fixture)."""
    path = _find("ome-tiff/Leica-2.ome.tiff")
    if path is None:
        pytest.skip("ome-tiff/Leica-2.ome.tiff not present")
    with Slide(path) as s:
        assert len(s.pyramids) == 4
        planes = [p.plane() for p in s.pyramids]
        assert len({id(p) for p in planes}) == 4 and len({p._ph for p in planes}) == 4
        assert s.default is planes[0]
        for i, (pyr, pl) in enumerate(zip(s.pyramids, planes)):
            assert pyr.index == i and pl.pyramid is pyr
            assert _ffi.plane_info(pl._ph).pyramid == i
            assert len(pl.levels) == pyr.level_count == 6
            assert pl.levels[0].size == pyr.size
        assert s.pyramids[0].size != s.pyramids[1].size
        # Each plane reads its own image: the coarsest levels differ.
        a, b = planes[0].levels[-1], planes[1].levels[-1]
        assert not np.array_equal(a.read_region(0, 0, 64, 64), b.read_region(0, 0, 64, 64))
