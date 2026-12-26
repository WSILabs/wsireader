# JPEG reconstruction test files (#156)

Each case is one stored JPEG tile from a local sample slide:

- `.prefix`: its level's `TilePrefix` (the JPEGTables, maybe an APP14);
- `.body`: the tile as stored (`TileBodyInto`);
- `.jpg`: the body spliced with `ReferencedJPEGTables(prefix, body)`;
- `.jxl`: `.jpg` recompressed by libjxl 0.12.0's encoder with JPEG reconstruction data (a container with a `jbrd` box).

Written by `mkvectors.go`; from the repository root:

```sh
go run ./decoder/jpegxl/testdata/jbrd/mkvectors.go <sample_files> decoder/jpegxl/testdata/jbrd
```

| Case | Slide, level, tile | Tables | Referenced |
|---|---|---|---|
| `aperio` | `svs/CMU-1-Small-Region.svs` L0 (4,6) | Q0 D0 A0, Adobe APP14 | all |
| `philips` | `philips-tiff/Philips-1.tiff` L5 (2,2) | Q0 Q1 D0 A0 D1 A1 | Q0 D0 A0: every component uses table 0 |
| `own-dqt` | `generic-tiff/CMU-1.tiff` L4 (2,2) | Q0 Q1 D0 A0 D1 A1 | the Huffman tables: the tile has its own DQT before its frame header |
| `nonsquare` | `szi/scan_618_grundium_SZI.szi` L9 (0,0) | none: a whole 288 × 160 JPEG | none (`.prefix` is empty, `.jpg` is `.body`) |

libjxl can't keep reconstruction data for the `philips` and `own-dqt` tiles spliced with all their level's tables.

`aperio-cjxl013.jxl` is `aperio.jpg` recompressed by cjxl 0.13.0 (`cjxl aperio.jpg aperio-cjxl013.jxl`, the default `--lossless_jpeg=1`). libjxl 0.13 rebuilds `aperio.jpg` from it exactly; libjxl 0.11 and 0.12 rebuild 25,673 bytes with differing scan data, and no error. `TestJPEGDigestOtherEncoder` checks that, with a digest box, either the exact JPEG or `ErrJPEGDigestMismatch` comes back.

`nonsquare` catches a width and height swapped anywhere along the way.
