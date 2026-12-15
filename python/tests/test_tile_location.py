import os

import pytest

import wsireader


def test_tile_location_round_trip(slide_path):
    """The located bytes, with the prefix spliced before SOS, are the raw tile."""
    with wsireader.Slide(slide_path) as s:
        sources = s.sources
        assert sources and all("\\" not in p for p in sources)
        base = os.path.dirname(slide_path)
        lv = s.default.levels[0]
        loc = lv.tile_location(0, 0)
        if loc is None:
            pytest.skip("first tile of this fixture isn't stored as a byte range")
        src, off, n = loc
        with open(os.path.join(base, sources[src]), "rb") as f:
            f.seek(off)
            body = f.read(n)
        prefix = lv.tile_prefix()
        if prefix:
            sos = body.index(b"\xff\xda")
            body = body[:sos] + prefix + body[sos:]
        assert body == lv.tile(0, 0)


def test_tile_location_out_of_range(slide_path):
    with wsireader.Slide(slide_path) as s:
        lv = s.default.levels[0]
        with pytest.raises(wsireader.WSIReaderError):
            lv.tile_location(lv.grid[0], 0)
