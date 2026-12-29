# Provenance

JPEG XL DICOM samples for #155, made for wsireader by the wsitools project
(WSILabs/wsitools#185): `scripts/fixtures/jxl-dicom/make.sh` in wsitools
78f6196, 2026-12-25. `jxl-wsitools/` was remade by the same script at the
wsitools v0.50.0 tag (65a8dfd), 2026-12-28, with wsitools 0.50.0 and the
same other tools. `SHA256SUMS` holds each file's hash.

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
| `jxl-dcmjs-xyb/` | `.112` JPEG XL, lossy (distance 1) | RGB; the frames are XYB | bare codestream | `dcmjs transcode jpeg --to jxl --lossy` (`make.sh`'s `jxl/`, renamed) |
| `jxl-wsitools/` | `.112` levels, lossy, coded in RGB; `.50` thumbnail | RGB | bare codestream | wsitools: its JPEG XL encoder (default quality, `xyb=false`, so modular mode) and DICOM writer |

The thumbnail is in the series' transfer syntax, except in `jxl-wsitools/`:
wsitools' DICOM writer copies only JPEG or JPEG 2000 associated images.

The Photometric Interpretation of each series is what its writer chose. The
lossy `.112` frames of `jxl-dcmjs-xyb/` are coded in XYB (#181) and labeled
RGB. Whether that is valid DICOM is not settled. PS3.5
Table 8.2.15-1 allows XYB as a `.112` label, but a Whole Slide Microscopy
image lists no XYB (PS3.3 C.8.12.4.1.5), so no WSM label names an XYB
coding. wsitools sidesteps the question by coding lossy frames in RGB
(WSILabs/wsitools#228).
`Validate` reports the label and the coding as a `photometric-mismatch`
Warning, without calling the file invalid.

- `jxl-dcmjs-xyb/` is kept as dcmjs wrote it, as a third-party writer's
  output. dcmjs-commands 1.2.0 can't encode lossy JPEG XL without XYB:
  `transcode` takes only `--lossy`, `--quality`, `--distance` and
  `--effort`, and codec-libjxl 1.2.1 has no setting for it.
- `jxl-wsitools/` is the lossy `.112` series whose label matches its
  stream: coded in RGB, labeled RGB. It is in libjxl's modular mode, because
  lossy VarDCT coded in RGB, at libjxl's default effort, leaves red far off
  in dark tissue (up to 96 levels in these frames; libjxl#4552). The first
  copy, from wsitools 0.45.0, was coded in XYB: `make.sh` built its own JPEG
  XL encoder with XYB on, instead of `convert --to dicom`'s RGB coding
  (WSILabs/wsitools#228).

The `.111` frames are YCbCr 4:2:0, labeled YBR_FULL_422, and the `.110`
frames are RGB, labeled RGB. wsireader doesn't use the label to decode JPEG
XL (PS3.5 8.2.15: the stream's own characteristics control decoding), so
every series reads correctly.

Checks made by `make.sh`:

- `dcmjs validate` passes every file.
- `dcmjs transcode jxl-jpeg --to jpeg` restores every frame of `jpeg/` byte
  for byte.
- `djxl` reconstructs every `.111` frame to its JPEG frame byte for byte.
- `jxlinfo` shows every `jxl-wsitools/` level frame coded in RGB, not XYB.

## Left out

The wsitools set also has `TILED_SPARSE` copies of `jpeg/` and `jxl-jpeg/`
(frame placement doesn't depend on the codec) and JPEG tiles with their
JPEG XL forms for #156.
