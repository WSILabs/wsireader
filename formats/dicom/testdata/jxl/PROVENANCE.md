# Provenance

JPEG XL DICOM samples for #155, made for wsireader by the wsitools project
(WSILabs/wsitools#185): `scripts/fixtures/jxl-dicom/make.sh` in wsitools
78f6196, 2026-12-25. `SHA256SUMS` holds each file's hash.

- wsitools 0.45.0
- dcmjs-commands 1.2.0, libjxl through @cornerstonejs/codec-libjxl 1.2.1
- cjxl/djxl v0.13.0
- Node v24.20.0

## Source and license

One tissue area of 3DHISTECH-1, from the openslide-testdata DICOM corpus
(<https://openslide.cs.cmu.edu/download/openslide-testdata/DICOM/>), CC0 1.0.
The area is at level-0 (26880, 28800) of 3DHISTECH-1, read from its own
levels 0 and 1. These derivatives are CC0 too.

## Contents

Every series has the same shape: 128 × 96 frames; level 0 is 300 × 200
(3 × 3 frames, the right column and bottom row padded with the slide's own
pixels beyond the area), level 1 is the same area at 150 × 100 (2 × 2
frames), and a 150 × 100 thumbnail.

| Folder | Transfer syntax | Photometric | Frames | Made by |
|---|---|---|---|---|
| `jpeg/` | `.50` JPEG Baseline, 4:2:0 | YBR_FULL_422 | JPEG | wsitools (`jxl-dicom series`) |
| `jxl-jpeg/` | `.111` JPEG XL JPEG Recompression | YBR_FULL_422 | container with `jbrd` | `dcmjs transcode jpeg --to jxl-jpeg` |
| `jxl-lossless/` | `.110` JPEG XL Lossless (of the decoded JPEG pixels) | RGB | bare codestream | `dcmjs transcode jpeg --to jxl-lossless` |
| `jxl/` | `.112` JPEG XL, lossy (distance 1) | RGB | bare codestream | `dcmjs transcode jpeg --to jxl --lossy` |
| `jxl-wsitools/` | `.112` levels, `.50` thumbnail | RGB | bare codestream | wsitools: its JPEG XL encoder (default quality) and DICOM writer |

The thumbnail is in the series' transfer syntax, except in `jxl-wsitools/`:
wsitools' DICOM writer copies only JPEG or JPEG 2000 associated images.

The Photometric Interpretation of each series is what its writer chose.
dcmjs labels `.110` and lossy `.112` RGB, not XYB. wsireader doesn't use it
to decode JPEG XL (PS3.5 8.2.15: the stream's own characteristics control
decoding).

Checks made by `make.sh`:

- `dcmjs validate` passes every file.
- `dcmjs transcode jxl-jpeg --to jpeg` restores every frame of `jpeg/` byte
  for byte.
- `djxl` reconstructs every `.111` frame to its JPEG frame byte for byte.

## Left out

The wsitools set also has `TILED_SPARSE` copies of `jpeg/` and `jxl-jpeg/`
(frame placement doesn't depend on the codec) and JPEG tiles with their
JPEG XL forms for #156.
