"""Writes the tiny Leica SCN files that channels_synthetic_test.go and
stitched_test.go open.

Each is a BigTIFF with the SCN XML in IFD 0: a 64 x 64 brightfield
collection photo (RGB JPEG; IFD 0) and a fluorescence main scan of two
channels, 150 x 100 at level 0 and 38 x 25 at level 1, each (level,
channel) its own directory of 64 x 64 JPEG tiles of one 8-bit gray sample,
as Leica-Fluorescence-1 stores them (#42 step 3).

  channels.scn          opens: two Gray8 channel planes
  two-regions.scn       the channels in two main scans: refused
  focal-plane.scn       a <dimension z="1">: refused
  rgb-channel.scn       channel 1 stored as RGB JPEG: refused
  missing-channel.scn   no <dimension> for level 1 channel 1: refused

regions.scn is the exception: three brightfield main scans (A, B, C), each
two levels of 32 x 32 RGB JPEG tiles, as Leica-2's four are stored, and
placed where no offset is a multiple of the tile size at level 1 (#152).
At 500 nm/px, level 0 offsets and sizes:

  A   (0, 0)     150 x 100   level 1 (0, 0)    38 x 25
  B   (170, 37)  120 x 88    level 1 (43, 9)   30 x 22
  C   (100, 70)  80 x 60     level 1 (25, 18)  20 x 15

C overlaps A's bottom-right corner (A, the first, is drawn there), and the
union is 290 x 130 (73 x 33 at level 1). Level 1 is every fourth pixel of
level 0.

It prints the sha256 of every channel tile of channels.scn as tifffile
decodes it (the stored 64 x 64 tile, padding included), for the test to
pin.

Run with tifffile 2026.12.12, imagecodecs and numpy:

  python -I make_channel_scn.py [output directory]
"""

import hashlib
import os
import sys

import numpy as np
import tifffile

OUT = sys.argv[1] if len(sys.argv) > 1 else os.path.dirname(os.path.abspath(__file__))
URN = "http://www.leica-microsystems.com/scn/2010/10/01"
TILE = (64, 64)

yy, xx = np.mgrid[0:100, 0:150]
chan = [
    ((xx * 3 + yy) % 256).astype(np.uint8),           # a diagonal ramp
    ((np.sin(xx / 9.0) * np.cos(yy / 7.0) + 1) * 120).astype(np.uint8),
]
small = [c[::4, ::4][:25, :38] for c in chan]
photo = np.zeros((64, 64, 3), np.uint8)
photo[..., 0], photo[..., 1], photo[..., 2] = 200, 180, 160


def image_xml(name, dims, view, illumination, channels=""):
    sx, sy, ox, oy = view
    return (
        f'<image name="{name}"><creationDate>2026-12-16T00:00:00Z</creationDate>'
        '<device model="Leica SCN400F;Leica SCN" version="synthetic" />'
        f'<pixels sizeX="{dims[0][1]}" sizeY="{dims[0][2]}">'
        + "".join(f'<dimension sizeX="{w}" sizeY="{h}" r="{r}"{c}{z} ifd="{ifd}" />' for (r, w, h, c, z, ifd) in dims)
        + f'</pixels><view sizeX="{sx}" sizeY="{sy}" offsetX="{ox}" offsetY="{oy}" spacingZ="0" />'
        '<scanSettings><objectiveSettings><objective>20</objective></objectiveSettings>'
        f'<illuminationSettings><numericalAperture>0.4</numericalAperture><illuminationSource>{illumination}</illuminationSource></illuminationSettings>'
        f"{channels}</scanSettings></image>"
    )


CHANNELS = (
    '<channelSettings>'
    '<channel index="0" name="DAPI" rgb="#0000ff"><exposureTime>1000</exposureTime><ccdGain>2</ccdGain></channel>'
    '<channel index="1" name="FITC" rgb="#00ff00"><exposureTime>2000</exposureTime><ccdGain>3</ccdGain></channel>'
    '</channelSettings>'
)
COLLECTION = (200000, 200000)  # nm: the photo covers it


def main_dims(first_ifd, z="", drop=None):
    """(r, w, h, ' c=".."', z, ifd) for 2 levels x 2 channels, in IFD order."""
    out, ifd = [], first_ifd
    for r, (w, h) in enumerate([(150, 100), (38, 25)]):
        for c in range(2):
            if (r, c) != drop:
                out.append((r, w, h, f' c="{c}"', z if (r, c) == (0, 1) else "", ifd))
            ifd += 1
    return out


