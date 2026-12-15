import numpy as np
from wsireader import _ffi


def _level0(h):
    """(level handle, native (samples, bits)) of the default plane's level 0."""
    dp = _ffi.default_plane(h)
    info = _ffi.plane_info(dp)
    return _ffi.level_get(dp, 0), (info.samples, info.bits)


def test_raw_tile_bytes(slide_path):
    h = _ffi.open_slide(slide_path)
    try:
        lv, _ = _level0(h)
        b = _ffi.tile(lv, 0, 0)
        assert isinstance(b, (bytes, bytearray)) and len(b) > 0
    finally:
        _ffi.close_slide(h)


def test_decoded_tile_shape(slide_path):
    h = _ffi.open_slide(slide_path)
    try:
        meta = _ffi.metadata(h)
        tw, th = meta["levels"][0]["tile_size"]
        lv, native = _level0(h)
        arr = _ffi.decoded_tile(lv, 0, 0, native, rgba=False)
        assert arr.dtype == np.uint8 and arr.ndim == 3 and arr.shape[2] == 3
        assert arr.shape[0] <= th and arr.shape[1] <= tw  # edge tiles may be smaller
        rgba = _ffi.decoded_tile(lv, 0, 0, native, rgba=True)
        assert rgba.shape[2] == 4
    finally:
        _ffi.close_slide(h)


def test_read_region_shape(slide_path):
    h = _ffi.open_slide(slide_path)
    try:
        lv, native = _level0(h)
        arr = _ffi.read_region(lv, 0, 0, 64, 48, native, rgba=False)
        assert arr.shape == (48, 64, 3) and arr.dtype == np.uint8
    finally:
        _ffi.close_slide(h)


def test_srgb_flag(slide_path):
    """srgb=True passes WR_DECODE_SRGB: it succeeds exactly when check_srgb
    does, and otherwise raises the same error instead of returning pixels
    that aren't sRGB."""
    import pytest
    from wsireader import WSIReaderError, Slide, color_management_available

    assert isinstance(color_management_available(), bool)
    with Slide(slide_path) as s:
        lvl = s.default.levels[0]
        plain = lvl.read_region(0, 0, 64, 48)
        assert np.array_equal(plain, lvl.read_region(0, 0, 64, 48, srgb=False))
        try:
            s.check_srgb()
        except WSIReaderError as e:
            with pytest.raises(WSIReaderError) as read_err:
                lvl.read_region(0, 0, 64, 48, srgb=True)
            assert str(read_err.value) == str(e)
            with pytest.raises(WSIReaderError):
                s.thumbnail(width=64, srgb=True)
            return
        conv = lvl.read_region(0, 0, 64, 48, srgb=True)
        assert conv.shape == plain.shape and conv.dtype == np.uint8
        assert s.thumbnail(width=64, srgb=True).shape[1] == 64


def test_associated_srgb(slide_path):
    """srgb=True on an associated image converts it only when a profile
    describes it: its own, or the slide's for an image built from the
    pyramid ("slide", e.g. an Aperio SVS thumbnail). One without (every TIFF
    fixture's labels) is unchanged."""
    import pytest
    from wsireader import WSIReaderError, Slide

    with Slide(slide_path) as s:
        for name in s.associated_images:
            info = s.associated_info[name]
            assert info["color_source"] in ("none", "own", "slide")
            if info["color_source"] == "none":
                assert info["icc_size"] == 0
            elif info["color_source"] == "own":
                assert info["icc_size"] > 0
            # "slide": icc_size is the slide's profile, 0 when it has none
            plain = s.associated_image(name)
            assert np.array_equal(plain, s.associated_images[name])
            if info["icc_size"] == 0:
                s.check_associated_srgb(name)
                assert np.array_equal(plain, s.associated_image(name, srgb=True))
        with pytest.raises(WSIReaderError):
            s.associated_image("no-such-image", srgb=True)


def test_associated_srgb_dicom_own_profile():
    """A DICOM label carries its own profile: srgb=True converts it, or
    fails like check_associated_srgb without color management."""
    import os
    import pathlib
    import pytest
    from wsireader import WSIReaderError, Slide, color_management_available

    roots = [pathlib.Path(os.environ["WSIREADER_TESTDIR"])] if os.environ.get("WSIREADER_TESTDIR") else []
    roots.append(pathlib.Path(__file__).resolve().parents[2] / "sample_files")
    path = next((r / "dicom" / "scan_621_grundium_dicom" for r in roots
                 if (r / "dicom" / "scan_621_grundium_dicom").is_dir()), None)
    if path is None:
        pytest.skip("scan_621_grundium_dicom fixture not found")
    with Slide(str(path)) as s:
        assert s.associated_info["label"]["color_source"] == "own"
        assert s.associated_info["label"]["icc_size"] > 0
        plain = s.associated_image("label")
        if not color_management_available():
            with pytest.raises(WSIReaderError):
                s.check_associated_srgb("label")
            with pytest.raises(WSIReaderError):
                s.associated_image("label", srgb=True)
            return
        s.check_associated_srgb("label")
        conv = s.associated_image("label", srgb=True)
        assert conv.shape == plain.shape and not np.array_equal(conv, plain)
