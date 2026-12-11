"""DICOM series listing and open-by-UID (API 1.2).

The two-series cases build a folder from the 3DHISTECH-JP2K fixture (five
VOLUME instances, one series): the original files plus three copies whose
Series Instance UID is byte-patched to a same-length UID that sorts first.
"""
import os
import pathlib

import pytest

import wsireader
from wsireader import WSIReaderError, Slide
from wsireader import _ffi

KEYS = {
    "series_uid", "study_uid", "frame_of_reference_uid", "container_identifier",
    "specimen_identifiers", "accession_number", "series_description", "series_number",
    "instance_count", "volume_level_count", "roles", "open_path", "dominant",
    "manufacturer", "model", "magnification", "duplicate_count", "conflicts",
}


def _find_dicom():
    roots = []
    if os.environ.get("WSIREADER_TESTDIR"):
        roots.append(pathlib.Path(os.environ["WSIREADER_TESTDIR"]))
    roots.append(pathlib.Path(__file__).resolve().parents[2] / "sample_files")
    for root in roots:
        d = root / "dicom" / "3DHISTECH-JP2K"
        if d.is_dir() and sorted(d.glob("*.dcm")):
            return d
    return None


@pytest.fixture(scope="module")
def jp2k_dir():
    d = _find_dicom()
    if d is None:
        pytest.skip("3DHISTECH-JP2K DICOM fixture not found")
    if _ffi._api_minor < 2:
        pytest.skip("libwsireader older than API 1.2")
    return d


@pytest.fixture
def two_series(jp2k_dir, tmp_path):
    """(folder, original uid, clone uid): 5-VOLUME original + 3-VOLUME clone."""
    orig = wsireader.dicom_list_series(jp2k_dir)[0]["series_uid"]
    low = orig[:-1] + ("0" if orig[-1] != "0" else "1")
    if low >= orig:
        pytest.skip("can't make a UID that sorts first")
    files = sorted(jp2k_dir.glob("*.dcm"))
    for i, p in enumerate(files):
        b = p.read_bytes()
        assert orig.encode() in b
        (tmp_path / ("a_" + p.name)).write_bytes(b)
        if i < 3:
            # A different series needs its own SOP Instance UIDs: sharing
            # the originals' makes its files conflicting instances (#15).
            sop = _sop_instance_uid(b)
            new_sop = sop[:-1] + str((int(sop[-1]) + 1) % 10)
            b = b.replace(orig.encode(), low.encode()).replace(sop.encode(), new_sop.encode())
            (tmp_path / ("b_" + p.name)).write_bytes(b)
    return tmp_path, orig, low


def _sop_instance_uid(b):
    """The SOP Instance UID (0008,0018, explicit VR UI) of a DICOM file."""
    i = b.index(b"\x08\x00\x18\x00UI")
    n = int.from_bytes(b[i + 6:i + 8], "little")
    return b[i + 8:i + 8 + n].rstrip(b"\x00 ").decode()


def test_list_fixture(jp2k_dir):
    series = wsireader.dicom_list_series(jp2k_dir)
    assert len(series) == 1
    s = series[0]
    assert set(s) == KEYS
    assert s["container_identifier"] == "826"
    assert s["accession_number"] == "A20210527083722"
    assert s["specimen_identifiers"] == ["Unknown_0_20210527083722"]
    assert s["series_number"] is None  # present but empty in this file
    assert s["series_description"] == ""
    assert s["roles"] == ["VOLUME"]
    assert s["instance_count"] == 5 and s["volume_level_count"] == 5
    assert s["dominant"] is True
    assert os.path.isabs(s["open_path"])
    # A single .dcm lists its own series.
    one = wsireader.dicom_list_series(s["open_path"])
    assert [x["series_uid"] for x in one] == [s["series_uid"]]


def test_two_series(two_series):
    folder, orig, low = two_series
    series = wsireader.dicom_list_series(folder)
    assert [s["series_uid"] for s in series] == [low, orig]  # sorted
    assert [s["dominant"] for s in series] == [False, True]  # most VOLUME wins
    assert [s["volume_level_count"] for s in series] == [3, 5]
    assert wsireader.dicom_list_series(folder) == series  # deterministic

    with Slide(folder) as s:  # default: the dominant series
        assert s.properties["dicom.SeriesInstanceUID"] == orig
        assert s.properties["dicom.series_count"] == "2"
    for entry in series:
        uid = entry["series_uid"]
        with wsireader.open(folder, series_uid=uid) as s:
            assert s.format == "dicom"
            assert s.properties["dicom.SeriesInstanceUID"] == uid
            assert len(s.levels) == entry["volume_level_count"]
        with Slide(entry["open_path"]) as s:
            assert s.properties["dicom.SeriesInstanceUID"] == uid


def test_series_errors(two_series):
    folder, orig, low = two_series
    with pytest.raises(WSIReaderError):
        Slide(folder, series_uid="1.2.3.4.5")
    with pytest.raises(WSIReaderError):  # the file decides the series
        Slide(folder / "b_000010.dcm", series_uid=orig)
    with pytest.raises(WSIReaderError):
        wsireader.dicom_list_series(folder / "missing")


def test_non_dicom(jp2k_dir, slide_path):
    if not slide_path.lower().endswith(".svs"):
        pytest.skip("needs a non-DICOM slide")
    with pytest.raises(WSIReaderError):
        wsireader.dicom_list_series(slide_path)
    with pytest.raises(WSIReaderError):
        Slide(slide_path, series_uid="1.2")
    with Slide(slide_path, series_uid="") as s:  # "" = default
        assert s.format == "svs"


def test_series_uid_needs_api_1_2(slide_path, monkeypatch):
    monkeypatch.setattr(_ffi, "_api_minor", 1)
    with pytest.raises(WSIReaderError, match="API 1.2"):
        Slide(slide_path, series_uid="1.2")
    with Slide(slide_path) as s:  # no UID: still fine
        assert s.format
