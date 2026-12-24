"""Scanned regions (#145): a multi-region Leica SCN and a multi-AOI BIF
report each region in level-0 pixels; other slides one covering level 0.
The files are the Go tests' synthetic ones."""
import pathlib

import pytest

from wsireader import Pyramid, Region, Slide

ROOT = pathlib.Path(__file__).resolve().parents[2]


@pytest.mark.parametrize("rel, want", [
    ("formats/leicascn/testdata/regions.scn",
     [Region(0, 0, 150, 100), Region(170, 37, 120, 88), Region(100, 70, 80, 60)]),
    ("tests/fuzz/testdata/seeds/bif-legacy.bif",
     [Region(0, 2, 61, 78), Region(58, 0, 62, 77)]),
    ("formats/leicascn/testdata/channels.scn", None),
])
def test_regions(rel, want):
    path = ROOT / rel
    if not path.is_file():
        pytest.skip(f"{path} not present")
    with Slide(str(path)) as s:
        pyr = s.pyramids[0]
        if want is None:  # one region covering level 0
            want = [Region(0, 0, *pyr.size)]
        assert pyr.regions == want


def test_regions_older_library():
    """A library older than API 2.7 writes no "regions": one region
    covering level 0."""
    meta = {"levels": [{"size": [300, 200]}], "channels": [], "focal_planes": []}
    assert Pyramid(None, meta, 0).regions == [Region(0, 0, 300, 200)]
    meta["regions"] = [{"x": 1, "y": 2, "width": 3, "height": 4}]
    assert Pyramid(None, meta, 0).regions == [Region(1, 2, 3, 4)]
