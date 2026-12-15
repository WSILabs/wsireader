from wsireader import _ffi


def test_open_metadata_close(slide_path):
    h = _ffi.open_slide(slide_path)
    try:
        meta = _ffi.metadata(h)
        assert meta["format"]
        assert meta["api_version"][0] == 2
        assert isinstance(meta["levels"], list) and meta["levels"]
        assert all("size" in lv and "downsample" in lv for lv in meta["levels"])
        assert meta["pyramids"]
        for p in meta["pyramids"]:
            assert p["channels"] and p["focal_planes"] and p["levels"]
            assert 0 <= p["nominal_focal_plane"] < len(p["focal_planes"])
            assert all("focal_plane" not in lv for lv in p["levels"])
    finally:
        _ffi.close_slide(h)


def test_open_bad_path_raises():
    import pytest
    from wsireader import WSIReaderError
    with pytest.raises(WSIReaderError):
        _ffi.open_slide("/no/such/slide.svs")
