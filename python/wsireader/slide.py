"""Public numpy-first facade: :class:`Slide`, :class:`Pyramid`, :class:`Plane`
and :class:`Level`.

A slide holds pyramids (imaged areas; most slides have one, multi-image
OME-TIFF several). A pyramid holds planes, one per channel ``c`` and focal
plane ``z``, which share one level geometry; a plane holds levels
(resolutions). A brightfield slide has one RGB plane per pyramid, and
:attr:`Slide.default` is pyramid 0's. A fluorescence pyramid has one gray
plane per channel, which :meth:`Pyramid.render_composite` combines into RGB.

Decoded pixels come back as ``numpy`` arrays: ``uint8`` for 8-bit samples,
little-endian ``uint16`` for 16-bit ones, shaped ``(H, W)`` for one sample
per pixel and ``(H, W, samples)`` otherwise, so ``(H, W, 3)`` for every
brightfield read and ``(H, W)`` for a fluorescence channel (``(H, W, 4)``
with ``rgba=True`` for both; a gray value is replicated). A 16-bit channel
reads only as ``(H, W)`` ``uint16``: ``rgba=True`` raises
:class:`WSIReaderError` there, since there is no 16-bit RGBA and 16 bits
don't narrow to 8. Raw tiles come back as compressed ``bytes``.
"""

from collections.abc import Mapping
from dataclasses import dataclass, field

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


@dataclass(frozen=True)
class Channel:
    """One channel of a :class:`Pyramid`: the RGB samples of a brightfield
    slide, or one fluorescence channel.

    Attributes
    ----------
    name : str
        The channel's name from the file; ``""`` when the file gives none
        (every brightfield slide).
    samples : int
        Samples per pixel: 3 for brightfield RGB, 1 for a fluorescence
        channel.
    bits_stored : int
        Significant bits per sample: 8 for brightfield; for a fluorescence
        channel, at most its plane's :attr:`Plane.bits` (8 or 16).
    color : tuple[int, int, int] or None
        The display color the file gives the channel, ``(r, g, b)``, or
        ``None``.
    component : int
        ``-1``, or the component of a shared stored image that holds this
        channel.
    properties : dict[str, str]
        Vendor passthrough (wavelengths, exposure, …); empty when the file
        has none.
    """

    name: str
    samples: int
    bits_stored: int
    color: tuple | None
    component: int
    properties: dict = field(default_factory=dict, compare=False)


@dataclass(frozen=True)
class FocalPlane:
    """One focal plane (z) of a :class:`Pyramid`.

    Attributes
    ----------
    offset_microns : float
        Distance from the nominal focal plane, in microns; ``0.0`` for a
        slide without Z, and for every plane when the pyramid's
        :attr:`Pyramid.focal_plane_spacing_unknown` is set (tell planes
        apart by ``z`` then). Positive is farther from the glass, toward the
        coverslip: DICOM states the direction, and for OME-TIFF it is
        assumed (OME gives Z no physical direction).
    """

    offset_microns: float


@dataclass(frozen=True)
class Region:
    """An area of a :class:`Pyramid` the scanner imaged
    (:attr:`Pyramid.regions`), as a rectangle in level-0 pixels.

    At another level, scale each axis by that level's size over level 0's
    (not by the downsample alone, the width's ratio): the edges then land
    within about a pixel.

    Attributes
    ----------
    x, y : int
        Top-left corner.
    width, height : int
        Size; both positive, and the rectangle lies inside level 0.
    """

    x: int
    y: int
    width: int
    height: int


@dataclass(frozen=True)
class Rotation:
    """An advisory display turn (:attr:`Slide.slide_rotation`,
    :attr:`Slide.label_rotation`). wsireader never applies it: pixels, sizes
    and coordinates stay as stored.

    Attributes
    ----------
    degrees : int
        Clockwise: 0, 90, 180 or 270.
    source : str
        ``"file"`` (what the slide's file records), ``"convention"`` (the
        format's usual layout, which can be wrong for a given slide) or
        ``"none"`` (nothing is known; ``degrees`` is 0).
    """

    degrees: int = 0
    source: str = "none"


def _rotation(meta):
    return Rotation(int(meta.get("degrees") or 0), meta.get("source") or "none") if meta else Rotation()


