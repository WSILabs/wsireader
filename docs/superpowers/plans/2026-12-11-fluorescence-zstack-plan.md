# Fluorescence and Z-stacks: discovery

Status: **discovery** (2026-12-11). No design or implementation yet. We
gather real samples, measure how each stores channels and focal planes, and
only then decide the API and the order of work.

## Ground rules

- **No examples, no implementation.** A format is worked on only once we
  hold real files of it, and its priority follows the samples we have.
- **Time (T) is out of scope.** DICOM can't represent it, so neither do we.
- **Bit depth is measured, not assumed.** Support >8-bit when a real sample
  needs it.
- **Zeiss CZI may be read for material** (it holds most public fluorescence
  and Z samples), without committing to a CZI reader.

## Measured so far

| Sample | Source / license | Channels | Bit depth | Storage | Focal planes |
|---|---|---|---|---|---|
| Mirax2-Fluorescence-1 | openslide-testdata, **"distributable"** (credit Yves Sucaet) | 3: Rhodamine, FITC, UV | **8** | packed into the R, G and B of one baseline JFIF JPEG per stored image (347×260, no chroma subsampling); `[LAYER_1_LEVEL_n_SECTION]` gives each filter's name, display color, exposure and `STORING_CHANNEL_NUMBER` 0/1/2; all data under FilterLevel_0 | 1 (`ZDIFF = 0`) |
| Mirax2-Fluorescence-2 | openslide-testdata, "distributable" (credit Yves Sucaet) | 3: Blue, Green, Red | **8** | same as -1: baseline JFIF JPEG, 3 components, 347×260 | 1 |
| Leica-Fluorescence-1.scn | openslide-testdata, **"distributable"** (credit Yves Sucaet; not CC0 as `docs/formats/leicascn.md` says) | 3 | **8** | one grayscale JPEG TIFF directory per (level, channel): 1 sample, BlackIsZero; 4 levels × 3 channels = 12 directories | 1 |
| Zeiss-1-Stacked.zvi | openslide-testdata, "distributable" (credit Yves Sucaet) | 3 | **14 in 16** (max 16383 = 2¹⁴−1) | OLE compound file; 39 items = 3 channels × 13 planes, each one uncompressed 1388×1040 camera field | **13** |
| Zeiss-1-Merged.zvi | same | 3 | 14 in 16 | 3 items, 1480×1132 uncompressed | 1 |
| Zeiss-5-SlidePreview-Zstd0.czi | openslide-testdata, CC0 | brightfield RGB | **16 per channel** (48 bpp) | zstd-compressed attachment | 1 |
| IDC htan_ohsu (smallest series, 132 MB) | IDC v25, CC BY 4.0 | **12** (CD163, CD45, CD68, PDL1, NUCLEI, …) | **8** | DICOM WSM, **one instance per (channel, level)**: 60 = 12 × 5 levels; MONOCHROME2, 1 sample, one optical path per instance, **uncompressed** (Explicit VR LE), TILED_FULL | 1 |
| IDC htan_hms (one 2 MB instance of a 53 GB series) | CC BY 4.0 | 36 per series (216 instances = 36 × 6 levels) | **16 allocated, 15 used** (max 24,958) | same structure, uncompressed | 1 |
| IDC htan_tnp_sardana (one instance of a 43 GB series) | CC BY 4.0 | 40 per series (240 = 40 × 6) | 16 | same structure, **JPEG 2000 lossless** | 1 |
| IDC htan_wustl (smallest series, 0.5 MB) | CC BY 4.0 | 26 | 16 allocated, values ≤ 88 | same structure, uncompressed; 84×54 images, no pyramid | 1 |
| LuCa-7color_Scan1.ome.tiff (2.1 GB, local `P:`) | OME sample data, `sub-resolutions/Fluorescence/` (a PerkinElmer Vectra scan, converted by Bio-Formats 6.0.0-rc1); **CC BY 4.0** | **5** despite the name: DAPI, FITC, CY3, Texas Red, CY5, each with an OME display color | **8** (`uint8`, `SignificantBits` 8) | BigTIFF; **one IFD per channel** (IFDs 0–4, `CYX`), each 512-px tiled LZW, 1 sample, BlackIsZero, with its pyramid as **5 SubIFDs** (6 levels, 24,960×34,560 down to 780×1,080); thumbnail, overview and label as RGB LZW strips in IFDs 5–7; 0.498 µm/px, 10× objective | 1 |
| retina_large.ome.tiff (225 MB, local `P:`) | OME sample data, `sub-resolutions/Z-stack/` (an Imaris `.ims` confocal file, converted by Bio-Formats 6.0.0-rc1); **CC BY 4.0** | 2 (no names; OME colors red, green) | **8** | classic TIFF; **one IFD per (channel, plane)**, `XYZCT` order: 128 = 2 × 64 at full size; Deflate strips of 1 row, **palette** photometric (3) with a 256-entry colormap per IFD; 3 SubIFD levels (2,048×1,567 to 512×391); Imaris' second resolution level as a separate OME Image (256×195, 32 planes) | **64**, 0.2 µm apart; microscopy (confocal), not a slide scan |
| XT375.ome.tif (682 MB, `sample_files/ome-tiff/`) | Zenodo [19355873](https://zenodo.org/records/19355873) (porcine kidney xenograft multiplex IF, written by `palom 2025.7.1`), **CC BY 4.0** | **22**, named (DNA1, CD45, Ki67, CD3e, CD8a, FOXP3, PD1, HLA-DR, CD31, SMA, …) | **16, all used**: maxima up to 65,074, 11 channels use all 16 bits, but the 99.9th percentiles are 406–16,095 | BigTIFF; one grayscale IFD per channel (22), 1024-px **Deflate** tiles, each with a 3-SubIFD pyramid (5,712×4,779 down to 714×598); 0.65 µm/px | 1 |

Notes:

- **MIRAX.** Both slides open with the brightfield reader once their ini
  says brightfield (same placement data), and OpenSlide 4.0.1 opens both,
  returning the stored RGB unchanged with no channel semantics. Each channel
  is one component of a YCbCr-encoded JPEG, so lossy compression mixes a
  little of each channel into the others; that is in the file.
- **Which JPEG component holds which channel is unresolved.** In -1, storing
  channel 0 is Rhodamine (display red); in -2, storing channel 0 is the
  "Blue" filter (display blue), and its "Green" filter declares display
  color 0,0,0. So decoded RGB is not reliably a faithful composite, and the
  storing-channel-to-component mapping needs evidence.
- **The `VIMSLIDE_HISTOGRAM_DATA` record** (6,144 bytes = 3 × 256 × 8) was
  tried as that evidence: per-channel histograms to match against decoded
  components. It decodes as neither uint64 nor float64 counts; its layout is
  unknown.
- **ZVI is microscopy, not WSI.** Its items are single camera fields with no
  pyramid. Bio-Formats is its reference reader (GPL: black-box only). Useful
  as material on Z/C organization and >8-bit fluorescence, not as a format
  to add.
- **IDC (NCI Imaging Data Commons)** is the US National Cancer Institute's
  free public archive of cancer imaging, all in DICOM, in public cloud
  buckets. It holds 76,300 slide series: 76,144 brightfield and **156
  fluorescence**, all HTAN multiplex projects, all CC BY 4.0. Every
  fluorescence instance is uncompressed (11,586) or lossless JPEG 2000 (330).
  Searched with IDC's `idc-index` catalog; downloaded with its bundled
  `s5cmd`.
- **DICOM fluorescence is one channel per instance**, so a channel is "the
  set of instances with optical path X". That's the same shape as #15/#28's
  multi-instance levels, with the optical path as an extra key.
- **wsireader can't open these today, even 8-bit.** The OHSU series fails
  with "Pixel Data is not encapsulated": the DICOM reader handles only
  compressed (encapsulated) frames for pyramid levels. That gap also affects
  uncompressed brightfield DICOM, independently of fluorescence.
- **">8-bit" is real but not universal.** HMS uses 15 of 16 bits; WUSTL
  allocates 16 but its values stay ≤ 88; OHSU is 8-bit. Compressed >8-bit
  tiles exist (Sardana: lossless JPEG 2000, 16-bit).
- **No focal planes in any IDC fluorescence series** (all
  `TotalPixelMatrixFocalPlanes = 1`). IDC's catalog doesn't record focal
  planes for brightfield, so finding a DICOM Z-stack means sampling headers.
- The other Leica samples (Leica-1/-2.scn) aren't on this Windows machine;
  SCN tests have been skipping here.
- **OME-TIFF multichannel is one grayscale IFD per channel** (and per Z
  plane), each with its own SubIFD pyramid: the opposite of MIRAX's packing
  into JPEG components, and the same shape as SCN and DICOM (one image per
  channel). Both samples are 8-bit, so neither is the >8-bit case.
- **wsireader can't open either today, and the errors are misleading.**
  LuCa-7color fails with "associated thumbnail StripOffsets: tag 273
  missing": the reader takes the OME Image named `thumbnail` to be IFD 1,
  which is the FITC channel's tiled page; the thumbnail is IFD 5. It assumes
  one IFD per OME Image instead of reading each Image's `TiffData IFD=`
  mapping. retina_large fails with "base page has no TileWidth", because its
  levels are strips. Neither says "multichannel" or "Z-stack". A clear
  refusal (as MIRAX and DICOM give) is worth doing before any channel
  support; the IFD mapping is a reader bug in its own right.
- **XT375 is the first >8-bit multichannel pyramid we hold** (the IDC
  HTAN series are DICOM). It uses its 16 bits, but faint: most channels'
  99.9th percentile sits under a quarter of the range, so display needs a
  per-channel window (as Bio-Formats/OMERO rendering settings do), and a
  fixed 16→8-bit scaling would flatten most markers to black. Same layout
  as LuCa-7color (one IFD per channel, SubIFD pyramids) with Deflate
  instead of LZW. wsireader refuses it with the #58 error ("22 channels
  stored as separate planes").
- **retina_large is the first real Z-stack we hold** (64 planes, 0.2 µm).
  It is microscopy material, like ZVI: a confocal volume, not a scanned
  slide. It still shows how OME-TIFF stores planes: one IFD per (C, Z), in
  `DimensionOrder`.

## IDC survey (v25, 2026-12-11)

- **Scale:** 76,300 slide series, 73 projects, ~49 TB, all DICOM. Mostly
  CC BY 3.0/4.0. Nearly all are conversions by PixelMed's TIFFToDicom
  (Aperio, NanoZoomer, Mirax, iScan and GT450 sources), not native scanner
  DICOM.
- **Codecs, all slide files:** JPEG baseline 223,528; uncompressed 127,751
  (mostly thumbnails, overviews and labels); JPEG 2000 38,732; JPEG 2000
  lossless 1,928. **Only 198 series (0.3%) store a pyramid level
  uncompressed**: 152 HTAN fluorescence (MONOCHROME2) and 46 RGB.
- **Headers of 1,570 level-0 instances** (every non-Leica series plus 300
  random Leica), read by HTTP range request:
  - focal planes 1 in all;
  - optical paths 1 in all;
  - TILED_FULL in all; no concatenations;
  - ICC profile on every RGB series;
  - photometric: YBR_ICT 520, YBR_FULL_422 501, RGB 444, MONOCHROME2 103,
    YBR_RCT 2;
  - 16-bit = the fluorescence series.
  **IDC has no Z-stacks** in this sample.
- **Compatibility: 14 brightfield series**, the smallest per (scanner, model,
  photometric, codec), 31–476 MB:
  - all open (6–25 ms), decode level 0 and the lowest level, decode their
    thumbnails, and pass `Validate` with no findings;
  - against wsidicom (black box), the level-0 512×512 center region is
    pixel-identical on 12, and within ±1 on ≤ 2.2% of pixels on two JPEG 2000
    series (color-conversion rounding);
  - most carry no label or overview (likely removed for de-identification).
- **Sweep: the smallest real series of each of 71 projects** (htan_hms
  53 GB and bonemarrowwsi 2.5 GB left out; 4.7 GB). On the released code
  (v0.72.0), 68 open with no `Validate` findings and every associated image
  decodes. Level-0 regions are pixel-identical to wsidicom on 62 and within
  ±1 on 6 (JPEG 2000 rounding). The 3 failures were all uncompressed levels.
  The fix (PR #36):
  - reads uncompressed levels (htan_vanderbilt now opens, pixel-identical);
  - refuses htan_ohsu's one-channel-per-instance layout instead of
    assembling 60 levels;
  - leaves out tcga_hnsc's stray instance, which images a different extent.
- **wsi-fixtures v11** adds IDC-TCGA-LUAD, -STAD, -HNSC and IDC-HTAN-OHSU
  (CC BY). No small public series has a real uncompressed level (the
  smallest is 466 MB).
- **Also in slide studies:** 27,191 segmentations (SEG) and 7,448 bulk
  annotations (ANN), plus a few OT/PR/SR objects. Not read by wsireader.

## What the code has today

- **SCN:** per-channel reads exist internally; the public API reaches
  channel 0 only.
- **BIF:** per-Z reads exist internally (synthetic fixture only); the public
  API reaches the nominal plane only.
- **OME-TIFF:** channel and Z counts only; the reader is 8-bit RGB, and
  multichannel or multi-Z files fail to open with unrelated errors (see the
  notes on LuCa-7color and retina_large).
- **DICOM:** refuses multi-optical-path and Z series.
- **MIRAX:** refuses fluorescence (#6 scope).
- **NDPI:** `Level.FocalPlane` set from tag 65424; multi-focal grouping
  unmeasured.
- **Decoder:** 8-bit RGB/RGBA only.
- **Caches** are keyed by tile position only; a plane would have to join the
  key.
- The v0.7 multi-dimensional API was dropped from the public surface in
  v0.41; `TileCoord` and `ErrDimensionUnavailable` remain exported, unused.

## Samples to find

| Want | Where to look | Notes |
|---|---|---|
| ~~Mirax2-Fluorescence-2~~ | done | |
| ~~Zeiss fluorescence + Z~~ | done: these are **ZVI**, not CZI (the CZI samples are brightfield) | Zeiss-2-Stacked.zvi (15 planes) and the two mosaic ZVIs (2.2 GB) not fetched |
| MIRAX component mapping | a 3DHISTECH-rendered view of a fluorescence slide (SlideViewer/CaseViewer export), or a slide with one channel known to be empty | settles which JPEG component is which channel |
| ~~DICOM fluorescence (incl. multiplex)~~ | done: IDC htan_* (see table) | larger HMS/Sardana series are 43–64 GB each |
| DICOM Z-stack | IDC, DICOM WG26 connectathon data | WG-26's connectathon site (2024–2026 pages, checked 2026-12-13) links requirements and results slides but no image downloads, and nothing mentions focal planes; the 2024 event required one focal plane. Its 2025 minutes list multiple Z-planes as planned for future events |
| OME-TIFF multichannel | done: LuCa-7color (5 ch, 8-bit), retina_large (2 ch × 64 Z, 8-bit), **XT375 (22 ch, 16-bit, pyramid)**, all CC BY 4.0 | OME's sample page (<https://ome-model.readthedocs.io/en/stable/ome-tiff/data.html>, 2026-12-13) lists no >8-bit multichannel file: the only stated bit depth is 8 (Tubhiswt). XT375 came from Zenodo instead (found 2026-12-14); the record's five other slides are 0.7–22 GB. MCMICRO's exemplars ship raw camera tiles only (CC BY-NC) |
| BIF Z-stack | Roche, scanner users | none public known |
| NDPI Z-stack | Hamamatsu users | none public known |

For each sample found, record here: license, channels and names, bit depth,
codec, storage layout, focal planes and spacing, and what an oracle returns
(tifffile, Bio-Formats, wsidicom, OpenSlide).

## Afterwards

Once the table is filled, decide:

- the API (planes on `Pyramid`, a plane selector on reads, grayscale and
  >8-bit pixel formats if needed, composite display);
- the order of work, by the samples we hold.

The earlier draft's API sketch (channel/focal-plane descriptors, `TileAt`,
`WithChannel`/`WithFocalPlane`, C API 1.4) is a starting point for that
decision, not a commitment.
