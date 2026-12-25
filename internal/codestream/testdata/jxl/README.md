# JPEG XL header test files

Each `WxH*.jxl` is a flat-color W × H image, so its SizeHeader must read
W × H. Together they cover the small form (both sides multiples of 8 up to
256), each of the four size classes (9, 13, 18 and 30 bits), and all seven
fixed aspect ratios. libjxl decodes each to that size
(`decoder/jpegxl`'s `TestSizeHeaderMatchesLibjxl`).

Made 2026-12-25 with cjxl v0.13.0 from Pillow PNGs of color (200, 120, 160):

```sh
cjxl WxH.png WxH.jxl -d 0 -e 1 --quiet               # most files
cjxl 1x8200.png 1x8200.jxl -d 0 -e 7 --quiet         # smaller than -e 1
cjxl 1920x1080.png 1920x1080-container.jxl -d 0 -e 1 --container=1 --quiet
```

| File | Header form |
|---|---|
| `1x1` | 9-bit height, ratio 1:1 |
| `3000x7` | 9-bit height, 13-bit width |
| `1x8200` | 18-bit height, ratio 0, 9-bit width |
| `262200x1` | 9-bit height, 30-bit width; cjxl made it a level-10 container (`jxll`, then `jxlc`), so it also covers a codestream box after another box |
| `256x256`, `64x40` | small form, ratio 1:1 and ratio 0 |
| `1200x1000`, `400x300`, `450x300`, `1920x1080`, `500x400`, `600x300` | ratios 12:10, 4:3, 3:2, 16:9, 5:4, 2:1 |
| `1920x1080-container` | container, codestream in a `jxlc` box |
| `1920x1080-jxlp` | container, codestream split across two `jxlp` boxes inside its SizeHeader |
| `1920x1080-largebox` | container, `jxlc` box with a 64-bit size |
| `4096x4096` | a 2,361-byte file declaring 4096 × 4096 (50 MB decoded): the oversized frame in `formats/dicom`'s tests |

The `-jxlp` and `-largebox` files were built from `1920x1080.jxl` by a
script: the 12-byte signature box, an `ftyp` box (`jxl `, version 0,
`jxl `), then the codestream boxes. `djxl` decodes both at 1920 × 1080.
