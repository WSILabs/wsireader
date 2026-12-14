"""Public numpy-first facade: :class:`Slide` and :class:`Level`.

Open a whole-slide image with :class:`Slide`, then read raw or decoded tiles,
arbitrary regions, associated images, and rendered thumbnails/macro — decoded
pixels come back as ``numpy`` ``uint8`` arrays shaped ``(H, W, 3)`` (or
``(H, W, 4)`` with ``rgba=True``); raw tiles come back as compressed ``bytes``.
"""

from collections.abc import Mapping

from . import _ffi
from . import WSIReaderError


class _AssociatedMap(Mapping):
    """Lazy, read-only ``{name: numpy array}`` mapping of associated images.

    Behaves like a dict (``in``, ``len``, iteration, ``.keys()``/``.items()``);
    each value is decoded on first access via the FFI shim, openslide-style.
    Reachable as :attr:`Slide.associated_images`.
    """

    def __init__(self, slide, names):
        self._slide = slide
        self._names = list(names)

    def __getitem__(self, name):
        if name not in self._names:
            raise KeyError(name)
        return self._slide._associated(name)

    def __iter__(self):
        return iter(self._names)

    def __len__(self):
        return len(self._names)


class Level:
    """One pyramid level of a :class:`Slide`.

    Obtained from :attr:`Slide.levels` (do not construct directly). All pixel
    methods raise :class:`WSIReaderError` if the owning slide has been closed.

    Attributes
    ----------
    index : int
        Level index; ``0`` is full resolution.
    size : tuple[int, int]
        ``(width, height)`` of the level in pixels.
    tile_size : tuple[int, int]
        ``(tile_width, tile_height)`` of the stored tile grid.
    grid : tuple[int, int]
        ``(columns, rows)`` — the number of tiles across and down.
    downsample : float
        Linear downsample factor relative to level 0 (``1.0`` at level 0).
    overlapping : bool
        ``True`` when stored tiles overlap and ``grid`` no longer tiles ``size``
        cleanly (e.g. stitched Ventana BIF); use :meth:`read_region` for a clean
        image rather than assembling tiles yourself.
    """

    def __init__(self, slide, meta, index):
        self._slide = slide
        self.index = index
        self.size = tuple(meta["size"])
        self.tile_size = tuple(meta["tile_size"])
        self.grid = tuple(meta["grid"])
        self.downsample = float(meta["downsample"])
        self.overlapping = bool(meta.get("overlapping", False))

    def _handle(self):
        """Return the live FFI handle, or raise WSIReaderError if the slide is closed."""
        h = self._slide._h
        if h is None:
            raise WSIReaderError("wsireader: slide is closed")
        return h

    def tile(self, x, y):
        """Return the raw compressed bytes of tile ``(x, y)`` — no decode.

        The bitstream is returned exactly as stored on disk (e.g. a JPEG or
        JPEG 2000 frame), the zero-copy fast path for tile servers/transcoders.

        Parameters
        ----------
        x, y : int
            Tile column and row in the level's tile grid.

        Returns
        -------
        bytes
            The compressed tile bitstream.

        Raises
        ------
        WSIReaderError
            If the slide is closed or ``(x, y)`` is out of range.
        """
        return _ffi.tile(self._handle(), self.index, x, y)

    def tile_location(self, x, y):
        """Where tile ``(x, y)``'s stored bytes live in a source file.

        For serving a tile with one HTTP range read. The ``length`` bytes at
        ``offset`` of ``slide.sources[source]``, with :meth:`tile_prefix`
        spliced in before the first SOS marker (``FF DA``) when it isn't
        empty, equal :meth:`tile`.

        Returns
        -------
        tuple[int, int, int] or None
            ``(source, offset, length)``, or ``None`` when wsireader builds the
            tile (every NDPI level, blank fills; bare DZI) or the cell is empty.

        Raises
        ------
        WSIReaderError
            If the slide is closed, ``(x, y)`` is out of range, or the library
            is older than API 1.4.
        """
        return _ffi.tile_location(self._handle(), self.index, x, y)

    def tile_prefix(self):
        """The level's shared JPEG tables prefix (``b""`` when tiles are
        self-contained); see :meth:`tile_location`."""
        return _ffi.tile_prefix(self._handle(), self.index)

    def decoded_tile(self, x, y, rgba=False, srgb=False):
        """Decode tile ``(x, y)`` to a numpy array.

        Parameters
        ----------
        x, y : int
            Tile column and row in the level's tile grid.
        rgba : bool, optional
            If ``True`` return ``(H, W, 4)`` RGBA; otherwise ``(H, W, 3)`` RGB.
        srgb : bool, optional
            If ``True`` convert the tissue from the slide's ICC profile to
            sRGB; the white background around it stays exactly white. A
            slide without a profile is returned as decoded (taken as sRGB);
            one whose profile can't be applied raises
            :class:`WSIReaderError` (see :meth:`Slide.check_srgb`).

        Returns
        -------
        numpy.ndarray
            ``uint8`` array of shape ``(H, W, 3)`` or ``(H, W, 4)``. Edge tiles
            may be smaller than ``tile_size``.

        Raises
        ------
        WSIReaderError
            If the slide is closed, the tile is out of range, or the codec is
            unavailable in this build.
        """
        return _ffi.decoded_tile(self._handle(), self.index, x, y, rgba=rgba, srgb=srgb)

    def read_region(self, x, y, w, h, rgba=False, srgb=False):
        """Decode an arbitrary ``w``×``h`` region of this level.

        Coordinates and size are in this level's pixel space (not level-0). For
        overlapping levels this composites a clean image (unlike raw tiles).

        Parameters
        ----------
        x, y : int
            Top-left corner of the region, in this level's pixels.
        w, h : int
            Region width and height in pixels.
        rgba : bool, optional
            If ``True`` return ``(h, w, 4)`` RGBA; otherwise ``(h, w, 3)`` RGB.
        srgb : bool, optional
            If ``True`` convert the pixels from the slide's ICC profile to
            sRGB. A slide without a profile is returned as decoded (taken as
            sRGB); one whose profile can't be applied raises
            :class:`WSIReaderError` (see :meth:`Slide.check_srgb`).

        Returns
        -------
        numpy.ndarray
            ``uint8`` array of shape ``(h, w, 3)`` or ``(h, w, 4)``.

        Raises
        ------
        WSIReaderError
            If the slide is closed or the region cannot be read.
        """
        return _ffi.read_region(self._handle(), self.index, x, y, w, h, rgba=rgba, srgb=srgb)

    @property
    def tiff_tags(self):
        """Raw TIFF tags for this level as a list of dicts, or ``None``.

        Each entry is ``{"number": int, "name": str}`` plus ``"ascii"`` or
        ``"uints"`` when the tag carries such a value. ``None`` for non-TIFF
        formats or levels without tags.

        Raises
        ------
        WSIReaderError
            If the slide is closed.
        """
        return _ffi.tiff_tags(self._handle(), self.index)


