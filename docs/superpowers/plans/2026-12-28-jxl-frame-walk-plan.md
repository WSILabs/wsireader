# JPEG XL frame walk: bound what libjxl allocates outside its manager (#161)

## Goal

Before libjxl decodes a JPEG XL codestream, Go reads every frame header and
refuses the two cases whose memory libjxl doesn't route through the budget
(#158) and that no known writer produces:

- **a frame with splines** (FrameHeader flag `kSplines` = 16). The drawing
  limit is min(1024 × image pixels + 2^32, 2^42), so an 8×8 image can commit
  546 MiB (`longspline-8x8.jxl`);
- **a frame larger than the image**, of any type: regular, LF (DC),
  reference-only or skip-progressive, and the preview. MA trees are limited
  by the frame's pixels, not the image's (`dec_modular.cc`), so a frame that
  isn't larger than the image ties tree memory, and patch and context-map
  sizes, to the image size the caller already accepts.

The walk already exists up to two gaps: `internal/codestream.ReadJXLHeader`
(#181) reads the image header, every frame header and table of contents,
and skips frame data, including across `jxlp` boxes. It returns
`ErrJXLFramesUnread` at the two places that need an entropy decoder:

- an embedded ICC profile (`jxlheader.go:85`), before the first frame;
- a permuted table of contents (`jxlheader.go:624`), in any frame.

A walk with gaps is bypassed by adding an ICC profile, so this ships whole:
the entropy decoder, both gaps closed, then the refusals.

## What changes for callers

- `jpegxl` `Decode` and `ReconstructJPEG` run the walk first. A refused
  file fails before libjxl runs; so does a file the walk can't read, since
  libjxl reads the same headers and would refuse it too.
- `Inspect` runs only libjxl's basic-info pass, which allocates nothing
  outside the manager, so it doesn't refuse. Its `ColorEncoding` is now
  known for files with an embedded ICC profile or a permuted TOC, which
  were `ColorUnknown` (#181). The `decoder/jpegxl/testdata/color` files
  that expect `ColorUnknown` for those reasons get updated.
- Splines and oversized frames are valid JPEG XL that wsireader refuses.
  libjxl's encoder API can't write splines, and no local sample has any;
  the false-positive gate re-checks both rules.

## Decisions

Decided by the user, 2026-12-28: 1, 2 (measure first), 3 and the T7
oracle as recommended.

**Decision 2, measured (2026-12-28).** Largest frame area ÷ image area:

| Frames | Largest |
|---|---|
| 5,377 frames of local files and tiles | 1.0 |
| regular frames of libjxl-made corpus files | 2.5 (a layer placed past the canvas) |
| reference-only (patch atlases) | 0.225 |
| LF frames | 0.016 |
| the preview | 0.039 |
| crafted `oom/` files | 524,288 |

One patch atlas is wider than its image (57 vs 40 px), so a rule per side is out. The user chose to **refuse any frame whose area is more than 4× the image's**, for every frame type. That ties libjxl's tree memory outside the budget to the image size: measured on crafted trees at libjxl's limit (T9), 21–23 B per pixel per channel, not the ~10 B first estimated (the vector can double). The user kept 4× after that measurement (2026-12-28).

1. **Error:** refusals wrap `decoder.ErrMemoryLimit`. The reason is memory
   the budget can't see, callers already handle that error (#158, #175),
   and no new public name is needed. The message names the frame and the
   rule.
2. **"Larger than the image":** frame pixels (after its custom size, before
   upsampling is undone) greater than image pixels. It's an area test
   because tree, patch and context-map limits follow area. Before it is
   fixed, measure every frame of the corpus and local files: largest
   frame / image ratio by frame type. If a real writer exceeds 1 (patch
   reference frames are the likely case), set the bound from the
   measurement, not a guess.
3. **ICC size:** libjxl refuses `enc_size` > 2^28 and checks the preamble
   (`osize + 65536 ≥ enc_size`, `osize` ≤ 2^28); the walk refuses the same.
   It also refuses `enc_size` over the decode budget (32 MiB + 16 B/px/ch +
   16 B/input byte). libjxl stores the decoded stream through the manager,
   so such a file can't decode anyway, and refusing early spares the walk
   up to 2^28 symbol reads.
4. **Patches and noise** aren't refused: libjxl's encoder writes patches.
   Their sizes follow the frame's, which decision 2 bounds.
5. **Decoding time** stays unbounded (2–8 s for the crafted files today,
   less once they're refused). Out of scope; noted in the issue.
6. **A file cut short in a later frame** fails as corrupt, though libjxl
   returns an animation's first frame without reading the rest (found by
   FuzzJXLWalk, T9). A cut file is damaged; the user kept the refusal
   (2026-12-28). FuzzJXLWalk logs the case instead of failing it.
7. **The independent review's two findings**, fixed here (user,
   2026-12-28):
   - `jxlp` boxes out of order under ftyp minor version 1 (libjxl 0.12+
     `JXL_ENC_FRAME_SETTING_OUTPUT_MODE` 2) were refused. They are now
     joined as libjxl's `decode.cc` joins them, for `Size`, the walk and
     the reconstruction data.
   - Lab and XYZ ICC profiles (color space unknown) were reported as RGB.
     They are now `ColorUnknown`. `Decode` still returns their samples as
     stored. Whether it should refuse them is open; no known file needs
     it.

## Port (libjxl 0.12.0, BSD 3-Clause, as #181)

Source: `lib/jxl/` in vcpkg's `buildtrees/libjxl/src/v0.12.0-*`.

| Go | From | ~Lines |
|---|---|---|
| `jxlentropy.go`: `HybridUintConfig`, LZ77 params and window (2^20, 120 special distances), `ANSSymbolReader.ReadHybridUint`, `CheckANSFinalState` | `dec_ans.h`, `dec_ans.cc` | 300 |
| ANS histograms and alias tables, flat histograms | `ans_common.cc/.h`, `ans_params.h`, `dec_ans.cc` | 150 |
| prefix (Huffman) codes | `dec_huffman.cc`, `huffman_table.h` | 150 |
| context maps (simple, entropy-coded, inverse MTF) | `dec_context_map.cc` | 60 |
| ICC stream skip: `ICCANSContext`, `ByteKind1/2`, preamble check | `icc_codec.cc` (`ICCReader::Init`, `Process`), `icc_codec_common.cc` | 80 |
| permuted TOC: `DecodePermutation`, `ReadPermutation`, Lehmer checks | `toc.cc`, `coeff_order.cc`, `lehmer_code.h` | 70 |

The ICC skip reads every symbol, keeping only the last two bytes (they
pick the context) and the preamble. It doesn't undo ICC prediction. The
LZ77 window is allocated at min(decoded so far, 2^20) entries.

`NOTICE` and `third_party/libjxl/` already credit libjxl (#181); the
`NOTICE` entry gets the new source files.

`JXLHeader` gains what the refusals need: the image size, `Splines` and
`Patches` (any frame), and the largest frame's pixels and type. The policy
lives in `decoder/jpegxl`; `internal/codestream` only reports.

## Tasks

Subagent-driven, one implementer per task, spec and quality review after
each; checkpoint after T4 and after T8.

- **T1 Entropy decoder.** Port the table rows 1–4. Unit tests: flat and
  simple histograms, prefix codes of each kind, a context map with MTF,
  LZ77 copies across the window, hybrid uint edge cases, final-state
  failure.
- **T2 ICC skip.** Replace the `wantICC` gap. Refusals as decision 3.
- **T3 Permuted TOC.** Replace the `skipFrame` gap; check the permutation
  as libjxl does.
- **T4 Header fields and refusals.** `JXLHeader` fields; `Decode` and
  `ReconstructJPEG` walk first. A test-only hook skips the walk, so the
  `std::bad_alloc` guard tests (#175) still reach libjxl.
- **T5 Corpus.** A reproducible generator (like `mkvectors.go`) with cjxl
  0.13: embedded ICC (a tabulated TRC and a fixed date, as #181 learned),
  progressive and center-first group order (permuted TOC), progressive AC
  and DC (LF frames), alpha and other extra channels, patches, upsampling,
  noise, animation, JPEG transcodes, lossless, efforts 1–9. Commit the
  small files; the generator rebuilds them.
- **T6 False-positive gate.** On the corpus and on every local JPEG XL file
  (`WSIREADER_TESTDIR`, the DICOM `.110`–`.112` frames, wsitools archives):
  - the walk ends at the codestream's end;
  - its regular frames match libjxl's `JXL_DEC_FRAME` events, coalescing
    off (count, size, name);
  - libjxl decodes every file the walk accepts, and the walk refuses no
    file libjxl decodes (the walk ports libjxl 0.12; the files decode with
    0.13, so this also catches a check 0.13 dropped);
  - the decision 2 table (largest frame / image by type).
- **T7 Oracle for the entropy decoder.** Prefix-coded streams have no final
  state check, so a wrong decoder could still land at the right end.
  A test-only port of `UnpredictICC` checks that the decoded profile
  equals libjxl's `JxlDecoderGetColorAsICCProfile` byte for byte on every
  ICC file (~200 test lines; it exercises every entropy path the ICC
  stream uses).
- **T8 Refusal tests and mutation.** `TestOutOfMemory`: each crafted file
  in `testdata/oom/` is refused before libjxl, with its reason. Mutation:
  remove each refusal and the file commits its memory again; mutate the
  entropy decoder (alias table, MTF, LZ77 distance, hybrid uint split) and
  the corpus gate fails.
- **T9 Fuzzing.** Seeds with ICC and permuted TOCs for `FuzzReadJXLHeader`.
  A new cgo target in `decoder/jpegxl`:
  - if libjxl decodes the input, the walk refused it only for splines or
    size;
  - when the walk accepts, the C-side commit during the decode stays
    within the budget plus a margin (process private bytes before and
    after, measured first to set the margin).

  Run 2 workers, 2 GiB each, after checking free commit.
- **T10 Cost and docs.** Benchmark `Decode` on the DICOM JPEG XL tiles
  before and after (the walk should be noise). CHANGELOG, the `Decode`
  doc comment (drop "which this doesn't bound (#161)"), `NOTICE`. Then an
  independent review aimed at "which conformant file would this refuse?"

## Gates, summarized

- No false positive on the corpus or any local file.
- Each crafted file refused; each refusal's mutation re-commits the memory.
- Entropy-decoder mutations caught.
- Fuzzing clean.
- Decode cost unchanged within noise.

## After this

- SVS and OME-TIFF decode wsitools' TIFF codes 50001, 50002, 60001,
  60003 (and SVS Deflate), as generic TIFF does (user 2026-12-28).
- Decode wsitools-a5's Aperio RGB JPEG XL recompression with jxl-oxide, to
  see whether libjxl's mean-3.8 gap from libjpeg is libjxl's alone (user
  2026-12-28: later).
