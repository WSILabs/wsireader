"""Focal planes without a known spacing (#125): an OME-TIFF Z-stack without
PhysicalSizeZ opens with every offset 0 and focal_plane_spacing_unknown set.
The synthetic files are the Go tests' (formats/ometiff/testdata)."""
import pathlib

import pytest

from wsireader import FocalPlane, Slide

TESTDATA = pathlib.Path(__file__).resolve().parents[2] / "formats" / "ometiff" / "testdata"


@pytest.mark.parametrize("name, unknown, offsets", [
    ("rgb-zstack-nophysz.ome.tif", True, [0.0, 0.0, 0.0]),
    ("rgb-zstack.ome.tif", False, [-2.0, 0.0, 2.0]),
])
def test_spacing_unknown(name, unknown, offsets):
    path = TESTDATA / name
    if not path.is_file():
        pytest.skip(f"{path} not present")
    with Slide(str(path)) as s:
        pyr = s.pyramids[0]
        assert pyr.focal_plane_spacing_unknown is unknown
        assert pyr.focal_planes == [FocalPlane(o) for o in offsets]
        assert pyr.nominal_focal_plane == 1
        # One focal plane has no spacing to know.
        assert s.pyramids[1].focal_plane_spacing_unknown is False
