"""Advisory display rotations (#37, API 2.3). A MIRAX quick save (public,
wsi-fixtures) stores the slide portrait without VIMSLIDE_SLIDE_ROTATION, so
90 by convention, and has a label, 180 by convention. An SVS says nothing:
Rotation(), 0 and "none"."""
import os
import pathlib

import pytest

from wsireader import Rotation, Slide


def _fixture(rel):
    roots = []
    if os.environ.get("WSIREADER_TESTDIR"):
        roots.append(pathlib.Path(os.environ["WSIREADER_TESTDIR"]))
    roots.append(pathlib.Path(__file__).resolve().parents[2] / "sample_files")
    path = next((r / rel for r in roots if (r / rel).exists()), None)
    if path is None:
        pytest.skip(f"{rel} not present")
    return str(path)


def test_mirax_rotation():
    with Slide(_fixture("mrxs/CMU-1-Saved-1_16.mrxs")) as s:
        assert s.slide_rotation == Rotation(90, "convention")
        assert s.label_rotation == Rotation(180, "convention")


def test_no_rotation():
    with Slide(_fixture("svs/CMU-1-Small-Region.svs")) as s:
        assert s.slide_rotation == Rotation() == Rotation(0, "none")
        assert s.label_rotation == Rotation()
