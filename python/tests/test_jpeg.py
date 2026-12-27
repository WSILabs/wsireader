"""JPEG splice and JPEG XL reconstruction (API 2.8, #156)."""
import pathlib

import pytest

import wsireader

JBRD = pathlib.Path(__file__).resolve().parents[2] / "decoder" / "jpegxl" / "testdata" / "jbrd"
CASES = ["aperio", "philips", "own-dqt", "nonsquare"]


def _read(name):
    p = JBRD / name
    if not p.exists():
        pytest.skip(f"{p} not present")
    return p.read_bytes()


@pytest.mark.parametrize("name", CASES)
def test_archive_round_trip(name):
    """Splice the tables a tile uses, reconstruct the JPEG from its JPEG XL,
    and take the tables back out: the stored tile again."""
    prefix, body = _read(name + ".prefix"), _read(name + ".body")
    jpg, jxl = _read(name + ".jpg"), _read(name + ".jxl")
    ref = wsireader.jpeg_referenced_tables(prefix, body)
    assert len(ref) <= len(prefix)
    assert wsireader.jpeg_splice(ref, body) == jpg
    assert wsireader.jpegxl_has_reconstruction(jxl)
    rec = _reconstruct(jxl, *_size(jpg))
    assert rec == jpg
    assert wsireader.jpeg_referenced_tables(prefix, rec) == ref
    assert wsireader.jpeg_unsplice(ref, rec) == body
    with_digest = wsireader.jpegxl_add_digest(jxl, jpg)
    assert len(with_digest) == len(jxl) + 65
    assert wsireader.jpegxl_add_digest(with_digest, jpg) == with_digest
    assert wsireader.jpegxl_reconstruct(with_digest, *_size(jpg)) == jpg


@pytest.mark.parametrize("name", CASES)
def test_full_splice_round_trip(name):
    prefix, body = _read(name + ".prefix"), _read(name + ".body")
    full = wsireader.jpeg_splice(prefix, body)
    assert wsireader.jpeg_unsplice(prefix, full) == body


def test_referenced_tables_trim():
    """Philips tables carry a second table set no component uses."""
    prefix, body = _read("philips.prefix"), _read("philips.body")
    assert len(wsireader.jpeg_referenced_tables(prefix, body)) < len(prefix)


def test_errors():
    prefix = _read("aperio.prefix")
    with pytest.raises(wsireader.WSIReaderError):
        wsireader.jpeg_unsplice(prefix, b"\xff\xd8\xff\xda\x00\x02\xff\xd9")
    with pytest.raises(wsireader.WSIReaderError):
        wsireader.jpeg_referenced_tables(prefix, b"not a JPEG")
    pixels = (JBRD.parent / "sample_tile.jxl").read_bytes()
    assert not wsireader.jpegxl_has_reconstruction(pixels)
    with pytest.raises(wsireader.WSIReaderError, match="reconstruction"):
        wsireader.jpegxl_reconstruct(pixels, 240, 240)
    jxl, jpg = _read("aperio.jxl"), _read("aperio.jpg")
    w, h = _size(jpg)
    with pytest.raises(wsireader.WSIReaderError, match="expected"):
        wsireader.jpegxl_reconstruct(jxl, w, h + 1)
    ns = _read("nonsquare.jxl")
    w, h = _size(_read("nonsquare.jpg"))
    assert w != h
    with pytest.raises(wsireader.WSIReaderError, match="expected"):
        wsireader.jpegxl_reconstruct(ns, h, w)
    for bad in [(0, 240), (240, 65536), (2**32 + 240, 240)]:
        with pytest.raises(ValueError):
            wsireader.jpegxl_reconstruct(jxl, *bad)
    with pytest.raises(wsireader.WSIReaderError):
        wsireader.jpegxl_add_digest(pixels, jpg)
    with_digest = wsireader.jpegxl_add_digest(jxl, jpg)
    with pytest.raises(wsireader.WSIReaderError, match="digest"):
        wsireader.jpegxl_add_digest(with_digest, _read("philips.jpg"))


def _reconstruct(jxl, w, h):
    """jpegxl_reconstruct, skipping the test where the library can't:
    it links a libjxl older than 0.13 (#166), as a dev build on Ubuntu's
    libjxl does."""
    try:
        return wsireader.jpegxl_reconstruct(jxl, w, h)
    except wsireader.WSIReaderError as e:
        if "needs libjxl 0.13" in str(e):
            pytest.skip(str(e))
        raise


def _size(jpg):
    """A baseline JPEG's (width, height), from its SOF0."""
    i = jpg.index(b"\xff\xc0")
    h = int.from_bytes(jpg[i + 5:i + 7], "big")
    w = int.from_bytes(jpg[i + 7:i + 9], "big")
    return w, h
