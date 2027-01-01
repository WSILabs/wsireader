# wsireader

**Formerly opentile-go** (`github.com/wsilabs/opentile-go`, renamed at v0.68.0; that repo is archived). Issue references written `opentile-go#N` point to the old tracker; plain `#N` means this repo. Historical records (`CHANGELOG.md` entries before v0.68.0, `docs/superpowers/`, `docs/migrations/`, `docs/deferred.md`) keep the old name verbatim.

Began as a Go port of [imi-bigpicture/opentile](https://github.com/imi-bigpicture/opentile) (Apache 2.0, Sectra AB); its functionality is now a **superset of opentile, additionally incorporating openslide-like decoded-region reading** — 14 WSI formats (SVS, NDPI, Philips-TIFF, OME-TIFF, BIF, Leica-SCN, generic-TIFF, COG-WSI, IFE, SZI, DICOM-WSI, bare-DZI, MIRAX, QPTIFF) with `ReadRegion`/scaled-strip (DZI), memory-budget, associated-image, and raw-tag APIs beyond upstream's raw-tile scope. Reads tiles from WSI (whole-slide imaging) files used in digital pathology. cgo is used only for codec decode (libjpeg-turbo core; optional OpenJPEG/JPEG2000, JPEG-XL, WebP, AVIF, HTJ2K, each `no<codec>`-disableable); raw-tile reads are pure Go except NDPI stripped/one-frame levels, Philips sparse tiles and OME-TIFF one-frame levels (lossless libjpeg-turbo crop/fill), and under `nocgo` every codec-dependent path returns an error wrapping `decoder.ErrCodecUnavailable` (opentile-go#104). Note: the DICOM reader uses `github.com/WSILabs/dicom` (a maintained pure-Go fork of `suyashkumar/dicom`, no new cgo) for cold-path attribute parsing.

## Current milestone — libwsireader C API + Python preview (shipped 2026-11-24, v0.64.0)

**opentile-go#120 steps 1–2 — one C API for all non-Go consumers.** New separate Go
module `capi/` (`github.com/wsilabs/wsireader/capi`, `replace ../`) builds
`libwsireader` (`c-shared`/`c-archive`) behind a hand-written MSVC-compatible
`capi/wsireader.h`; `header_test.go` keeps the header, exports, constants and
generated `libwsireader.def` in sync (`go test -run TestDefFile -update`).
Design: `docs/superpowers/specs/2026-11-23-capi-design.md`.

- **Shape:** `uint64` handle table, per-entry in-flight `WaitGroup` →
  `wr_close` blocks until calls drain; thread-local last-error in C (a cgo
  export runs on the caller's thread); size-query buffers (no `wr_free`);
  `struct_size`-versioned structs; frozen `int32` codes/enums.
- **Color:** per-call `WR_DECODE_SRGB` → lcms2 ICC→sRGB, lazily built per
  slide per profile (`cmsFLAGS_NOCACHE`; RGBA converts through the RGB transform since #53); `nolcms2` drops it. Since
  opentile-go#130 this lives in the core (`wsireader.WithSRGB`, `Slide.ToSRGB`,
  `internal/color`); capi only passes the flag through. No profile → pixels
  pass through (taken as sRGB); a profile that can't be applied (no lcms2,
  or lcms2 rejects it) **fails** the read (`ErrColorManagementUnavailable` /
  `ErrICCProfileUnusable`, C `WR_ERR_UNSUPPORTED`, `Slide.CheckSRGB` /
  `wr_srgb_check`) rather than returning non-sRGB pixels.
- **Python:** `python/` `wsireader` preview binding (Go `c-shared` shim +
  ctypes/numpy) and a 5-target `Wheels` workflow. **Never publishes unless
  asked:** PyPI only on a `py-v*` tag, TestPyPI only on dispatch with
  `publish` (default off). Go `v*` tags only run `release.yml`.
- **Windows CI blocking again** (v0.63.0 added it non-blocking): winlibs
  `bin` must precede Git Bash's `/mingw64/bin` (`0xc0000139` libstdc++
  shadowing), and `-Wa,-muse-unaligned-vector-move` (vcpkg overlay triplet in
  `.github/vcpkg-triplets/` + `CGO_CFLAGS`) works around GCC bug 54412 —
  aligned AVX stack stores faulting at `0xffffffffffffffff` in libjxl/openjph.
  Found by reproducing locally and disassembling the fault, not by guessing.
- **opentile-go#121 IFE ICC fix:** Iris encoders before upstream `c7e3070` stored the
  ICC length with a 16-bit write; the reader recovers the true size from the
  ICC header under a strict guard.
