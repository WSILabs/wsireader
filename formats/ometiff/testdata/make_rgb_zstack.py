"""Writes the tiny OME-TIFFs that zstack_rgb_test.go opens (#122).

  rgb-zstack.ome.tif       An RGB Image of 3 focal planes 2 um apart, as
                           Bio-Formats writes one: SizeC 3, one <Channel
                           SamplesPerPixel="3">, XYCZT, one TiffData per
                           plane, each plane a 32 x 32 RGB directory in
                           16 x 16 LZW tiles with one 16 x 16 SubIFD level.
                           Then a single-plane RGB Image of the same size
                           (as Bio-Formats writes a DICOM EDF image), and a
                           40 x 24 label in 16 x 16 JPEG tiles, each tile one
                           flat color, cut at the right and bottom edges.
  rgb-zstack-nophysz.ome.tif  rgb-zstack's Z Image without PhysicalSizeZ
                           (refused: the offsets would be unknown).
  rgba-zstack.ome.tif      2 focal planes of 4 samples (refused).
  rgb16-zstack.ome.tif     2 focal planes of 3 16-bit samples (refused).
  rgb-gray-zstack.ome.tif  2 focal planes, the first RGB, the second 1 gray
                           sample (refused).

Sample values are v(x, y, c, z) = (7x + 13y + 50c + 20z) mod 256 at level 0
(c the RGB component), and level 1 is level 0 at every second row and
column. Label tile (tx, ty) is LABEL_COLORS[ty][tx].

Run with tifffile 2026.12.12, imagecodecs and numpy:

  python -I make_rgb_zstack.py [output directory]
"""

import os
import sys

import numpy as np
import tifffile

OUT = sys.argv[1] if len(sys.argv) > 1 else os.path.dirname(os.path.abspath(__file__))

LABEL_COLORS = [
    [(200, 40, 40), (40, 200, 40), (40, 40, 200)],
    [(220, 220, 40), (40, 220, 220), (220, 40, 220)],
]


def path(name):
    return os.path.join(OUT, name)


def rgb(w, h, z, samples=3, dtype=np.uint8):
    y, x = np.mgrid[0:h, 0:w]
    return np.stack([((7 * x + 13 * y + 50 * c + 20 * z) % 256) for c in range(samples)], axis=-1).astype(dtype)


def label():
    out = np.zeros((24, 40, 3), dtype=np.uint8)
    for ty, row in enumerate(LABEL_COLORS):
        for tx, col in enumerate(row):
            out[ty * 16:(ty + 1) * 16, tx * 16:(tx + 1) * 16] = col
    return out


def z_image(idx, z, samples, size_z, typ="uint8"):
    pz = "" if size_z is None else ' PhysicalSizeZ="%s" PhysicalSizeZUnit="µm"' % size_z
    tds = "".join(
        '<TiffData FirstC="0" FirstT="0" FirstZ="%d" IFD="%d" PlaneCount="1"/>' % (zi, zi) for zi in range(z)
    )
    return (
        '<Image ID="Image:%d" Name="VOLUME"><Pixels ID="Pixels:%d" DimensionOrder="XYCZT" Type="%s"'
        ' Interleaved="true" SizeX="32" SizeY="32" SizeC="%d" SizeZ="%d" SizeT="1"'
        ' PhysicalSizeX="0.00025" PhysicalSizeXUnit="mm" PhysicalSizeY="0.00025" PhysicalSizeYUnit="mm"%s>'
        '<Channel ID="Channel:%d:0" SamplesPerPixel="%d"/>%s</Pixels></Image>'
        % (idx, idx, typ, samples, z, pz, idx, samples, tds)
    )


def single_image(idx, name, w, h, ifd):
    return (
        '<Image ID="Image:%d" Name="%s"><Pixels ID="Pixels:%d" DimensionOrder="XYCZT" Type="uint8"'
        ' Interleaved="true" SizeX="%d" SizeY="%d" SizeC="3" SizeZ="1" SizeT="1">'
        '<Channel ID="Channel:%d:0" SamplesPerPixel="3"/>'
        '<TiffData FirstC="0" FirstT="0" FirstZ="0" IFD="%d" PlaneCount="1"/></Pixels></Image>'
        % (idx, name, idx, w, h, idx, ifd)
    )


def ome(*images):
    return (
        '<?xml version="1.0" encoding="UTF-8"?>'
        '<OME xmlns="http://www.openmicroscopy.org/Schemas/OME/2016-06">' + "".join(images) + "</OME>"
    )


TILED = dict(photometric="rgb", compression="lzw", tile=(16, 16), metadata=None)


def write_rgb_zstack(name, size_z):
    xml = ome(z_image(0, 3, 3, size_z), single_image(1, "VOLUME", 32, 32, 3), single_image(2, "label", 40, 24, 4))
    with tifffile.TiffWriter(path(name)) as tw:
        for zi in range(3):
            base = rgb(32, 32, zi)
            tw.write(base, subifds=1, description=xml.encode() if zi == 0 else None, **TILED)
            tw.write(base[::2, ::2], subfiletype=1, **TILED)
        base = rgb(32, 32, 9)
        tw.write(base, subifds=1, **TILED)
        tw.write(base[::2, ::2], subfiletype=1, **TILED)
        tw.write(label(), photometric="rgb", compression="jpeg", compressionargs={"level": 95}, tile=(16, 16), metadata=None)


write_rgb_zstack("rgb-zstack.ome.tif", "2")
write_rgb_zstack("rgb-zstack-nophysz.ome.tif", None)

# rgba-zstack: 4 samples per plane.
xml = ome(z_image(0, 2, 4, "1"))
with tifffile.TiffWriter(path("rgba-zstack.ome.tif")) as tw:
    for zi in range(2):
        tw.write(rgb(32, 32, zi, 4), photometric="rgb", extrasamples=["unassalpha"], compression="lzw",
                 tile=(16, 16), description=xml.encode() if zi == 0 else None, metadata=None)

# rgb16-zstack: 3 16-bit samples per plane.
xml = ome(z_image(0, 2, 3, "1", typ="uint16"))
with tifffile.TiffWriter(path("rgb16-zstack.ome.tif")) as tw:
    for zi in range(2):
        tw.write(rgb(32, 32, zi, 3, np.uint16) * 257, photometric="rgb", compression="lzw", tile=(16, 16),
                 description=xml.encode() if zi == 0 else None, metadata=None)

# rgb-gray-zstack: plane 0 RGB, plane 1 one gray sample.
xml = ome(z_image(0, 2, 3, "1"))
with tifffile.TiffWriter(path("rgb-gray-zstack.ome.tif")) as tw:
    tw.write(rgb(32, 32, 0), description=xml.encode(), **TILED)
    tw.write(rgb(32, 32, 1)[..., 0], photometric="minisblack", compression="lzw", tile=(16, 16), metadata=None)
