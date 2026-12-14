"""Regenerate oracle_regions.json: OpenSlide's read_region output for MIRAX
samples, as SHA-256 of the RGBA bytes, plus OpenSlide's level sizes.

Developer tool, not run by tests. OpenSlide is used as a black-box oracle
(its output only; see docs/formats/mrxs.md):

    python -m venv venv && venv/bin/pip install openslide-python openslide-bin
    venv/bin/python oracle_regions.py $WSIREADER_TESTDIR/mrxs > oracle_regions.json
"""
import hashlib, json, random, sys
from pathlib import Path

import openslide

SAMPLES = ["CMU-1", "CMU-1-Saved-1_2", "CMU-1-Saved-1_16", "Mirax2.2-1",
           "Mirax2.2-4-PNG", "Mirax2.2-4-BMP", "CMU-1-Exported", "CMU-2", "CMU-3"]
LEVELS = [0]  # Phase 2 gates level 0; Phase 3 adds the rest


def regions(s, level, rng, covered=8, empty=2, size=384):
    """Random regions inside the content bounds: `covered` that show some
    image and `empty` that show none, then two straddling the bounds' corners."""
    ds = s.level_downsamples[level]
    bx, by = int(s.properties["openslide.bounds-x"]), int(s.properties["openslide.bounds-y"])
    bw, bh = int(s.properties["openslide.bounds-width"]), int(s.properties["openslide.bounds-height"])
    size = min(size, int(bw / ds), int(bh / ds))
    want = {True: covered, False: empty}
    out = []
    for _ in range(2000):
        if not any(want.values()):
            break
        x = rng.randrange(bx, bx + bw - int(size * ds))
        y = rng.randrange(by, by + bh - int(size * ds))
        rgba = s.read_region((x, y), level, (size, size)).tobytes()
        has = any(rgba[3::4])
        if want[has]:
            want[has] -= 1
            out.append((x, y, size, size))
    out += [(bx - int(size * ds) // 2, by - int(size * ds) // 2, size, size),
            (bx + bw - int(size * ds) // 2, by + bh - int(size * ds) // 2, size, size)]
    return out


def main(root):
    doc = {"generator": f"openslide {openslide.__library_version__}", "samples": {}}
    for name in SAMPLES:
        path = Path(root) / f"{name}.mrxs"
        if not path.exists():
            continue
        s = openslide.OpenSlide(str(path))
        rng = random.Random(name)
        entry = {"levels": [list(d) for d in s.level_dimensions], "regions": []}
        for level in LEVELS:
            for x, y, w, h in regions(s, level, rng):
                rgba = s.read_region((x, y), level, (w, h)).tobytes()
                entry["regions"].append({"level": level, "x": x, "y": y, "w": w, "h": h,
                                         "sha256": hashlib.sha256(rgba).hexdigest(),
                                         "covered": sum(rgba[3::4]) // 255})
        doc["samples"][name] = entry
        s.close()
    json.dump(doc, sys.stdout, indent=1)
    print()


if __name__ == "__main__":
    main(sys.argv[1])
