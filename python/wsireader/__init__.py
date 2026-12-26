"""wsireader — Python bindings for the Go wsireader whole-slide-image reader.

Read whole-slide pathology images as numpy arrays::

    from wsireader import Slide

    with Slide("slide.svs") as s:
        print(s.format, s.mpp, s.magnification)
        level  = s.default.levels[0]                        # full resolution
        region = level.read_region(0, 0, 1024, 1024)        # numpy (H, W, 3) uint8
        raw    = level.tile(0, 0)                           # bytes (compressed)
        label  = s.associated_images["label"]               # numpy
        thumb  = s.thumbnail(width=1024)                    # numpy

A slide holds pyramids (``s.pyramids``; multi-image OME-TIFF has several),
a pyramid holds a plane per channel and focal plane
(``s.pyramids[i].plane(c, z)``), and a plane holds levels. ``s.default`` is
pyramid 0's plane of channel 0 at the nominal focal plane: for a
brightfield slide, its only plane.

A fluorescence pyramid has one gray plane per channel; combine them into RGB
with display settings::

    pyr = s.pyramids[0]
    dapi = pyr.plane(c=0).levels[0].read_region(0, 0, 512, 512)  # (512, 512) uint8
    d = pyr.display_defaults()                                    # list[ChannelDisplay]
    d[1].end = 60                                                 # brighten channel 1
    rgb = pyr.render_composite(0, 0, *pyr.size, out_w=1024, out_h=768, display=d)

A folder of DICOM files can hold several slides (series); list them and open
one by UID::

    import wsireader

    for series in wsireader.dicom_list_series("case_folder"):
        with wsireader.open("case_folder", series_uid=series["series_uid"]) as s:
            ...

Public API: :class:`Slide`, :class:`Pyramid`, :class:`Plane`, :class:`Level`,
:class:`Channel`, :class:`FocalPlane`, :class:`Region`, :class:`ChannelDisplay`, :class:`Rotation`,
:class:`WSIReaderError`, :func:`color_management_available`,
:func:`dicom_list_series`, the JPEG tile and JPEG XL reconstruction
functions :func:`jpeg_splice`, :func:`jpeg_unsplice`,
:func:`jpeg_referenced_tables`, :func:`jpegxl_reconstruct` and
:func:`jpegxl_has_reconstruction`, and
:func:`open` (not in ``__all__``, so ``from wsireader import *`` doesn't
shadow the builtin ``open``).
"""

__version__ = "0.1.0.dev0"


class WSIReaderError(Exception):
    """Raised for any error from the binding.

    Covers open failures, out-of-range tiles/regions, unavailable codecs, and
    use of a slide after :meth:`Slide.close`.
    """


from .slide import Slide, Pyramid, Plane, Level, Channel, FocalPlane, Region, ChannelDisplay, Rotation  # noqa: E402
from . import _ffi  # noqa: E402


def color_management_available():
    """Report whether the library can convert ICC profiles to sRGB (lcms2).

    Without it, ``srgb=True`` reads of a slide that has an ICC profile raise
    :class:`WSIReaderError`; see :meth:`Slide.check_srgb`.
    """
    return _ffi.color_management_available()


def open(path, series_uid=None):  # noqa: A001 - shadows the builtin on purpose
    """Open a slide; the same as ``Slide(path, series_uid=series_uid)``.

    ``series_uid`` picks a DICOM series by its Series Instance UID; see
    :class:`Slide`.
    """
    return Slide(path, series_uid=series_uid)


def dicom_list_series(path):
    """List the DICOM whole-slide series under ``path`` without opening them.

    ``path`` is a folder (every series in it) or one DICOM file (its own
    series). Returns a list of dicts sorted by ``series_uid``, with keys
    ``series_uid``, ``study_uid``, ``frame_of_reference_uid``,
    ``container_identifier``, ``specimen_identifiers`` (list),
    ``accession_number``, ``series_description``, ``series_number`` (int or
    ``None``), ``instance_count``, ``volume_level_count``, ``roles`` (list of
    ``"VOLUME"``/``"LABEL"``/``"OVERVIEW"``/``"THUMBNAIL"``), ``open_path``
    (a file that opens this series), ``dominant`` (the series a plain
    ``Slide(folder)`` opens), ``manufacturer``, ``model`` and
    ``magnification`` (float or ``None``). Missing strings are ``""``.

    Copies of one image (same SOP Instance UID, same image, e.g. a JPEG 2000
    and an HTJ2K re-encoding) are listed once; ``duplicate_count`` counts the
    copies dropped. ``conflicts`` lists SOP Instance UIDs carried by files
    that describe different images, as dicts with ``sop_instance_uid`` and
    ``paths``; such a series doesn't open until the wrong copies are removed.
    Both keys are present from library v0.69.0.

    Raises
    ------
    WSIReaderError
        If the path can't be read or is a file that isn't a DICOM whole-slide
        instance.
    """
    return _ffi.dicom_list_series(path)


