"""Writes the JPEGs structure_test.go walks: a progressive JPEG (several
scans, as 3DHISTECH's canned blank tile) and a baseline JPEG with restart
markers. Run from this directory: python make_structure.py (Pillow 13)."""
from PIL import Image

im = Image.new("RGB", (48, 32))
im.putdata([((x * 5) % 256, (y * 8) % 256, ((x + y) * 3) % 256) for y in range(32) for x in range(48)])
im.save("progressive.jpg", "JPEG", quality=80, progressive=True)
im.save("restart.jpg", "JPEG", quality=80, restart_marker_blocks=1)
