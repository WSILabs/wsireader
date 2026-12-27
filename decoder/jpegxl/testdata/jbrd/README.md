# JPEG reconstruction test files (#156)

Each case is one stored JPEG tile from a local sample slide:

- `.prefix`: its level's `TilePrefix` (the JPEGTables, maybe an APP14);
- `.body`: the tile as stored (`TileBodyInto`);
- `.jpg`: the body spliced with `ReferencedJPEGTables(prefix, body)`;
- `.jxl`: `.jpg` recompressed by libjxl 0.12.0's encoder with JPEG reconstruction data (a container with a `jbrd` box). The files were made before the vcpkg move to libjxl 0.13.0.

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

`mkvectors.go` turns LF smoothing off (`JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS = 0`) when built against libjxl 0.13 or later, as libjxl before 0.13 always did, so its files rebuild exactly on every libjxl, including other readers' older ones.

Three files come from cjxl 0.13.0 (MSYS2), with its default `--lossless_jpeg=1`:

| File | Command | Smoothing | libjxl 0.11 and 0.12 | libjxl 0.13 |
|---|---|---|---|---|
| `aperio-cjxl013.jxl` | `cjxl aperio.jpg aperio-cjxl013.jxl` | on: 0.13's default for a 4:4:4 JPEG | rebuild 25,673 bytes with differing scan data, and no error | exact |
| `aperio-cjxl013-lfs0.jxl` | `cjxl --jpeg_reconstruction_lfs=0 aperio.jpg aperio-cjxl013-lfs0.jxl` | off | exact | exact |
| `philips-cjxl013-lfs1.jxl` | `cjxl --jpeg_reconstruction_lfs=1 philips.jpg philips-cjxl013-lfs1.jxl` | on, for a 4:2:0 JPEG (not a default yet) | refuse the frame | exact |

libjxl 0.11 and 0.12 apply adaptive LF smoothing to the DC coefficients even while rebuilding a JPEG (`FinalizeDC`, `lib/jxl/dec_frame.cc`). libjxl 0.13 doesn't (libjxl#4931) and leaves smoothing on for 4:4:4 JPEGs by default (libjxl#4932). So `ReconstructJPEG` needs libjxl 0.13 (#166). The tests:
- `TestReconstructJPEGCjxl013` checks that libjxl 0.13 rebuilds all three exactly, with and without a digest.
- `TestReconstructJPEGOldLibjxl` checks that, linked with an older libjxl (or made to see one), `ReconstructJPEG` returns no JPEG and an error wrapping `ErrCodecUnavailable`.

`nonsquare` catches a width and height swapped anywhere along the way.