def jpeg_splice(prefix, body):
    """A stored JPEG tile with its level's tables spliced in.

    ``body`` is the tile as stored (the bytes :meth:`Level.tile_location`
    points at) and ``prefix`` its level's :meth:`Level.tile_prefix`, or
    :func:`jpeg_referenced_tables` of it; the prefix goes before the body's
    first ``FF DA``. With the full prefix this is :meth:`Level.tile`.
    """
    return _ffi.jpeg_splice(prefix, body)


def jpeg_unsplice(prefix, jpeg):
    """Undo :func:`jpeg_splice`: ``jpeg`` without ``prefix``, byte for byte.

    Raises :class:`WSIReaderError` unless ``prefix`` sits right before the
    JPEG's first SOS marker.
    """
    return _ffi.jpeg_unsplice(prefix, jpeg)


def jpeg_referenced_tables(prefix, tile):
    """``prefix`` (a level's tables) with only the tables ``tile`` uses.

    Keeps the DQT and DHT tables the tile's frame and scans use and the tile
    doesn't define before its frame header; other segments (an Adobe APP14)
    stay. ``tile`` is a stored tile or the JPEG spliced from it, with the
    same result. Splice this, not the whole prefix, into a tile before
    recompressing it as JPEG XL with JPEG reconstruction data (libjxl can't
    keep it for Philips or ImageScope tiles spliced with all their tables).
    To restore a tile::

        jpg = wsireader.jpegxl_reconstruct(jxl, *level.tile_size)
        ref = wsireader.jpeg_referenced_tables(level.tile_prefix(), jpg)
        stored = wsireader.jpeg_unsplice(ref, jpg)
    """
    return _ffi.jpeg_referenced_tables(prefix, tile)


def jpegxl_reconstruct(src, width, height):
    """The JPEG a JPEG XL codestream was recompressed from.

    Uses the codestream's JPEG reconstruction data (a ``jbrd`` box).
    ``width`` and ``height`` are the JPEG's expected size, known apart from
    ``src``: the stored tile's (DZI and SZI edge tiles are smaller than the
    level's tile size), or one recorded when archiving. Taking it from the
    JPEG XL header defeats the bound. A codestream declaring another size is
    refused before it's decoded; a size outside 1 to 65535 raises
    :class:`ValueError`. Raises :class:`WSIReaderError` when there is no
    reconstruction data (it never decodes and re-encodes instead; see
    :func:`jpegxl_has_reconstruction`), and when the JPEG isn't the one the
    container's digest names.

    libjxl 0.11 and 0.12 rebuild another JPEG, with no error, from a 4:4:4
    JPEG that libjxl 0.13 recompressed with its defaults, which leave
    adaptive LF smoothing on; recompressed with smoothing off
    (``JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS`` = 0, as encoders before 0.13
    always wrote), it rebuilds exactly on every libjxl. A container with a
    JPEG digest (:func:`jpegxl_add_digest`) is checked against it; without
    one, nothing can tell, so an archive should record one. The digest
    guards against that and accidental damage, not tampering: it isn't
    keyed.
    """
    return _ffi.jpegxl_reconstruct(src, width, height)


def jpegxl_add_digest(jxl, jpeg):
    """``jxl`` with a box recording the length and SHA-256 of ``jpeg``.

    ``jxl`` is a container with JPEG reconstruction data and ``jpeg`` the
    JPEG it was recompressed from; :func:`jpegxl_reconstruct` then refuses
    to return any other JPEG. The box is 65 bytes, before the codestream,
    and JPEG XL readers skip it. A container with a digest of ``jpeg``
    already comes back unchanged; one with a digest of another JPEG, or
    without reconstruction data, raises :class:`WSIReaderError`.
    """
    return _ffi.jpegxl_add_digest(jxl, jpeg)


def jpegxl_has_reconstruction(src):
    """Whether ``src`` carries JPEG reconstruction data libjxl looks for.

    One ``jbrd`` box, before the codestream ends. Reads only the container's
    boxes. libjxl's encoder puts the box before the codestream's first frame;
    one placed inside the frame also gives ``True``, though libjxl doesn't
    use it.
    """
    return _ffi.jpegxl_has_reconstruction(src)


__all__ = ["Slide", "Pyramid", "Plane", "Level", "Channel", "FocalPlane", "Region", "ChannelDisplay", "Rotation",
           "WSIReaderError", "color_management_available", "dicom_list_series",
           "jpeg_splice", "jpeg_unsplice", "jpeg_referenced_tables", "jpegxl_reconstruct",
           "jpegxl_has_reconstruction", "jpegxl_add_digest",
           "__version__"]
