"""Writes the tiny OME-TIFFs that zstack_synthetic_test.go opens (#42 step 5).

  palette-zstack.ome.tif   retina_large's layout in small: 2 channels x 3
                           focal planes (XYZCT, one TiffData per plane), each
                           plane a palette directory (PhotometricInterpretation
                           3, red or green ramp of index x 256) in Deflate
                           strips of one row, 40 x 30 with one 20 x 15 SubIFD
                           level; PhysicalSizeZ 0.5 um. A second Image, 2 x 2
                           planes of 10 x 8 without SubIFDs, PhysicalSizeZ 1,
                           as Imaris' second resolution level in retina_large.
  palette-tiled.ome.tif    2 channels, 32 x 32 in 16 x 16 Deflate tiles,
                           palettes of index x 257: gray (every component) and
                           blue.
  palette-indexed.ome.tif  2 channels in strips; channel 1's palette maps
                           index i to 255 - i (indexed color, refused).
  gray-zstack.ome.tif      1 channel x 4 focal planes, BlackIsZero, 32 x 32 in
                           16 x 16 LZW tiles; PhysicalSizeZ 1500 nm.

Sample values are v(x, y, c, z) = (7x + 13y + 50c + 20z) mod 256 at level 0,
and level 1 is level 0 at every second row and column.

Run with tifffile 2026.12.12 and numpy:

  python -I make_zstack.py [output directory]
"""

import os
import sys

import numpy as np
import tifffile

OUT = sys.argv[1] if len(sys.argv) > 1 else os.path.dirname(os.path.abspath(__file__))

RED, GREEN = "-16776961", "16711935"  # OME Color: RGBA as a signed int32


def path(name):
    return os.path.join(OUT, name)


def plane(w, h, c, z):
    y, x = np.mgrid[0:h, 0:w]
    return ((7 * x + 13 * y + 50 * c + 20 * z) % 256).astype(np.uint8)


def ramp(lit, scale=256, invert=False):
    cm = np.zeros((3, 256), dtype=np.uint16)
    idx = np.arange(256, dtype=np.uint32)
    if invert:
        idx = 255 - idx
    for comp in lit:
        cm[comp] = idx * scale
    return cm


def image(idx, name, w, h, c, z, ifd0, order="XYZCT", size_z=None, colors=(), extra=""):
    pz = "" if size_z is None else ' PhysicalSizeZ="%s" PhysicalSizeZUnit="%s"' % size_z
    chans = "".join(
        '<Channel ID="Channel:%d:%d" SamplesPerPixel="1"%s/>' % (idx, k, ' Color="%s"' % colors[k] if k < len(colors) else "")
        for k in range(c)
    )
    tds = []
    for n in range(c * z):
        # Plane n in DimensionOrder: XYZCT numbers Z fastest.
        if order == "XYZCT":
            zi, ci = n % z, n // z
        else:
            ci, zi = n % c, n // c
        tds.append('<TiffData FirstC="%d" FirstT="0" FirstZ="%d" IFD="%d" PlaneCount="1"/>' % (ci, zi, ifd0 + n))
    return (
        '<Image ID="Image:%d" Name="%s"><Pixels ID="Pixels:%d" DimensionOrder="%s" Type="uint8"'
        ' SignificantBits="8" SizeX="%d" SizeY="%d" SizeC="%d" SizeZ="%d" SizeT="1"'
        ' PhysicalSizeX="0.25" PhysicalSizeY="0.25"%s>%s%s%s</Pixels></Image>'
        % (idx, name, idx, order, w, h, c, z, pz, chans, "".join(tds), extra)
    )


def ome(*images):
    return (
        '<?xml version="1.0" encoding="UTF-8"?>'
        '<OME xmlns="http://www.openmicroscopy.org/Schemas/OME/2016-06">' + "".join(images) + "</OME>"
    )


def planes_in_order(c, z, order):
    """(c, z) of each directory, in DimensionOrder."""
    if order == "XYZCT":
        return [(ci, zi) for ci in range(c) for zi in range(z)]
    return [(ci, zi) for zi in range(z) for ci in range(c)]


# palette-zstack: Image 0 (2 x 3, SubIFD) then Image 1 (2 x 2, no SubIFD).
xml = ome(
    image(0, "stack", 40, 30, 2, 3, 0, size_z=("0.5", "µm"), colors=(RED, GREEN)),
    image(1, "stack level 2", 10, 8, 2, 2, 6, size_z=("1", "µm"), colors=(RED, GREEN)),
)
palettes = [ramp([0]), ramp([1])]
with tifffile.TiffWriter(path("palette-zstack.ome.tif")) as tw:
    first = True
    for ci, zi in planes_in_order(2, 3, "XYZCT"):
        base = plane(40, 30, ci, zi)
        strips = dict(photometric="palette", colormap=palettes[ci], compression="zlib", rowsperstrip=1, metadata=None)
        tw.write(base, subifds=1, description=xml.encode() if first else None, **strips)
        tw.write(base[::2, ::2], subfiletype=1, **strips)
        first = False
    for ci, zi in planes_in_order(2, 2, "XYZCT"):
        tw.write(plane(10, 8, ci, zi), photometric="palette", colormap=palettes[ci], compression="zlib", rowsperstrip=1, metadata=None)

# palette-tiled: 2 channels, tiles, index x 257 palettes (gray, blue).
xml = ome(image(0, "tiled", 32, 32, 2, 1, 0, order="XYCZT"))
with tifffile.TiffWriter(path("palette-tiled.ome.tif")) as tw:
    for ci, cm in enumerate([ramp([0, 1, 2], 257), ramp([2], 257)]):
        tw.write(plane(32, 32, ci, 0), photometric="palette", colormap=cm, compression="zlib", tile=(16, 16),
                 description=xml if ci == 0 else None, metadata=None)

# palette-indexed: channel 1's palette isn't a ramp of its index.
xml = ome(image(0, "indexed", 32, 32, 2, 1, 0, order="XYCZT"))
with tifffile.TiffWriter(path("palette-indexed.ome.tif")) as tw:
    for ci, cm in enumerate([ramp([0]), ramp([1], invert=True)]):
        tw.write(plane(32, 32, ci, 0), photometric="palette", colormap=cm, compression="zlib", rowsperstrip=1,
                 description=xml if ci == 0 else None, metadata=None)

# gray-zstack: one channel, 4 focal planes 1.5 um apart (given in nm).
xml = ome(image(0, "gray stack", 32, 32, 1, 4, 0, size_z=("1500", "nm")))
with tifffile.TiffWriter(path("gray-zstack.ome.tif")) as tw:
    for zi in range(4):
        tw.write(plane(32, 32, 0, zi), photometric="minisblack", compression="lzw", tile=(16, 16),
                 description=xml if zi == 0 else None, metadata=None)
