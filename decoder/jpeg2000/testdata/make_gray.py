"""Writes the 1-component JPEG 2000 codestreams jp2_gray_test.go decodes.

Each is a 40 x 24 image, encoded losslessly (reversible 5/3), so a correct
decode returns exactly the pattern the test recomputes:

  gray8.j2k     8-bit   (x*7 + y*3) % 256
  gray12.j2k    12-bit  (x*97 + y*31) % 4096
  gray16.j2k    16-bit  (x*997 + y*331) % 65536
  signed16.j2k  16-bit signed: refused

Run with imagecodecs 2026.11.11 and numpy:

  python -I make_gray.py [output directory]
"""

import os
import sys

import imagecodecs
import numpy as np

OUT = sys.argv[1] if len(sys.argv) > 1 else os.path.dirname(os.path.abspath(__file__))
y, x = np.mgrid[0:24, 0:40]


def write(name, data, bits):
    b = imagecodecs.jpeg2k_encode(data, codecformat="J2K", reversible=True, bitspersample=bits, resolutions=3)
    with open(os.path.join(OUT, name), "wb") as f:
        f.write(b)
    back = imagecodecs.jpeg2k_decode(b)
    assert (back == data).all(), name


write("gray8.j2k", ((x * 7 + y * 3) % 256).astype(np.uint8), 8)
write("gray12.j2k", ((x * 97 + y * 31) % 4096).astype(np.uint16), 12)
write("gray16.j2k", ((x * 997 + y * 331) % 65536).astype(np.uint16), 16)
write("signed16.j2k", ((x * 997 + y * 331) % 65536 - 32768).astype(np.int16), 16)
