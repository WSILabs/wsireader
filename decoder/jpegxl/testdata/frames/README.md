# JPEG XL frame-structure test files (#161)

Written by `mkvectors.go` with libjxl 0.13.0's encoder; the JPEGs it
recompresses come from libjpeg-turbo 3.2.0, and the ICC profiles from lcms2
2.19. From the repository root:

```sh
go run ./decoder/jpegxl/testdata/frames/mkvectors.go decoder/jpegxl/testdata/frames
```

The pixels are synthetic: a smooth gradient, or black-on-white "text" of
5 × 7 glyphs drawn from a hash (each drawn 2×, in cells of 12 × 18), or
the gradient above the text. The files exercise what `codestream.ReadJXLHeader`
walks before libjxl decodes a file: embedded ICC profiles, permuted tables
of contents, LF frames, extra channels, patches and their reference frames,
upsampling, noise, crops, a preview, jxlp boxes out of order.
`TestJXLFrameGate` checks that the
walk ends where each codestream ends, finds the frames libjxl reports, and
that libjxl decodes each file, and that each file has what it was made
with (`corpusFeatures`). `TestJXLICCOracle` checks that the ICC profile the
walk's entropy decoder reads from each `icc-*.jxl` file is libjxl's, byte
for byte.

Frames as the walk reads them: R regular, Ref reference-only, LF*n* an LF
frame of level *n*, P the preview; a size is in image pixels, `@x,y` an
origin, `up`*n* the upsampling.

| File | Made with | Frames |
|---|---|---|
| `icc-gray-lossless.jxl` | 64×48 gray, lossless, a gray ICC profile (64-entry tone curve) | R |
| `icc-large-vardct.jxl` | 64×48, distance 1, `uses_original_profile`, an RGB ICC profile with 256-entry curves (about 2 KB) | R |
| `icc-noisy-lossless.jxl` | 64×48 lossless, an RGB ICC profile with 256-entry curves of a ramp plus noise, whose stream's context map libjxl codes with move-to-front | R |
| `icc-progressive-center.jxl` | 300×264 XYB, the 16-entry ICC profile of `../color`, `PROGRESSIVE_DC` 1, `PROGRESSIVE_AC` 1, `GROUP_ORDER` 1 | LF1 38×33, R |
| `progressive-ac-center.jxl` | 300×264 XYB, `PROGRESSIVE_AC` 1, `GROUP_ORDER` 1 (center first: a permuted TOC) | R |
| `qprogressive-ac-corner.jxl` | as above with `QPROGRESSIVE_AC` 1, the center at (0, 0) | R |
| `responsive-lossless-center.jxl` | 300×264 lossless, `RESPONSIVE` 1, `GROUP_ORDER` 1 | R |
| `progressive-dc1-wide.jxl` | 2100×64 XYB, `PROGRESSIVE_DC` 1: an LF frame of two groups | LF1 263×8, R |
| `progressive-dc2-ac.jxl` | 300×264 XYB, `PROGRESSIVE_DC` 2, `PROGRESSIVE_AC` 1 | LF2 5×5, LF1 38×33, R |
| `alpha-vardct-ecres2.jxl` | 128×96 RGBA XYB, `EXTRA_CHANNEL_RESAMPLING` 2 | R |
| `alpha-res4-ecres8.jxl` | 300×264 RGBA XYB, `RESAMPLING` 4, `EXTRA_CHANNEL_RESAMPLING` 8 | R up4 |
| `extra-channels-lossy.jxl` | 64×48 XYB, alpha, depth, selection mask and thermal channels | R |
| `extra-channels-lossless16.jxl` | 64×48 16-bit lossless, alpha, depth and selection mask | R |
| `patches-vardct.jxl` | 128×72 text, XYB, `PATCHES` 1 | Ref 38×38, R |
| `patches-lossless.jxl` | 128×72 text, lossless, `PATCHES` 1 | Ref 38×38, R |
| `patches-lossless-gray.jxl` | as above, gray | Ref 38×38, R |
| `patches-narrow.jxl` | 40×444 text of 36 glyphs, each twice, lossless, `PATCHES` 1 | Ref 57×50 (wider than the image), R |
| `patches-small.jxl` | 64×40 text of 3 glyphs, lossless, `PATCHES` 1 | Ref 24×24, R |
| `resampling4.jxl`, `resampling8.jxl` | 300×264 XYB, `RESAMPLING` 4 or 8 | R up4, R up8 |
| `resampling2-modular.jxl` | 300×264 lossy Modular, `RESAMPLING` 2 | R up2 |
| `noise-iso3200.jxl` | 128×96 XYB, `PHOTON_NOISE` 3200 | R (noise) |
| `animation-crops.jxl` | 64×48 animation: a full frame, then crops, the last with a negative origin | R, R 16×12@8,6, R 24×18@40,30, R 20×15@-4,-3 |
| `layers-past-canvas.jxl` | 64×48, a second layer 32 pixels larger each way, at (-16, -8) | R, R 96×80@-16,-8 |
| `layers-reference.jxl` | 64×48 RGBA, the first frame saved as reference 1, a cropped layer blended from it | R, R 40×30@10,12 |
| `effort`*e*`-lossy.jxl` | 96×64 gradient over text of 3 glyphs, XYB, `EFFORT` *e*, 1 to 9 | R; Ref 28×28, R from effort 7 |
| `effort`*e*`-lossless.jxl` | the same, lossless | R; Ref 28×28, R from effort 5 |
| `jpeg-progressive-420.jxl` | a 96×64 progressive 4:2:0 JPEG (quality 90), recompressed with reconstruction data | R |
| `jpeg-odd-420.jxl` | a 75×53 baseline 4:2:0 JPEG, the same | R |
| `preview.jxl` | 300×264 XYB with a 64×48 preview, joined from two of libjxl's codestreams | P 64×48, R |
| `jxlp-out-of-order.jxl` | 384×384 lossless, `MODULAR_GROUP_SIZE` 0 (9 groups of 128), `OUTPUT_MODE` 2: 15 jxlp boxes, in file order 0, 1, 3, 4, 6–13, 14 (the last), 5, 2 | R |
| `jxlp-out-of-order-icc.jxl` | 128×1152, the same, with the 16-entry ICC profile of `../color`: 16 jxlp boxes, 0, 1, 3, 4, 7–14, 5, 15 (the last), 6, 2 | R |

libjxl's encoder can't write a preview (`have_preview` isn't supported), so
`preview.jxl` is two codestreams joined: a new image header declaring the
preview, then the frames of a 64×48 and a 300×264 codestream made with the
same settings, whose image headers libjxl wrote all_default. libjxl decodes
the preview and the image.

With `JXL_ENC_FRAME_SETTING_OUTPUT_MODE` 2, libjxl 0.12 and later write a
frame of more than 8 groups as it encodes it, in jxlp boxes whose counters
aren't in file order, under ftyp minor version 1; its decoder joins them by
counter, and so does the walk. Fewer groups, and libjxl writes the frame in
order (two boxes); 9 groups of 128 pixels is its smallest out-of-order
layout. Both files are lossless, so they decode to the gradient they were
made from.

`layers-past-canvas.jxl` has a frame larger than the image, which libjxl's
API allows: a layer need not lie inside the canvas. libjxl writes no LF
frame for `PROGRESSIVE_DC` with `RESAMPLING` 2, and finds no patches in a
small text of 2 glyphs, so neither is here.

Every JPEG was recompressed with LF smoothing off
(`JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS` 0, #167). The ICC profiles' dates
are fixed (lcms2 writes the current date), so the files are reproducible.
