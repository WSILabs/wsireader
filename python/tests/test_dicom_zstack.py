"""A DICOM Z-stack (#85): 3DHISTECH stores each level twice, as a 5-plane
Z-stack 1 um apart and as its extended-depth-of-field (EDF) image. They open
as two pyramids, the EDF one first. The fixture is the wsi-fixtures v16 crop
(8192 x 4096 of level 0); the raw tile hash is pydicom's frame (TILED_FULL
order, PS3.3 C.7.6.17.3)."""
import hashlib
import os
import pathlib

import pytest

from wsireader import FocalPlane, Slide

ZSTACK = "dicom/3DHISTECH-ZSTACK-crop"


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


def test_edf_provenance(zstack):
    # #96: every EDF instance records Number of Focal Planes 5 and Distance
    # Between Focal Planes 1 um; the Z-stack isn't EDF and reports neither.
    edf, z = zstack.pyramids
    assert (edf.edf_focal_planes, edf.edf_focal_plane_spacing_microns) == (5, 1.0)
    assert (z.edf_focal_planes, z.edf_focal_plane_spacing_microns) == (0, 0.0)


def test_plane_tile(zstack):
    # Focal plane 3, level 0, tile (5, 2): frame 117, the first of the
    # level's second concatenation part.
    tile = zstack.pyramids[1].plane(0, 3).levels[0].tile(5, 2)
    assert hashlib.sha256(tile).hexdigest() == "c19b77a258bcca9caf04c13d5eef6728defcd5b02cd76840d5f5250dacbb8d1d"
    assert zstack.pyramids[1].size == zstack.pyramids[0].size == (8192, 4096)


def test_thumbnail_size(zstack):
    # 3DHISTECH's thumbnail swaps its Total Pixel Matrix against its frame
    # (2024 x 896 for an 896 x 2024 JPEG); its size is the frame's (#87).
    assert zstack.associated_info["thumbnail"]["size"] == [896, 2024]
    assert zstack.associated_image("thumbnail").shape == (2024, 896, 3)