@dataclass
class ChannelDisplay:
    """How one channel shows in a composite (:meth:`Pyramid.render_composite`).

    A sample ``x`` maps through the display window onto
    ``v = clip((x - start) / (end - start), 0, 1)`` (when ``end <= start``,
    ``v`` is 1 for ``x >= end`` and 0 below), and the channel contributes
    ``v * color[k]`` to each component ``k``. Edit the entries
    :meth:`Pyramid.display_defaults` returns, or build your own.

    Attributes
    ----------
    channel : int
        Index into :attr:`Pyramid.channels`.
    color : tuple[int, int, int]
        ``(r, g, b)``, each 0–255: the color of a sample at or above ``end``.
    start, end : float
        The display window, in stored sample units (0–255 for 8 bits,
        0–65,535 for 16).
    min, max : float
        The data range, the bounds a window slider spans; the render doesn't
        use them. :meth:`Pyramid.display_defaults` gives 0 and 255 for an
        8-bit channel and the coarsest level's actual minimum and maximum
        for a 16-bit one. The defaults below (0 and 255) are for a display
        you build yourself.
    visible : bool
        Whether the channel is part of the composite.
    """

    channel: int
    color: tuple
    start: float
    end: float
    min: float = 0.0
    max: float = 255.0
    visible: bool = True


