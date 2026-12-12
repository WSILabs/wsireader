"""Dump OpenSlide read_region RGBA bytes: osregion.py slide level x y w h out

Used by the parity-tagged MRXS registration test (WSIREADER_OPENSLIDE_PYTHON)."""
import sys, openslide
p, lvl, x, y, w, h, out = sys.argv[1], *map(int, sys.argv[2:7]), sys.argv[7]
s = openslide.OpenSlide(p)
img = s.read_region((x, y), lvl, (w, h))
open(out, "wb").write(img.tobytes())
s.close()
