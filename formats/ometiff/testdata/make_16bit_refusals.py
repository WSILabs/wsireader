"""Writes the tiny 16-bit OME-TIFFs that refusal_synthetic_test.go opens.

Each holds two 32 x 32 channels, 16 x 16 Deflate tiles, and one layout the
OME-TIFF reader refuses for 16-bit channels (#42 step 2):

  be16-channels.ome.tif        16-bit channels in a big-endian file
  predictor16-channels.ome.tif 16-bit channels with Predictor 2
  stripped16-level.ome.tif     a 16-bit SubIFD level stored in strips
  mixed-bits-channels.ome.tif  channel 0 8-bit, channel 1 16-bit

Run with tifffile 2026.12.12 and numpy:

  python -I make_16bit_refusals.py [output directory]
"""

import os
import sys

import numpy as np
import tifffile

OUT = sys.argv[1] if len(sys.argv) > 1 else os.path.dirname(os.path.abspath(__file__))

data = (np.arange(2 * 32 * 32, dtype=np.uint32) * 97 % 65536).astype(np.uint16).reshape(2, 32, 32)
common = dict(photometric="minisblack", compression="zlib", metadata={"axes": "CYX"})


def path(name):
    return os.path.join(OUT, name)


tifffile.imwrite(path("be16-channels.ome.tif"), data, ome=True, byteorder=">", tile=(16, 16), **common)
tifffile.imwrite(path("predictor16-channels.ome.tif"), data, ome=True, tile=(16, 16), predictor=True, **common)

with tifffile.TiffWriter(path("stripped16-level.ome.tif"), ome=True) as tw:
    tw.write(data, subifds=1, tile=(16, 16), **common)
    tw.write(data[:, ::2, ::2], subfiletype=1, photometric="minisblack", compression="zlib")

# tifffile writes one dtype per OME series, so this one gets its OME-XML by
# hand: one Image, two channels, at IFDs 0 and 1.
xml = (
    '<?xml version="1.0" encoding="UTF-8"?>'
    '<OME xmlns="http://www.openmicroscopy.org/Schemas/OME/2016-06">'
    '<Image ID="Image:0" Name="mixed"><Pixels ID="Pixels:0" DimensionOrder="XYCZT" Type="uint16"'
    ' SizeX="32" SizeY="32" SizeC="2" SizeZ="1" SizeT="1">'
    '<Channel ID="Channel:0:0" SamplesPerPixel="1"/><Channel ID="Channel:0:1" SamplesPerPixel="1"/>'
    '<TiffData IFD="0" PlaneCount="2"/></Pixels></Image></OME>'
)
with tifffile.TiffWriter(path("mixed-bits-channels.ome.tif")) as tw:
    plain = dict(photometric="minisblack", compression="zlib", tile=(16, 16), metadata=None)
    tw.write((data[0] >> 8).astype(np.uint8), description=xml, **plain)
    tw.write(data[1], **plain)