def write(name, mains, rgb_channel=False):
    """mains: list of (dims, view) for each fluorescence main scan."""
    photo_xml = image_xml("photo", [(0, 64, 64, "", "", 0)], (*COLLECTION, 0, 0), "brightfield")
    body = "".join(image_xml(f"main{i}", d, v, "fluorescence", CHANNELS) for i, (d, v) in enumerate(mains))
    xml = (
        f'<?xml version="1.0"?><scn xmlns="{URN}"><collection name="synthetic" uuid="urn:uuid:0" '
        f'sizeX="{COLLECTION[0]}" sizeY="{COLLECTION[1]}">{photo_xml}{body}</collection></scn>'
    )
    with tifffile.TiffWriter(os.path.join(OUT, name), bigtiff=True) as tw:
        tw.write(photo, description=xml, metadata=None, photometric="rgb", compression="jpeg", tile=TILE)
        for _ in mains:
            for lv in (chan, small):
                for c in range(2):
                    if rgb_channel and c == 1:
                        rgb = np.repeat(lv[c][..., None], 3, axis=2)
                        tw.write(rgb, metadata=None, photometric="rgb", compression="jpeg", tile=TILE)
                    else:
                        tw.write(lv[c], metadata=None, photometric="minisblack", compression="jpeg", tile=TILE)


# 150 x 100 px at 500 nm/px, inside the collection.
VIEW = (75000, 50000, 5000, 6000)
write("channels.scn", [(main_dims(1), VIEW)])
write("two-regions.scn", [(main_dims(1), VIEW), (main_dims(5), (75000, 50000, 90000, 6000))])
write("focal-plane.scn", [(main_dims(1, z=' z="1"'), VIEW)])
write("rgb-channel.scn", [(main_dims(1), VIEW)], rgb_channel=True)
write("missing-channel.scn", [(main_dims(1, drop=(1, 1)), VIEW)])


def region_pixels(w, h, k):
    """A distinct RGB pattern per region, kept in 20..219 (never white)."""
    y, x = np.mgrid[0:h, 0:w]
    rgb = [(x * 5 + k * 40) % 200, (y * 3 + k * 70) % 200, ((x + y) * 2 + k * 90) % 200]
    return (np.stack(rgb, axis=-1) + 20).astype(np.uint8)


def write_regions(name):
    """Brightfield main scans of 32 x 32 RGB JPEG tiles, two levels each."""
    # (level 0 size, view offset in nm); 500 nm/px, so A's 5000, 6000 is (0, 0).
    regions = [((150, 100), (5000, 6000)), ((120, 88), (90000, 24500)), ((80, 60), (55000, 41000))]
    photo_xml = image_xml("photo", [(0, 64, 64, "", "", 0)], (*COLLECTION, 0, 0), "brightfield")
    body, levels, ifd = "", [], 1
    for k, ((w, h), (ox, oy)) in enumerate(regions):
        l0 = region_pixels(w, h, k)
        l1 = l0[::4, ::4]
        dims = [(0, w, h, "", "", ifd), (1, l1.shape[1], l1.shape[0], "", "", ifd + 1)]
        body += image_xml("ABC"[k], dims, (w * 500, h * 500, ox, oy), "brightfield")
        levels += [l0, l1]
        ifd += 2
    xml = (
        f'<?xml version="1.0"?><scn xmlns="{URN}"><collection name="synthetic" uuid="urn:uuid:0" '
        f'sizeX="{COLLECTION[0]}" sizeY="{COLLECTION[1]}">{photo_xml}{body}</collection></scn>'
    )
    with tifffile.TiffWriter(os.path.join(OUT, name), bigtiff=True) as tw:
        tw.write(photo, description=xml, metadata=None, photometric="rgb", compression="jpeg", tile=TILE)
        for lv in levels:
            tw.write(lv, metadata=None, photometric="rgb", compression="jpeg", tile=(32, 32))


write_regions("regions.scn")

with tifffile.TiffFile(os.path.join(OUT, "channels.scn")) as t:
    fh = t.filehandle
    for ifd, (c, level) in zip(range(1, 5), [(0, 0), (1, 0), (0, 1), (1, 1)]):
        pg = t.pages[ifd]
        decode = pg.decode  # built on first access, which moves the file position
        gw = (pg.imagewidth + TILE[1] - 1) // TILE[1]
        for i, (off, n) in enumerate(zip(pg.dataoffsets, pg.databytecounts)):
            fh.seek(off)
            data = fh.read(n)
            arr, _, _ = decode(data, i)
            a = np.ascontiguousarray(arr.reshape(TILE)).astype("u1")
            print(f'{{{c}, {level}, {i % gw}, {i // gw}, "{hashlib.sha256(a.tobytes()).hexdigest()}"}},')