class Slide:
    """An open whole-slide image.

    Use as a context manager (recommended) so the native handle is always
    released::

        with Slide("slide.svs") as s:
            region = s.levels[0].read_region(0, 0, 1024, 1024)

    Parameters
    ----------
    path : str or os.PathLike
        Filesystem path to the slide (or, for multi-file formats such as DICOM,
        a directory or a member file).
    series_uid : str, optional
        DICOM only: the Series Instance UID of the series to open (see
        :func:`wsireader.dicom_list_series`). By default a folder opens its
        dominant series and a DICOM file its own series. A path that isn't
        DICOM, a UID with no series in the folder, or a DICOM file of another
        series raises :class:`WSIReaderError`, as does a library older than
        API 1.2.

    Attributes
    ----------
    format : str
        Detected format identifier (e.g. ``"svs"``, ``"ndpi"``).
    mpp : tuple[float, float] or None
        Microns-per-pixel ``(x, y)`` at level 0, or ``None`` if the slide does
        not carry it.
    magnification : float or None
        Objective magnification (e.g. ``40.0``), or ``None`` if unknown.
    properties : dict[str, str]
        Format-specific and vendor-namespaced metadata key/value pairs.
    levels : list[Level]
        Pyramid levels, finest first (``levels[0]`` is full resolution).
    associated_images : Mapping[str, numpy.ndarray]
        Lazy mapping of associated-image name (e.g. ``"label"``, ``"macro"``,
        ``"thumbnail"``) to a decoded ``(H, W, 3|4)`` ``uint8`` array, as
        decoded (never color-converted; see :meth:`associated_image`).
    associated_info : dict[str, dict]
        Per associated-image name (first image of that name), its entry from
        the library's metadata: ``index``, ``type``, ``size``,
        ``compression`` and, with libwsireader API 1.2 or later,
        ``color_source`` (``"own"`` when the image carries its own ICC
        profile, ``"slide"`` when it was built from the pyramid so the
        slide's profile describes it, e.g. an Aperio SVS thumbnail,
        ``"none"`` otherwise) and ``icc_size`` (bytes of that profile, 0
        for ``"none"`` or a slide without one).

    Raises
    ------
    WSIReaderError
        If the slide cannot be opened.
    """

    def __init__(self, path, series_uid=None):
        self._h = _ffi.open_slide(path, series_uid)
        self._closed = False
        meta = _ffi.metadata(self._h)
        self.format = meta["format"]
        self.mpp = tuple(meta["mpp"]) if meta.get("mpp") else None
        self.magnification = meta.get("magnification")
        self.properties = meta.get("properties") or {}
        self._levels = [Level(self, lmeta, i) for i, lmeta in enumerate(meta["levels"])]
        self.associated_images = _AssociatedMap(self, meta.get("associated") or [])
        self.associated_info = {}
        for a in meta.get("associated_images") or []:
            self.associated_info.setdefault(a["type"], a)

    @property
    def levels(self):
        """list[Level]: the pyramid levels, finest first."""
        return self._levels

    def _handle(self):
        """Return the live FFI handle, or raise WSIReaderError if closed."""
        if self._h is None:
            raise WSIReaderError("wsireader: slide is closed")
        return self._h

    def _associated(self, name):
        return _ffi.associated(self._handle(), name)

    def associated_image(self, name, rgba=False, srgb=False):
        """Decode the associated image ``name`` (e.g. ``"label"``).

        Parameters
        ----------
        name : str
            Associated-image name, a key of :attr:`associated_images`; the
            first image of that name is decoded.
        rgba : bool, optional
            If ``True`` return ``(H, W, 4)`` RGBA; otherwise ``(H, W, 3)`` RGB.
        srgb : bool, optional
            If ``True`` convert the image to sRGB with the ICC profile that
            describes it: its own (``associated_info[name]["color_source"]
            == "own"``, e.g. a DICOM label), or the slide's for an image
            built from the pyramid (``"slide"``, e.g. an Aperio SVS
            thumbnail). One whose profile can't be applied raises
            :class:`WSIReaderError` (see :meth:`check_associated_srgb`). An
            image no profile describes is returned as decoded: the slide's
            profile describes the pyramid, not labels or overviews.
            Needs libwsireader API 1.2 or later.

        Returns
        -------
        numpy.ndarray
            ``uint8`` array of shape ``(H, W, 3)`` or ``(H, W, 4)``.

        Raises
        ------
        WSIReaderError
            If the slide is closed, there is no image named ``name``, or
            ``srgb`` can't be honored.
        """
        return _ffi.associated(self._handle(), name, rgba=rgba, srgb=srgb)

    def check_associated_srgb(self, name):
        """Check that ``associated_image(name, srgb=True)`` will succeed.

        Returns ``None`` when no ICC profile describes the image (it is then
        returned as decoded) or the one that does, its own or the slide's
        (see :attr:`associated_info`), is one this build can apply.

        Raises
        ------
        WSIReaderError
            If the image's own profile can't be applied (no color management
            in this library, or lcms2 can't use it), if there is no image
            named ``name``, or if the library is older than API 1.2.
        """
        _ffi.check_associated_srgb(self._handle(), name)

    @property
    def sources(self):
        """The files :meth:`Level.tile_location` indexes, relative to the
        opened path (its folder, for a file), with forward slashes: the slide
        file, or the data/instance files of MRXS and DICOM."""
        return _ffi.sources(self._handle())

    def check_srgb(self):
        """Check that ``srgb=True`` pyramid reads (tiles, regions, thumbnail,
        macro) of this slide will succeed; for associated images see
        :meth:`check_associated_srgb`.

        Returns ``None`` when the slide's ICC profile can be applied, or when
        it has no profile (its pixels are then returned as decoded, taken as
        sRGB). The answer is fixed for the life of the slide.

        Raises
        ------
        WSIReaderError
            If the slide has a profile this build can't apply: the library
            has no color management (see
            :func:`wsireader.color_management_available`), or lcms2 can't
            use the profile. ``srgb=True`` reads raise the same error.
        """
        _ffi.check_srgb(self._handle())

    def thumbnail(self, width=None, height=None, srgb=False):
        """Render a whole-slide thumbnail as a numpy array.

        Fits the slide within the given bounding box, preserving aspect ratio
        and never upscaling past level 0. Pass one axis (the other is derived);
        with neither given a default width of 1024 is used.

        Parameters
        ----------
        width, height : int, optional
            Maximum width and/or height of the thumbnail, in pixels.
        srgb : bool, optional
            If ``True`` convert the pixels from the slide's ICC profile to
            sRGB. A slide without a profile is returned as decoded (taken as
            sRGB); one whose profile can't be applied raises
            :class:`WSIReaderError` (see :meth:`Slide.check_srgb`).

        Returns
        -------
        numpy.ndarray
            ``uint8`` array of shape ``(H, W, 3)``.

        Raises
        ------
        WSIReaderError
            If the slide is closed.
        """
        if not width and not height:
            width = 1024  # default fit-box when neither axis is given
        return _ffi.thumbnail(self._handle(), width or 0, height or 0, srgb=srgb)

    def macro(self, width=None, height=None, srgb=False):
        """Render a synthesized pseudo-macro image as a numpy array.

        Composites the tissue at its true physical size (using :attr:`mpp` or
        :attr:`magnification`) on a scan-area canvas. Bounds behave as in
        :meth:`thumbnail` (default width 1024 when neither axis is given).

        Parameters
        ----------
        width, height : int, optional
            Maximum width and/or height, in pixels.
        srgb : bool, optional
            If ``True`` convert the pixels from the slide's ICC profile to
            sRGB. A slide without a profile is returned as decoded (taken as
            sRGB); one whose profile can't be applied raises
            :class:`WSIReaderError` (see :meth:`Slide.check_srgb`).

        Returns
        -------
        numpy.ndarray
            ``uint8`` array of shape ``(H, W, 3)``.

        Raises
        ------
        WSIReaderError
            If the slide is closed or carries neither MPP nor magnification.
        """
        if not width and not height:
            width = 1024
        return _ffi.macro(self._handle(), width or 0, height or 0, srgb=srgb)

    def close(self):
        """Release the native slide handle. Idempotent; called automatically on
        context-manager exit and garbage collection. After ``close()`` every
        pixel/metadata method raises :class:`WSIReaderError`."""
        if not self._closed:
            _ffi.close_slide(self._h)
            self._h = None  # sentinel: prevents Level._handle() from passing a stale handle to the shim
            self._closed = True

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.close()

    def __del__(self):
        try:
            self.close()
        except Exception:
            pass
