"""A DICOM Z-stack (#85): 3DHISTECH stores each level twice, as a 5-plane
Z-stack 1 um apart and as its extended-depth-of-field (EDF) image. They open
as two pyramids, the EDF one first. Local only (6.8 GB); the raw tile hash is
pydicom's frame (TILED_FULL order, PS3.3 C.7.6.17.3)."""
import hashlib
import os
import pathlib

import pytest

from wsireader import FocalPlane, Slide

ZSTACK = "dicom/3DHISTECH-ZSTACK"


@pytest.fixture(scope="module")
def zstack():
    roots = []
    if os.environ.get("WSIREADER_TESTDIR"):
        roots.append(pathlib.Path(os.environ["WSIREADER_TESTDIR"]))
    roots.append(pathlib.Path(__file__).resolve().parents[2] / "sample_files")
    path = next((r / ZSTACK for r in roots if (r / ZSTACK).is_dir()), None)
    if path is None:
        pytest.skip(f"{ZSTACK} not present")
    with Slide(str(path)) as s:
        yield s


def test_pyramids(zstack):
    edf, z = zstack.pyramids
    assert edf.extended_depth_of_field and not z.extended_depth_of_field
    assert edf.focal_planes == [FocalPlane(0.0)]
    assert z.focal_planes == [FocalPlane(float(dz)) for dz in (-2, -1, 0, 1, 2)]
    assert z.nominal_focal_plane == 2
    assert zstack.default is edf.plane()


def test_plane_tile(zstack):
    # Focal plane 3, level 0, tile (30, 44): frame 11545, the first of the
    # level's second concatenation part.
    tile = zstack.pyramids[1].plane(0, 3).levels[0].tile(30, 44)
    assert hashlib.sha256(tile).hexdigest() == "4218af334649c160523127b92ff79fc75762b3cd9a244587b93d06d1e1c44a3d"
