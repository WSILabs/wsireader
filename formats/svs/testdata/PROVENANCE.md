# Provenance

## `ycbcr.svs` (#164)

An SVS whose pages are tagged Photometric YCbCr (6). The JPEG data is
abbreviated, with shared JPEGTables, and the tiles have no JFIF marker. It
was made with libtiff 4.7.2's tools (MSYS2) from
`svs/CMU-1-Small-Region.svs` (openslide-testdata, CC0 1.0), so it is CC0
too:

```sh
tiffcp -c none CMU-1-Small-Region.svs,0 plain.tif
tiffcrop -U px -m 1200,900,0,0 -X 512 -Y 512 plain.tif crop.tif
tiffcrop -U px -m 1200,900,0,0 -X 128 -Y 96 plain.tif thsrc.tif
tiffcp -c jpeg:90 -t -w 256 -l 256 crop.tif ycbcr.svs
tiffcp -a -c jpeg:90 -s -r 16 thsrc.tif ycbcr.svs
tiffset -d 0 -s 270 "$(printf 'Aperio Image Library v12.0.15 \n512x512 [0,0 512x512] (256x256) JPEG/YCbCr Q=90|AppMag = 20|MPP = 0.499')" ycbcr.svs
tiffset -d 1 -s 270 "$(printf 'Aperio Image Library v12.0.15 \n512x512 -> 128x96 - ')" ycbcr.svs
```

What it contains:

- **Page 0:** a 512 × 512 level in 256 × 256 JPEG tiles, quality 90.
- **Page 1:** the thumbnail, 128 × 96 in JPEG strips of 16 rows.

Both pages are YCbCr 4:2:0 with 574 bytes of JPEGTables.

`tests/svs_ycbcr_test.go` reads it as SVS. It also reads it as a generic
TIFF, after changing the description so the SVS reader doesn't claim it.
Both readers must decode the same colors.

SHA-256: `5638a2fa38157b6b1d5eaaac022426d8860df7cbd31f39ef8bf80c1dcfb26f3c`
