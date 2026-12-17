"""Focal planes (#42 step 5) on the retina_large crop: a confocal Z-stack of
2 channels x 64 focal planes 0.2 um apart (and Imaris' second resolution
level as a second pyramid of 2 x 32), Gray8, the middle plane nominal.

Expected hashes are tifffile's (each page's palette indices)."""
import hashlib
import os
import pathlib

import numpy as np
import pytest

from wsireader import FocalPlane, Slide, WSIReaderError

RETINA = "ome-tiff/retina_large_crop.ome.tiff"


@pytest.fixture(scope="module")
def retina():
    roots = []
    if os.environ.get("WSIREADER_TESTDIR"):
        roots.append(pathlib.Path(os.environ["WSIREADER_TESTDIR"]))
    roots.append(pathlib.Path(__file__).resolve().parents[2] / "sample_files")
    path = next((r / RETINA for r in roots if (r / RETINA).is_file()), None)
    if path is None:
        pytest.skip(f"{RETINA} not present")
    with Slide(str(path)) as s:
        yield s


def test_focal_planes(retina):
    assert len(retina.pyramids) == 2
    for pyr, n, nominal, dz in ((retina.pyramids[0], 64, 31, 0.19999999999999998),
                                (retina.pyramids[1], 32, 15, 0.39999999999999997)):
        assert pyr.focal_planes == [FocalPlane((z - nominal) * dz) for z in range(n)]
        assert pyr.nominal_focal_plane == nominal
        assert [ch.color for ch in pyr.channels] == [(255, 0, 0), (0, 255, 0)]
        assert all((ch.name, ch.samples, ch.bits_stored) == ("", 1, 8) for ch in pyr.channels)
    pyr = retina.pyramids[0]
    assert retina.default is pyr.plane() is pyr.plane(0, 31)
    pl = pyr.plane(1, 63)
    assert (pl.c, pl.z, pl.samples, pl.bits) == (1, 63, 1, 8)
    assert pl.focal_plane is pyr.focal_planes[63]
    with pytest.raises(WSIReaderError):
        pyr.plane(0, 64)


def test_stack(retina):
    pyr = retina.pyramids[0]
    stack = np.stack([pyr.plane(1, z).levels[2].read_region(0, 0, 144, 96) for z in range(64)])
    assert stack.dtype == np.uint8 and stack.shape == (64, 96, 144)
    want = "c0111ec799ae5c4af786b7ea0bd8d84c2c3482134501a2e4e07d10ec4fa6c7a5"  # all 64 planes
    assert hashlib.sha256(stack.tobytes()).hexdigest() == want
    want = "a2309b9abef9d1744aecd4e9f712976e4fd1b1d0d8a7afddc77881d7bb2b3cf2"
    assert hashlib.sha256(stack[63].tobytes()).hexdigest() == want
    nominal = pyr.plane(1, 31).levels[0].read_region(0, 0, 576, 384)
    want = "1cf37abfb6d8a3dbed980685f97daa9df9eb189324f56d575922c1776c05f458"
    assert hashlib.sha256(nominal.tobytes()).hexdigest() == want


def test_composite_at_z(retina):
    pyr = retina.pyramids[0]
    d = pyr.display_defaults(31)
    assert [(e.start, e.end) for e in d] == [(0, 183), (0, 170)]
    rgb = pyr.render_composite(0, 0, 576, 384, out_w=576, out_h=384, display=d, z=31)
    want = "3bf75824784291c0228dc333f114150ba81fea4433645a306e7373baee3132d6"
    assert rgb.shape == (384, 576, 3)
    assert hashlib.sha256(rgb.tobytes()).hexdigest() == want