class Level:
    """One resolution of a :class:`Plane`.

    Obtained from :attr:`Plane.levels` or :meth:`Plane.level` (do not
    construct directly). All methods raise :class:`WSIReaderError` once the
    owning slide has been closed.

    Attributes
    ----------
    plane : Plane
        The plane this level belongs to.
    index : int
        Level index; ``0`` is full resolution.
    size : tuple[int, int]
        ``(width, height)`` of the level in pixels.
    tile_size : tuple[int, int]
        ``(tile_width, tile_height)`` of the stored tile grid.
    grid : tuple[int, int]
        ``(columns, rows)`` — the number of tiles across and down.
    stitched_grid : tuple[int, int]
        ``(columns, rows)`` of the display grid :meth:`stitched_tile` reads.
    downsample : float
        Linear downsample factor relative to level 0 (``1.0`` at level 0).
    overlapping : bool
        ``True`` when stored tiles overlap and ``grid`` no longer tiles ``size``
        cleanly (e.g. stitched Ventana BIF); use :meth:`read_region` or
        :meth:`stitched_tile` for a clean image rather than assembling tiles
        yourself.
    """

    def __init__(self, plane, handle, meta, index):
        self.plane = plane
        self._lh = handle
        self.index = index
        self.size = tuple(meta["size"])
        self.tile_size = tuple(meta["tile_size"])
        self.grid = tuple(meta["grid"])
        self.stitched_grid = tuple(meta.get("stitched_grid") or meta["grid"])
        self.downsample = float(meta["downsample"])
        self.overlapping = bool(meta.get("overlapping", False))

    def _handle(self):
        """Return the live level handle, or raise WSIReaderError if the slide is closed."""
        self.plane.pyramid._slide._handle()
        return self._lh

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
        return _ffi.tile(self._handle(), x, y)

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
            If the slide is closed or ``(x, y)`` is out of range.
        """
        return _ffi.tile_location(self._handle(), x, y)

    def tile_prefix(self):
        """The level's shared JPEG tables prefix (``b""`` when tiles are
        self-contained); see :meth:`tile_location`."""
        return _ffi.tile_prefix(self._handle())

    def decoded_tile(self, x, y, rgba=False, srgb=False):
        """Decode tile ``(x, y)`` to a numpy array.

        Parameters
        ----------
        x, y : int
            Tile column and row in the level's tile grid.
        rgba : bool, optional
            If ``True`` return RGBA, ``(H, W, 4)`` ``uint8`` (a gray value
            replicated, alpha 255; 8-bit planes only); otherwise the plane's
            native format: ``(H, W, 3)`` RGB for brightfield, ``(H, W)`` gray
            (``uint8`` or ``uint16``) for a fluorescence channel.
        srgb : bool, optional
            If ``True`` convert the tissue from the slide's ICC profile to
            sRGB; the white background around it stays exactly white. A
            slide without a profile is returned as decoded (taken as sRGB);
            one whose profile can't be applied raises
            :class:`WSIReaderError` (see :meth:`Slide.check_srgb`). A no-op
            on a fluorescence channel, whose samples are signal, not colors.

        Returns
        -------
        numpy.ndarray
            The full stored tile (edge tiles are not cropped), shaped and
            typed as described in the module docstring.

        Raises
        ------
        WSIReaderError
            If the slide is closed, the tile is out of range, the codec is
            unavailable in this build, or ``rgba=True`` on a 16-bit plane.
        """
        return _ffi.decoded_tile(self._handle(), x, y, self.plane._native,
                                 rgba=rgba, srgb=srgb)

    def stitched_tile(self, x, y, rgba=False, srgb=False):
        """Decode display tile ``(x, y)`` of :attr:`stitched_grid`.

        On a stitched level (BIF, MRXS, multi-region Leica SCN) this composites the
        stored tiles into a clean tile, the same pixels as
        :meth:`read_region` over that tile's area; on any other level it is
        :meth:`decoded_tile`. ``rgba`` and ``srgb`` are as in
        :meth:`decoded_tile`.

        Raises
        ------
        WSIReaderError
            If the slide is closed or ``(x, y)`` is out of range.
        """
        return _ffi.stitched_tile(self._handle(), x, y, self.plane._native,
                                  rgba=rgba, srgb=srgb)

    def read_region(self, x, y, w, h, rgba=False, srgb=False):
        """Decode an arbitrary ``w``×``h`` region of this level.

        Coordinates and size are in this level's pixel space (not level-0). For
        overlapping levels this composites a clean image (unlike raw tiles).
        Pixels outside the level are white (0 on a fluorescence channel).

        Parameters
        ----------
        x, y : int
            Top-left corner of the region, in this level's pixels.
        w, h : int
            Region width and height in pixels.
        rgba : bool, optional
            If ``True`` return RGBA, ``(h, w, 4)`` ``uint8`` (a gray value
            replicated, alpha 255; 8-bit planes only); otherwise the plane's
            native format: ``(h, w, 3)`` RGB for brightfield, ``(h, w)`` gray
            (``uint8`` or ``uint16``) for a fluorescence channel.
        srgb : bool, optional
            If ``True`` convert the pixels from the slide's ICC profile to
            sRGB. A slide without a profile is returned as decoded (taken as
            sRGB); one whose profile can't be applied raises
            :class:`WSIReaderError` (see :meth:`Slide.check_srgb`). A no-op
            on a fluorescence channel.

        Returns
        -------
        numpy.ndarray
            Shaped and typed as described in the module docstring.

        Raises
        ------
        WSIReaderError
            If the slide is closed, the region cannot be read, or
            ``rgba=True`` on a 16-bit plane.
        """
        return _ffi.read_region(self._handle(), x, y, w, h, self.plane._native,
                                rgba=rgba, srgb=srgb)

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
        return _ffi.tiff_tags(self._handle())


class Plane:
    """One stored image of a :class:`Pyramid`: channel ``c`` at focal plane
    ``z``, as a stack of :class:`Level` resolutions.

    Obtained from :attr:`Slide.default` or :meth:`Pyramid.plane` (do not
    construct directly); asking for the same plane again returns the same
    object. All methods raise :class:`WSIReaderError` once the owning slide
    has been closed.

    Attributes
    ----------
    pyramid : Pyramid
        The pyramid this plane belongs to.
    c : int
        The plane's channel, an index into ``pyramid.channels``.
    z : int
        The plane's focal plane, an index into ``pyramid.focal_planes``.
    samples, bits : int
        The native pixel format: samples per pixel and bits per sample (3
        and 8 for brightfield, 1 and 8 or 16 for a fluorescence channel).
        Reads without ``rgba=True`` return it: ``(H, W)`` ``uint16`` for a
        16-bit channel, which ``rgba=True`` refuses.
    levels : list[Level]
        The plane's levels, finest first (``levels[0]`` is full resolution).
    """

    def __init__(self, pyramid, handle):
        self.pyramid = pyramid
        self._ph = handle
        info = _ffi.plane_info(handle)
        self.c = info.c
        self.z = info.z
        self.samples = info.samples
        self.bits = info.bits
        self._native = (info.samples, info.bits)
        self.levels = [Level(self, _ffi.level_get(handle, i), meta, i)
                       for i, meta in enumerate(pyramid._level_meta[:info.level_count])]

    @property
    def channel(self):
        """Channel: ``pyramid.channels[c]``."""
        return self.pyramid.channels[self.c]

    @property
    def focal_plane(self):
        """FocalPlane: ``pyramid.focal_planes[z]``."""
        return self.pyramid.focal_planes[self.z]

    def _handle(self):
        """Return the live plane handle, or raise WSIReaderError if the slide is closed."""
        self.pyramid._slide._handle()
        return self._ph

    def level(self, i):
        """Return level ``i`` (``0`` is full resolution).

        Raises
        ------
        WSIReaderError
            If ``i`` is out of range.
        """
        if not 0 <= i < len(self.levels):
            raise WSIReaderError(
                f"wsireader: level index out of range: {i} (plane has {len(self.levels)})")
        return self.levels[i]

    def read_region_scaled(self, x, y, w, h, *, out_w, out_h, rgba=False, srgb=False,
                           kernel="default"):
        """Read a region given in level-0 pixels, resampled to ``out_w``×``out_h``.

        The pixels come from the best level for the scale, so a whole-plane
        overview costs about one coarse level's decode.

        Parameters
        ----------
        x, y, w, h : int
            The source region, in level-0 pixels.
        out_w, out_h : int
            The output size in pixels. Keyword-only, so it can't be mistaken
            for the source size or read in numpy's (height, width) order.
        rgba, srgb : bool, optional
            As in :meth:`Level.read_region`.
        kernel : str, optional
            The resampling kernel: ``"default"``, ``"nearest"``,
            ``"bilinear"``, ``"lanczos"`` or ``"box"``.

        Returns
        -------
        numpy.ndarray
            ``(out_h, out_w, 3)`` for a brightfield plane, ``(out_h, out_w)``
            for a fluorescence channel (``(out_h, out_w, 4)`` for both with
            ``rgba=True``), shaped and typed as described in the module
            docstring.

        Raises
        ------
        WSIReaderError
            If the slide is closed, a size isn't positive, the kernel is
            unknown, or ``rgba=True`` on a 16-bit plane.
        """
        return _ffi.read_region_scaled(self._handle(), x, y, w, h, out_w, out_h,
                                       self._native, rgba=rgba, srgb=srgb, kernel=kernel)


class Pyramid:
    """One imaged area of a :class:`Slide`, holding a :class:`Plane` per
    channel and focal plane; every plane shares one level geometry.

    Obtained from :attr:`Slide.pyramids` or :meth:`Slide.pyramid` (do not
    construct directly). Most slides have one pyramid; multi-image OME-TIFF
    has several, and so does a DICOM series that stores an
    extended-depth-of-field image beside a Z-stack.

    Attributes
    ----------
    index : int
        Position in :attr:`Slide.pyramids`.
    name : str
        The pyramid's name (for OME-TIFF the ``<Image Name>``); ``""`` for
        single-image formats.
    channels : list[Channel]
        The channels, indexed by :attr:`Plane.c`: one RGB channel for
        brightfield, one gray channel per fluorophore for fluorescence
        (see :meth:`render_composite`).
    focal_planes : list[FocalPlane]
        The focal planes, indexed by :attr:`Plane.z` (one, at offset 0, for
        a slide without Z).
    nominal_focal_plane : int
        Index into :attr:`focal_planes` of the nominal (in-focus) plane.
    extended_depth_of_field : bool
        An extended-depth-of-field image, which the scanner combined from
        several focal planes. A DICOM series may store one beside a Z-stack
        of the same slide; it is then pyramid 0. ``False`` from a library
        older than API 2.2.
    edf_focal_planes : int
        How an extended-depth-of-field image was made: the number of focal
        planes the scanner combined (DICOM Number of Focal Planes). These
        were combined, not stored (see :attr:`focal_planes`). ``0`` when the
        pyramid isn't EDF, the file doesn't record it, or the library is
        older than API 2.4.
    edf_focal_plane_spacing_microns : float
        The distance between those focal planes in microns (DICOM Distance
        Between Focal Planes); ``0.0`` when unknown, as above.
    focal_plane_spacing_unknown : bool
        ``True`` when the file gives the focal planes' order but not their
        spacing (an OME-TIFF Z-stack without ``PhysicalSizeZ``): every
        :attr:`FocalPlane.offset_microns` is then ``0.0`` and means nothing,
        so tell planes apart by ``z``. ``False`` when the spacing is known,
        with one focal plane, or from a library older than API 2.6.
    regions : list[Region]
        The areas the scanner imaged, in the file's order: at least one. A
        pyramid scanned as one area has one region covering level 0, as does
        every format that records no regions (and a library older than API
        2.7). Leica SCN (its main scans) and BIF (its scanned areas of
        interest) can report several; the rest of level 0 was then never
        imaged, and region reads return background there.
    level_count : int
        Number of levels of each plane.
    size : tuple[int, int]
        ``(width, height)`` of level 0, shared by every plane.
    """

    def __init__(self, slide, meta, index):
        self._slide = slide
        self.index = index
        self.name = meta.get("name") or ""
        self.channels = [
            Channel(
                name=ch.get("name") or "",
                samples=int(ch["samples"]),
                bits_stored=int(ch["bits_stored"]),
                color=tuple(ch["color"]) if ch.get("color") is not None else None,
                component=int(ch["component"]),
                properties=dict(ch.get("properties") or {}),
            )
            for ch in meta.get("channels") or []
        ]
        self.focal_planes = [FocalPlane(float(fp["offset_microns"]))
                             for fp in meta.get("focal_planes") or []]
        self.nominal_focal_plane = int(meta.get("nominal_focal_plane", 0))
        self.extended_depth_of_field = bool(meta.get("extended_depth_of_field", False))
        self.edf_focal_planes = int(meta.get("edf_focal_planes", 0))
        self.edf_focal_plane_spacing_microns = float(
            meta.get("edf_focal_plane_spacing_microns", 0.0))
        self.focal_plane_spacing_unknown = bool(meta.get("focal_plane_spacing_unknown", False))
        self._level_meta = list(meta.get("levels") or [])
        self.level_count = len(self._level_meta)
        self.size = tuple(self._level_meta[0]["size"]) if self._level_meta else (0, 0)
        self.regions = [Region(int(r["x"]), int(r["y"]), int(r["width"]), int(r["height"]))
                        for r in meta.get("regions") or []] or [Region(0, 0, *self.size)]

    def plane(self, c=0, z=None):
        """Return the plane of channel ``c`` at focal plane ``z``.

        ``z`` defaults to :attr:`nominal_focal_plane`, so ``plane()`` is the
        brightfield plane. The same object is returned every time.

        Raises
        ------
        WSIReaderError
            If the pyramid stores no such plane, or the slide is closed.
        """
        if z is None:
            z = self.nominal_focal_plane
        h = _ffi.plane_get(self._slide._handle(), self.index, c, z)
        return self._slide._plane(self, h)

    @property
    def _renders_composite(self):
        """Whether the slide thumbnail of this pyramid is a composite: several
        channels, or one single-sample channel (libwsireader's rule)."""
        return len(self.channels) > 1 or any(ch.samples == 1 for ch in self.channels)

    def display_defaults(self, z=None):
        """Default display settings for the channels at focal plane ``z``.

        One :class:`ChannelDisplay` per channel, in channel order: the
        channel's color from the file (else a fixed palette by index: blue,
        green, red, cyan, magenta, yellow, white), the window ``start``,
        ``end`` from the 0.1st and 99.9th percentiles of the channel's
        coarsest level, ``min``, ``max`` = 0, 255 for an 8-bit channel and
        that level's actual minimum and maximum for a 16-bit one, and
        visible. ``z`` defaults to :attr:`nominal_focal_plane`.

        For a constant channel ``end = start + 1``, which can be one above
        ``max`` (a 16-bit channel's ``max`` is its data maximum; an 8-bit
        channel constant at 255 gets ``end`` 256). Rendering is unaffected;
        a slider over ``[min, max]`` should allow for it.

        Raises
        ------
        WSIReaderError
            If the pyramid's channels aren't gray (8- or 16-bit; brightfield
            RGB has no display window), ``z`` is out of range, the slide is
            closed, or the library predates API 2.1.
        """
        if z is None:
            z = self.nominal_focal_plane
        return [ChannelDisplay(channel=e.channel, color=tuple(e.color_rgb),
                               start=e.start, end=e.end, min=e.min, max=e.max,
                               visible=bool(e.visible))
                for e in _ffi.display_defaults(self._slide._handle(), self.index, z)]

    def render_composite(self, x, y, w, h, *, out_w, out_h, display=None, mode="add",
                         z=None):
        """Render the channels at focal plane ``z`` as one RGB image.

        Each visible entry of ``display`` reads its channel's plane over the
        level-0 region as :meth:`Plane.read_region_scaled` does (Lanczos; 0
        outside the image) and maps it through its window onto its color
        (see :class:`ChannelDisplay`); a 16-bit channel's window is in its
        stored 16-bit units. Per pixel and component the entries combine in
        ``display`` order, in float64, and the result is
        ``min(255, floor(acc + 0.5))``, 8-bit whatever the channels' depth.

        Parameters
        ----------
        x, y, w, h : int
            The source region, in level-0 pixels.
        out_w, out_h : int
            The output size in pixels (keyword-only).
        display : list[ChannelDisplay], optional
            The channels to show and how; :meth:`display_defaults` when
            ``None``. An entry may repeat a channel; no visible entry renders
            black.
        mode : str, optional
            ``"add"`` sums the colors, saturating at 255 (OMERO); ``"max"``
            takes the largest per component ("lighten").
        z : int, optional
            The focal plane; :attr:`nominal_focal_plane` by default.

        Returns
        -------
        numpy.ndarray
            ``uint8`` array of shape ``(out_h, out_w, 3)``. The slide's ICC
            profile doesn't apply: the channels are signal, not colors.

        Raises
        ------
        ValueError
            If ``mode`` isn't ``"add"`` or ``"max"``, or a color isn't
            ``(r, g, b)`` in 0–255.
        WSIReaderError
            If a size isn't positive, a channel or ``z`` is out of range, a
            visible channel isn't gray (8- or 16-bit), the slide is closed,
            or the library predates API 2.1.
        """
        _ffi.combine_code(mode)  # a bad mode fails before any work
        if z is None:
            z = self.nominal_focal_plane
        display = self.display_defaults(z) if display is None else list(display)
        return _ffi.render_composite(self._slide._handle(), self.index, z, x, y, w, h,
                                     out_w, out_h, display, mode)


class Slide:
    """An open whole-slide image.

    Use as a context manager (recommended) so the native handle is always
    released::

        with Slide("slide.svs") as s:
            region = s.default.levels[0].read_region(0, 0, 1024, 1024)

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
        series raises :class:`WSIReaderError`.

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
    slide_rotation : Rotation
        The turn meant to show the slide landscape with its label on the
        left, as Aperio stores it; a ``"file"`` value is what the file
        records. MIRAX: its ``VIMSLIDE_SLIDE_ROTATION`` (360 is 0), else 90
        by convention. ``Rotation()`` (0, ``"none"``) for other formats, and
        from a library older than API 2.3.
    label_rotation : Rotation
        The turn that makes the label's text upright. MIRAX: 180 by
        convention, wrong for some slides. ``Rotation()`` for other formats,
        a slide without a label, and a library older than API 2.3.
    pyramids : list[Pyramid]
        The slide's pyramids (imaged areas); most slides have one.
    default : Plane
        The default plane: pyramid 0, channel 0, at the nominal focal plane;
        for a brightfield slide, the plane of pyramid 0.
    associated_images : Mapping[str, numpy.ndarray]
        Lazy mapping of associated-image name (e.g. ``"label"``, ``"macro"``,
        ``"thumbnail"``) to a decoded ``(H, W, 3)`` ``uint8`` array, as
        decoded (never color-converted; see :meth:`associated_image`).
    associated_info : dict[str, dict]
        Per associated-image name (first image of that name), its entry from
        the library's metadata: ``index``, ``type``, ``size``,
        ``compression``, ``color_source`` (``"own"`` when the image carries
        its own ICC profile, ``"slide"`` when it was built from the pyramid
        so the slide's profile describes it, e.g. an Aperio SVS thumbnail,
        ``"none"`` otherwise) and ``icc_size`` (bytes of that profile, 0 for
        ``"none"`` or a slide without one).

    Raises
    ------
    WSIReaderError
        If the slide cannot be opened.
    """

    def __init__(self, path, series_uid=None):
        self._h = _ffi.open_slide(path, series_uid)
        self._closed = False
        try:
            meta = _ffi.metadata(self._h)
            self.format = meta["format"]
            self.mpp = tuple(meta["mpp"]) if meta.get("mpp") else None
            self.magnification = meta.get("magnification")
            self.properties = meta.get("properties") or {}
            self.slide_rotation = _rotation(meta.get("slide_rotation"))
            self.label_rotation = _rotation(meta.get("label_rotation"))
            self._planes = {}  # plane handle -> Plane; the library returns one handle per plane
            self._pyramids = [Pyramid(self, pmeta, i)
                              for i, pmeta in enumerate(meta.get("pyramids") or [])]
            dh = _ffi.default_plane(self._h)
            info = _ffi.plane_info(dh)
            self._default = self._plane(self._pyramids[info.pyramid], dh)
            self.associated_images = _AssociatedMap(self, meta.get("associated") or [])
            self.associated_info = {}
            for a in meta.get("associated_images") or []:
                self.associated_info.setdefault(a["type"], a)
        except BaseException:
            self.close()
            raise

    @property
    def pyramids(self):
        """list[Pyramid]: the slide's pyramids."""
        return self._pyramids

    def pyramid(self, i):
        """Return pyramid ``i``.

        Raises
        ------
        WSIReaderError
            If ``i`` is out of range.
        """
        if not 0 <= i < len(self._pyramids):
            raise WSIReaderError(
                f"wsireader: pyramid index out of range: {i} (slide has {len(self._pyramids)})")
        return self._pyramids[i]

    @property
    def default(self):
        """Plane: pyramid 0's plane of channel 0 at the nominal focal plane."""
        return self._default

    def _plane(self, pyramid, handle):
        """The one Plane object for a plane handle."""
        p = self._planes.get(handle)
        if p is None:
            p = self._planes.setdefault(handle, Plane(pyramid, handle))
        return p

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
            in this library, or lcms2 can't use it), or if there is no image
            named ``name``.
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
        """Render a thumbnail of the slide as a numpy array.

        Brightfield: the :attr:`default` plane. Fluorescence: the composite of
        pyramid 0's channels at the nominal focal plane with
        :meth:`Pyramid.display_defaults`, ``mode="add"`` for up to 7 channels
        and ``mode="max"`` for more (adding many channels saturates), RGB.

        Fits the plane within the given bounding box, preserving aspect ratio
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
            :class:`WSIReaderError` (see :meth:`Slide.check_srgb`). A no-op
            on a composite.

        Returns
        -------
        numpy.ndarray
            ``uint8`` ``(H, W, 3)``, for brightfield and composites alike.

        Raises
        ------
        WSIReaderError
            If the slide is closed.
        """
        if not width and not height:
            width = 1024  # default fit-box when neither axis is given
        d = self._default
        native = (3, 8) if d.pyramid._renders_composite else d._native
        return _ffi.thumbnail(self._handle(), width or 0, height or 0, native,
                              d.pyramid.size, srgb=srgb)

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
            Array of shape ``(H, W, 3)``: ``uint8``, or ``uint16`` when the
            :attr:`default` plane is 16-bit (a gray plane's value is
            replicated).

        Raises
        ------
        WSIReaderError
            If the slide is closed or carries neither MPP nor magnification.
        """
        if not width and not height:
            width = 1024
        native = (3, self._default.bits)  # RGB at the default plane's bit depth
        return _ffi.macro(self._handle(), width or 0, height or 0, native, srgb=srgb)

    def close(self):
        """Release the native slide handle. Idempotent; called automatically on
        context-manager exit and garbage collection. After ``close()`` every
        pixel/metadata method, including those of its planes and levels,
        raises :class:`WSIReaderError`."""
        if not self._closed:
            _ffi.close_slide(self._h)
            self._h = None  # sentinel: Plane/Level._handle() refuse instead of passing a dead handle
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