- **v0.64.1 (2026-11-24):** per-platform libwsireader release binaries
  (opentile-go#120 step 3; AVIF through dav1d, no AV1 encoder); the Python pytest suite
  in CI (opentile-go#127); `python/` moved onto libwsireader and `python/cshim` dropped
  (opentile-go#120 step 4) — wheels bundle the static release build. openscope-qt
  uses the release (opentile-go#120 closed).
- **v0.65.0 (2026-11-27):** capi logic moved into the core —
  `wsireader.WithSRGB` / `Slide.ToSRGB` / `Slide.CheckSRGB` (opentile-go#130; lcms2 now
  links through `decoder/all`, and a profile that can't be applied fails the
  read instead of returning non-sRGB pixels), `BackingAuto` as `OpenFile`'s
  default (opentile-go#132), `wsireader.CodecAvailable` (opentile-go#133). C API 1.1 adds
  `wr_srgb_check`.
- **v0.66.0 (2026-12-09):** first release under **PolyForm Noncommercial
  1.0.0** (v0.65.0 and earlier stay Apache 2.0; their GitHub releases were
  withdrawn, tags kept); legacy-BIF coarse-level seam fix (opentile-go#137) and stitched
  `ReadRegion` through the frame cache (opentile-go#140).
- **v0.67.0 (2026-12-10):** **C API 1.2** + the openscope-qt issues.
  Structs can now grow: the library accepts `struct_size` down to each
  struct's frozen API 1.0 size (`capi/internal.h`; a new field never sits in
  an older version's tail padding) (opentile-go#151). opentile-go#146: `ThumbnailSize`/`MacroSize`,
  size queries don't render, `WithScale` ignored on scaled reads, and
  `ReadRegion` scale > 1 → `ErrUnsupportedScale` on every format (#16 —
  support may come later). opentile-go#147: associated images never use the slide's
  ICC profile (own profile converts: DICOM, TIFF 34675; none → unconverted),
  `RenderMacro`/`wr_macro` convert only the tissue; `wr_associated_info`
  gains `color_source`/`icc_size`. opentile-go#148: DICOM series listing + open by
  series UID (`wr_dicom_list_series`, `wr_open_opts.dicom_series_uid`,
  `WithDICOMSeriesUID`), one shared scan so `dominant` is what opens. Also
  NDPI slide-center offset (opentile-go#142), DICOM out-of-grid tiles (opentile-go#154).
- **v0.68.0 (2026-12-10):** **renamed opentile-go → wsireader** (new repo
  `WSILabs/wsireader`, one snapshot commit, no Apache-era history). Module
  `github.com/wsilabs/wsireader`, `libwsireader`/`wsireader.h`, C prefix
  `wr_`/`WR_` (API stays 1.2, layouts unchanged), Python `wsireader`,
  env `WSIREADER_*`. Output byte-identical to v0.67.0. Open issues moved
  (#1–#16); `opentile-go#N` refers to the archived tracker. Migration guide:
  `docs/migrations/2026-12-10-opentile-go-to-wsireader.md`.
- **v0.69.0 (2026-12-11):** **DICOM reads only headers** (#21, for
  openscope-qt's folder gallery). An own header walk
  (`internal/dicom/header.go`) finds Pixel Data without reading values, and
  the attribute parse sees only the bytes before it; level files stay open
  and frames are read with `ReadAt` (no in-memory copy). Open ~1.5 s → ~10 ms
  and ~400 MB → 4 MB on the 352 MB CMU-2 instance; byte-identical output.
  Frame positions: Extended Offset Table → Basic → one-time item walk.
  **Never trust an offset table blindly**: wsitools wrote zero-filled BOTs
  (wsitools#49) and trusting one returned the wrong tiles — caught only by
  hashing every tile against the previous release. `Validate` reports
  tables that break PS3.5 §A.4 as `non-conformant-format` (Error), valid
  but unusable ones as the new `CheckUnverifiedIndex` Warning. Also #15:
  files sharing a SOP Instance UID are copies when the image matches
  (series, sizes, frames, samples per pixel — **not** Photometric
  Interpretation, which is per-encoding: JP2K `YBR_FULL` vs HTJ2K `RGB`;
  and the 0028,2110 lossy flag is history, not a ranking signal) → keep one;
  otherwise `ErrDICOMConflict` on open, reported by listing. No real
  TILED_SPARSE fixture runs anywhere (#23).
- **v0.70.0 (2026-12-11):** **DICOM concatenations + sparse fixes** (#28),
  found on openslide-testdata 3DHISTECH-2 (SlideMaster output, local-only
  2.4 GB): level 0 split across two instances now joins into one level (strict
  offset/size checks, refuse on mismatch); files found by DICM preamble, not
  `*.dcm`; and an **absent Dimension Organization Type means sparse**, not
  raster (PS3.3: it's Type 3; Plane Position is required unless TILED_FULL) —
  the old reader silently scrambled such levels. A sparse level without a
  position per frame now refuses to open rather than guess. Principle: read
  what the standard allows in full; work around writer errors only when the
  answer is unambiguous (and report them in `Validate`); refuse when
  ambiguous. Pixel gate without ground truth = cross-level registration
  (downsample L0 tiles vs L1). Also #27: frame positions read by an own
  parser (Leica-4 list/open 285 → 33 ms; rest is a 13 MB ICC per instance,
  left by choice); #23: wsi-fixtures v9 adds Leica-4, CI fails on a missing
  public fixture. #32/#33 (another session) change associated `Bytes()` on
  purpose — not byte-identical to v0.69.0.
- **v0.71.0 (2026-12-11):** **`ScaledStrips` cancellation + exact identity**
  (#14). The issue blamed "the first big NDPI decode"; reproducing wsitools'
  exact call showed a cancel was *never* seen (ctx checked only while waiting
  on a tile, and workers had them ready) and that 85% of the time was a
  pointless Lanczos resample at scale 1 — the +1 interpolation margin row
  defeated the same-size copy, so identity output also wasn't the source
  pixels (Lanczos ~10% of bytes, Bilinear/Box a row). Now: ctx checked on
  entry and before resampling, `resample.ImageIntoContext` (checks every 16
  rows), identity strips copied (exact, ~20× faster), `fillWhite` by doubling
  copy. Lesson again: profile the real call before trusting the issue's
  diagnosis.
- **v0.72.0 (2026-12-11):** **MIRAX/MRXS reader** (#6), the 13th format,
  clean-room from OpenSlide's format page + measurements, OpenSlide 4.0.1 as
  black-box oracle (openslide-python + openslide-bin in a venv; no WSL).
  Stored images are placed at their camera's measured position (+ offset in
  the camera photo); when a stored image spans k×k cameras (D > divisions:
  1/16 quick save, full-scan levels from D = 8) it splits into per-camera
  pieces, cut at rounded boundaries. Unscanned cameras skipped; draw order =
  image index. Level 0 bit-exact vs OpenSlide (48 regions); above it
  OpenSlide antialiases fractional positions, so the gates are registration
  (round-to-nearest: ≤0.51 px vs OpenSlide, ≤1 px adjacent levels; floor
  was biased +0.84). `Level.Tile` = stored images on the image grid
  (`ErrSparseTile` for empty cells); `OverlapStitched`; per-unit sizes via
  internal `unitSizer`. OpenFile hook falls through only on the bare
  sentinel (fluorescence refusal stays final). Found by measuring: 2.2
  positions are zlib, not raw DEFLATE; lazily opened data files raced
  (CMU-1-Saved-1_2 shows it without the lock). C API 1.3
  (`WR_FORMAT_MRXS`). wsi-fixtures v10 adds the two quick saves.
- **v0.73.0 (2026-12-12):** **IDC sweep + MRXS seams.** Ran wsireader over
  one series from each of 71 NCI Imaging Data Commons (IDC) projects: 68
  opened, pixel-identical or ±1 vs wsidicom; the 3 failures were uncompressed
  DICOM levels, now read (8-bit RGB / MONOCHROME2; >8-bit refused for
  decoding, raw tiles readable). Making them readable exposed two
  mis-assemblies, now refused or fixed: one channel per instance (HTAN
  fluorescence, 12 ch × 5 levels → 60 "levels") is refused, and a VOLUME
  instance imaging a different extent (ImagedVolumeWidth/Height) is left out
  with a Validate warning. wsi-fixtures v11 adds four IDC series (CC BY).
  MRXS: white seams at deep levels (openscope-qt CMU-2) — pieces of 2.66 px
  vs a 2.42 px camera step; independent rounding left 1-px gaps.
  closeSeams widens a piece ≤2 px to its scanned neighbor; TestNoSeams gates
  camera pairs (registration gates can't see a 1-px seam — gate the
  property, not a proxy). Confirmed fixed in openscope-qt. Fluorescence/Z is
  in discovery (docs/superpowers/plans/2026-12-11-fluorescence-zstack-plan.md):
  no examples, no implementation.
- **v0.74.0 (2026-12-12):** **tile byte locations** (#24) for range-read
  tile serving: `Level.TileLocation`/`TileLocations`, `Slide.Sources()`
  (relative to the opened path), `ErrTileNotStored` for tiles wsireader
  builds (NDPI, fills, bare DZI). Contract: bytes at [Offset, Offset+Length)
  of the source, spliced with `TilePrefix()`, equal `Tile` — gated by a
  round-trip test on every fixture (design rests on a byte-search over every
  local sample: SVS/generic-TIFF/legacy-BIF/Philips need the prefix). C API
  1.4 (`wr_tile_location_get`, `wr_tile_prefix`, `wr_source_count`/`_path`,
  `WR_ERR_NOT_STORED` -12), Python `tile_location`/`tile_prefix`/`sources`.
  Also: DICOM empty sparse cells return `ErrSparseTile`; empty cells read
  white in `ReadRegion`/`ScaledStrips` (only that sentinel — broken tiles
  still fail; the fast path skips the up-front fill, so the cell is filled
  itself); bare DZI reads a `scan-properties.xml` sidecar for metadata (#7).
- **v0.75.0 (2026-12-13):** **predictor fix, SCN label, MRXS mmap.** #50:
  tiled LZW/Deflate levels with Predictor = 2 returned differenced bytes
  (ImageScope LZW exports read as dark edge images); now reversed, Predictor
  = 3 refused, new `Level.Predictor` for raw-tile copiers. #8: Leica SCN
  gets a synthesized `label`, the **bottom** third of the brightfield
  collection photo (measured on all four samples; the issue assumed top),
  bit-identical to OpenSlide on Leica-1/2; the SCN `overview` now decodes at
  its reported size, not the padded 512×512 tile. #39: MRXS data files follow
  `WithBacking` (mmap by default). `(*os.File).ReadAt` on Windows takes a
  per-file lock, so parallel raw reads anti-scaled (CMU-1 67k → ~220k
  tiles/s at 1 goroutine, 47k → ~250–350k at 8); flat scaling past that is
  Go allocation, same as SVS. #10 parked: 65324/65325 came from reading
  NDP.view2's code; no file carries them.
- **v0.76.0 (2026-12-13):** **color speed + Aperio thumbnail color** (#53,
  openscope-qt's report). The cost wasn't the duplicate transform the issue
  suspected: profiling the release DLL showed RGBA skipped the codec-scaled
  fast path (64-px RGBA thumbnail ~300 ms per call, color on or off → ~10
  ms). Also one lcms2 transform per profile; RGBA packs through the RGB one,
  byte-identical to lcms2's RGBA transform on all 16.7 M colors. Aperio SVS
  thumbnails report `ColorSourceSlide` (new optional `SlideColorer`): no
  document says so, so the bar became "documented **or measured**" — 25
  Aperio files register with a pyramid render at zero offset, no color
  shift; Grundium thumbnails are recolored (G +30–39) and stay NONE, as does
  IFE (Iris copies associated images from its source).
- **v0.77.0 (2026-12-13):** **MRXS BMP/PNG/2.3 + NDPI AuthCode.** #40: BMP24
  tiles (plain 24-bit bottom-up bitmaps) decoded in pure Go — new
  `CompressionBMP`, **C API 1.5** (`WR_COMPRESSION_BMP` 12); PNG confirmed;
  version 2.3 = SlideMaster's overlap-free MRXS export, no camera layout,
  256-px images edge to edge (grid mode only when divisions, positions and
  overlap are all absent). All three bit-exact vs OpenSlide at level 0, the
  export on every level. 1/16 quick-save canvas left as documented blank
  margin (one sample; no rule fits all three). #9/#11: `ndpi.Metadata`
  AuthCode (65428, opaque, per level) + FileFormat (65420, always 1);
  `Validate` warns on a McuStarts level without AuthCode and on FileFormat
  ≠ 1 (new `CheckUnverifiedVersion`); measured on 20 files, 4 scanner models.
  Claims about Hamamatsu's viewer behavior recorded as unmeasured, not fact.
  Lesson again: the C smoke test pinned "PNG is the last compression" — a new
  enum value needs every "last value" bound updated (Go, C, header test).
- **v0.78.0 (2026-12-13):** **OME-TIFF correctness.** #60: Leica-1/-2's small
  levels are planar JPEG strips (one 1-component JPEG per row per plane);
  wsireader — like upstream opentile — read strip 0 only, serving one row
  over gray, and the parity snapshots pinned it. Surfaced only because
  libjpeg-turbo 3.x refused one crop ("Transform is not perfect": a 576×1
  SOF left unpadded on an MCU-aligned page). New `stripImage` assembles every
  strip — pixel-identical to tifffile on every such level — and re-encodes
  raw tiles (q95); deviation in deferred.md §1a, oracle skips them. #58: OME
  Images map to directories by `<TiffData IFD>`; multichannel/Z/T images
  refused clearly (channel planes = SizeC ÷ the directory's spp, since
  CMU-1-Small-Region lists three 1-sample Channels for RGB). #59: MRXS
  CMU-2/3 measured; the adjacent-level gate skips blank glass. Lessons: a
  snapshot made from upstream output can pin a shared bug — look at the
  pixels (identical hashes on every corner tile were the tell); and the Leica
  OME files were never on the Windows dev machine (it was set up from
  wsi-fixtures + openscope samples), so their tests skipped unnoticed and
  nothing ran this path.
- **v0.79.0 (2026-12-14):** **tile order in the file** (#66, for wsitools).
  New public `tileorder` package (moved from wsitools `internal/tiff/tileorder`;
  adds `ColumnMajor` and `InOrder`), `Level.TilesInFileOrder` (stored tiles
  sorted by source, offset) and `Level.TileOrder` (the strategy the stored
  tiles follow exactly, or nil; measured, cached per level). The issue
  assumed some formats have a fixed order; Leica-4 DICOM (bottom row first)
  disproved it, so it is always measured. Measured: Aperio L0 and MRXS quick
  saves column-major, Aperio L≥1 row-major; Philips, legacy BIF (bottom-up,
  shuffled), DP 200 BIF (serpentine vertical swaths, not a fixed order) and
  Iris follow none. Per format in `docs/formats/` "Tile order in the file".
  The declared-order marker (tag 65088) waits on wsitools (later dropped: wsitools reads the order rather than trust a tag).
- **v0.80.0 (2026-12-15):** **COG-WSI v0.2: any `BLOCK_ORDER`** (wsitools#86).
  The spec now lets a level's tiles be stored row-major, column-major,
  Hilbert or Morton, with `BLOCK_ORDER` naming the order. The reader
  accepts any value (the key must still be present) and finds tiles through
  `TileOffsets`; `Level.TileOrder` still measures the real order. Vendored
  spec updated to v0.2 (new §4.3 defines each order). wsitools had been
  writing Hilbert/Morton COG-WSI files that claimed `ROW_MAJOR`.
- **v0.81.0 (2026-12-15):** **Slide → Pyramid → Plane → Level** (#42 step 0)
  + **NDPI frames decoded once.** The planes API break with output
  byte-identical (every read hashed on 147 samples vs v0.80.0): a Pyramid
  (DICOM sense) holds Planes, one per (channel, focal plane);
  `Slide.Default()` is the brightfield shortcut; `decoder.PixelFormat` is
  samples × bits (zero = the plane's native format); **C API 2.0** (`wr_plane`/
  `wr_level` handles owned by the slide, `wr_pixels`); Python `Pyramid`/`Plane`,
  output sizes keyword-only `out_w=`/`out_h=` (never a `(w, h)` tuple next to
  numpy's `(H, W)`). Every reader still reports one plane; fluorescence is
  step 1. Migration: `docs/migrations/2026-12-14-planes-step0.md`. NDPI raw
  tiles: a frame (strips up to 4096 px wide) held 4–16 tiles and
  `tjTransform` decoded it once per tile; `jpegturbo.Frame` decodes its DCT
  coefficients once (libjpeg API) and crops each tile byte-identically to
  `tjTransform`, in a per-slide cache of 1/16 of `WithMemoryBudget`. Row walk
  56 → 280 tiles/s; random access with no locality ~4% slower. Lessons: the
  libjpeg API differs by build — vcpkg ships `JPEG_LIB_VERSION` 62, Ubuntu
  and Homebrew 80, and `transupp.c`'s branches differ (the 6.2-only mirror
  corrupted the heap on CI; MSYS2's libjpeg-turbo is a local 8-API stand-in).
  A byte-identity gate must build both sides in one environment (the
  2026-12-14 tools linked MSYS2's lcms2 2.20 DLL, today's vcpkg's 2.19: 15
  sRGB hashes moved on both sides). Never `t.Skip` inside a load another
  goroutine waits on.
- **v0.82.0 (2026-12-16):** **Fluorescence OME-TIFF channels, 8- and
  16-bit** (#42 steps 1–2). An OME Image stored as one 1-sample directory
  per channel opens as one pyramid with a plane per channel: LuCa-7color
  (5 × 8-bit) and XT375 (22 × 16-bit). Z, T, JPEG/JPEG 2000 channels,
  big-endian 16-bit, 16-bit Predictor 2 and 16-bit stripped levels stay
  refused until a sample needs them. Native formats `Gray8`/`Gray16`: reads
  default to `Plane.Format()`, conversions are lossless only
  (`decoder.CanConvert`; 16 → 8 bits refused, the composite is the path to
  display pixels). `resample` takes gray and 16-bit (wide, rounded half up,
  clamped; 8-bit output unchanged). Composites: `Pyramid.RenderComposite`,
  `DisplayDefaults` (0.1/99.9 percentile windows of the coarsest level;
  16-bit Min/Max = its data range), add/max; composite thumbnails add up to
  7 channels and take the max beyond (`ThumbnailCombine`; 22 channels added
  were 98% white). Stripped LZW/Deflate/raw OME levels are assembled once,
  raw tiles re-encoded as LZW. **C API 2.1** (`wr_display_defaults`,
  `wr_render_composite`, 16-bit `wr_pixels`); Python `(H, W)` `uint8`/
  `<u2` arrays. Fixes: #69 (RGBA destination on JPEG levels), RGBA reads of
  raw codecs, padded-stride `Into` reads. Gates: every plane and level
  bit-exact vs tifffile (all 968 XT375 tiles), composites vs a NumPy
  reference, brightfield byte-identical (149 samples). wsi-fixtures v12/v13
  add the LuCa and XT375 crops. Found, not fixed (they change 8-bit
  output): #77 bilinear edges/wrap, #79 Box drops a column. Lessons: a hash
  gate fed by Python on Windows needs `\r` stripped (CRLF stdout showed
  1,936 false diffs); packing wsi-fixtures on Windows, the local
  `fixtures/` lacks most binaries and autocrlf makes sidecars CRLF (take
  them from `git cat-file`).
- **v0.83.0 (2026-12-16):** **Fluorescence Leica SCN and DICOM channels**
  (#42 steps 3–4) **+ resampling edge fixes** (#77, #79). SCN: a
  fluorescence main scan (one 1-sample JPEG directory per level and
  channel) opens as one Gray8 plane per channel, with names, colors and
  filter settings from `<channelSettings>`; the JPEG codec decodes a
  1-component JPEG to Gray8. DICOM: a series whose optical paths are all
  epifluorescence (DCM 111743), one instance per (level, path) as in every
  IDC fluorescence collection, opens as one Gray8/Gray16 plane per path,
  numerically ordered by Optical Path Identifier, even with one path (fixes
  #41); the JPEG 2000 codec decodes 1-component codestreams to Gray8/Gray16.
  Layouts without a sample (several regions or paths per instance, Z,
  signed or partly stored samples, HTJ2K channels) are refused, naming what
  is missing; `OpenFile` now reports DICOM refusals instead of "unknown
  format". Gates: Leica-Fluorescence-1 every tile vs tifffile (432);
  OHSU/WUSTL/HMS/Sardana every channel and level vs wsidicom + pydicom;
  composites vs NumPy; brightfield byte-identical. wsi-fixtures v14 adds
  IDC-HTAN-WUSTL and a Sardana level. Fixes found on the way:
  `DecodedTileInto` into padded rows on every compressed codec (and NDPI's
  fallback); the JPEG decoder checks a caller's `Dst`. Resampling: bilinear
  upscaling clamps its coordinates (the edge "darkening" and wrap were both
  extrapolation with weight −0.25), Box edges are exact integers (the last
  pixel was dropped at some ratios); the hash gate showed no default read
  affected. Lessons: an independent review after each step found real bugs
  every time (an `OpenFile` fall-through that swallowed DICOM messages, a
  single-path regression, NDPI's padded fallback); `go test -race ./...`
  can exhaust this machine's memory, so use `-p 2`.
- **v0.84.0 (2026-12-16):** **OME-TIFF focal planes (Z)** (#42 step 5).
  An OME Image stored as one 1-sample directory per (channel, focal plane)
  opens as one pyramid with a plane per pair, mapped from `<TiffData>` in
  `DimensionOrder`: retina_large (2 ch × 64 planes, plus Imaris' 2 × 32
  second level as a second pyramid). Nominal plane = the middle one,
  `(Z − 1) / 2`; offsets `(z − nominal) × PhysicalSizeZ`. Palette
  directories read as Gray8 indices only when the ColorMap is an intensity
  ramp in the components it lights (measured first: red/green index × 256);
  any other palette is refused. Channel/Z pyramids stored only in strips get
  virtual tiles of `WithTileSize`, else 512 × 512, per pyramid (brightfield
  strip-only OME stays refused). Assembled strip levels now share a
  byte-bounded LRU of 1/4 of `WithMemoryBudget` (focusing through retina
  would have held 538 MB). Refused until a sample needs them: Z without a
  finite positive µm-convertible `PhysicalSizeZ`, RGB focal planes, C × Z
  without `DimensionOrder`, 16-bit palettes, T. Gates: every tile and level
  of all 192 planes vs tifffile, composites vs NumPy, hash gate changed only
  the two retina files. wsi-fixtures v15 adds a reproducible crop. Review
  found a crash at open — an Image claiming a huge `SizeC`/`SizeZ` made a
  plane table of that size (`makeslice` panic, since step 1 for C); planes
  are now bounded by the directory count before allocating. #42 has no
  remaining step with a sample: MIRAX (channel mapping unresolved) and
  BIF/NDPI/DICOM Z (no samples) stay blocked.
- **v0.85.0 (2026-12-17):** **DICOM focal planes (Z) + EDF pyramids**
  (#85, #42 step 6). The wsitools session found a sample: a 3DHISTECH
  Pannoramic MIDI scan from the DICOM WG-26 2025 Connectathon, every level
  stored twice in one series, as a 5-plane TILED_FULL Z-stack 1 µm apart
  and as its extended-depth-of-field image. They open as two pyramids, EDF
  first (`Default()`, the thumbnail); the series splits only where EDF and
  other levels share a size. New `Pyramid.ExtendedDepthOfField`, **C API
  2.2** (`wr_pyramid_info.extended_depth_of_field`, appended at the 2.0
  size, so no tail padding). Frame order measured and matched to PS3.3
  C.7.6.17.3: along the row, down the columns, then through Z from the
  glass toward the coverslip; plane z = frames [z·n, (z+1)·n) across
  concatenation parts. Nominal = `(Z − 1) / 2` (the sharpest on the
  sample); offsets `(z − nominal) × SpacingBetweenSlices`. Refused until a
  sample needs them: TILED_SPARSE Z, differing plane counts, frames ≠
  planes × tiles, missing/differing spacing, several optical paths,
  fluorescence Z. Series selection counts EDF and Z levels apart (the
  folder's partial copy no longer wins a tie). Review found a TILED_FULL
  concatenation missing its **last** part opened with blank tiles
  (3DHISTECH writes no In-concatenation Total Number): now refused by frame
  count. Gates: all 25,494 tiles of each complete series vs pydicom frames
  (item offsets), hash gate changed only the Z-stack sample.
  wsi-fixtures v16 adds a reproducible crop (8192 × 4096, every plane and
  level, both images, 294 tiles) that keeps the two-part concatenation
  split inside a plane and 3DHISTECH's canned blank tile — a progressive
  4:2:0 JPEG under the baseline transfer syntax. Found, not fixed: the
  swapped thumbnail reports its Total Pixel Matrix size (2024 × 896 for an
  896 × 2024 frame); DICOM `Level.MPP` is 0 everywhere.
- **v0.86.0 (2026-12-17):** **DICOM associated-image fixes + a damaged-JPEG
  check** (#87–#89, follow-ups to #85, all measured on the 3DHISTECH
  folder). #87: a single-frame label/overview/thumbnail whose Total Pixel
  Matrix doesn't fit its frame takes the frame's size (3DHISTECH's
  thumbnail: 2024 × 896 for 896 × 2024; a C caller keeping a size query's
  stride got `WR_ERR_BUFFER`); a padded single tile (legal) keeps the TPM;
  `Validate` reports the misfit as `non-conformant-format`. #88: one
  complete copy's overview JPEG starts over from its own first byte at 1 MiB
  — the repeat lines up with the JPEG's start, not the file's, so a writer
  bug, not a download. New `internal/jpeg.CheckStructure` (marker walk, no
  decode) runs on every JPEG associated image in every format; new
  `CheckCorruptData` (Error). It walked 92 images in 45 slides / 12 formats
  and flagged only that overview. #89: of series tied on levels, the first
  whose associated JPEGs pass the walk opens (read only on a tie), so the
  folder opens the intact copy. The independent review found four ways the
  new checks would call a conformant file broken — a padded tile, a single
  frame across several fragments (now joined, PS3.5 §A.4), unknown
  transfer syntaxes reported as JPEG (associated images now
  `CompressionUnknown`), reader limitations reported as damage (skipped) —
  all fixed before merge. wsi-fixtures#15 asks for a cleaner DICOM Z-stack.
  Lesson: a new validity check needs a false-positive gate over every
  format, and a review aimed at "which conformant file would this call
  broken?"; DICOM `Level.MPP` = 0 is the slide-level-MPP convention
  (opentile-go#55), not a bug.
- **v0.87.0 (2026-12-18):** **advisory display rotation** (#37, for
  openscope-qt) **+ the C API's fixture tests in CI** (#93).
  `Metadata.SlideRotation` / `LabelRotation` are `Rotation{Degrees,
  Source}` (`RotationSourceNone`/`File`/`Convention`), never applied:
  pixels, sizes, coordinates and associated images stay as stored, and a
  viewer decides. Slide rotation = the turn to landscape with the label on
  the left (Aperio's layout); label rotation = the turn that makes its text
  upright. MIRAX only: slide = `VIMSLIDE_SLIDE_ROTATION` when present
  (integer, normalized to 0/90/180/270; 360 is 0, so Mirax2.2-4 stays
  portrait), else 90 by convention; label 180 by convention (4 of 5 sample
  labels upside down, Mirax2.2-4's upright, so openscope-qt's
  text-orientation detector knows better). Other formats 0 / None.
  **C API 2.3** (`wr_slide_info` gains four `int32` at offset 48, size 64;
  `WR_ROTATION_SOURCE_*`; JSON `slide_rotation`/`label_rotation`), Python
  `Rotation`. Gate: only the 9 MIRAX samples changed. #93: the libwsireader
  workflow ran the capi Go tests before fetching any slide and without
  `WSIREADER_TESTDIR`, so every fixture-backed C API test had skipped in CI
  since v0.82.0 (the v0.85.0 notes said otherwise); it now fetches them
  from wsi-fixtures v16. Lesson: a test that skips on a missing fixture is
  invisible in CI — check that it ran (capi 0.06 s → ~1 s was the tell).
- **v0.88.0 (2026-12-18):** **how an EDF image was made** (#96, for
  wsitools) **+ NDPI focal planes refused** (#94). `Pyramid.EDFFocalPlanes`
  / `EDFFocalPlaneSpacingMicrons`: the planes the scanner combined into an
  EDF pyramid and their spacing, which a DICOM writer needs for EDF = YES
  (PS3.3 C.8.12.4). DICOM reads Number of / Distance Between Focal Planes
  (0048,0013/0014) from every instance of the pyramid's levels; 0 unless
  all agree on a usable value (3DHISTECH: 5 planes, 1 µm). Not the stored
  planes (`FocalPlanes`), nor Total Pixel Matrix Focal Planes / Spacing
  Between Slices. **C API 2.4** (`wr_pyramid_info` gains `int32` at 32 and
  `double` at 40, size 48; JSON + Python fields). #94: the NDPI reader
  appends every `mag > 0` page as a level, so a Z-stack would open with
  bogus extra levels; now two or more level pages of one size are refused
  (`ErrUnsupportedFormat`, naming size and each ZOffsetFromSlideCenter),
  offsets equal or not — at least wherever tifffile's page-hash grouping
  makes a Z axis. Measured first: 22 NDPI files (4 models) all store one
  level page per size at offset 0 and open unchanged. #12 (real NDPI Z)
  still waits on a sample.
- **v0.89.0 (2026-12-19):** **`Validate` checks how a DICOM EDF image was
  made** (follow-up to #96). An instance whose Extended Depth of Field
  (0048,0012) is YES without Number of or Distance Between Focal Planes
  (0048,0013/0014), which PS3.3 C.8.12.4 then requires (Type 1C), is a
  `missing-metadata` Warning at its pyramid and level (−1/−1 for a label,
  overview or thumbnail), naming the file and what it lacks; concatenation
  parts are checked one by one. A Warning, not an Error: reading is
  unchanged, and the matching `EDFFocalPlanes` /
  `EDFFocalPlaneSpacingMicrons` is 0. Presence only: the standard gives no
  range. Every local EDF instance records both (ValidateFile identical
  before and after on 16 series). wsitools writes EDF = YES only with both,
  so for `wsitools validate` it is a regression guard.
- **v0.90.0 (2026-12-19):** **Akoya (PerkinElmer) QPTIFF reader** (#13),
  the 14th format: Vectra whole-slide scans, brightfield (one RGB8 plane)
  and multiplex fluorescence (one Gray8 plane per band, with name, color
  and `qptiff.exposure_time`). Clean-room from PerkinElmer's format note
  and the OME samples, tifffile as oracle. Detected by `Software`
  `PerkinElmer-QPI`. Layout measured on every sample: N full-resolution
  bands, the thumbnail, reduced levels in groups of N (exactly halved),
  then overview/label; each directory's XML `ImageType` must follow that
  order or the file is refused (no guessing roles from sizes). The
  coarsest level is stored in 16-row strips, assembled through
  `internal/striplevel` (moved out of OME-TIFF, #101), raw tiles
  re-encoded, `ErrTileNotStored`. JPEG tiles are RGB-encoded (component
  IDs R, G, B, no APP14). MPP from `XResolution` in px/cm; Magnification =
  ScanProfile's scan resolution (20), the objective in properties. inForm
  component exports (unmixed float32) are analysis output and refused.
  **C API 2.5** (`WR_FORMAT_QPTIFF` 14). Found on the way (#102): a
  BigTIFF RATIONAL stored inline in its 8-byte cell was read as an offset,
  so Grundium BigTIFF generic-TIFF MPP was 0 (now 0.2506 µm) and
  `RenderMacro` failed; mistyped resolution tags now read as missing.
  Gates: 31,013 tile/associated hashes vs tifffile on the 3 scans, LuCa's
  22,460 tiles identical to Bio-Formats' OME-TIFF conversion, hash gate
  unchanged on the other 147 samples beyond the Grundium MPP.
  wsi-fixtures v17 adds two crops. Lesson: Go 1.25 (CI) and 1.26 (local)
  `image/jpeg` encode the same pixels differently, so snapshots hash
  re-encoded tiles over decoded pixels (`decoded:`); never pin bytes from
  Go's encoder.
- **v0.90.1 (2026-12-20):** **sizes read from a file are bounded by the
  file** (#105, #106, #107, #110), found while building QPTIFF. A crafted
  file could make a reader allocate far more than the file holds, or
  panic:
  - strips were inflated to the end of their stream, and the declared
    raster allocated first (a 50 KB strip for a 1×1 label: 158 MiB);
  - every TIFF reader allocated tile, strip and tag-value counts as stated
    (1.4 KB SVS: 256 MiB per read; 26-byte TIFF: a 64 MiB ImageDescription;
    BigTIFF counts overflowed and panicked);
  - SZI trusted deflated metadata and declared entry sizes;
  - repeated references multiplied every bounded read: SubIFDs, and
    overlapping strips, tags or IFE images naming the same bytes.

  Now reads are checked against the file at read time: a truncated file
  still opens and only its damaged tiles fail. Strips decode only their
  rows. One image's strips, a file's IFD tables and a page's tag values
  may not total more than the file. Deflate's ~1032:1 limit bounds what
  compressed data may declare. Every limit was measured on the samples
  first: 867 strip and tile tables, none over its file; IFDs ≤ 0.73% of
  their file; tag values ≤ 0.86%. Gates hashed every tile, associated
  image and TIFF tag before and after: unchanged. Lessons:
  - Independent reviews found real gaps in every round: panics, NDPI
    frames, 32-bit, zero-length ranges.
  - Bounding each read still needs a total bound wherever references can
    repeat.
  - Benchmark large valid images too: the first #105 fix grew rasters by
    append, +10–20% time.

  Next: a fuzz harness to find this class mechanically.
- **v0.91.0 (2026-12-20):** **a fuzz harness and what it found, plus the
  format list for wsitools** (#114, #116, #118, #109, #104).
  - **Fuzz harness (#114):** `tests/fuzz`'s `FuzzOpen` opens fuzzed bytes
    and makes every read a caller would. An input fails on a panic, or on
    allocating more than 8 MiB + 1,100 B per input byte + 32 B per decoded
    pixel. Seeds are synthetic files of each byte-read format
    (`make fuzz-seeds`). `make fuzz` caps each Windows worker at 2 GiB with
    a job object. Runs compete with the wsitools session for memory: check
    free commit first and use 2 workers.
  - **Found in about 80 minutes of fuzzing, both BIF:**
    - a `level=-1` panic at open (#116); levels must now be numbered 0 to
      N−1, each once;
    - blank tiles synthesized at any declared tile size, through a global
      cache (#118). Now encoded from a uniform image (byte-identical, no
      raster), at most 4096² pixels, cached per slide. No local BIF has an
      empty tile.
  - **`wsireader.Formats()` (#109, for wsitools' capabilities report):**
    `FormatInfo{Format, PathOnly, Fallback}` in `OpenFile`'s order, built
    from the registrations; formats register under their public `Format`.
    The byte formats' order is Go's package init order, not `formats/all`'s
    import order. `ErrUnknownFormat` is exported and also matches
    `ErrUnsupportedFormat`, so the C API now returns `WR_ERR_FORMAT` for a
    file that isn't a slide (it returned `WR_ERR`).
  - **Focal-plane direction (#104), docs only:** a positive `OffsetMicrons`
    is farther from the glass. DICOM states it; for OME-TIFF it is assumed,
    matching Bio-Formats' DICOM ↔ OME mapping. Bio-Formats was read under
    a new clean-room carve-out: an isolated agent reads its source and
    reports behavior in prose only.
  - **Lessons:**
    - The allocation test caught the "raster-free" encoder boxing its color
      per pixel (5.6 MB); hold it as a `color.Color`.
    - An `int64(w)*int64(h)` limit check overflows on crafted sizes; use
      `w > max/h`.
- **v0.92.0 (2026-12-20):** **OME-TIFF brightfield Z-stacks** (#122, for
  wsitools' `convert --to ome-tiff --z all`).
  - **RGB focal planes:** an RGB Image with `SizeZ` > 1, one 3-sample
    directory per focal plane (SubIFD levels), opens as one pyramid with
    an RGB plane per focal plane. Every level of every plane must be 3
    unsigned 8-bit samples.
  - **The sample is a third-party conversion.** Bio-Formats 9.0.0's
    `bfconvert -noflat -precompressed -tilex 1024` of the DICOM Z-stack
    crop, run from bftools as a black-box tool. wsi-fixtures v18 has it.
    Measured on it:
    - Bio-Formats keeps DICOM's Z order, from the glass (#104, now
      measured).
    - It writes no `PhysicalSizeZ`. The fixture has it added with
      `tiffcomment`. Z without it stays refused (decided 2026-12-20; #125
      proposes a "spacing unknown" signal).
    - Copied tiles carry 8 bytes after the EOI: the next DICOM item header.
    - Both images are named `VOLUME`, and their original-metadata keys
      collide.
    - Its thumbnail follows the misstated Total Pixel Matrix (#87).
  - **Two fixes the sample needed:**
    - OME associated images in tiles (Bio-Formats' `-tilex` layout) failed
      the whole open; JPEG tiles are now assembled, each decoded into a
      tile-sized buffer.
    - `Level.MPP` ignored `PhysicalSizeX/YUnit` (Bio-Formats writes mm:
      1000× too small).
  - **Gates:**
    - every raw tile and decoded level of both pyramids, and each
      associated image, equal tifffile;
    - OME plane z = DICOM plane z where the tiles were copied;
    - hash gate over every local OME-TIFF: only the new sample changed.
  - **Lessons:**
    - The independent review again found a crafted-size panic (a tiled
      label's raster overflowing int) and a stale test.
    - Converting a sample we hold with another tool is a quick way to get a
      third-party file. Check what the tool leaves out (here
      `PhysicalSizeZ`) before trusting it as the reference.
    - Commit before mutation tests: `git checkout` of a mutated file
      discards uncommitted work too.
- **v0.93.0 (2026-12-21):** **fuzzing the path formats, and what it found**
  (#126–#133).
  - **Fuzz targets:** `FuzzOpenDICOM`, `FuzzOpenMRXS` and `FuzzOpenDZI`
    take three fuzzed byte strings, write them as the format's files into
    a new folder and open it with `OpenFile`. Seeds live in
    `tests/fuzz/testdata/seeds/<format>/<seed>/`. `make fuzz` takes
    `FUZZTARGET`.
  - **The `TileInto` contract (#132):** a buffer one byte short gets
    `io.ErrShortBuffer`; a stored tile (one `TileLocation` reports) fits
    `TileMaxSize`; a tile wsireader builds, or a bare DZI tile file, may
    outgrow that estimate. Before choosing it, every tile of the 878
    levels of the local samples was read: all fit.
  - **Found and fixed:**
    - #127, security: a bare DZI `Format` could name any file
      (`Level.Tile` read it). MRXS names now pass `filepath.IsLocal`:
      on Windows, `<folder>\NUL` opens the device (measured).
    - #129: Philips sparse tiles. `TileInto` served different bytes from
      `Tile` on all 16,840 of Philips-4's, and `TileMaxSize` didn't count
      the blank tile.
    - #130: DICOM `TileInto` didn't return `io.ErrShortBuffer`.
    - #131: a DICOM `Columns` 0 divided by zero; `buildNavigation` now
      refuses a nonpositive level size or tile size for every format.
    - #133: `WSILabs/dicom` allocates each value at its declared length
      before reading it, and the header walk skipped defined-length
      sequences whole (a 6 KB file allocated 32 MB). The walk now checks
      every nested length. The fork is unchanged: it's a tracking fork
      for wsitools' writer.
    - #126/#128: error messages that named the path or the reader twice.
  - **Lessons:**
    - Hash gates hash `Tile`, so a `TileInto` that disagreed with `Tile`
      on real data went unseen. Check that equivalent APIs agree.
    - A parser library can allocate before it reads. Check every length
      it will see, nested ones included, not just the top level.
    - A new fuzz target starts slowly (1–9 inputs/s) while Go minimizes
      each new coverage input; the DICOM finds came in 2–4 minutes anyway.
- **v0.94.0 (2026-12-21):** **focal-plane spacing unknown** (#125) **+ SZI
  `TileMaxSize`** (#134).
  - **#125:** an OME-TIFF Z-stack without a `PhysicalSizeZ` attribute
    (Bio-Formats' DICOM conversions) opens instead of being refused, with
    `Pyramid.FocalPlaneSpacingUnknown` set (zero value = known) and every
    `OffsetMicrons` 0. A given but unusable value is still refused: the
    attribute is parsed through a pointer, so absent and `""`/`"0"`
    differ. **C API 2.6** (`wr_pyramid_info.focal_plane_spacing_unknown`,
    `int32` at offset 48; 2.6 has 4 bytes of tail padding, so the next
    field starts at 56), JSON bool, Python attribute. Reverses the
    2026-12-20 "keep refusing" decision. A consumer that needs distances
    must check the flag: wsitools' DICOM writer (Spacing Between Slices),
    and C callers built against 2.5 or older don't see it.
  - **#134:** SZI `TileMaxSize` is the level's largest tile entry, found
    on first use; the tileSize² × 4 estimate was exceeded by overlap plus
    noisy RGBA PNG.
  - **Lesson:** the independent review of a new API field found no bugs but
    four stale docs (version examples, a refusal the change removed);
    a new state needs every doc that described the old one updated.
- **v0.95.0 (2026-12-24):** **scanned regions, stitched multi-region SCN,
  empty TIFF tiles, and what fuzzing found** (#136–#154).
  - **Multi-region Leica SCN (#152):** each region's offset was snapped to
    the level's tile grid at every level, so coarse levels collided
    (Leica-2 L4/L5: all four regions at (0, 0)). The levels are now
    `OverlapStitched`, like BIF and MRXS: region reads draw each region at
    its `<view>` offset rounded per level, `Grid` stacks the regions' own
    grids (one band of rows per region), gap cells are `ErrSparseTile`.
    Gate: OpenSlide 4.0.1 registration ≤1 px (2 px for two regions at L4).
  - **`Pyramid.Regions` (#145):** the scanned areas in level-0 pixels,
    at least one per pyramid (the Slide defaults to level 0): SCN main
    scans, BIF scanned AOIs (per-AOI box of placed tiles). Other levels:
    scale each axis by Size over level 0's (`Downsample` is 3 px off on
    Leica-2). **C API 2.7** (`region_count` at 56 after `reserved0`, which
    names 2.6's tail padding; `wr_region_info_get`), JSON, Python
    `Region`. `len(Regions) > 1` replaces wsitools' `TileLocation`
    inference. OpenSlide's BIF `openslide.region[i]` rectangles aren't
    where OpenSlide draws the AOIs; ours match its drawing.
  - **Empty TIFF tiles (#138, #148):** offset and count 0 are
    `ErrSparseTile` (GDAL's `SPARSE_OK`, wsitools' `sparsify`), SVS edge
    tiles included; new `CheckEmptyLevel` Warning.
  - **Fuzz finds:** `TilesInFileOrder` walks stored cells only; tile and
    associated-image codestream headers bounded by the declared size;
    pixel-copy bounds; SCN directory numbers and blank-tile size;
    `TileReader`/`TileLocation` checked as `Tile` is (the harness now
    checks the raw reads agree); SZI CRC and location; MRXS layer counts;
    DICOM meta group length and transfer syntax; fuzz workers' crash logs.
  - **Lessons:**
    - Check a table's "true" values the same way as the measured ones: #152
      first gave snapped level-0 offsets over the downsample.
    - The review found an SCN region 1 px past level 0 (offset and level
      size rounded separately); regions are clipped to the level.
    - An oracle's metadata can disagree with its own rendering (OpenSlide's
      BIF regions); compare against what it draws.
    - `go test -race -p 2 ./...` was still killed for memory; rerun the
      packages that didn't run one at a time.
- **v0.96.0 (2026-12-26):** **DICOM JPEG XL, libjxl memory bounds,
  reversible JPEG XL archives** (#155–#159, for wsitools#176).
  - **DICOM JPEG XL (#155):**
    - `.110`, `.111` and `.112` frames were read as JPEG and failed to
      decode. They are now `CompressionJPEGXL`.
    - Syntaxes with no decoder, JPEG-LS included, are now
      `CompressionUnknown`.
    - JPEG XL headers are bounded by the tile size before decoding.
    - The samples come from WSILabs/wsitools#185 and live in
      `formats/dicom/testdata/jxl`.
  - **libjxl memory budget (#158):**
    - libjxl gets a memory manager with a budget of 32 MiB, plus 16 B per
      pixel and channel, plus 16 B per input byte. Going past it gives the
      new `decoder.ErrMemoryLimit`.
    - What libjxl allocates outside the manager is #161: splines, MA trees,
      JPEG coefficients and `jbrd` APP data. Under a memory cap, a failed
      allocation there ends the process with an escaped `std::bad_alloc`.
  - **Reversible JPEG XL archives (#156):**
    - `ReferencedJPEGTables` keeps only the tables a tile uses. libjxl can't
      keep reconstruction data for Philips or ImageScope tiles spliced with
      all their tables.
    - `UnspliceJPEGTile` takes the tables back out.
    - `jpegxl.ReconstructJPEG(src, w, h)` takes the expected size, known
      apart from the file, so a header can't make libjxl allocate more. It
      also checks the `jbrd` marker sizes in Go.
    - `AddJPEGDigest` adds a 65-byte `uuid` box with the JPEG's length and
      SHA-256. It isn't keyed.
    - `HasJPEGReconstruction` follows libjxl's box rules.
    - **C API 2.8** and Python have the same calls.
  - **libjxl 0.13 and LF smoothing (#167):**
    - libjxl 0.11 and 0.12 apply adaptive LF smoothing to the DC
      coefficients while rebuilding a JPEG. libjxl 0.13's defaults leave
      smoothing on for 4:4:4 JPEGs, so older versions rebuild those files
      to a wrong JPEG with no error: 72 of 72 local 4:4:4 tiles. They
      refuse a subsampled file with smoothing on.
    - Writers turn smoothing off (`JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS` =
      0). The digest catches any other cause. #166 proposes a check in the
      reader.
    - The release libraries and wheels now link libjxl 0.13.0 from vcpkg.
      The baseline is vcpkg's libjxl commit, and overrides pin every other
      library at its earlier version.
  - **Strip races (#157, #159):**
    - `Slide.Close` closes live strip iterators and runs once.
    - `StripIterator.Close` can no longer hang on a full cache.
    - The decoder pool and the tile cache no longer race.
  - **Lessons:**
    - The first "version rule" was wrong: "exact only if the decoding
      libjxl is at least as new as the encoder". It was inferred from the
      symptom. The cause was one frame-header flag, found in libjxl's
      changelog and pull requests and confirmed by encoding with the flag
      both ways. Find the cause before writing the rule.
    - DICOM pads odd-length frames with a zero byte. A refusal of
      "damaged" trailing bytes broke 6 of 13 real frames until a
      false-positive gate ran over them.
    - A fixture's encoder settings are part of its provenance: two #185
      tiles made with cjxl 0.13's defaults had to be rebuilt.
- **v0.96.1 (2026-12-26):** **SVS pages tagged YCbCr, libjxl 0.11
  minimum** (#164).
  - **#164:**
    - **The bug:** the SVS reader spliced Adobe's RGB APP14 marker into
      every JPEG tile and associated image that has JPEGTables. A page
      tagged YCbCr whose tiles have no JFIF marker decoded with wrong
      colors.
    - **The fix:** a page tagged YCbCr now gets the tables only. Every
      other value keeps the marker, as in opentile's bytes.
    - **Measured:** on 52 local SVS files with 164 JPEG levels, bytes
      changed on exactly the 52 YCbCr levels with tables, and pixels
      nowhere. Those levels are in converted files whose tiles carry a JFIF
      marker.
    - **Test file:** `formats/svs/testdata/ycbcr.svs`, made with libtiff's
      tools because no local sample has the failing layout.
    - **For wsitools:** Philips tiles can now be copied into SVS
      abbreviated, saving 8.5 MB on Philips-4 (299.3 → 290.8 MB,
      measured by wsitools).
  - **libjxl 0.11 or later** is needed to build `decoder/jpegxl`. An older
    version stops with a compile-time `#error` that names `-tags nojxl`.
    Ubuntu 24.04's 0.7 had never been built or tested.
  - **Docs:** the generic TIFF "Decoder responsibility" section said
    wsireader only passes those tiles through. It now lists the codec
    packages.
  - **Lessons:**
    - Go's build cache replays a cgo compile after pkg-config's output
      changes. The first test of the version check passed on a stale
      result, so use a fresh `GOCACHE`.
    - A file list passed through `$(cat …)` splits names with spaces.
      Three SVS files went unread in the first gate; use `mapfile`.
- **v0.97.0 (2026-12-27):** **SVS descriptions and scanner attribution,
  JPEG XL out-of-memory errors** (#172, #177, #161 in part, #166).
  - **SVS descriptions (#172):** Aperio ImageScope's Extract Image Region
    writes its Description box into level 0's ImageDescription, followed by
    the source's description, so a crop of a crop records every export.
    - **API:** `svs.Metadata.Exports` lists the exports, newest first
      (`Software`, `Geometry`, `Description`). The newest non-empty
      description is also `Properties["comments"]`, which reaches C and
      Python through the metadata JSON.
    - **Measured on real ImageScope 12.4.7 exports** that the user made:
      - `;` is written as is (segments are joined back);
      - `|` ends the description, and the rest becomes properties;
      - the box takes no line break (Enter presses Export);
      - text is in the Windows code page (`日本` was already `??` in the
        dialog), read as UTF-8 when valid, else Windows-1252.
    - **The rule:** a description ends at the first segment that starts
      the source. That is a line break, or `Aperio Image` plus a geometry
      for ImageScope 9.1.5's two-space copy of an FS90 scan, which the
      review found in a 2011 file. At most 64 exports are read.
    - **Test files:** wsi-fixtures v19 adds nine description exports
      (CMU-1 ones CC0, one Grundium export CC BY 4.0), with the recipe and
      a check script.
  - **Scanner attribution (#177, for wsitools#220):** exports report the
    scanner of the chain's oldest banner, and `Writer` is the first line.
    - **Fallback:** a banner with no known maker (GT450, an empty source)
      keeps the first line's writer.
    - **wsitools conversions:** `(from X)` names the scanner.
    - **Keys:** property names follow the scanner's maker without a
      `/version`. This breaks code that reads `wsitools/<v>.*` keys.
    - **Thumbnails:** wsitools crop and downsample thumbnails keep the
      slide's color, measured against the pyramid.
  - **JPEG XL out of memory (#175, part of #161):** a C++ wrapper catches
    libjxl's `std::bad_alloc`, which now returns `ErrMemoryLimit`.
    - **Leaks:** none on Windows. On Linux, about 24 MiB per failed spline
      decode, because libjxl is built `-fno-exceptions` outside Windows.
    - **Test:** `TestOutOfMemory` runs crafted files in child processes
      under a memory cap (`testutil.LimitMemory`).
    - **Still open:** bounding the allocations needs a Go JPEG XL entropy
      decoder. #161 stays open with that analysis.
  - **Also:**
    - #174: `ReconstructJPEG` needs libjxl 0.13 at run time (#166).
    - #173: JPEG XL archive fuzz targets, and an `UnspliceJPEGTile` fix.
    - #180: libjxl's JPEG coefficients outside the budget are 6 B/px
      (4:4:4) or 3 B/px (4:2:0).
  - **Lessons:**
    - Say what a number measured. "1,050 MiB of coefficients" was the
      whole commit (853 MiB of it through the budget); the coefficients
      were 192 MiB.
    - A third-party writer's behavior needs a real file of each case.
      ImageScope's handling of `;`, `|`, non-ASCII text and line breaks
      each differed from a guess.
    - Software that copies a file writes its own first line, so a field
      read from the first line names the copier. The scanner is in the
      chain's oldest banner.
- **v0.98.0 (2026-12-28):** **JPEG XL `Inspect` reports how the color is
  coded** (#181, for wsitools#230).
  - **Now:** `CodestreamInfo.ColorEncoding` is `ColorXYB` (new),
    `ColorYCbCr` or `ColorRGB`, with `ChromaSubsampling` from the YCbCr
    frames' headers. It is `ColorUnknown` where the frame headers need an
    entropy decoder (an embedded ICC profile, a permuted table of
    contents), where frames differ, for CMYK, and for an XYB color space
    without XYB coding. Gray XYB is `ColorXYB` (three channels stored).
    `Lossless` is `LosslessNo` for XYB or a single VarDCT frame.
  - **Why:** libjxl reports XYB (`uses_original_profile`) but not a
    frame's transform, and it codes every JPEG it recompresses that isn't
    RGB as YCbCr frames. So a stream that isn't XYB isn't necessarily RGB.
    - **DICOM:** PS3.5 Table 8.2.15-1 allows only XYB, YBR_RCT or RGB for
      3 samples under `.110` and `.112`; YBR_FULL_422 is allowed only
      under `.111`.
    - **WSM:** PS3.3 C.8.12.4.1.5 lists no XYB, and RGB "is not used when
      the compressed components are actually YBR".
    - **What a copier does:**
      - RGB → `.112` (`.110` if lossless), labeled RGB;
      - YCbCr with reconstruction data → `.111`, labeled YBR_FULL_422;
      - otherwise, re-encode or refuse.
  - **How:** `internal/codestream.ReadJXLHeader`, a Go port of how libjxl
    0.12 reads the image header, each frame header and each table of
    contents. It skips the frame data. libjxl is credited in `NOTICE`
    (`third_party/libjxl/LICENSE`).
  - **Gates:**
    - 34 libjxl 0.13 test files (`decoder/jpegxl/testdata/color`,
      reproducible with `mkvectors.go`);
    - every rebuilt JPEG compared with libjpeg-turbo;
    - the frame walk ends at the codestream's end in every committed file
      and in 198 local frames;
    - 20 mutations, all caught;
    - about 15 M fuzz inputs, all clean.
  - **Found:** in the wsitools#185 DICOM samples, the lossy `.112` frames
    are XYB but labeled RGB:
    - `jxl/`, written by dcmjs, which can't write lossy JPEG XL without
      XYB;
    - `jxl-wsitools/`, written by wsitools' fixture script, which bypassed
      #228's RGB coding.

    The dcmjs set is kept as a known mislabeled case; the wsitools set
    will be remade.
  - **Lessons:**
    - Disagree with a consumer's issue when the standard and the source
      say otherwise. #181 first asked for "not XYB means RGB", which
      PS3.5, PS3.3 and libjxl's source contradict.
    - **Reproducible ICC test files:**
      - libjxl's encoder stores a plain sRGB ICC profile as an enumerated
        encoding, so an embedded profile needs a tabulated TRC;
      - lcms2 stamps the current date in a profile's header, so fix the
        date.
    - A surviving mutation can mean a missing test file rather than a
      missing assertion. A blend source was read only for partial frames;
      `layers-replace.jxl` now covers it.
- **v0.99.0 (2026-12-28):** **GT450 scanner and time zone, an XYB warning in
  DICOM `Validate`** (#182, #186, #189).
  - **#182 (from OpenScope):** GT450 SVS scans (banner `Aperio Leica
    Biosystems GT450 DX v1.2.4`) report `Leica Biosystems` / `GT450 DX`, the
    maker as Leica's own GT450 DICOM names it. Their properties are
    `aperio.*`: the header is Aperio's, so this is an exception to #177's
    rule that keys follow the maker. The two-word maker is split whole in
    `(from …)` and `Aperio Image, …` banners, in any case. Gate: of 28 local
    SVS files, only the three GT450 scans changed.
  - **#186:** an SVS `Time Zone` (`GMT-05:00`, `GMT+0200`) gives
    `AcquisitionDateTime` its fixed offset, with the wall clock unchanged;
    absent or unreadable, the wall clock is still labeled UTC. Only the four
    local files that record a zone changed.
  - **#189 (for wsitools#230):** `Validate` warns, with the new
    `CheckProvisionalValue` (`provisional-value`), on a WSM instance labeled
    XYB. PS3.3 C.8.12.4.1.5 doesn't list XYB yet, and CP 2693 (in Work)
    would add it. XYB only; checking the label against the coded color stays
    on hold while that question is unsettled. Gate: identical findings on
    the 124 local DICOM series.
  - **Tests and docs:**
    - wsi-fixtures v20 adds the five wsitools 0.49.0 #220 samples, so they
      now run in CI.
    - The dcmjs JPEG XL sample is renamed `jxl-dcmjs-xyb/`: XYB-coded and
      labeled RGB, validity unsettled.
    - IFE `TILE_TABLE` extents are the coarsest layer's size in pixels, not
      tile counts.
  - **Found on the way:**
    - libjxl's lossy VarDCT without XYB, at effort ≥ 7, ruins the first
      channel (libjxl#4552). jxl-oxide agrees with djxl, so the fault is in
      the encoder. wsitools now codes such frames as Modular.
    - DICOM CP 2693 would add XYB to the WSM list.
    - Issue drafts for other projects now live in wsilabs-meta's
      `external-issues/`.
  - **Lessons:**
    - Commit before mutation tests. `git stash` then `stash apply` leaves the
      index at HEAD, so `git checkout -- file` restored the old file. The
      edits came back from the dropped stash, found with `git fsck`.
    - Measure before optimizing CI. The 2 GB corpus downloads in 10–18 s per
      job, so caching it would save nothing.
    - A record built on a coincidence can be wrong for years. IFE's 496
      matched the tile count only because max_scale equals the tile side;
      the other axis (345 vs 346 tiles) showed it.
- **v0.100.0 (2026-12-29):** **JPEG XL allocations outside libjxl's
  budget bounded, SVS and OME-TIFF archive codecs** (#161, #195).
  - **#161:** `jpegxl.Decode` and `ReconstructJPEG` read every frame
    header before libjxl runs (`decoder/jpegxl/walk.go`, `checkHeaders`).
    They refuse with `ErrMemoryLimit` splines, a frame of more than 4×
    the image's area and an ICC profile encoded larger than the budget.
    A header the walk can't read is `ErrCorruptInput`. `Inspect` refuses
    nothing.
    - **How:** a Go port of libjxl 0.12's entropy decoder (prefix codes,
      ANS, context maps, LZ77) in `internal/codestream` lets the #181 walk
      read past ICC profiles and permuted tables of contents, so
      `Inspect`'s `ColorEncoding` is now known for those files.
    - **Decisions (user):**
      - the 4× bound was measured first: local maximum 1.0 on 5,377
        frames, 2.5 on a libjxl layer past the canvas, and 21–23 B per
        pixel and channel for crafted trees at the limit;
      - an animation cut short in a later frame fails as corrupt;
      - Lab and XYZ profiles (JPEG XL's unknown color space) report
        `ColorUnknown`, and `Decode` returns their samples as stored.
    - **`jxlp` boxes out of order:** libjxl 0.12+ writes them with
      `JXL_ENC_FRAME_SETTING_OUTPUT_MODE` 2, under ftyp minor version 1.
      They are now joined by counter, as `decode.cc` does, for `Size`, the
      walk and the reconstruction data. libjxl 0.11 reads them in file
      order, so with it linked such a file is refused
      (`ErrCodecUnavailable`).
    - **Gates:**
      - no false positive on 5,377 local frames, the 48-file libjxl 0.13
        corpus (`decoder/jpegxl/testdata/frames`), the repository's other
        JPEG XL files and 55 DICOM frames;
      - ICC profiles byte-equal to libjxl's;
      - mutations caught;
      - fuzzing clean: the new `FuzzJXLWalk` (the walk against libjxl,
        and libjxl's commit against the budget) 11.7 M inputs and
        `FuzzReadJXLHeader` 14 M, over two campaigns.

      The walk costs under 40 µs per tile.
  - **#195:** SVS and OME-TIFF decode wsitools' `--allow-nonconformant`
    archive codes as generic TIFF does: WebP 50001, JPEG XL 50002, AVIF
    60001 and HTJ2K 60003. SVS also gains Deflate and JPEG 2000 under
    34712.
  - **Tests:** the wsitools JPEG XL DICOM sample is remade in RGB (#193),
    and SVS descriptions and time zones have fuzz targets (#194).
  - **Lessons:**
    - An independent review aimed at "which conformant file would this
      refuse?" found two: `jxlp` boxes out of order, and Lab/XYZ reported
      as RGB.
    - Check a library's behavior against the oldest supported version,
      not only the local one. Local vcpkg links libjxl 0.13 and Linux CI
      0.11.1, which ignores `jxlp` counters. CI caught a bypass the local
      suite couldn't.
    - The plan's "~10 B per pixel and channel" was half the measured
      21–23. Measure a margin before stating it.
- **v0.101.0 (2026-12-29):** **`Validate` warns on SVS and OME-TIFF
  levels in codecs those formats don't define** (#198, for wsitools)
  **+ a Linux test flake fixed** (#197).
  - **#198:** a new `CheckNonstandardCompression`
    (`nonstandard-compression`), always a Warning. It flags levels in WebP
    50001, JPEG XL 50002, AVIF 60001 or HTJ2K 60003, which wsitools
    writes only with `--allow-nonconformant`. Since #195 these files had
    validated clean.
    - **Placement:** one finding per level, with planes rolled up into
      `Count`. The code list is in `internal/tiffvalidate`, called by the
      SVS and OME-TIFF `Validate` hooks.
    - **Measured** (black-box): OpenSlide 4.0.1 and Bio-Formats 9.0.0
      refuse all four codes at open, and both read Deflate SVS. JPEG 2000
      under 34712 in SVS is refused by OpenSlide and read by Bio-Formats.
    - **Decisions (user):**
      - a new Warning code rather than `non-conformant-format`, which is
        always an Error (one severity per code);
      - Deflate isn't flagged;
      - 34712 is left out: no writer is known.
    - **Gate:** 91 local SVS/OME-TIFF files show the same findings as
      before, plus 13 warnings on the 8 archives; nothing else changed
      across 130 TIFFs.
  - **#197:** `TestOutOfMemory`'s child raises its cap before the last
    decode on Linux (`testutil.RaiseMemoryLimit`). libjxl 0.11's
    `-fno-exceptions` leak had left no headroom (254 of 256 MiB).
  - **Lessons:**
    - Measure the other readers before writing a conformance message.
      The published SVS and OME-TIFF pages name no complete codec list.
      OpenSlide and Bio-Formats themselves settled what to flag, and
      showed Deflate is fine.
    - A test that runs after a known leak needs its own headroom. It
      passed 54 times before a small change tipped it.
- **v0.102.0 (2026-12-30):** **DICOM: Extended Offset Tables read,
  the parser bounded and maintained, no header leak** (#202, #203, #205)
  **+ a JPEG XL label check** (#201, for wsitools#230).
  - **#202:** released versions couldn't list or open explicit-VR
    instances with an Extended Offset Table (VR OV). The parser,
    WSILabs/dicom, read OV/SV/UV with a 2-byte length, lost sync, and
    allocated gigabytes. A capped gate over every local series found it:
    listing ran out of memory, series vanished from listings, or opened
    with "no VOLUME level".
    - **The fork:** v1.1.0-wsilabs.3 cherry-picks upstream PR 398.
    - **The walk:** it no longer hands the parser the Extended Offset
      Table, and asks the linked parser how it reads each VR
      (`parserAgrees`).
  - **#203:** three independent reviews found nine more headers that the
    walk and the parser read differently in crafted files, each 64 MiB to
    4 GiB. Among them: a transfer syntax read two ways, delimiter lengths,
    0xFFFF lengths, misplaced item tags, undefined lengths the parser
    doesn't read as items, and undefined-length UNs. The walk refuses or
    cuts each, and every Per-Frame sequence is cut.
  - **#205:** the parser's `FindElementByTagNested` leaked a goroutine
    holding the parsed dataset, so every listed or opened instance stayed
    in memory. wsireader searches the dataset itself.
  - **The fork is the maintained parser now.** Upstream merged one PR in
    2026. Surveys of its 56 PRs and 93 issues led to:
    - **.4:** TravvDX/dicom's 12 bounding commits (Marc Akbar, MIT), the
      leak, Thai and Latin-9 character sets, and truncation as an error.
    - **.5:** a UN of undefined length read as Implicit VR.
    - **wsireader:** it refuses the JPIP Referenced Deflate syntaxes (.4
      inflates them), and reads standard and nested UNs once
      `parserReadsUN` says the parser agrees.
    - **Gates:** a before/after sweep over 1,726 local files gave identical
      datasets.
    - **NEMA WG-26:** its new Extended Offset Table case (CPTAC-AML, CC BY
      4.0, offsets past 4 GiB) matches its no-table copy tile for tile.
  - **#201:** `CheckPhotometricMismatch` warns when a DICOM JPEG XL
    label contradicts the first frame's coding.
  - **Lessons:**
    - Ask a dependency how it behaves rather than assume a version. The
      probes (`parserAgrees`, `parserReadsUN`, `TestParserImplicitVR`)
      keep the walk right with any parser version and gate each bump.
    - A capped gate needs a watcher. Under a Windows job object Go's fatal
      "out of memory" can leave the process alive at the cap, and the
      driver waited 1h50m.
    - Keep reviewing until a round finds nothing new. Each of the three
      #203 rounds found real gaps, the worst being the transfer syntax
      read two ways.
    - Measure before narrowing a search. Skipping private sequences in
      the nested search changed nothing on 1,711 instances; that's why it
      was safe.
    - A session's WSL VM counts against everyone's memory: 11 GB of
      vmmemWSL stopped a background task here.
- **v0.103.0 (2026-12-31):** **scaled reads map the region once, Box is
  the exact area average, DICOM levels list without indexing** (#211,
  #200, #213).
  - **#211:** `ScaledStrips` resampled each strip on its own (truncated
    window plus a margin row, stretched about a source pixel, changing
    with strip height, every kernel, since v0.26), and `ReadRegionScaled`
    truncated a region's origin and size on reduced levels. Found while
    planning #200 by checking that strips join. Now one `resample.Axis`
    per axis for the region and `resample.PartInto` per strip: strips join
    byte for byte into one resample, both APIs agree, and from level 0
    without codec scaling it is `ImageInto(ReadRegion(region))`.
    - **New public resample API:** `Axis`, `FullAxis`, `Needs`, `Part`
      (`Background`: off-source pixels read as that pixel, byte-identical
      to a padded source, memory follows the slide), `PartInto`.
    - **Level factors (decided):** a level of size l0/n rounded maps by
      exactly n; one smaller than its own factor chains from the finer
      level's n times the step (34 of 932 local levels settle at 2^i or
      4^i); else the size ratio. Scaled reads pick levels by these, not
      `Downsample`.
    - **Guards** for inputs no real read makes: Axis sizes past 2^50 or
      overflowing products, regions 2^50 px from the slide, Lanczos
      weights past 2^25 and background work past 2^26 per piece.
    - `ReadRegionScaled` of a rect wholly off the slide is
      `ErrRegionEmpty` on every path; `RenderComposite` renders black.
  - **#200 (for wsitools):** Box weighs border pixels by their part
    inside the output's area. Whole-number ratios keep the integer path,
    byte for byte; others go through the separable weighted kernels.
    Zone-plate blur at 1.5× 36.2 → 11.2 levels; 1.3–2.7× the old Box's
    time at fractional ratios. Lanczos stays the default.
  - **#213 (for OpenScope):** `wr_level_info_get` reports
    `tile_max_bytes` 0 for a DICOM level with no offset table until its
    first tile read, instead of walking every frame header at open (0.6 s
    warm, 5.9 s cold for 116k frames). **C API 2.9** adds
    `wr_level_tile_max_bytes`; Go adds `Level.KnownTileMaxSize`.
  - **Found, filed:** #212 (Lanczos enlargement past 6× is black), #214
    (`WithStripIDCTScale` forced on codecs that can't scale gives wrong
    pixels), both on v0.102.0 too.
  - **Lessons:**
    - A test helper that copies the code's rule passes with the code's
      bug: the level-area test used the same rounding as the reader, so
      the 257-vs-256 levels showed only when real coarse levels were run.
    - A kernel meant to equal another byte for byte must share its loop
      shape: at GOAMD64=v3 the compiler fused one into FMA and not the
      other. Random data almost never ties; test on tie-heavy data.
    - Matching a padded source exactly costs work per background weight;
      bound the work, not just the memory.
    - Stop review rounds once findings are only inputs no caller sends:
      rounds 1–3 found real bugs, rounds 4–5 absurd regions.
- **v0.104.0 (2026-12-31):** **Lanczos enlargement interpolates, scaled
  reads enlarge at most 64×, a forced codec scale only where it applies**
  (#212, #214, #221). C API unchanged (2.9).
  - **#212:** enlarging, Lanczos divided each source pixel's distance by
    the scale, so the kernel narrowed by the enlargement factor. A smooth
    signal came out 6–23 levels off at 1.5–6×, and past 6× outputs between
    source pixels were black (65,940 black pixels in a 50 × 50 region read
    onto 400 × 400). The kernel now keeps 3 source pixels when enlarging.
    - **Who saw it:** OpenScope's fluorescence snapshots (its 2× zoom times
      the display's density), reads at another aspect than their region,
      and, by a hair, one axis of rounded sizes (DZI levels, fitted
      overviews), since the level and codec scale are chosen by the other
      axis.
    - **Gates:** `ImageInto`, 2,000 cases against v0.103.0: only Lanczos
      enlargements changed (364 of 368). 179 local slides, 1,807 scaled
      reads: DZI-sized strips 45 of 720 changed, by at most 2 levels;
      thumbnails 1 of 344.
  - **The 64× bound (decided):** `ReadRegionScaled`, `ScaledStrips` and
    `RenderComposite` refuse more than 64 output pixels per level-0 pixel
    on an axis (`decoder.ErrUnsupportedScale`, C `WR_ERR_UNSUPPORTED`).
    Measured callers stay far below it: OpenScope at most 2× its display's
    density, wsitools never enlarges. `resample` itself has no bound.
  - **#214:** a forced `WithStripIDCTScale` applies only to JPEG, JPEG
    2000 and HTJ2K levels, as documented; Deflate and the other codecs had
    97,772 of 97,800 samples wrong at a quarter size. A value other than
    0, 1, 2, 4 or 8 is an error. No consumer forces the scale.
  - **#221:** `TestScaledReadsTooFarPastTheSlide` allows 30 s under a
    sanitizer: its Box case takes 1 s, and 5.5 s under `-race` here.
  - **Lessons:**
    - Again, a reference that copies the code's rule passes with its bug:
      the naive and 16-bit Lanczos references narrowed the kernel too. A
      property that doesn't share the rule (a sampled sine stays a sine)
      found it.
    - Enlargement happens without a caller asking for it: a level chosen
      by one axis enlarges the other. Gate a kernel change on ordinary
      reads, not only on the case it fixes.
    - For inputs no caller sends, refuse them with a named bound measured
      against real callers, rather than review and handle each one.
- **v0.105.0 (2026-12-31):** **DICOM frame indexes outlive the slide, in
  memory and (opt-in) on disk** (#220 items 1–2, for OpenScope). **C API
  2.10.**
  - **Why:** a level with no usable offset table is indexed on its first
    read by walking every frame's item header, which reads the whole file
    (0.6 s for 116,000 frames from the OS file cache, 5–8 s cold). The index
    died with the slide, and OpenScope's Gallery reopens slides on every
    switch.
  - **Memory (on by default):** a process LRU keyed by absolute path, size
    and modification time; the SOP Instance UID and transfer syntax must
    match (a UID alone isn't the key, #15). 4 bytes per frame: item lengths,
    offsets rebuilt from where the first item is now. Before use the headers
    of frames 0, n/2 and n−1 and the delimiter after the last are read back;
    frame reads and `TileLocation` re-read the header at every cached
    offset; `Validate` walks again. 64 MiB (`dicom.SetIndexCacheMemory`,
    `WSIREADER_DICOM_INDEX_CACHE_MEMORY`).
  - **Disk (opt-in, decided):** `dicom.SetIndexCacheDir` (e.g.
    `DefaultIndexCacheDir`, `<user cache>/wsireader/dicom-index`), one file
    per instance: a hash of path, UID, syntax, size and time, the lengths, a
    CRC-32C; written by rename; LRU by file time, never the entry just
    written; 256 MiB (`SetIndexCacheDisk`). An entry that fails a check is
    deleted, one that can't be read just now kept; only the cache's own file
    names are deleted. A process rescans the folder on its first write, then
    when its writes may have reached the limit or after 10 minutes.
  - **C API 2.10:** `wr_dicom_index_cache_memory_set`/`_get`, `_clear`,
    `_dir_set`/`_get`, `_default_dir`, `_disk_set`/`_get`.
  - **Measured** on a WG-26 Pramana series (9 levels): the first tile of
    every level took 830 ms warm, 0.5 ms reopened in the same process, and
    0 ms in a second process using the disk cache.
  - **Lessons:**
    - Tell an I/O error from a mismatch before dropping cached state: the
      review found a network hiccup would delete good entries for every
      process.
    - A process-wide cache leaks between tests: a test that needs a cold
      level clears it first, and tests must never write or clear a
      developer's real cache folder (unset the environment variable).
    - A check another check already covers survives its mutation: drop it
      (the stored first-item offset), or test it where only it decides (a
      size change after the last item).
    - Coarse file clocks tie, so never evict the entry just written.
    - Locally, the root package under `-race` sits at Go's 10-minute
      default timeout (595–604 s): use `-timeout 30m`, and run heavy
      packages one at a time when memory is short.
- **v0.106.0 (2026-12-31):** **ask whether a DICOM level is indexed, and
  stop its walk partway** (#220 items 4–5, for OpenScope's background
  indexer; #220 is complete). **C API 2.11.**
  - **`Level.IndexState`** (#224) reads nothing: `IndexNotNeeded` (every
    non-DICOM level; DICOM with an offset table or native Pixel Data),
    `IndexBuilt` (an earlier read, or the cache at open), `IndexNeeded`
    (also while the walk runs), `IndexFailed` (the walk failed, damaged or
    unreadable at that moment, until the slide is reopened). A
    concatenation: failed, else needed, else built. C
    `wr_level_index_state`, `WR_INDEX_*`.
  - **`Level.WarmContext`** (#225): the walk checks `ctx` before each
    64 KiB read; a stopped walk records nothing for its instance (not
    walked, not cached), so the next starts over (decided), and a read
    waiting behind it walks itself. The walk's `sync.Once` became a mutex
    plus the atomic `walked` flag. C `wr_level_index(level, &cancel)`
    indexes only levels that need it (others `WR_OK` at once, no page
    warming), watching the flag every 2 ms from a goroutine that stops
    before the call returns; `WR_ERR_CANCELLED` (-13).
  - **Fixed:** `Level.Warm` walked native DICOM Pixel Data as item headers
    and failed.
  - **Measured** on the Pramana series' level 0 (116,000 frames): a
    deadline of 20–200 ms stopped the walk within 1 ms of it.
  - **Lessons:**
    - A mutation the race detector can't see needs something observable:
      count the live flag watchers rather than hope for a race report.
    - A context whose `Err` turns on at its nth call stops a walk at the
      same point every run: a partway test without timing.
    - A "do it if needed" call must not fall back to a broader operation
      for the cases where nothing is needed: `wr_level_index` went through
      `Warm`'s page warming on SVS (review).
    - Before a release in the middle of a multi-PR issue, say what is
      still open: v0.105.0 shipped #220's first two items when the user
      thought all four were done.

## Previous milestone — DecodedColorSpace on CodestreamInfo (shipped 2026-07-21, v0.62.0)

**opentile-go#112 — expose the decoded-plane colorspace.** New
`decoder.CodestreamInfo.DecodedColorSpace ColorEncoding` reports the colorspace
of the sample planes the decode library hands back **before** wsireader's own
reader-side YCbCr→RGB normalization — the decoded-pixel counterpart to the
existing `ColorEncoding`, which is the **stored** codestream colorspace (what a
frame-copy preserves). The two genuinely diverge: a raw Aperio-33003 JP2K tile
stores `RGB` (no MCT / no colr box → the stored-default rule) yet decodes as
`YCbCr` (OpenJPEG hands back YCbCr, wsireader converts); a baseline JPEG stores
`YCbCr` yet decodes as `RGB` (libjpeg converts). Only ever takes the
decoded-pixel subset (`Grayscale`/`RGB`/`YCbCr`/`Unknown`), never the
`YBR_ICT`/`YBR_RCT` stored transforms.

- **Four inspector codecs** (the only ones implementing `CodestreamInspector`):
  jpeg + jpegxl color → `RGB` (their libs convert); jpeg2000 → the
  decode-policy rule (MCT→RGB, sRGB-box→RGB, sYCC-box→YCbCr,
  no-MCT-no-box→YCbCr [Aperio-33003], 1-comp→Grayscale); **htj2k → `RGB`/
  `Grayscale` by component count** — openjph reconstructs planes and wsireader
  applies **no** chroma conversion, so decoded is always RGB even for the
  no-MCT synthetic fixture. That htj2k must **not** reuse the jpeg2000 rule was
  caught by *measuring* the fixture (`shim.cpp` `set_color_transform(false)`),
  not reasoning — the recurring lesson again.
- **One source of truth.** The decode-time `decodeIsYCbCr` (opentile-go#53) and the new
  inspect-time value now share a build-tag-free `decoder/jpeg2000/color.go`
  (`decodedColorSpaceFromHeader`), so they can't drift. Byte-neutral refactor:
  additive field, no `Decode` output change (pinned by a parity truth-table
  test + the existing decode/RGBA/MCT pixel tests). Subagent-driven (7 tasks).
- **CI fix shipped alongside** (`ci: don't persist Go build cache for
  macOS+HTJ2K`): Go's build cache doesn't track `pkg-config` output, so the
  restored cache replayed cgo LDFLAGS pinned to a versioned Homebrew Cellar path
  (`openjph/0.27.4/lib`); a brew bump to 0.30.1 made that path vanish →
  `ld: library 'openjph' not found` reddened main since opentile-go#109. `cache: false` on
  that push-only job forces cgo to re-run pkg-config against the live openjph.

**Recent releases since the BIF arc** (CHANGELOG is canonical): **v0.61.0**
reader-metadata fixes (opentile-go#106 OME `<Microscope>` scanner identity, opentile-go#108
generic-TIFF provenance-date time component, opentile-go#110 JP2K tag 33005 + more
compression tags); **v0.60.2** fixed JPEG-XL decode (it never worked —
subscribed to the return-only `JXL_DEC_NEED_IMAGE_OUT_BUFFER` status instead of
`BASIC_INFO|FULL_IMAGE`; "registered + Inspect works" ≠ "decode works", so a
real end-to-end decode test was added); **v0.60.1** BIF `OverlapMode` on
stitched levels; **v0.60.0** bare DZI/SZI `Overlap>0` support + the
`wsireader.OverlapMode` enum (`None`/`Bordered`/`Stitched`; `Overlapping`
retained as derived `!= None`) + a pre-existing edge-tile `ReadRegion` fix.

## Previous milestone — BIF stitching completed (shipped 2026-06-26, v0.59.1)

The BIF overlap-aware stitching arc (begun v0.46.0) is **complete** — the
whole backlog (opentile-go#60/opentile-go#63/#67/#68/#80/#83) is closed and OS-1/OS-2 render
clean across zoom in openscope. BIF tiles are overlapping camera frames;
the displayed slide is the *stitched* result. Per-tile raw/decoded bytes
and the 11 non-BIF formats are unchanged throughout.

The four layers, each found by **measuring pixels, not guessing** (render /
cross-correlate before theorizing — the recurring lesson; sign errors hid
in every reasoned-only hypothesis):

- **L0 stitching (v0.46.0, opentile-go#60/opentile-go#63).** DP generation (`"VENTANA DP*"`):
  pixel-exact, byte-identical to bio-formats — `buildDPLayout` reads the
  `<Frame XY="C,R">` nodes + `<TileJointInfo>` overlap compaction. Legacy
  iScan (Coreo/HT, no `<Frame>` nodes): clean-room `buildLegacyLayout`
  reconstructs placement from the `<TileJointInfo>` graph. `Level.Size` →
  stitched content hull; `Grid` keeps the raw frame grid.
- **Reduced levels — subtile model (v0.56.0, opentile-go#80/opentile-go#83).** A stored reduced
  tile is the downsample of a 2ⁱ×2ⁱ L0-frame block with overlap baked
  *inside*; decompose into per-frame **subtiles** placed at `L0pos>>i`.
  Internal `subtileLayout` (`UnitSize`+`SubtileSource`) honored by all
  three pixel paths (`ReadRegion`, `StitchedTile`, `ScaledStrips`).
- **Multi-AOI (v0.58.0, opentile-go#67).** A legacy slide may carry several scanned
  Areas of Interest; each is placed at its own `(Pos-X, Pos-Y)` anchor
  (Pos-Y measured from the AOI bottom → Y-flip), union hull. Single-AOI
  (OS-1) is the degenerate, byte-identical case.
- **Cross-axis drift (v0.59.0, opentile-go#68) + precise subtile crop (v0.59.1).**
  Joints encode a per-column vertical (and per-row horizontal) scanner
  skew; integrate the full 2-D join vector so tile `(c,r)` lands at
  `(X[c]+xRow[r], Y[r]+yCol[c])`. Then the subtile crop origin uses the
  precise `round(q·Dim/2ⁱ)` — legacy tiles are **non-square 1024×1360**, so
  `1360/32=42.5` drifted the L5+ vertical crop ~15px (TileW=1024 is a power
  of two → clean X). Cross-level registration is now ≤1px at every level.

- **Compositing:** the internal `regionLayout`/`subtileLayout` capability
  (discovered via the `UnwrapReader` chain) makes `ReadRegion`/
  `ReadRegionScaled`/`ScaledStrips`/`StitchedTile` composite stitched
  output; non-BIF formats bit-identical. `Level.Overlapping` (opentile-go#71) signals
  that `Grid` no longer tiles `Size` (consumers route per-tile reassembly
  through the region API).
- **Validation philosophy:** placement-fidelity is the headline gate
  (per-join residual, seam-continuity pixel MAD, **whole-region & cross-level
  registration** vs downsampled L0), dims secondary. Deep/fractional levels
  need their OWN gate — the L5 non-square-tile bug survived because the
  whole-region gate only checked the (exact) L1/L2.
- **Clean-room:** algorithm from the Roche whitepaper
  (`sample_files/bif/Roche-Digital-Pathology-BIF-Whitepaper.pdf`) + the
  file's own joints; bio-formats (GPL) / openslide (LGPL) are black-box
  oracle constants only, never translated. The opentile-go#68 cross-axis drift and the
  legacy height residual it resolved are derived from the file's joints —
  NOT a translation of openslide's `columnYAdjust`.
- **Consumer note:** legacy BIF `Level.Size`/`Downsample` now slightly
  exceed openslide's nominal de-sheared extent (honoring the skew makes the
  hull a faint parallelogram; openslide is the lower bound). Fixtures
  (OS-1/OS-2/AC1.592/1_19/S12-18199-1A) are PHI/local-only → all legacy
  pixel/dims/geometry gates skip in CI.
- **Docs:** `docs/formats/bif.md` (current); deferred L36 retired.

> **Version history note:** the CHANGELOG (`CHANGELOG.md`) is the
> canonical per-release record. The milestone sections here are a
> curated subset and skip v0.32–v0.45 and v0.47–v0.57 (DICOM 11th-format
> reader, codec-domain scaled decode, `Validate()` API, decoder
> codestream-inspect, render-thumbnail APIs, bare-DZI 12th-format reader,
> StitchedTile display tiles, caller-chosen tile size, and assorted format
> fixes) — see the CHANGELOG for those. v0.60–v0.62 are summarized under
> the current milestone above.

## Previous milestone — v1.0 API breaking pass (shipped 2026-06-13, v0.41.0)

- **Scope:** Mechanical API restructure to the v1.0 public surface. No
  new format support or behavior changes — purely a naming and receiver
  reorganization to achieve the stable v1.0 shape.
- **Breaking changes (summary):**
  - `wsireader.Image` → `wsireader.Pyramid`; `slide.Images()` →
    `slide.Pyramids()`; `slide.Image(i)` → `slide.Pyramid(i)`.
  - `slide.Associated()` → `slide.AssociatedImages()`.
  - All tile/region reads moved from `*Slide` to `*Level` /
    `*Pyramid`: `level.Tile(tx,ty)`, `level.DecodedTile(...)`,
    `level.ReadRegion(Region,...)`, `pyr.ReadRegionScaled(...)`,
    `pyr.ScaledStrips(...)`. The `Slide.ImageRawTile` /
    `ImageDecodedTile` / `ImageReadRegion` / `LevelTIFFTags` twin
    methods are removed.
  - `Encoding()` / `TIFFTags()` / `IFDOffset()` moved from Slide-level
    methods onto the `AssociatedImage` interface.
  - `AssociatedImage.Type()` returns `AssociatedType`
    (string-underlying), not bare `string`.
  - `level.MPP` and `md.MPP` are now `wsireader.MPP{X,Y float64}`
    (microns); `SizeMm`-typed MPP and `MicronsPerPixel*` float64 fields
    removed.
  - Geometry unified: `TilePos` removed; `Tiles` yields `Point`;
    `ReadRegion` takes `wsireader.Region`; stdlib `image.*` types gone
    from public surface.
  - `wsireader.TIFFDirectoriesOf(s)` → `s.TIFFDirectories()`.
- **API additions:** all prior additive additions (constants,
  options) unchanged. (A `Pyramid.LevelPtrs()` convenience was
  proposed but dropped in final review — it does not exist; use
  `Slide.Levels()`, which returns `[]*Level` directly.)
- **Correctness bar:** `make test` green under `-race`; all 11 format
  readers compile against the new surface.
- **Migration note:** docs/migrations/2026-06-12-v1-api-breaking-pass.md
- **Work branch:** feat/v1-api-breaking-pass

## Previous milestone — v0.31 (shipped 2026-06-01)

- **Scope:** Raw TIFF tag exposure (public API headline), plus a
  standing cross-format benchmark suite and the restored byte-parity
  oracle. Three things that merged since v0.30: the tag API, the bench
  suite, and the `tests/oracle` build-fix.
- **API additions (public):** `TIFFTag` (`Number`, `Name`, `Type`,
  `Count`, `Raw []byte`, getters `ASCII`/`Uints`/`Rationals`),
  `TIFFType` (+consts), `Rational`, `TIFFTags` (`Tag`/`ByName`),
  `TIFFDirectory`/`DirectoryType`, `TIFFDirectoriesOf`, and
  `Slide.LevelTIFFTags`/`ImageLevelTIFFTags`/`AssociatedTIFFTags` — tags
  anchored to the same `(image, level)` coords as `ImageRawTile`, with a
  `TIFFDirectoriesOf` completeness view over orphan IFDs. Internal:
  `internal/tiff.Page.RawTags()`, `TIFFTagsFromPage` bridge.
- **API breaks:** none. All tag API is additive; RawTile / DecodedTile /
  ReadRegion / ScaledStrips unchanged.
- **Architecture:** lazy type-assertion provider — TIFF readers
  implement exported `TIFFDirectories()`; the Slide walks the
  `UnwrapReader` chain (the `MetadataOf` pattern). Decode on call,
  nothing at Open. Implemented for all 8 TIFF formats (SVS, NDPI,
  Philips, OME-TIFF multi-image, BIF, generic-TIFF, Leica-SCN; COG-WSI
  **free** via its existing `UnwrapReader` delegation to inner
  generic-TIFF). Pixel-pointer tags (273/279/324/325) excluded;
  best-effort name dictionary; non-TIFF (IFE/SZI) → `ok=false`.
- **Benchmark suite:** `bench/` — `go test ./bench/ -bench BenchmarkRead`
  (10 formats × Tile/DecodedTile/ReadRegion × single/parallel),
  `make bench-all` per-format gate, `make bench-compare` competitive
  report vs openslide (in-process build-tagged cgo shim,
  `//go:build openslidebench`) + python opentile (subprocess). Measured:
  wsireader ReadRegion **3–12× openslide**; RawTile **5–17× python
  opentile**. One-cgo-dep invariant preserved (shim tagged out by
  default).
- **Oracle restored:** `tests/oracle` (`-tags parity`) builds + passes
  again (Level/Image struct API drift fixed). Green on **Python ≤3.12**
  (3.14 breaks ome-types/xsdata OME-XML parsing — pinned in
  requirements.txt). wsireader verified byte-identical to tifffile +
  python opentile. `-tags bfparity` (Leica/Bio-Formats) still separate
  (uses removed `Image.SizeC`).
- **Correctness bar:** `make test` green under `-race` (39 packages);
  `TestTIFFTagsAllFormats` cross-format sufficiency gate over all 8 TIFF
  formats + non-TIFF exclusion + ASCII/Raw fidelity. CI green mac+linux.
- **Design:** docs/superpowers/specs/2026-05-31-tiff-tag-exposure-design.md;
  docs/superpowers/specs/2026-05-30-comprehensive-benchmark-suite-design.md
- **Plans:** docs/superpowers/plans/2026-05-31-tiff-tag-exposure.md (+ -all-readers.md)
- **Work branches:** feat/tiff-tags, feat/bench-suite, fix/oracle-parity-build

## Previous milestone — v0.30 (shipped 2026-05-30)

- **Scope:** Read-path memory-budget milestone. Bounds NDPI
  `ScaledStrips` (DZI conversion) peak memory to ~2 GB regardless of
  slide width, closing a `wsitools convert --to dzi` system-memory
  panic on wide NDPI slides. The OOM predates and is independent of
  v0.29 (v0.26 vs v0.29 had identical peaks).
- **Corrected root cause (heap-profiled):** the dominant consumer is
  **C1, the `StripIterator` decoded-tile cache** (count-based, grew
  with slide width — ~2 GB CMU-1, ~6 GB OS-2), NOT the NDPI
  `pixelCache` (C2) the original geometry hypothesis blamed. C2 is the
  *smallest* term (~0.1–0.7 GB); the "OS-2 = C2" reading was an
  artifact of measuring total wsitools RSS (which includes wsitools'
  own DZI level-builder cascade). Profiled via the new in-tree
  `cmd/bench/ndpi-strips` harness.
- **Fix (4 layers, priority C1 ≫ C3 > C4 > C2):**
  - **C1:** `StripIterator` tile-cache capacity re-expressed from a
    width-proportional count to byte-derived (`budget/bytesPerTile`,
    floored `max(workers,8)`, capped at the old count formula).
  - **C3:** NDPI `framesByKey` (was **unbounded**) → 128 MiB
    `frameByteLRU`.
  - **GOMEMLIMIT:** default budget shrinks to ≤ half an externally-set
    `GOMEMLIMIT` (floor 128 MiB); library never *sets* it.
  - **C2:** deferred (already count-bounded, smallest term).
- **API additions:** `WithMemoryBudget(bytes int64) Option` (public,
  additive); `WSIREADER_READ_MEMORY_BUDGET` env (precedence option > env
  > default 1 GiB); `Slide.readBudget` (internal); `make bench-ndpi-mem`
  peak-memory gate (asserts `HeapInuse`).
- **API breaks:** none. RawTile / DecodedTile / ReadRegion /
  ScaledStrips byte-identical.
- **Concurrency fix:** the smaller cache exposed a latent deadlock —
  `tileCache.evictLocked` evicted in-flight (reserved, `ready`-open)
  entries, orphaning `waitGet` waiters; now it skips in-flight entries.
  Also `tileReqs` is never closed (workers exit via cancel ctx),
  removing a shutdown send-on-closed-channel race.
- **Active limitations:** **C4** — the irreducible full-width output
  strip buffer scales with width × DZI-tile-size; at dziTile 1024 on
  very wide slides it's the residual term (Hamamatsu-1 ~3.5 GB @1024,
  still no OOM; default 256 tiles → ~2 GB). C2 byte-budgeting deferred.
  `StripIterator.Next` doesn't `acquire`-pin around `waitGet`
  (pre-existing spurious-"tile missing" window). Workers now strictly
  require `Close()` (contractually mandatory). wsitools DZI cascade is
  co-dominant on wide slides and outside the library fix.
- **Correctness bar:** `make test` green under `-race`; new tests
  (frame byte-LRU ×4, budget resolution ×6, capacity helper ×4);
  `ScaledStrips` green under `-race -count=3` (the deadlock
  reproducer). `make bench-ndpi-mem` gate (CMU-1 ≤2300, OS-2 ≤3300 MiB
  under `GOMEMLIMIT=2GiB`). `make bench-ndpi` ≥270 (measured 293).
- **Bench reality (worst case, `GOMEMLIMIT=2GiB`):**
  - CMU-1 @256: 2633 → **1948 MiB**
  - OS-2 @256: 6643 → **2037 MiB** (2.5× wider, ~same peak — width-
    independent), 157 → 241 Mpix/s
  - OS-2 @1024: 7852 → **2751 MiB**
  - Hamamatsu-1 @1024: completes at **3470 MiB** (was suspected hard-OOM)
- **Design:** docs/superpowers/specs/2026-05-30-wsireader-v30-ndpi-memory-budget-design.md
- **Plan:** docs/superpowers/plans/2026-05-30-wsireader-v30-ndpi-memory-budget.md
- **Work branch:** feat/v0.30-memory-budget

## Previous milestone — v0.29 (shipped 2026-05-29)

- **Scope:** ReadRegion allocation-elimination perf milestone. Two
  layers shipped (of three planned):
  - **Layer 1:** `imageReadRegionImpl` skips `fillWhite(dst)` when
    the requested region is fully in-bounds and doesn't touch an
    edge tile.
  - **Layer 2:** module-level `sync.Pool` of per-tile decode-output
    `*decoder.Image` buffers, keyed by `(W, H, Format)`. ReadRegion
    borrows once per call via `ImageDecodedTileInto`. Required
    `strippedImage.DecodedTile` to honor `opts.Dst`.
  - **Layer 3 (abandoned):** NDPI pixelCache scratchPool implemented
    then reverted within v0.29. Race detected (evicted-buffer-recycled
    while a cache-hit reader still held the pointer). Deferred
    pending refcount or alternative cache topology.
- **API additions:** none public. Internal: `borrowTileScratch` /
  `returnTileScratch` in new `decoded_tile_scratch.go`.
- **API breaks:** none. RawTile / DecodedTile / ReadRegion /
  ScaledStrips behave bit-identically.
- **Active limitations:** bench-svs unchanged because it calls
  `DecodedTile` directly (bypasses Layer 1+2's ReadRegion-only
  scope). 11 GB of NDPI pixelCache frame allocations remain (was
  Layer 3's target).
- **Correctness bar:** `make test` green; new tests under
  `-race -count=3`: 5 scratch-pool tests, 2 fillWhite-skip tests
  with synthetic `knownPixelReader`, 2 NDPI fast-path Dst tests.
  v0.27 + v0.28 regression suite green. `make bench-ndpi` ≥270
  Mpix/s (up from 220); `make bench-svs` ≥475 Mpix/s (unchanged).
- **Sealed Q-decisions** (per spec): see design doc. Spec's Layer 3
  Q-decisions effectively void after JIT abandonment.
- **Deferred forward:** Layer 3 (NDPI pixelCache scratchPool) needs
  refcount design or alternative; direct DecodedTile allocation
  pooling; ScaledStrips internal cache profile.
- **Bench reality (v0.29 final, Layer 1+2 only):**
  - bench-ndpi: ~300 Mpix/s single-thread (vs 251 v0.28: **+19%**)
  - bench-ndpi-mt: 593 Mpix/s multi-thread (vs 539 v0.28: **+10%**)
  - bench-svs: unchanged at ~577 Mpix/s (no `ReadRegion`)
  - bench-svs-mt: unchanged at ~2117 Mpix/s
  - Allocation: 38.7 GB → 17 GB on bench-ndpi-mt (**-57%**)
- **Layer 3 lessons:** the v0.27 promise pattern protects
  population but doesn't track readers post-population. Any pool
  reuse of cached buffers needs explicit reader-lifetime tracking
  (refcount) — by-design future work, not a bug to chase.
- **Design:** docs/superpowers/specs/2026-05-29-wsireader-v29-readregion-perf-design.md
- **Plan:** docs/superpowers/plans/2026-05-29-wsireader-v29-readregion-perf.md
- **Work branch:** feat/v0.29

## Previous milestone — v0.28 (shipped 2026-05-29)

- **Scope:** Cross-format decoder-handle pool. New
  `internal/decoderhandle.Pool` primitive — a fixed-size pool of
  long-lived `decoder.Decoder` instances per `(Slide, codec)`, sized
  `min(NumCPU, 8)`. NDPI's v0.27 per-`strippedImage` `decoderHandle`
  migrates to the same shared primitive (instance ownership stays
  per-level). `Slide.ImageDecodedTile` slow path replaces per-call
  `fac.New() / dec.Close()` with `pool.Borrow() / pool.Return()`.
  `Slide.Close` drains every cached pool. v0.27 NDPI fast path gains
  multi-core parallelism (was capped at single-thread by mutex).
  Cross-format slow paths (SVS, OME-TIFF tiled, BIF, Leica SCN, IFE,
  SZI, COG-WSI, generictiff, Philips) get measurable bulk throughput
  improvement from eliminated `tjInit + tjDestroy` churn
  (~290 µs/call avoided, dominated by `tjDestroy`).
- **API additions:** none public. Internal: `decoderhandle.Pool`,
  `Slide.decoderFor`, `Slide.handlesMu`, `Slide.handles`,
  `Slide.HandleCountForTest` (test-only via export_test.go).
- **API breaks:** none. RawTile bit-for-bit unchanged.
- **Active limitations:** NDPI handle instance scope stays
  per-strippedImage (no Slide-level consolidation). Pool capacity is
  hardcoded at `min(NumCPU, 8)` — no public knob.
- **Correctness bar:** `make test` green; new pool unit tests
  (`internal/decoderhandle/handle_test.go`, 8 tests) and Slide
  integration tests (`slide_handle_test.go`, 3 tests) pass under
  `-race -count=3`. v0.27 NDPI fast-path tests
  (`TestNDPIFastPathPixelParity`, `TestNDPIFastPathConcurrent`,
  `TestNDPIDecodedTilePathParity`) pass unchanged. `make bench-ndpi`
  ≥220 Mpix/s (tightened from 130). `make bench-svs` ≥566 Mpix/s
  (new gate, 95% of measured 596 baseline).
- **Sealed Q-decisions** (per spec): 10 sealed Qs covering scope,
  primitive migration, concurrency shape, lazy vs eager init, API
  surface, instance scope, bench coverage, gate level, multi-thread
  bench validation, Close lifecycle.
- **Deferred forward:** NDPI Slide-level handle consolidation;
  sync.Pool migration; NDPI oneframe fast path (confirmed
  unprofitable during v0.28 brainstorm); JPEG-frame cache bounding;
  `WithScale != 1` integration. `tests/oracle/` build break stays
  pre-existing.
- **Bench reality:**
  - bench-ndpi: 251 Mpix/s single-thread (v0.27 was 243; ~3% diff
    is noise), 539 Mpix/s multi-thread (2.15× — masked by
    ReadRegion's fillWhite Go-side allocation).
  - bench-svs: 596 Mpix/s single-thread, **2121 Mpix/s
    multi-thread (3.56× single-thread)** — clean validation of the
    pool's deliverable on the slow path.
- **Design:** docs/superpowers/specs/2026-05-29-wsireader-v28-cross-format-decoder-pool-design.md
- **Plan:** docs/superpowers/plans/2026-05-29-wsireader-v28-cross-format-decoder-pool.md
- **Work branch:** feat/v0.28

## Previous milestone — v0.27 (shipped 2026-05-28)

- **Scope:** NDPI striped fast pixel path
  (decode-once-per-strip + blit). Closes the ~5× per-thread perf gap
  between wsireader and openslide on NDPI tile decode. Adds a
  decoded-pixel-frame LRU cache (`formats/ndpi.pixelFrameCache`,
  bounded `max(NumCPU, 16)` with promise-pattern population) plus a
  reusable long-lived decoder handle (`formats/ndpi.decoderHandle`)
  on `strippedImage`. `Slide.ImageDecodedTile` type-asserts on a new
  unexported `decodedTiler` interface; non-NDPI readers, non-striped
  NDPI levels, and `WithScale != 1` calls fall through to the v0.26
  path. Critical wrapper-delegation fix on `fileCloser`/`mmapCloser`
  so the type assertion finds the underlying `*ndpi.tiler`. Measured
  CMU-1.ndpi single-thread: 44.25 s → 8.03 s (44.1 → 243.1 Mpix/s);
  v0.27 is now 0.96× of openslide.
- **API additions:** none public. Internal: unexported `decodedTiler`
  interface; `internal/fastpath.ErrUnsupported` sentinel;
  `(*strippedImage).DecodedTile`, `(*tiler).ImageDecodedTile`,
  `(*fileCloser).ImageDecodedTile`, `(*mmapCloser).ImageDecodedTile`.
  `(*tiler).Close` now releases decoder handles (was no-op).
- **API breaks:** none. RawTile (compressed bytes API) bit-for-bit
  unchanged; `ScaledStrips`/`ReadRegion` inherit the speedup
  transparently.
- **Active limitations:** NDPI oneframe path
  (`internal/oneframe`, Hamamatsu-1.ndpi) still uses the v0.26 slow
  path through the dispatch fallback. RawTile + assembled JPEG-frame
  cache unchanged. `WithScale != 1` keeps the slow path per call.
- **Correctness bar:** `make test` green across 25 packages including
  the 104s fixture suite; new `TestNDPIFastPathPixelParity`,
  `TestNDPIFastPathConcurrent` (32-way fanout), cross-fixture
  `TestNDPIDecodedTilePathParity` (CMU-1, OS-2, Hamamatsu-1 all
  levels) all green; `make bench-ndpi` PASS at 243 Mpix/s (gate is
  ≥130). Plan execution included a foundational pre-gate (T1.1)
  that confirmed the design assumption (decode-then-blit ==
  crop-then-decode at the pixel level) before building anything.
- **Sealed Q-decisions** (per spec): see design doc §3 (10 sealed
  Qs). Q1 architectural lever; Q2 striped only; Q3 purely internal
  API; Q4 small bounded LRU; Q5 edge tiles keep current path;
  Q6 RawTile + JPEG cache unchanged; Q7 mutex-serialized single
  handle (pool deferred); Q8 type-assertion dispatch with
  `ErrUnsupported` fallthrough; Q9 single canonical RGB frame at
  frame resolution; Q10 `WithScale != 1` falls to slow path.
- **Deferred forward:** NDPI oneframe fast path (next obvious lever);
  tactical handle pooling for RawTile + ScaledStrips; JPEG-frame
  cache bounding; `WithScale` integration. Pre-existing
  `tests/oracle/` build break (v0.24 Level API drift) flagged as not
  v0.27 introduced.
- **Bench reality:** wsireader is now per-thread competitive with
  openslide on NDPI. wsitools' multi-thread `convert --to dzi/szi`
  inherits the win automatically through `ScaledStrips`.
- **Design:** docs/superpowers/specs/2026-05-28-wsireader-v27-ndpi-pixel-cache-design.md
- **Plan:** docs/superpowers/plans/2026-05-28-wsireader-v27-ndpi-pixel-cache.md
- **Work branch:** feat/v0.27

## Previous milestone — v0.26 (shipped 2026-05-26)

ScaledStrips iterator — the libvips-speed primitive that dzsave / tile-
server / region-extract tools consume. `*Slide.ScaledStrips` emits
horizontal strips of a slide scaled to a target resolution, with
internal parallel decode workers, per-iterator LRU tile cache, and
lookahead pre-fetch. Per-thread throughput inherits from
`Slide.ImageDecodedTile`, which v0.27 has now made competitive with
openslide on NDPI.

## Previous milestone — v0.20 (shipped 2026-05-20)

- **Scope:** Cross-format `Writer` typed field — closes R22.
  Adds `Writer string` to `wsireader.Metadata` carrying the
  file-producer identifier (distinct from `ScannerManufacturer`
  scanner-OEM and `ScannerSoftware []string` broader stack).
  Per-format population in all 10 readers (SVS canonical +
  Grundium detection from v0.18; NDPI; Philips; OME-TIFF
  promoting ome.creator; Leica SCN; BIF; IFE; SZI; Generic-TIFF
  with wsi-tools override; COG-WSI from WSIToolsVersion private
  tag 65084). 5 plan tasks single-batch execution. Pure-additive;
  no API or behavior breakage.
- **API additions:** `wsireader.Metadata.Writer string` typed
  field. No new sentinels, packages, or interface methods.
- **API breaks:** none.
- **Active limitations:** unchanged from v0.19. No new L items.
- **Deviations from upstream Python opentile** (canonical list at
  docs/deferred.md §1a): unchanged — v0.20 is a typed-field
  surfacing of values wsireader already reads.
- **Correctness bar:** make test green; TestSlideParity 40 fixtures
  green; TestCrossFormatMetadata extended with per-fixture
  `wantWriterContains` substring assertions (Aperio Image
  Library, Grundium Ocus, NanoZoomer, "4.0.3", Bio-Formats,
  iScan 1.1, GT450, 1.4.0 SCN, "Scan it", wsitools); all green.
  `make cover` ≥80% per package.
- **Sealed Q-decisions** (per spec): typed `Writer` (Q1);
  per-format population at the same site as existing
  ScannerSoftware logic (Q2); Properties keys retained
  backward-compat (Q3); converted-file semantics — writer is the
  converter, scanner attribution preserved (Q5); R23 derived
  bug filed for separate fix (out-of-scope).
- **Deferred forward:** R19 (bare DZI), R23 (re-apply v0.18 SVS
  detectWriter to Grundium-source COG-WSI). L19, L20, L23-L25,
  L26-L29, L30-L34, R4/R6/R9, R15.
- **R22 retired:** cross-format Writer typed field — shipped
  (see deferred.md §8n).
- **Bench reality:** no perf-axis work; pure metadata-surfacing
  milestone.
- **Design:** docs/superpowers/specs/2026-05-20-wsireader-v20-writer-typed-field-design.md
- **Plan:** docs/superpowers/plans/2026-05-20-wsireader-v20-writer-typed-field.md
- **Work branch:** feat/v0.20

## Previous milestone — v0.19 (shipped 2026-05-20)

COG-WSI support. Closed the user's two GH issues
([opentile-go#5](https://github.com/wsilabs/opentile-go/issues/5) generic-
TIFF WSI-tag awareness + integer-multiple pyramid ratio
relaxation; [opentile-go#6](https://github.com/wsilabs/opentile-go/issues/6)
dedicated `cogwsi` reader). New `formats/cogwsi/` package +
`internal/cog/` ghost-area parser + 8 typed WSI private-tag
accessors on `*tiff.Page` (tags 65080-65087). cogwsi wraps an
inner generictiff Tiler (Option A); validation at Open returns
`ErrNotConformantCOGWSI`. Added `wsireader.FormatCOGWSI`.
TestSlideParity grew 30 → 40 fixtures. R21 retired — plain
geospatial COG permanently YAGNI for wsireader.

**Patch v0.19.1 (shipped 2026-05-20):** coverage cleanup —
cogwsi 77.5% → 91.2%; szi 76.8% → 92.8%; oneframe 70.4% →
93.1% (new `internal/oneframe/oneframe_test.go` from scratch).
No API or behavior changes. Flagged `internal/oneframe.warm()`
as dead-code candidate.

## Previous milestone — v0.18 (shipped 2026-05-09)

SVS writer-vendor detection. Closes misattribution bug where
Grundium-written SVS files (and any other non-Aperio writer)
reported ScannerManufacturer="Aperio". v0.18 detects the actual
writer from ImageDescription first-line + TIFF Software/Make
tags; namespaces Properties keys per detected writer. Documents
recognized writer set explicitly. OME-TIFF audited (already
correct; docs extended). 3 plan tasks single batch.

## Previous milestone — v0.17 (shipped 2026-05-09)

Cross-format Metadata expansion — closes R20. Hybrid: typed
additions (MicronsPerPixel + per-axis X/Y; ImageDescription) +
Properties map[string]string for wsireader-canonical extensions
and vendor-namespaced passthrough. Every format reader updated
to populate the new fields. Format-specific Metadata structs
cleaned up per Q4 Option B.

## Previous milestone — v0.16 (shipped 2026-05-09)

Smart Zoom Image (SZI) reader. Closes R18. New formats/szi/ +
internal/dzi/ packages; wsireader.FormatSZI + wsireader.CompressionPNG
enums; mmap-aliased ZIP-entry tile fetch; szi.MetadataOf accessor +
szi.Metadata with VendorProperties map; 2 fixtures (CMU-1.szi +
scan_618_grundium 709 MB) wired into TestSlideParity (28 → 30).
Bare DZI (R19) still parked but pre-prepared via internal/dzi.

## Earlier milestones

- v0.15 (2026-05-08): Naming cleanup — AssociatedImage.Kind() →
  Type() (DICOM convention); generic-TIFF + Leica SCN emitted
  "macro" → "overview" (aligns with DICOM + Python opentile + 6
  sibling format readers). IFE preserves both. Breaking change;
  pre-1.0; sole-consumer sign-off.
- v0.14 (2026-05-08): Novel-codec milestone — generic-TIFF reader
  recognizes 4 new tile compression tag values (WebP / JPEG XL /
  AVIF / HTJ2K) produced by the user's wsi-tools transcoder. Plus
  a wsi-tools ImageDescription parser. Additive — no breaking
  changes.
- v0.13 (2026-05-08): Bandwidth-deduplication API — Level.TilePrefix
  + TileBodyInto + TileBodyMaxSize + wsireader.SpliceJPEGTile helper.
  Additive (no breaking changes).
- v0.12 (2026-05-07): Naming cleanup — striped→stripped; Format-
  Philips→FormatPhilipsTIFF; FormatOME→FormatOMETIFF; package
  renames formats/philips→philipstiff and formats/ome→ometiff.
  First milestone using subagent-driven-development skill.
- v0.11 (2026-05-06): Leica SCN reader; first real-fixture multi-
  channel; first multi-region "discontinuous scanning" reader.
- v0.10 (2026-05-06): generic-TIFF catch-all reader.
- v0.9 (2026-05-01): perf milestone — mmap default + TileInto +
  WarmLevel + splice template.
- v0.8: Iris IFE — first non-TIFF format.
- v0.7: Ventana BIF — first format beyond upstream coverage.
- v0.6: OME-TIFF — closes upstream Python opentile's format set.
- v0.5: Philips TIFF (third format).
- v0.4: NDPI completeness (L12 OOB-fill + L17 label crop).
- v0.3: polish, settled the public API shape.
- v0.2: NDPI + BigTIFF + associated images + Python parity oracle.
- v0.1: Aperio SVS tiled-level passthrough.

## Invariants

- **Don't gratuitously break the public API.** The sibling projects `wsitools` and `openscope` import this package directly ([[project_wsi_ecosystem]]), so renaming/moving/removing exported names breaks real consumers — coordinate such a change with the owner. Adding new exported names is always fine. (This is a practical consumer-compat note, not an API freeze: there is no v1.0 ceremony and no version-bump gate — refactor freely as long as the exported surface keeps working.)
- **Don't guess format behavior — read upstream.** This is a **direct port** of Python opentile (which delegates format details to tifffile). Whenever classification, layout, tag semantics, or edge-case handling is unclear: **read `imi-bigpicture/opentile` first, then `cgohlke/tifffile`**. Guessed behavior cost v0.2 five separate debugging cycles (NDPI IFD layout, NDPI metadata tag numbers, NDPI StripOffsets tag, NDPI striped vs. oneframe gate, APP14 byte values) — every one fixed by reading the actual upstream source. The v0.4 plan elevates this to a structural per-task `Step 0: Confirm upstream` action that the executor must run before any production-code edit. The rule: if you catch yourself reasoning from first principles about a WSI format quirk, stop and find the upstream code that handles it. Port directly, adapt for Go idioms, but preserve the logic.
- **No cutting corners; no active users yet.** Complete things we know are broken before moving on. When a bug is identified, the rule is: fix it, don't defer. Plan thoroughly for v0.3+ rather than race.
- **Architectural placement of ported logic:** format-specific quirks belong in the format package (`formats/ndpi/`, `formats/svs/`), not `internal/tiff`. `internal/tiff` stays a generic TIFF/BigTIFF/NDPI-IFD parser. Examples: NDPI page-series grouping, SVS ImageDescription quirks, Philips sparse-tile filling.
- **cgo is for codec decode only.** `internal/jpegturbo/` links libjpeg-turbo (the `tjTransform` lossless DCT-domain crops, and through the libjpeg API `jpegturbo.Frame`, which decodes an NDPI frame's coefficients once and crops each of its tiles byte-identically to `tjTransform`); it is the only codec linked under *every* `cgo` build. `decoder/jpeg2000` (OpenJPEG) and `decoder/{jpegxl,webp,avif,htj2k}` (libjxl/libwebp/libavif/openjph) are each disableable via a `no<codec>` build tag — `nojp2k`, `nojxl`, `nowebp`, `noavif`, `nohtj2k` (Linux CI builds `nohtj2k`; macOS + Windows CI build all six). `internal/openslideshim/` (build tag `openslidebench`) links libopenslide for the benchmark suite only. The one non-codec cgo dependency is **lcms2** for ICC→sRGB color management (`wsireader.WithSRGB` / `Slide.ToSRGB`, opentile-go#130): `internal/color`, linked through `decoder/all` and dropped by `-tags nolcms2` (or `nocgo`) like a codec, so importers that pick codec packages individually never link it. The separate `capi/` module uses cgo for the C ABI itself and passes `WR_DECODE_SRGB` through to that; the Python binding (`python/`) is pure ctypes over that library. Library importers never link capi. Raw-tile reads are pure Go except NDPI stripped/one-frame levels, the NDPI label, Philips sparse tiles and OME-TIFF one-frame levels, which crop/fill through libjpeg-turbo. Under `nocgo` / `CGO_ENABLED=0` every codec-dependent path returns an error wrapping `decoder.ErrCodecUnavailable` (tests skip on it via `internal/testutil.SkipIfNoDecode`) and the rest works. (`wsireader.ErrCGORequired` is the same value, so either name works.) The same six codecs build on Windows (x86-64) via vcpkg's `x64-mingw-static` triplet with a MinGW-w64 toolchain — the `integration-windows` CI job runs the full suite there (openjph is not an MSYS2 package, so vcpkg is the only MinGW HTJ2K path). See `docs/windows-dev.md`.
- **License: PolyForm Noncommercial 1.0.0** (Toby C. Cornish). Material derived from opentile (Apache 2.0, Sectra AB) and tifffile (BSD 3-Clause, Christoph Gohlke) is used under those licenses: keep their attribution in `NOTICE` and their texts in `third_party/` (license obligations — keep them even as the project grows independent), and credit any newly ported code the same way. Not affiliated with or endorsed by Sectra AB or the BigPicture project.
- **Parity with upstream is the correctness bar.** Upstream's pytest cases are ported to Go tests; a fixture-backed integration suite compares tile bytes against a committed snapshot. An opt-in `//go:build parity` harness that shells out to Python opentile is v0.2.
- **Lock-free hot path for metadata.** Parsed IFDs, per-tile offset/length arrays, and metadata are populated at `Open()` time and immutable thereafter. `Tile()` is safe to call concurrently from many goroutines — the shared-state caches in `formats/ndpi/stripped.go` (per-frame assembly cache) and `formats/ndpi/oneframe.go` (extended-frame cache) use double-checked locking and `sync.Once` respectively and produce byte-deterministic results regardless of which goroutine populates them first.

## Conventions

- Module path: `github.com/wsilabs/wsireader`
- Go 1.23+ (for `iter.Seq2`)
- `internal/tiff` and `internal/jpeg` are internal — both shaped for wsireader's needs, not general-purpose libraries. `internal/jpegturbo` is the only cgo package in the module.
- Format subpackages (`formats/svs/`, `formats/ndpi/`, …) are public; `formats/all` is the umbrella registration package
- `io.ReaderAt` + `int64` size is the core input (stdlib `*os.File` satisfies concurrent-use semantics)
- Public tile methods: `Level.Tile(x, y int)` returns raw compressed bytes; `Level.TileReader(x, y)` streams via `io.SectionReader`; `Level.Tiles(ctx)` is serial row-major via `iter.Seq2`
- **Spelling: a strip-organized TIFF level is `stripped`, never `striped`.** The TIFF spec word is `strip` (`StripOffsets`/`StripByteCounts`/`RowsPerStrip`), so the past participle is `stripped`; `striped` derives from `stripe` (a color band) and is the legacy v0.2 misspelling the v0.12 rename retired. The wrong spelling *looks* right, so it keeps creeping back into fresh identifiers/comments — don't reintroduce it. (Historical records — CHANGELOG, `docs/deferred.md §terminology`, milestone notes above — deliberately keep the old spelling verbatim.)

## Sample slides

Local slides live in `/sample_files/` (gitignored). **Not every machine has
all of them:** the list below is the full set the tests know about, from the
original dev machine. The Windows machine was set up from wsi-fixtures (the
CI corpus) plus links into `openscope/samples`, and a test whose slide is
absent skips with "fixture missing" / "not present", which is easy to miss.
Before relying on a format's local coverage, check the files are actually
there. Extra local samples: `P:\wsi_sample_files` and `openscope/samples`.
v0.6 fixture set:
- `sample_files/svs/CMU-1-Small-Region.svs` (1.9 MB, JPEG) — primary fixture
- `sample_files/svs/CMU-1.svs` (177 MB, JPEG) — full-slide fixture
- `sample_files/svs/JP2K-33003-1.svs` (63 MB, JPEG 2000 passthrough) — proves JP2K path works without a codec
- `sample_files/svs/scan_620_.svs` (270 MB, BigTIFF JPEG, Grundium) — full-walk fixture exercising L18 (no shared JPEGTables)
- `sample_files/svs/svs_40x_bigtiff.svs` (4.8 GB, BigTIFF JPEG, Grundium) — sampled fixture; first BigTIFF SVS in the suite
- `sample_files/ndpi/CMU-1.ndpi` (188 MB) — small NDPI fixture
- `sample_files/ndpi/OS-2.ndpi` (931 MB) — medium NDPI with multiple series + a Map page
- `sample_files/ndpi/Hamamatsu-1.ndpi` (6.6 GB) — **NDPI 64-bit offset extension**; sampled fixture; carries a Map page
- `sample_files/philips-tiff/Philips-1.tiff` (311 MB, 8 levels) — Hamamatsu-scanned, no associated images
- `sample_files/philips-tiff/Philips-2.tiff` (872 MB, 10 levels) — 3D Histech-scanned, Macro-only
- `sample_files/philips-tiff/Philips-3.tiff` (3.1 GB, 9 levels, BigTIFF) — Hamamatsu-scanned, Macro + Label
- `sample_files/philips-tiff/Philips-4.tiff` (277 MB, 9 levels) — Philips-scanned, exercises sparse-tile blank-tile path heavily
- `sample_files/ome-tiff/Leica-1.ome.tiff` (689 MB, 5 levels, BigTIFF) — single main pyramid + macro
- `sample_files/ome-tiff/Leica-2.ome.tiff` (1.2 GB, 6 levels × 4 main pyramids, BigTIFF) — multi-image OME; exercises the v0.6 multi-image deviation
- `sample_files/bif/Ventana-1.bif` (227 MB) — DP 200 spec-compliant; tifffile parity oracle target
- `sample_files/bif/OS-1.bif` (3.6 GB) — legacy iScan Coreo; sampled fixture
- `sample_files/ife/cervix_2x_jpeg.iris` (2.16 GB, 9 levels, JPEG) — first non-TIFF fixture; downloaded from Iris's public S3 bucket; original-download SHA256 `b080859913d2…`. Sampled fixture (cervix is too large for full-walk under the 5 MB per-fixture cap). **NOTE:** the S3 file ships a stale resolution header (opentile-go#81 — computed for a 4-layer max_scale=64 pyramid but the file is 9-layer max_scale=256); after downloading, make it conformant with `go run ./cmd/ifefixheader -appmag 40 -mpp 0.262968 sample_files/ife/cervix_2x_jpeg.iris` (this changes the SHA). The IFE resolution tests expect the patched header.
- `sample_files/szi/CMU-1.szi` (1.5 MB, 16 levels, JPEG) — canonical CMU-1 re-encoded as SZI by smartinmedia spec authors; first ZIP-backed fixture
- `sample_files/szi/scan_618_grundium_SZI.szi` (709 MB, 19 levels, JPEG) — Grundium-scanner-produced SZI; sampled fixture

## Commands

The Makefile bundles every gate. Prefer it over typing the env-var dance manually:

```sh
make test     # go test ./... -race -count=1
make cover    # ≥80% per package; WSIREADER_TESTDIR auto-set
make parity   # batched parity oracle vs Python opentile 0.20.0
make vet      # go vet ./...
make bench    # NDPI per-tile throughput regression gate
```

Direct invocations (when the Makefile-implicit env defaults aren't right):

```sh
# regenerate parity fixtures from real slides (walks svs/ and ndpi/)
WSIREADER_TESTDIR="$PWD/sample_files" \
  go test ./tests -tags generate -run TestGenerateFixtures -generate -v

# byte-parity vs Python opentile 0.20.0 with custom Python interpreter
WSIREADER_ORACLE_PYTHON=/private/tmp/opentile-py/bin/python \
WSIREADER_TESTDIR="$PWD/sample_files" \
  go test ./tests/oracle/... -tags parity -v
```

## Execution mode

Plan execution uses `superpowers:subagent-driven-development`: one fresh implementer subagent per plan task, followed by a spec-compliance review subagent and a code-quality review subagent. Tasks are batched 4–6 at a time; after each batch, execution halts for a controller checkpoint before the next batch begins.
