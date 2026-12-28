# JPEG XL color-coding test files (#181)

Written by `mkvectors.go` with libjxl 0.13.0's encoder; the JPEGs it
recompresses come from libjpeg-turbo 3.2.0, and the ICC profile from lcms2
2.19. From the repository root:

```sh
go run ./decoder/jpegxl/testdata/color/mkvectors.go decoder/jpegxl/testdata/color
```

Each file is a smooth gradient, 300×264 (2×2 groups) unless noted, so the
files are small. They test `codestream.ReadJXLHeader`, which reads what
libjxl's API doesn't report: each frame's color transform (`do_YCbCr`) and
chroma subsampling. `Inspect` reports them as `ColorEncoding`,
`ChromaSubsampling` and `Lossless`.

| File | Made with | ColorEncoding | Subsampling | Lossless |
|---|---|---|---|---|
| `xyb.jxl` | distance 1 (XYB, VarDCT) | XYB | 4:4:4 | lossy |
| `xyb-icc.jxl` | as `xyb.jxl`, with an ICC profile | XYB | 4:4:4 | lossy |
| `rgb-vardct.jxl` | distance 1, `uses_original_profile` | RGB | 4:4:4 | lossy |
| `rgb-vardct-2100x24.jxl` | as `rgb-vardct.jxl`, 2100×24 (2 DC groups) | RGB | 4:4:4 | lossy |
| `rgb-vardct-progressive-ac.jxl` | `PROGRESSIVE_AC` 1 (several passes) | RGB | 4:4:4 | lossy |
| `rgb-vardct-progressive-dc.jxl` | `PROGRESSIVE_DC` 1 (a DC frame first) | RGB | 4:4:4 | unknown |
| `rgb-vardct-progressive-dc2.jxl` | `PROGRESSIVE_DC` 2 (DC frames of levels 2 and 1) | RGB | 4:4:4 | unknown |
| `rgb-vardct-filters.jxl` | `GABORISH` 0, `EPF` 3 | RGB | 4:4:4 | lossy |
| `rgb-vardct-group-order.jxl` | `GROUP_ORDER` 1 (a permuted table of contents) | unknown | unknown | unknown |
| `rgb-vardct-resampling2.jxl` | `RESAMPLING` 2 (upsampled 2×) | RGB | 4:4:4 | lossy |
| `rgb-modular-lossy.jxl` | distance 1, Modular, `uses_original_profile` | RGB | 4:4:4 | unknown |
| `rgb-modular-epf.jxl` | as `rgb-modular-lossy.jxl`, `EPF` 2 | RGB | 4:4:4 | unknown |
| `rgb-lossless.jxl` | lossless; an intrinsic size and an intensity target of 1000 | RGB | 4:4:4 | unknown |
| `rgb-lossless-custom-color.jxl` | lossless; a custom white point and primaries, gamma 2.2, perceptual intent | RGB | 4:4:4 | unknown |
| `rgb-lossless-group128.jxl` | lossless, Modular groups of 128 | RGB | 4:4:4 | unknown |
| `rgb-lossless-group1024.jxl` | lossless, Modular groups of 1024 | RGB | 4:4:4 | unknown |
| `rgb16-lossless.jxl` | lossless, 16 bits | RGB | 4:4:4 | unknown |
| `rgb-lossless-icc.jxl` | lossless, with an ICC profile | unknown | unknown | unknown |
| `gray-lossless.jxl` | lossless, gray | grayscale | none | unknown |
| `gray-vardct.jxl` | distance 1, gray, `uses_original_profile` | grayscale | none | lossy |
| `gray-xyb.jxl` | distance 1, gray, XYB (three channels stored, one decoded) | XYB | 4:4:4 | lossy |
| `animation.jxl` | 64×48, three animation frames, lossless | RGB | 4:4:4 | unknown |
| `animation-timecodes.jxl` | as `animation.jxl`, with timecodes | RGB | 4:4:4 | unknown |
| `layers-alpha.jxl` | 64×48 with alpha, a second frame cropped, blended and named | RGB | 4:4:4 | unknown |
| `layers-replace.jxl` | 64×48, a second frame cropped and replacing | RGB | 4:4:4 | unknown |
| `extra-channels.jxl` | 64×48 with alpha, a named spot color and a named depth channel | RGB | 4:4:4 | unknown |
| `cmyk.jxl` | 64×48 with a black extra channel | unknown | unknown | unknown |
| `jpeg-420.jxl` | a 4:2:0 JPEG, recompressed with reconstruction data | YCbCr | 4:2:0 | lossy |
| `jpeg-422.jxl` | a 4:2:2 JPEG, the same | YCbCr | 4:2:2 | lossy |
| `jpeg-440.jxl` | a 4:4:0 JPEG, the same | YCbCr | 4:4:0 | lossy |
| `jpeg-444.jxl` | a 4:4:4 JPEG, the same | YCbCr | 4:4:4 | lossy |
| `jpeg-gray.jxl` | a grayscale JPEG, the same | grayscale | none | lossy |
| `jpeg-rgb.jxl` | an RGB JPEG (Adobe marker, transform 0), the same | RGB | 4:4:4 | lossy |
| `jpeg-420-nojbrd.jxl` | a 4:2:0 JPEG, recompressed without reconstruction data | YCbCr | 4:2:0 | lossy |

Unknown is what `Inspect` reports where the frame headers can't be read
without an entropy decoder (the embedded ICC profile, the permuted table of
contents) and for CMYK. XYB comes from libjxl's basic info, so it holds with
the ICC profile too. The profile is sRGB's primaries with a tabulated tone
curve, which libjxl can't name as an enumerated color encoding, so it embeds
the profile. A Modular frame's header doesn't say whether it was quantized,
so only a single VarDCT frame (or XYB) reports lossy.

Every JPEG was recompressed with LF smoothing off
(`JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS` 0, #167). libjxl recompresses a JPEG
in YCbCr unless an Adobe marker says RGB or the component IDs are R, G, B,
and a grayscale JPEG with `do_YCbCr` set too; libjpeg-turbo reads the
rebuilt JPEGs with the same color and subsampling.
