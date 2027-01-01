# Changelog

All notable changes to wsireader (formerly opentile-go) are recorded here. Format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) loosely;
versioning is semantic (`MAJOR.MINOR.PATCH`).

The single source of truth for "what was deferred and why" is
[`docs/deferred.md`](docs/deferred.md). This file is the curated
front-page summary; the deferred file has the full reasoning,
upstream references, and retirement audit per milestone.

Versions up to v0.67.0 were released as opentile-go. Their entries keep that
name, and their issue references are written `opentile-go#N`; that repository
is archived.

## [Unreleased]

## [0.106.0] — 2026-12-31

### Added

- **Ask whether a level is indexed, without indexing it** (#220 item 4, for
  OpenScope). `Level.IndexState` reads nothing and returns one of:
  - `IndexNotNeeded`: the file gives the tile positions. That is every level
    of every format but DICOM, and DICOM levels with an offset table or
    native Pixel Data.
  - `IndexBuilt`: indexed by an earlier read, or from the frame-index cache
    at open.
  - `IndexNeeded`: the first tile read, `TileMaxSize`, `TileLocation` or
    `Warm` reads every frame's item header first; also while that runs.
  - `IndexFailed`: indexing ran and failed, because the file is damaged or
    couldn't be read at that moment. Reads of the frames it covers fail
    until the slide is opened again.

  A level stored as a concatenation reports failed if any part failed, else
  needed if any part needs it. A viewer that indexes slides ahead of time
  skips the levels that aren't needed and can show its progress. **C API
  2.11:** `wr_level_index_state` and `WR_INDEX_*`.
- **Stop indexing a level partway** (#220 item 5, for OpenScope).
  `Level.WarmContext(ctx)` is `Warm` stopped when `ctx` is done. A DICOM
  level's walk of its item headers checks `ctx` before each read.
  - **Stopped partway:** it returns `ctx`'s error and leaves the level
    `IndexNeeded`. Nothing is recorded or cached for the instance it was
    walking, and the next read or `Warm` starts that instance over
    (decided). The files of a concatenation already walked keep their index.
  - **Readers waiting on it:** a tile read waiting for the stopped walk
    walks the level itself.
  - **Other formats:** their `Warm` isn't stopped once begun. A `ctx` already
    done returns its error before any reading.
  - **C API 2.11:** `wr_level_index(level, &cancel)` indexes a level that
    needs it, checking `cancel` about every 2 ms, and returns at once for any
    other level; another thread sets it to stop, for instance before
    `wr_close`, which waits for calls in flight.
    It returns the new `WR_ERR_CANCELLED` (-13), which `context.Canceled`
    and `context.DeadlineExceeded` now map to.
  - **Measured** on the WG-26 Pramana series' level 0 (116,000 frames): a
    walk with a deadline of 20, 50 or 200 ms returned within 1 ms of it.
    The next `Warm` indexed the level in full, in 560 ms with the file in the
    OS file cache.

### Fixed

- **`Level.Warm` no longer fails on uncompressed DICOM levels.** It walked
  native Pixel Data as if it held item headers, and returned "unexpected
  item tag". Native frames need no index, so `Warm` now skips them. Found
  in review: the new docs point callers to `Warm`.

## [0.105.0] — 2026-12-31

### Added

- **DICOM frame indexes outlive the slide** (#220, for OpenScope).
  - **Why:** a level whose instance has no usable offset table is indexed on
    its first tile read by walking every frame's item header, which reads
    the whole file. The index was lost on close, so OpenScope's Gallery,
    which closes and reopens slides, indexed each one again on every switch.
  - **Now:** a walked index stays in a process-wide cache after the slide
    closes. Opening the same file again reads back three item headers rather
    than every frame's, and `Level.KnownTileMaxSize` (C: `wr_level_info_get`'s
    `tile_max_bytes`) is known at open.
  - **Reuse:** an entry is keyed by the file's absolute path, size and
    modification time. The SOP Instance UID and transfer syntax must also
    match, and the item headers of the first, middle and last frames, and
    the sequence delimiter after the last, are read back before it is used.
    Otherwise the entry is dropped and the level indexed again. A UID alone
    isn't the key: files sharing one can differ in their encoding (#15).
    `Validate` still walks the items itself.
  - **Memory:** 4 bytes per frame, at most 64 MiB by default, least recently
    used dropped first.
  - **Controls (decided: process-wide, on by default):**
    `dicom.SetIndexCacheMemory` (0 turns the cache off, a negative value
    restores the default), `dicom.IndexCacheMemory`, `dicom.ClearIndexCache`
    and `WSIREADER_DICOM_INDEX_CACHE_MEMORY` (bytes). **C API 2.10:**
    `wr_dicom_index_cache_memory_set`, `wr_dicom_index_cache_memory_get` and
    `wr_dicom_index_cache_clear`.
  - **Measured** on a WG-26 Pramana series (9 levels, 116,000 frames at
    level 0): the first tile of every level took 830 ms with the file in the
    OS file cache, and 0.5 ms in total when the series was opened again. Open time is
    unchanged, and the indexes take about 0.8 MB.
  - **On disk, opt-in (decided):** `dicom.SetIndexCacheDir(dir)` also
    writes each index to a folder, one file per instance, so other processes
    using the folder skip the walk too: a viewer can index slides ahead of
    time, and its next session opens them indexed.
    - **The folder:** `dicom.DefaultIndexCacheDir` gives the per-user one,
      `<user cache folder>/wsireader/dicom-index` (`%LocalAppData%` on
      Windows). It is created if missing, for the user only where Unix
      permissions apply (on Windows it takes its parent's). The cache
      deletes only its own files, never anything next to a slide.
    - **Entries:** checked as in memory, and deleted when they fail any
      check: damaged, for another file, or failing the read-back. One that
      can't be checked just now, as on a network drive's hiccup, is kept.
      Each is written to a temporary file and renamed, so another process
      never reads half of one.
    - **What a folder shows:** no path or UID in readable form. The file
      name is a hash of the slide's path, and the entry a hash of the path,
      UID, transfer syntax, size and modification time, then 4 bytes per
      frame and a CRC-32C. Someone who can read the folder and knows a
      slide's path can still tell that it was cached, and when it was last
      opened.
    - **Limit:** 256 MiB by default (`dicom.SetIndexCacheDisk`), least
      recently used deleted first, never the entry just written. A process
      scans the folder on its first write, then when its own writes may have
      reached the limit or 10 minutes have passed, so other processes'
      entries can take the folder past the limit for a while.
      `dicom.ClearIndexCache` empties the folder too.
    - **Environment:** `WSIREADER_DICOM_INDEX_CACHE_DIR` and
      `WSIREADER_DICOM_INDEX_CACHE_DISK` set the defaults.
    - **C API 2.10:** `wr_dicom_index_cache_dir_set`/`_get`,
      `wr_dicom_index_cache_default_dir`, `wr_dicom_index_cache_disk_set`/
      `_get`.
    - **Measured** on the same series: a second process opened it with every
      level indexed and read its first tiles in 0 ms in total. Reading the 9
      entries (622 KB) added a few ms to the open.
  - A query for whether a level is indexed, and a way to stop indexing
    partway, follow in their own changes.

## [0.104.0] — 2026-12-31

### Fixed

- **Lanczos enlargement narrowed the kernel** (#212).
  - **The bug:** enlarging, Lanczos divided each source pixel's distance
    by the scale, which narrowed the kernel by the enlargement factor.
    From 1.5× to 6×, a smooth signal came out 6–23 levels off. Past 6×,
    outputs between source pixels got no weight and were black: a 50 × 50
    region read onto 400 × 400 had 65,940 black pixels where the slide
    isn't dark.
  - **Who saw it:** any Lanczos read with an enlarged axis, in
    `resample.Image`, `ImageInto` and `PartInto`, `ReadRegionScaled`,
    `ScaledStrips` and `RenderComposite`.
    - OpenScope's fluorescence snapshots enlarge 2–4× when zoomed in.
    - An output whose aspect differs from its region's enlarges one axis.
      The level and codec scale are chosen by the other axis.
    - Rounded output sizes, such as DZI levels and fitted overviews, can
      enlarge one axis by a hair when the other matches the level's factor
      exactly.
  - **The fix:** when enlarging, the kernel keeps its width of 3 source
    pixels and interpolates them. A smooth signal now stays within about 1
    level at every factor. Reductions are unchanged.
  - **What changed (hash gates):**
    - **`ImageInto`, 2,000 cases against v0.103.0:** only Lanczos cases
      with an enlarged axis changed, 364 of 368. The other 4 enlarge a
      source 1 pixel wide. No other kernel changed, nor any reduction.
    - **179 local slides, 1,807 scaled reads.** One axis was enlarged by
      a hair here:
      - thumbnails: 1 of 344 changed, 1,991 bytes by 1;
      - DZI-sized whole-slide strips: 45 of 720 changed, and the 16
        checked differ by at most 2 levels.
    - **Real enlargements changed as expected:**
      - fitted overviews of images smaller than the read: 13 of 360 (test
        crops of 1000 × 1000 and less, and small fluorescence series);
      - composites of such images: 5 of 16;
      - a region read at another aspect: 116 of 180, by up to 69 levels in
        the four checked.
    - Twelve golden hashes are re-recorded: the six Lanczos enlargements
      and their naive-reference twins.

- **A forced `WithStripIDCTScale` gave wrong pixels on codecs that can't
  scale** (#214).
  - **The bug:** the option's doc says codecs that can't scale ignore it,
    but `ScaledStrips` took the forced scale on any level. Its geometry
    assumed tiles decoded at 1/s, while Deflate, LZW, raw, WebP, JPEG XL,
    AVIF, PNG and BMP decode them at full size. On XT375 at a quarter of its
    size, a forced 2 or 4 gave 97,772 of 97,800 samples wrong, with no
    error.
  - **The fix:** the forced scale applies only to JPEG, JPEG 2000 and HTJ2K
    levels; on the others the strips are those of scale 1. A value other
    than 0, 1, 2, 4 or 8 is now an error on every codec. JPEG already
    failed one at the first tile decode.
  - The default (auto) was never affected, and no consumer forces the
    scale: wsitools, OpenScope, the C API and Python leave it on auto.

### Changed

- **Scaled reads enlarge at most 64× per axis** (#212). `ReadRegionScaled`,
  `ScaledStrips` and `RenderComposite` refuse more than 64 output pixels
  per level-0 pixel on an axis, with an error matching
  `decoder.ErrUnsupportedScale` (C: `WR_ERR_UNSUPPORTED`).
  - **Why 64×:** real reads stay far below it. OpenScope's snapshots
    enlarge at most its 2× zoom times the display's pixel density, and
    wsitools never enlarges.
  - The kernels are correct past 64× too: the bound only refuses reads no
    caller makes. `resample` itself has no bound.

### Tests

- **`TestScaledReadsTooFarPastTheSlide` allows 30 s under the race
  detector** (#221, after #211). Its slowest case, Box reading the
  2^22-pixel square, takes about 1 s, and 5.5 s under `-race` on the
  Windows dev machine, so the 5 s limit failed every `-race` run there.
  Under a sanitizer the limit is now 30 s; without one it stays 5 s.

## [0.103.0] — 2026-12-31

### Fixed

- **`ScaledStrips` resampled each strip on its own** (#211).
  - **The bug:** each strip's source window started at a truncated row and
    column and took one extra row and column, and the whole window was
    resampled onto the strip. For every kernel the output was stretched by
    about one source pixel and changed with the strip height.
    - On a 2048 × 2048 JPEG region without codec scaling, 50–60% of bytes
      differed from the same kernel on the full-resolution region, by up to
      63–133 levels at edges. Box at 2× wasn't exact either.
    - Lanczos is the default, so everything built on `ScaledStrips` was
      affected (DZI and SZI conversion, thumbnails, scaled regions), since
      it shipped in v0.26.
  - **The fix:** a region gets one mapping per axis, and each strip
    resamples its part of it, from the source pixels the mapping names (the
    new `resample.PartInto`). The strips join into exactly the image one
    resample makes, whatever their height. From level 0 without codec
    scaling, that is `resample.ImageInto` of `ReadRegion(region)`, for
    every kernel.
  - **Reduced levels** (decided by the user): a level whose size is level
    0's divided by a whole number n, rounded either way, maps by exactly n.
    - Its pixels then line up with level 0's. On CMU-1.svs (8228 rows =
      32914 / 4 rounded down), dividing by 4 registers best against level
      0, where the size ratio was 0.25 level px off mid-slide. BIF and MRXS
      place their tiles at exactly 2^i.
    - A level smaller than its own factor fits more than one whole number:
      CMU-1.tiff's 179-pixel level 8 is 46000 / 256 rounded down and
      46000 / 257 rounded up. It takes the next finer level's number times
      the whole-number step between the two. Of 932 levels on 221 local
      slides, this settles 34, each at its pyramid's 2^i or 4^i, where
      rounding the size ratio drifted by up to a level pixel.
    - Any other level maps by its size over level 0's. A reader's
      `Downsample` is from the widths alone for most readers.
    - Scaled reads choose their level by the same factors. By `Downsample`,
      an exact 4× read skipped a level 4737 / 1184 = 4.0008 wide. The
      public `BestLevelForDownsample` still goes by `Downsample`, so it can
      name a different level from the one a scaled read uses, finer or
      coarser.
    - A level rounded down covers a little less than the slide. A region
      of only the level-0 lines past its last pixel reads that pixel.
  - **`ReadRegionScaled`** uses the same mapping and gives the image
    `ScaledStrips` gives. Without codec scaling it truncated a region's
    origin and size on a reduced level, which put 5,089 samples of one
    test region up to 89 levels away from where they belong.
  - **Past the slide's edge,** a region's outside reads as background, as
    in `ReadRegion`, and only output pixels that read the slide are
    resampled. `ScaledStrips` used to stretch the inside over the whole
    output. `ReadRegionScaled` of a rectangle entirely outside the slide
    returns `ErrRegionEmpty` on every path, as documented; with codec
    scaling it returned background. `RenderComposite` of such a rectangle
    renders black on every plane, as its documentation says
    (out-of-image pixels are 0; decided by the user); it failed with
    `ErrRegionEmpty` on planes without codec scaling.
    - Only the slide's pixels are read and held, however far past the
      slide a region reaches: each output adds the background's share
      from its kernel weights (the new `resample.Part.Background`).
      Holding the background as pixels, a region 30 times the slide's
      size onto 2 × 2 took 271 MB, where v0.102.0 took 4 MB.
    - A region more than 2^50 pixels from the slide is an error. One
      2^62 pixels wide panicked.
    - A Lanczos read so far past the slide that matching a padded source
      would take more than 2^26 multiply-adds of background per piece is
      an error, returned at once: a 2^22-pixel square onto 8 × 8 took 9 s,
      and a 2^25-row region onto 2220 × 2 minutes. The other kernels still
      read it. Regions up to 100 times the slide's size stay well under it.
    - An unknown kernel is an error even when the read is a copy at
      scale 1.
  - **What changes:** every scaled read except a copy (scale 1, or a
    level's own area at its size) changes slightly. `resample.ImageInto`
    is unchanged: byte-identical on 2,000 cases of every format, kernel
    and size pair, and on 22,964 random cases in the review. An empty
    source now returns an error instead of panicking.
  - **Checked:**
    - new gates on CI fixtures, which fail on v0.102.0;
    - the background read is byte-identical to a padded source on 3,000
      random pieces and 40,000 that round on exact halves, of every format
      and kernel, on the default amd64 build and at GOAMD64=v3 (whose fused
      multiply-adds the RGB Lanczos kernels share, as on arm64);
    - every mutation caught;
    - five rounds of independent review.
  - **Found, not fixed:** Lanczos enlargement past 6× gives black pixels,
    on v0.102.0 too (#212).

- **`wr_level_info_get` indexed every frame of a DICOM level with no offset
  table** (#213, for OpenScope).
  - **The bug:** it filled `tile_max_bytes` by walking every frame's item
    header, which the frame index otherwise leaves for the level's first
    tile read. OpenScope calls `wr_level_info_get` for every level at open
    and never reads `tile_max_bytes`. On a WG-26 Pramana series (level 0:
    116,358 frames in a 1.2 GB instance), level 0 took 607 ms from the disk
    cache and 5.9 s cold, so the slide took about 0.9 s to open in
    OpenScope.
  - **The fix:** `wr_level_info_get` reports `tile_max_bytes` as 0
    (unknown, as documented) for such a level until its frames are
    indexed, by its first tile read or the new `wr_level_tile_max_bytes`.
    Listing that series' 9 levels now reads nothing past the open (96 ms).
    Every other level, DICOM with an offset table included, reports
    `tile_max_bytes` as before. Go's `Level.TileMaxSize` is unchanged.

### Changed

- **`resample.Box` is the exact area average at every ratio** (#200, for
  wsitools). Each output pixel is the mean of the source area it covers,
  a source pixel on its border weighted by the part of it inside, with one
  rounding. It averaged whole pixels only, so at 3.33× its boxes were 3 or
  4 pixels wide.
  - **Unchanged where every output covers whole pixels** (a whole-number
    ratio on both axes, 2×, 4×, 8×): the same integer arithmetic, byte for
    byte. Other ratios go through the separable weighted kernels Lanczos
    uses, with area weights, background reads included.
  - **Quality, measured on a 2048 × 2048 zone plate** (RMS levels, as in
    #200):

    | Shrink | Box blur before → after | Box aliasing before → after | Lanczos blur, aliasing |
    |---|---|---|---|
    | 1.5× | 36.2 → 11.2 | 46.0 → 27.3 | 1.3, 27.8 |
    | 2.5× | 22.1 → 9.1 | 27.9 → 19.4 | 1.2, 7.0 |
    | 3.33× | 17.9 → 8.4 | 17.4 → 13.1 | 1.2, 4.3 |
    | 2×, 4×, 8× | unchanged | unchanged | |

    Lanczos stays the default; Box doesn't overshoot at edges.
  - **Speed:** unchanged at whole-number ratios; at others, 1.3–1.9× the
    old Box's time for Gray8 and Gray16 and 2.6× for RGB8 (2048 × 2048
    sources).
  - **`ScaledStrips` with Box** equals the exact area average of the
    full-resolution pixels without codec scaling, and is within 0.01
    levels on average with it (a 4096 × 4096 CMU-1.svs region at 1.5×,
    2×, 2.5× and 3.33×).
  - **Reads far past the slide** with Box at a ratio that isn't a whole
    number take the weighted kernels' background bound (#211).
  - **Checked:** against exact integer arithmetic for every 1-D size pair
    up to 40, and a 2-D 16-bit reference; the 2,000-case hash gate changed
    only Box cases at ratios that aren't whole numbers (437 of 482; none
    of the 18 whole-ratio ones, nor any other kernel's).
  - Error messages no longer say "resample:" twice.

### Added

- **`Level.KnownTileMaxSize`** (#213): `TileMaxSize` when finding it reads
  nothing more from the file, else 0, false.
- **C API 2.9:** `wr_level_tile_max_bytes` returns a level's
  `tile_max_bytes` even where `wr_level_info_get` reports 0, indexing the
  level if it has to (#213).

- **`resample.Axis`, `FullAxis`, `Part`, `PartInto`, `PartIntoContext`
  and `Axis.Needs`** (#211): resample an output in pieces that join into
  exactly the image one call makes. An `Axis` can start and end inside
  source pixels. With `Part.Background`, a piece's source holds only the
  pixels there are, and the rest read as that pixel.

## [0.102.0] — 2026-12-30

### Added

- **DICOM: `Validate` warns when a JPEG XL instance's Photometric
  Interpretation contradicts how its frames are coded** (for
  WSILabs/wsitools#230, after #181 and #189).
  - **Why a warning:** JPEG XL decoders ignore the label (PS3.5 8.2.15), so
    such a slide reads the same in wsireader. A copier that keeps the label
    passes it on, and other validators may trust it.
  - **New check code:** `CheckPhotometricMismatch` (`photometric-mismatch`),
    always a Warning. One finding per instance: levels at their pyramid and
    level, labels, overviews and thumbnails at −1/−1, rolled up as #189's
    are.
  - **Flagged,** for a three-sample instance under `.110`, `.111` or `.112`
    labeled:
    - RGB, its first frame coded in XYB. Whether that is valid is unsettled,
      so the message states the facts only. The dcmjs sample
      (`formats/dicom/testdata/jxl/jxl-dcmjs-xyb/`) is one;
    - RGB, coded in YCbCr. PS3.3 C.8.12.4.1.5 says RGB "is not used when the
      compressed components are actually YBR";
    - XYB, coded in RGB or YCbCr;
    - YBR_FULL_422, coded in RGB or XYB;
    - YBR_FULL_422 under `.110` or `.112`. PS3.5 Table 8.2.15-1 allows it
      for three samples only under `.111`. This needs no frame.
  - **Not flagged:** a coding the header walk can't tell (a color space only
    an ICC profile names, CMYK, frames coded differently, headers it can't
    read), other labels (YBR_FULL, YBR_ICT, YBR_RCT, MONOCHROME2, ...),
    one-sample images, other transfer syntaxes, and chroma subsampling
    (4:2:0 under YBR_FULL_422 is common practice).
  - **How:** only each instance's first frame is read, and its headers
    walked without decoding. The decision `Inspect` makes moved to
    `internal/codestream` (`JXLCodedColor`), so `Validate` makes it the same
    way from the headers alone: on all 120 JPEG XL files in the repository,
    both give the same answer. `Inspect`'s output is unchanged.
  - **Checked:** of the committed JPEG XL samples, only the dcmjs series is
    flagged, on both levels and the thumbnail. Copies relabeled, or with
    their transfer syntax changed, give each case once; 20 mutations of the
    check were caught by the tests.
  - **Gate:** on the 213 local DICOM series that list, `Validate` gives the
    same findings as before plus 8 warnings, all on XYB frames labeled RGB:
    the dcmjs series (the committed copy and a local one) and a local copy
    of the wsitools set from before #193 remade it. Four more folders can't
    be listed by either build, because of a separate bug with Extended Offset
    Tables (#202).

### Fixed

- **DICOM: explicit-VR instances with an Extended Offset Table list and
  open** (#202). Released versions failed them in three ways: listing ran
  out of memory, a series was left out without an error, or a series listed
  but failed to open ("no VOLUME level in series").
  - **Cause:** the dataset parser, `github.com/WSILabs/dicom` up to
    `v1.1.0-wsilabs.2`, read Explicit VR OV, SV and UV with a 2-byte
    length. PS3.5 Table 7.1-1 gives two reserved bytes and a 4-byte length.
    Large instances need an Extended Offset Table (7FE0,0001, VR OV) for
    offsets past 4 GiB. After one, the parser lost sync and declared values
    of hundreds of megabytes. The header walk reads the standard's layout,
    so #133's rule, that the parser sees only lengths the walk checked,
    didn't hold.
  - **Fix:**
    - **The parser:** moves to `v1.1.0-wsilabs.3`, which cherry-picks
      upstream PR 398 (WSILabs/dicom#1).
    - **The table:** wsireader no longer hands the parser the Extended
      Offset Table, which the walk reads itself.
    - **Other VRs:** the walk asks the linked parser how it reads each VR,
      once per VR. A top-level element the parser would misread is cut from
      what it sees. One inside a sequence or in the file meta group can't be
      cut, so the instance is refused. Every version reads "NA", which is no
      VR, with a 4-byte length.
  - **Gate:** over the 214 local DICOM folders:
    - 219 series list, up from 213. None fails to list; 4 folders did.
    - 3 more series open.
    - The only new finding: a 3DHISTECH thumbnail's swapped Total Pixel
      Matrix (#87), in a series that now reads.
    - No local file has OV, SV or UV inside a sequence.
  - **Tests:**
    - synthetic instances whose misread bytes declare 64 MiB: an Extended
      Offset Table, which failed with the old parser, and "NA" elements at
      the top level, without Pixel Data, as a Per-Frame Functional Groups
      Sequence and inside a sequence, which fail on the old code with any
      parser;
    - the walk's cuts and the parser's view, checked directly;
    - the parser's layout for every standard VR;
    - a `FuzzOpenDICOM` seed with an Extended Offset Table.
  - **Found on the way:** the independent review found five more headers
    that the walk and the parser read differently in crafted files (#203,
    below).
- **DICOM: crafted headers can no longer make the parser allocate up to
  4 GiB** (#203, found by the reviews of #202 and of this fix). The header
  walk and the dataset parser read some headers differently. So the parser
  read lengths the walk never checked, and a file of a few hundred bytes
  could allocate 64 MiB to 4 GiB; some ended the process with an
  unrecoverable "out of memory". Since v0.69.0.
  - **Refused, all malformed:**
    - a delimiter whose length isn't 0 (PS3.5 §7.5). The parser reads the
      length as a value's, or in Explicit VR as a VR and a length;
    - a 2-byte length of 0xFFFF, which the parser takes for an undefined
      length. No value has an odd length;
    - an item or delimiter tag where a data element belongs. The walk
      skipped its value, and the parser descends into it;
    - an undefined length the parser doesn't read as a sequence of items.
      In Implicit VR it takes the VR from its dictionary: a DA of undefined
      length allocated 4 GiB, and an OB or nested Pixel Data was read as raw
      items. It also reads Pixel Data by tag whatever the VR. The walk now
      asks the parser's own `tag.GetVRKind`;
    - an undefined length in the file meta group;
    - a second Transfer Syntax UID, or one that isn't a plain UID. The
      parser takes the first, trims both ends and splits on backslashes,
      the walk took the last: a leading space, a second value or a second
      element made the parser read the whole data set under another syntax
      (Implicit for Explicit VR, or Big Endian), which voided every length
      the walk had checked.
  - **UN of undefined length:** it holds Implicit VR (PS3.5 §6.2.2), which
    the parser reads as the file's syntax.
    - **Cut:** a private one at the top level, so such files now parse.
    - **Refused:** a standard tag written that way, as the parser's error did
      before. Cutting would lose its contents, such as Shared Functional
      Groups' pixel spacing. Also refused: one inside a sequence.
    - **Left alone:** an empty one, with no items or only empty ones, which
      both read the same.
  - **The Per-Frame Functional Groups Sequence:** every one is now cut from
    what the parser sees, not only the last. Inside it, the walk and
    `readFramePositions` allow what only the parser misreads, such as a
    nested UN of undefined length. A sparse instance without Pixel Data has
    its positions read by `readFramePositions` too.
  - **Accepted:** a zero-length Item Delimitation Item ending a
    defined-length item. It isn't conformant, but both read it alike.
  - **Skipped:** Pixel Data nested in a sequence, such as an Icon Image, was
    decoded at its declared size. It is now skipped.
  - **Gate:** every local DICOM folder lists and opens as before: 214
    folders, 219 series, identical findings.
  - **Tests:**
    - every refused layout fails on the old code; two of them allocated
      4.3 GB and 67 MB there;
    - the files that must still open, among them sparse Per-Frame groups with
      nested UNs, fail on this fix before the second review;
    - eighteen mutations, one per check, all caught;
    - the VR the walk assumes in Implicit VR, checked against the parser's;
    - a `FuzzOpenDICOM` seed with a private UN of undefined length and an
      Icon Image.

- **DICOM: listed and opened instances no longer stay in memory** (#205,
  found by the survey of the upstream parser's issues). Every DICOM
  instance wsireader listed or opened kept its whole parsed header alive
  for the life of the process, ICC profile included: about 13 MB per
  instance on a GT450 series.
  - **Cause:** the parser's `Dataset.FindElementByTagNested` ranges over a
    channel fed by a goroutine and returns on the first match, leaving the
    goroutine blocked for good. `ParseInstance` called it for the ICC
    profile, objective power, pixel spacing and spacing between slices.
  - **Fix:** wsireader searches the dataset itself, in the same depth-first
    order, with no goroutine.
  - **Checked:** 20 parses of a synthetic instance left 20 goroutines behind
    on the old code and none now. On all 1,650 local DICOM files, the new
    search finds the same element as the parser's for each of the four
    attributes (6,600 lookups).

### Changed

- **The DICOM parser moves to `github.com/WSILabs/dicom` v1.1.0-wsilabs.4,**
  the first release of the fork as the maintained parser (upstream merged
  one change in 2026).
  - **What's in it:**
    - every declared length is checked against the bytes left before
      anything is allocated, deflated input included. This is a second guard
      behind wsireader's header walk (#203);
    - nesting is limited to 64;
    - malformed values return errors instead of panicking;
    - `FindElementByTagNested` no longer leaks (#205);
    - Thai and Latin-9 character sets decode;
    - truncated input is an error rather than a shorter data set.
  - **Where it comes from:** most of the bounding is from TravvDX/dicom
    (Marc Akbar, MIT); `WSILABS-FORK.md` in the fork lists every change.
  - **JPIP Referenced Deflate refused:** the parser now inflates the two JPIP
    Referenced Deflate transfer syntaxes (1.2.840.10008.1.2.4.95 and .4.205),
    as the standard says, so the walk refuses them as it refuses Deflated
    Explicit VR. It would otherwise check bytes the parser never reads as
    elements. Such an instance references its pixels elsewhere, so there was
    nothing to read.
  - **Checked:**
    - every local DICOM file (1,715) parses to the same dataset as with .3;
    - the DICOM gate over every local series is unchanged;
    - NEMA WG-26's new Extended Offset Table case reads the same on both:
      CPTAC-AML C3L-01187-41 (CC BY 4.0), 9.4 GB at level 0, offsets past
      4 GiB. All 420,000 tiles of its copy with the table, which is also a
      BigTIFF file, match the copy without one.

- **A UN of undefined length is read, not refused** (WSILabs/dicom
  v1.1.0-wsilabs.5).
  - **The parser:** it now reads a UN of undefined length as Implicit VR
    Little Endian in any transfer syntax (PS3.5 §6.2.2), as the walk does.
  - **The walk:** it asks the parser once whether it reads UNs that way
    (`parserReadsUN`). If it does, the walk no longer refuses a standard
    sequence written as UN or a UN nested in a sequence (#203).
    - A standard sequence written as UN, such as Shared Functional Groups
      from a converter with an old dictionary, now opens with its contents,
      Pixel Spacing included.
    - A private top-level UN is still cut: it holds nothing wsireader reads.
  - **Nested search:** it skips private sequences, so a standard attribute
    copied into one can't win over the real one. No local instance takes a
    value from one (1,711 measured).
  - **Also in .5:** a delimiter's nonzero length is ignored, and a 2-byte
    0xFFFF length is an error; the walk already refused both.
  - **Checked:**
    - all 1,726 local DICOM files parse identically to .4;
    - the DICOM gate over 222 local series is unchanged;
    - an independent review.

## [0.101.0] — 2026-12-29

### Added

- **`Validate` warns on SVS and OME-TIFF levels in codecs those formats
  don't define** (#198, for WSILabs/wsitools).
  - **Why:** since #195 the SVS and OME-TIFF readers decode levels stored
    as WebP (TIFF compression 50001), JPEG XL (50002), AVIF (60001) or
    HTJ2K (60003), which wsitools writes into archives only with
    `--allow-nonconformant`. Other readers refuse such files, but
    `Validate` reported nothing.
  - **New check code:** `CheckNonstandardCompression`
    (`nonstandard-compression`), always a Warning, since wsireader reads
    the slide. One finding per level, at its pyramid and level; a
    pyramid's planes share it, its `Count` the number of planes.
  - **Measured** (black-box, on files made from CMU-1-Small-Region):

    | Level 0 compression | OpenSlide 4.0.1 | Bio-Formats 9.0.0 |
    |---|---|---|
    | JPEG (control) | reads | reads |
    | Deflate (8), SVS | reads | reads |
    | JPEG 2000 under 34712, SVS | refuses | reads |
    | 50001, 50002, 60001, 60003 (SVS; 50002 also OME-TIFF) | refuses at open ("Unsupported TIFF compression: N") | refuses ("Unable to find TiffCompression with code: N") |

  - **Not flagged:** Deflate (8, 32946), which both read (measured with 8);
    JPEG 2000 under 34712 in SVS, which Bio-Formats reads and no known
    writer uses. Generic TIFF and COG-WSI define no codec list, and these
    archives keep their associated images in the original codecs, so neither
    is checked.
  - **Gate:** `ValidateFile` over the 91 local SVS and OME-TIFF files (73
    and 18) gives the same findings before and after, plus 13 new
    warnings, all on the 8 files that use one of the four codes: wsitools'
    JPEG XL archives of CMU-1-Small-Region (SVS and OME-TIFF) and 239551,
    its HTJ2K OME-TIFF archive of CMU-2, and four test conversions
    (WebP, AVIF and HTJ2K SVS, JPEG XL OME-TIFF). The Deflate and 34712
    conversions get none. Over every local TIFF (130 files, COG-WSI and
    generic TIFF archives included) nothing else changed.

### Tests

- **`TestOutOfMemory` no longer fails at random on Linux** (#197, after #161).
  On Linux, libjxl is built without C++ exceptions and leaks what a failed
  decode held. After the three failed spline decodes, the child's 256 MiB
  cap could be almost reached (170, 218, then 254 MiB on CI's libjxl
  0.11.1), and the real tile decoded after them failed: once in four Linux
  runs since #161 added a refused `Decode` to the child. The child now
  raises the cap to 256 MiB above what is committed before that last
  decode (new `testutil.RaiseMemoryLimit`; on Linux, `LimitMemory` now
  leaves the hard limit as it was). Windows frees what a failed decode
  held, which the test checks, so its cap stays.

## [0.100.0] — 2026-12-29

### Fixed

- **SVS and OME-TIFF read wsitools' archive codecs** (#195, for
  WSILabs/wsitools#215). wsitools writes WebP (TIFF code 50001), JPEG XL
  (50002), AVIF (60001) and HTJ2K (60003) levels into an SVS or OME-TIFF
  only with `--allow-nonconformant`, as an archive to restore later. The
  generic TIFF and COG-WSI readers decoded those levels, but the SVS and
  OME-TIFF readers reported them as `CompressionUnknown` and couldn't
  decode them. Both readers now map the same codes as generic TIFF: SVS
  also gains Deflate (8, 32946) and JPEG 2000 under its registered code
  (34712).
  - **Measured:** every tile of wsitools' JPEG XL archives of
    CMU-1-Small-Region (SVS and OME-TIFF) and of 239551 (SVS, three
    levels) decodes, with the same pixels as the COG-WSI archive. A
    wsitools HTJ2K OME-TIFF archive of CMU-2 decodes on all four levels.
  - **Nothing else changes:** of 66 local SVS files and 21 OME-TIFF
    files, only that HTJ2K archive uses a newly mapped code.
- **libjxl's allocations outside its memory budget are bounded** (#161).
  libjxl allocates splines, MA trees, patches and context maps outside the
  memory manager that `Decode`'s budget (#158) goes through, and sizes them
  by what the frame headers declare: an 8×8 file of about 100 bytes could
  commit 546 MiB. `jpegxl.Decode` and `ReconstructJPEG` now read every
  frame header before libjxl runs, and refuse with `ErrMemoryLimit`:
  - a frame that draws splines. libjxl's encoder API can't write them, and
    no local file has any;
  - a frame of any type, the preview included, whose area is more than 4
    times the image's. The largest measured is 1.0 on 5,377 frames of local
    files and tiles, and 2.5 on a libjxl-made layer placed past the canvas.
    At the limit, crafted MA trees took 21–23 bytes per image pixel and
    channel outside the budget;
  - an embedded ICC profile whose encoded size is more than the budget.
    libjxl stores it through the manager, so such a file couldn't decode
    anyway; refusing it first spares the walk up to 2^28 symbol reads.

  Headers the walk can't read fail as `ErrCorruptInput`. That includes an
  animation cut short in a later frame, whose first frame libjxl alone
  would return. `Inspect` refuses nothing.
  - **How:** a Go port of libjxl 0.12's entropy decoder (prefix codes, ANS,
    context maps, LZ77) in `internal/codestream` lets the header walk
    (#181) read past embedded ICC profiles and permuted tables of contents.
    The walk stops at the last codestream box, as libjxl does. `NOTICE`
    lists the ported files.
  - **Codestream boxes out of order:** libjxl 0.12 and later write a
    container's `jxlp` boxes out of order when they stream a frame of more
    than 8 groups (`JXL_ENC_FRAME_SETTING_OUTPUT_MODE` 2, `cjxl
    --output_mode=2`), and mark the file with ftyp minor version 1. The size
    check before every JPEG XL decode read the boxes in file order and
    refused such a file when it reached a box out of order. It, the walk,
    `ReconstructJPEG` and `HasJPEGReconstruction` now join the boxes as
    libjxl's `decode.cc` does.
    - A repeated box, a missing one and one out of order under minor
      version 0 are refused, as libjxl refuses them.
    - Two layouts that no writer is known to make are refused although
      libjxl can decode them: a box numbered after the one flagged last, and
      a box missing after the codestream's last frame.
    - **libjxl 0.11** reads the boxes in file order whatever their counters,
      a different codestream from the one the walk checks. With it linked
      (Ubuntu 26.04's), `Decode` refuses a file whose boxes come out of
      order with `ErrCodecUnavailable`.
  - **`Inspect`:** `ColorEncoding` is now known for files with an embedded
    ICC profile or a permuted table of contents, which were `ColorUnknown`.
    - **Lab and XYZ profiles:** JPEG XL records these as an unknown color
      space. Where such samples are stored as they are, not as XYB,
      `ColorEncoding` stays `ColorUnknown` and `DecodedColorSpace` becomes
      `ColorUnknown` (it was RGB).
    - **Why:** libjxl hands those samples back unconverted.
    - **`Decode`** still returns them as they are stored.
  - **Cost:** under 40 µs per tile, 0.01–0.26% of a decode. Decoding time
    stays unbounded: a crafted ICC stream on a large declared image still
    takes the walk about 7 s.
  - **Gates:**
    - no false positive on 5,377 local frames, a 48-file libjxl 0.13 corpus
      (`decoder/jpegxl/testdata/frames`, rebuilt by `mkvectors.go`), the
      repository's other JPEG XL files and 55 DICOM frames; the walk's
      frames match libjxl's frame events;
    - the two corpus files with boxes out of order, and 8 random
      reorderings of their boxes, decode to libjxl's pixels;
    - every embedded ICC profile rebuilt from the walk's decoded stream
      equals libjxl's, byte for byte (6 committed, 71 more made locally),
      and the three Lab and XYZ profiles, which libjxl doesn't hand out,
      equal the ones embedded (`decoder/jpegxl/testdata/color`);
    - each crafted file is refused for its reason, and mutations of each
      refusal, of the entropy decoder and of the box join are caught;
    - fuzzing found nothing else: `FuzzJXLWalk` (new, the walk against
      libjxl and libjxl's commit against the budget) 6.3 M inputs, then
      5.4 M after the box join; `FuzzReadJXLHeader` 9.4 M, then 4.6 M.

### Tests

- **The wsitools JPEG XL DICOM sample is coded in RGB** (#181, for
  WSILabs/wsitools#228). `formats/dicom/testdata/jxl/jxl-wsitools/` is
  remade from wsitools 0.50.0: lossy `.112` levels coded in RGB in libjxl's
  modular mode, and labeled RGB, so the label now matches the stream. The
  old copy was coded in XYB, because wsitools' fixture script had turned
  XYB on. `TestJPEGXLCodedColor` expects RGB for it. `TestJPEGXLDecode`
  measured it up to 20 and a mean of 1.97 from the JPEG series. The mean
  bound goes from 2 to 3 to allow for other libjxl versions.
- **Fuzz targets for SVS descriptions and time zones** (#182, #186, #189).
  `FuzzParseDescription` checks that the scanner's maker and model are
  words of the description, that every key other than the cross-format
  ones is under the maker's namespace, and that an acquisition time has a
  whole-minute offset within ±14:00. `FuzzParseAperioTimeZone` checks that
  a zone that parses starts with `GMT`, has such an offset and reads back
  the same in both forms seen (`GMT-05:00`, `GMT+0200`). New `FuzzOpen`
  seed `svs-gt450.svs` (a GT450 banner and a time zone) and `FuzzOpenDICOM`
  seed series `jxl-xyb` (labeled XYB, which `Validate` warns about). About
  7.4 M, 2.5 M, 1.9 M and 58 K inputs found nothing.

## [0.99.0] — 2026-12-28

### Added

- **DICOM: `Validate` warns on a Whole Slide Microscopy frame labeled XYB**
  (#189, for WSILabs/wsitools#230).
  - **Why a warning:** PS3.3 C.8.12.4.1.5 doesn't list XYB as a Photometric
    Interpretation for Whole Slide Microscopy images yet. CP 2693 ("Add XYB
    to PhotometricInterpretation Enumeration of WholeSlideMicroscopyImage
    Module") is in Work and would add it. The label doesn't affect decoding,
    since a JPEG XL decoder ignores it, but readers that check the list may
    refuse the file.
  - **New check code:** `CheckProvisionalValue` (`provisional-value`), a
    Warning for a value the file's specification doesn't list yet that a
    change in progress would add.
  - **Where it's reported:** levels at their pyramid and level; labels,
    overviews and thumbnails at −1/−1. Instances roll up as the EDF check's
    do.
  - **Scope:** XYB only. Other values outside the list aren't checked.
    Comparing the label with the coded color (an XYB-coded frame labeled
    RGB) stays on hold while that question is unsettled.
  - **Gates:**
    - `ValidateFile` gives identical findings before and after on the 124
      local DICOM series, none labeled XYB.
    - A copy of the dcmjs sample relabeled XYB gets three warnings: both
      levels and the thumbnail.
    - Three mutations of the check were caught by the test.
  - **Who sees it:** `wsitools validate`, on the XYB-coded DICOM that
    wsitools will write with `--quality xyb=true`.

### Fixed

- **SVS: GT450 scans report their scanner** (#182, from OpenScope).
  - **Before:** an Aperio GT450 scan's banner, `Aperio Leica Biosystems
    GT450 DX v1.2.4`, matched no known writer. Such scans reported no
    `ScannerManufacturer` or `ScannerModel`, and their properties came out
    as `svs.*`.
  - **Now:** they report manufacturer `Leica Biosystems`, as Leica's own
    GT450 DICOM export names it (openslide-testdata Leica-4), and the model
    from the banner (`GT450 DX`, `GT450`). Their properties are
    `aperio.*`: the header is Aperio's, with the same keys as Aperio Image
    Library files. That's an exception to #177's rule that the namespace
    follows the maker.
    - An ImageScope export of a GT450 scan now reports the GT450 too: it
      was the first line's writer, Aperio.
    - A wsitools#220 crop of a GT450 scan reports the GT450 too. It reported
      `wsitools/<version>` and `wsitools.*` keys.
    - A wsitools conversion naming its source `(from Leica Biosystems
      GT450 DX)` reads the two-word maker whole, in any case. Other makers
      are still the first word. That includes conversions of GT450 DICOM
      (`(from Leica Biosystems GT450)`, as the DICOM reader reports
      Leica-4). Those reported maker `Leica`, model `Biosystems GT450` and
      `leica.*` keys; they now report `Leica Biosystems`, `GT450` and
      `aperio.*`. The same split applies to an `Aperio Image, <maker>
      <model>` banner.
    - A COG-WSI converted from SVS whose `Software` tag keeps a GT450
      banner reports the same manufacturer and model, since the COG-WSI
      reader uses the same detection. No local sample has one.
  - **Leica sources split by reader:** Leica SCN conversions keep
    `leica.*`. GT450 scans, and conversions of GT450 scans or GT450 DICOM,
    get `aperio.*`.
  - **Measured:** metadata of the 28 local SVS files, before and after.
    Only the three GT450 DX scans changed. Each gained a manufacturer and a
    model, and its 22 properties moved from `svs.*` to `aperio.*` with the
    same values. `Writer` and `ScannerSoftware` are unchanged.
  - **Who sees it:** code that read `svs.<key>` for GT450 scans now finds
    `aperio.<key>`. wsitools copies the new manufacturer and model into its
    outputs (DICOM Manufacturer, its `(from …)` banner).
  - **Unchanged:** GT450 thumbnails still don't report the slide's color.
    That needs measuring, as #53 did for Aperio Image Library files.
  - **Time zone:** the `Time Zone` these scans record is now read too
    (#186, below).

- **SVS: `AcquisitionDateTime` takes the recorded time zone** (#186).
  - **Before:** some Aperio files record a `Time Zone` next to `Date` and
    `Time`. The reader ignored it and labeled the wall clock UTC, so the
    instant was off by the zone's offset. Its doc comment said Aperio
    records no time zone.
  - **Now:** a `Time Zone` of `GMT`, a sign and `HH:MM` or `HHMM` gives the
    time that fixed offset; the wall clock is unchanged. These are the two
    forms seen: `GMT-05:00` (Aperio Image Library v10.2.41) and `GMT+0200`
    (GT450 DX v1.2.4). Without a `Time Zone`, or with an unreadable one or
    one past ±14:00, the wall clock is still labeled UTC.
  - **Measured:** of the 28 local SVS files, only the four that record a
    zone changed: `239551.svs` (12:40:53Z → 12:40:53-05:00) and three GT450
    scans (+02:00).
  - **Who sees it:** for those files, the C API's metadata JSON writes
    `acquisition_datetime` with the offset (`…-05:00`) instead of `…Z`, and
    the instant moves by the offset. wsitools can copy the offset into its
    outputs.

### Documentation

- **IFE: what `TILE_TABLE` `x_extent`/`y_extent` hold.** The cervix
  samples' values (496 × 345) were recorded as the finest layer's tile
  counts. They are the coarsest (scale 1) layer's size in pixels: the
  finest layer is 496 × 346 tiles, and every layer's grid fits 496 × 345 ×
  its scale. Corrected in `docs/formats/ife.md`, `docs/deferred.md` and the
  reader's comments. Reading is unchanged: the reader still sizes levels
  from `LAYER_EXTENTS` for these files.

### Tests

- **wsitools#220 samples run in CI** (wsi-fixtures v20). The five SVS
  crops and downsamples that wsitools writes in wsitools#220's form
  (`*_wsitools220.svs`) were local-only. They are now in the public corpus,
  remade with the released wsitools 0.49.0, so the #177 scanner, export and
  thumbnail-color tests run on them in CI. `TestPublicFixturesPresent`
  lists them, and their expected writer is `wsitools/0.49.0`.

- **The dcmjs DICOM JPEG XL sample is renamed `jxl-dcmjs-xyb/`**
  (it was `formats/dicom/testdata/jxl/jxl/`) and kept as dcmjs wrote it.
  Its lossy `.112` frames are coded in XYB (#181) and labeled RGB. Whether
  that is valid DICOM is not settled: a Whole Slide Microscopy image lists
  no XYB label. dcmjs-commands 1.2.0 can't encode lossy JPEG XL without
  XYB, so the set can't be remade. `jxl-wsitools/` has the same labeling
  and is to be remade without XYB. `TestJPEGXLCodedColor` now checks each
  JPEG XL thumbnail too.

## [0.98.0] — 2026-12-28

### Changed

- **JPEG XL: `Inspect` reports how the color is coded** (#181, for
  wsitools#230).
  - **Why:** a frame copied into DICOM must be labeled with what is
    actually encoded. A JPEG XL stream that isn't XYB isn't necessarily
    RGB: each frame can be coded in YCbCr, and libjxl does that whenever it
    recompresses a JPEG that isn't RGB. libjxl's API reports XYB
    (`uses_original_profile`) but not a frame's transform.
  - **Now:** `CodestreamInfo.ColorEncoding` is `ColorXYB` (new) for an
    XYB stream, and `ColorYCbCr` or `ColorRGB` from the frame headers. It
    was `ColorRGB` for every 3-channel stream.
    - **Gray in XYB** is `ColorXYB` too: it stores three channels and
      decodes to one. It was `ColorGrayscale`.
    - **Unknown:** `ColorUnknown` where the frame headers can't be read
      without an entropy decoder (an embedded ICC profile, a permuted table
      of contents) or without the whole codestream, where frames differ,
      for CMYK, and for a color space of XYB without XYB coding.
    - `ChromaSubsampling` comes from the YCbCr frames' headers (4:4:4 for
      RGB and XYB). It was always unknown.
    - `Lossless` is `LosslessNo` for XYB or a single VarDCT frame, and
      otherwise still unknown: a Modular frame's header doesn't say
      whether it was quantized.
    - `DecodedColorSpace` is unchanged: libjxl converts to RGB or gray.
  - **How:** `internal/codestream.ReadJXLHeader` reads the image header,
    each frame header and each table of contents in Go, as libjxl reads
    them, and skips each frame's data. libjxl is credited in `NOTICE`
    (BSD 3-Clause, `third_party/libjxl/LICENSE`).
  - **Gates:**
    - **Test files:** 34 written with libjxl 0.13's encoder
      (`decoder/jpegxl/testdata/color`) cover each layout the reader
      handles. Among them are JPEGs of each subsampling, gray and RGB,
      recompressed.
    - **Rebuilt JPEGs:** every file with JPEG reconstruction data reports
      the color and subsampling that libjpeg-turbo reads from the JPEG it
      rebuilds.
    - **Frame ends:** in every committed JPEG XL file and each of the 164
      local tiles and images, the frames end where the codestream ends
      (before DICOM's pad byte).
  - **Found on the wsitools#185 DICOM samples:** the lossy `.112` frames of
    `jxl/` and `jxl-wsitools/` are XYB, though both writers label them
    RGB. The `.111` frames are YCbCr 4:2:0 (labeled YBR_FULL_422), and the
    `.110` frames are RGB.
  - **Who sees it:** code that expects `ColorRGB` for a 3-channel JPEG XL
    tile now gets `ColorXYB`, `ColorYCbCr` or `ColorUnknown` where that
    was wrong.

## [0.97.0] — 2026-12-27

### Added

- **SVS: the descriptions ImageScope writes** (#172).
  - **What:** Aperio ImageScope's Extract Image Region writes its
    Description box into level 0's ImageDescription, followed by the
    source's own description, so a crop of a crop records every export.
    `svs.Metadata.Exports` lists them newest first, each with its software
    line, geometry and description. The newest description, when it isn't
    empty, is also `Properties[PropertyComments]`, so the C API and Python
    have it in the metadata JSON's `properties.comments`.
  - **Measured** on real ImageScope 12.4.7 exports (2026-12-27):
    - A `;` typed in the box is written as is.
    - A `|` ends the description: ImageScope adds the rest to the
      `key = value` properties.
    - The box can't take a line break.
    - Characters outside ASCII are written in the Windows code page, read
      here as UTF-8 when valid, else as Windows-1252.
  - **Older exports:** the chain has the same form in exports by
    ImageScope 9.1.5 to 12.2.2. One, of an Aperio FS90 scan, has two spaces
    where the scan's line break was, and is read too.
  - **Same form from wsitools:** wsitools' `crop --description` output is
    read the same way.
  - **Unchanged:** on the 63 local SVS files, every other metadata field
    and property is unchanged. `comments` appeared on the eight files with
    a description.
  - **Test files:** seven ImageScope exports of CMU-1 and a Grundium scan,
    and two wsitools crops, in wsi-fixtures v19, so CI reads them.
    `docs/formats/svs.md` has the format.

- **Fuzz targets for the JPEG XL archive calls** (`tests/fuzz`):
  - `FuzzJPEGXLArchive` fuzzes `jpegxl.HasJPEGReconstruction`,
    `AddJPEGDigest` and `ReconstructJPEG` on a fuzzed container, JPEG and
    expected size.
  - `FuzzJPEGSplice` fuzzes `SpliceJPEGTile`, `UnspliceJPEGTile` and
    `ReferencedJPEGTables` on a fuzzed prefix and tile body.
  - Besides panics, allocations and undocumented errors, both check that
    the calls agree with each other and that each round trip gives its
    input back. `make fuzz FUZZTARGET=FuzzJPEGXLArchive` runs one.
  - 35 minutes of `FuzzJPEGXLArchive` on libjxl 0.13 (5.5 million inputs)
    found nothing. `FuzzJPEGSplice` found the bug below in 8 minutes, then
    nothing else: 25 minutes with that case set aside (5.6 million inputs)
    and 15 with the fix (2.9 million).

### Changed

- **Rebuilding a JPEG from JPEG XL needs libjxl 0.13** (#166).
  - **Why:** libjxl 0.11 and 0.12 apply adaptive LF smoothing to the DC
    coefficients while rebuilding a JPEG whose frame has it on. libjxl
    0.13's encoder leaves it on by default for a 4:4:4 JPEG, so 0.11 and
    0.12 rebuilt those files to another JPEG with no error.
  - **Now:** linked with a libjxl older than 0.13, `jpegxl.ReconstructJPEG`
    returns an error wrapping `decoder.ErrCodecUnavailable`, as a build
    without libjxl does (C `WR_ERR_CODEC`, Python `WSIReaderError`), for
    every file, digest or not. Its checks of the input come first, so a
    file without reconstruction data still gets `ErrNoJPEGReconstruction`.
  - **Unchanged:** decoding JPEG XL to pixels, which is correct from 0.11,
    and `HasJPEGReconstruction`, which reads only the container's boxes.
  - **Who sees it:** builds on Ubuntu's libjxl 0.11.1, our Linux CI among
    them. The release libraries, the wheels and wsitools link 0.13.
- **SVS property keys are named after the scanner's maker, without a
  version** (#177). **Breaking** for code that reads these keys by name.
  - **Before:** keys were named after the first line's writer, version
    included: wsitools conversions gave `wsitools/0.26.10.MPP`, so the
    names changed with each wsitools release.
  - **Now:** the namespace is the scanner's maker (see Fixed), in lower
    case, with any `/<version>` dropped.
    - wsitools conversions give the source's maker: `aperio.*` for a
      conversion of an Aperio scan, `roche.*` for one of a Ventana BIF.
      Without `(from …)`, they give `wsitools.*`.
    - ImageScope exports of Grundium scans give `grundium.*`, which was
      `aperio.*`.
    - wsitools crops of Aperio scans keep `aperio.*` after
      WSILabs/wsitools#220 changes their first line.
  - **Measured:** of the 65 local SVS files, keys changed on two groups:
    - five files in wsitools' conversion form (`Aperio Image,
      wsitools/<v>` with no crop chain; two of them are crops of non-SVS
      slides);
    - the two ImageScope exports of Grundium scans.

    They also changed on the two wsitools#220 crops, which would otherwise
    get `wsitools/0.48.0.*`.

### Fixed

- **SVS exports report the scanner, not the exporting software** (#177).
  - **The bug:** an ImageScope or wsitools export's first line names the
    software that made it, and `ScannerManufacturer`/`ScannerModel` came
    from it. ImageScope exports of Grundium scans reported "Aperio", with
    no model.
  - **The fix:** in an export, they now come from the oldest banner in the
    chain #172 parses, normally the scanner's own line. `Writer` and
    `ScannerSoftware` still come from the first line. The two local
    ImageScope exports of Grundium scans now report Grundium / Ocus.
  - **When the banner names no known maker:** the first line's writer is
    kept, as before. This covers a GT450 scan's `Aperio Leica Biosystems
    GT450 v1.0.1` and a source with no description.
  - **wsitools#220:** it changes wsitools crops to start
    `Aperio Image, wsitools/<v>`. Its crops of CMU-1 now report Aperio as
    the scanner and wsitools as the writer.
  - **wsitools conversions:** these start `Aperio Image, wsitools/<v> (from
    <maker> <model>)` and have no chain. They reported `wsitools/<v>` as the
    scanner and `(from …)` as the model. They now report the source they
    name as the scanner, which is what wsireader reports for that source
    (Roche / VENTANA DP 200 for Ventana-1.bif), with `Writer` "wsitools/<v>".
    Measured on four local conversions.
  - **Thumbnail color:** a crop's thumbnail keeps the slide's color
    profile (`ColorSourceSlide`), since wsitools rebuilds it from the
    cropped pyramid. Measured on four wsitools crops: the thumbnail
    registers with the pyramid at zero offset, with channel shifts under 1.
    A wsitools#220 downsample of an SVS, chained the same way, keeps its
    source's thumbnail, rebuilt from the same pixels; it keeps the slide's
    color too (checked on wsitools#220 samples). wsitools conversions
    (`... (from <source>)`) may carry their source's thumbnail, and stay
    `ColorSourceNone`.

- **`UnspliceJPEGTile` could return a body other than the one spliced**
  (a fuzz find). Spliced in after an FF byte, a prefix starting with DA
  can make two bodies give the same JPEG: prefix DA turns both
  DA FF FF DA and FF DA FF DA into DA FF DA FF DA. It returned one of them
  with no error, and now returns `ErrBadJPEGSplice`, as its documentation
  said it would. A prefix of marker segments, such as a `TilePrefix` or
  `ReferencedJPEGTables` of one, starts with FF, so real tiles were never
  affected.
- **A JPEG XL decode that runs out of memory returns an error instead of
  ending the process** (#161).
  - **Before:** libjxl allocates some structures with `std::vector`,
    outside the memory budget: splines, MA trees, JPEG coefficients and
    `jbrd` markers. When one of those allocations failed, under a memory
    cap or because the system ran out, libjxl's `std::bad_alloc` reached no
    handler and ended the process. A crafted file of about 100 bytes could
    do it.
  - **Now:** a C++ wrapper (`decoder/jpegxl/guard.cpp`) catches the
    exception. `Decode`, `ReconstructJPEG` and `Inspect` return
    `decoder.ErrMemoryLimit` (C `WR_ERR_UNSUPPORTED`). So does a `malloc`
    that fails in the memory manager or for the output buffer, which was
    reported as corrupt input.
  - **Linux and macOS:** libjxl's CMake turns C++ exceptions off outside
    Windows, so its destructors don't run on the way out. On Ubuntu's
    libjxl 0.11.1 under a 256 MiB cap, a failure while drawing a spline
    leaked about 24 MiB each time; the other five test files leaked
    nothing. On Windows nothing leaked. macOS isn't measured: it doesn't
    enforce a memory cap to test with.
  - **Unchanged:** the allocations themselves are still unbounded. Without
    a cap, the same files commit hundreds of MB before libjxl gives up.
  - **Test:** `TestOutOfMemory` decodes six crafted files, each in a child
    process under a 256 MiB cap (a Windows job object, or `RLIMIT_DATA` on
    Linux). The fuzz harness's memory cap moved to `internal/testutil` and
    now works on Linux too.

## [0.96.1] — 2026-12-26

### Changed

- **Building with JPEG XL needs libjxl 0.11 or later.**
  - **Why:** 0.11 is the oldest version CI builds and tests; Ubuntu's
    package is 0.11.1, alongside 0.13.0 from Homebrew and vcpkg. Nothing
    older had ever been built or tested here, including Ubuntu 24.04 LTS's
    0.7.
  - **What happens with an older one:** `decoder/jpegxl` now stops at
    compile time with "decoder/jpegxl needs libjxl 0.11 or later; build
    with -tags nojxl to leave JPEG XL out", instead of building against
    an untested version.
  - **Not affected:** the release libraries link libjxl 0.13.0
    statically, and so will the next wheels.

### Fixed

- **SVS pages tagged YCbCr decoded with wrong colors** (#164). The SVS
  reader splices an Adobe APP14 marker meaning RGB into every JPEG tile and
  associated image it splices JPEGTables into. Aperio needs that: it stores
  RGB in JPEG with no marker and tags it RGB. But a page tagged YCbCr whose
  tiles have no JFIF marker then decoded as RGB: salmon background and teal
  tissue. libtiff, and so OpenSlide, decode it by the tag.
  - **The fix:** a page tagged YCbCr (6) now gets the tables only, in
    `Tile`, `TileInto`, `TilePrefix`, `DecodedTile` and the associated
    images. Every other value keeps the marker, as Python opentile does
    (`docs/deferred.md` §1a).
  - **Measured:** 52 local SVS files with 164 JPEG levels; some files
    are copies. Each was read before and after the fix.
    - **Raw tiles and `TilePrefix`:** changed on exactly the 52 levels
      tagged YCbCr with JPEGTables, all in converted files whose tiles
      carry a JFIF marker, and nowhere else.
    - **Unchanged:** decoded pixels (16 tiles a level) and every
      associated image.
    - **Before, by level:** 63 levels were tagged RGB with tables, and 44
      YCbCr without tables, which have nothing spliced.
  - **For wsitools:** YCbCr tiles, such as Philips TIFF's, can now be
    copied into SVS abbreviated, with the source's JPEGTables; on
    Philips-4 the standalone alternative adds 8.5 MB (wsitools measured
    299.3 MB standalone, 290.8 MB abbreviated).
  - **Test file:** `formats/svs/testdata/ycbcr.svs` (CC0, made with
    libtiff's tools from CMU-1-Small-Region). Its tiles and thumbnail now
    decode with the generic TIFF reader's colors.

## [0.96.0] — 2026-12-26

### Added

- **Reversible JPEG XL archives** (#156, for WSILabs/wsitools#176). The
  workflow: splice a stored JPEG tile with its tables, recompress it as
  JPEG XL with JPEG reconstruction data, and later rebuild the JPEG and
  take the tables back out, giving the stored tile byte for byte.
  - **`jpegxl.ReconstructJPEG(src, width, height)`:** the JPEG a JPEG XL
    codestream was recompressed from, from its `jbrd` box.
    - **No reconstruction data:** it returns the new
      `jpegxl.ErrNoJPEGReconstruction` and never decodes and re-encodes
      instead. `jpegxl.HasJPEGReconstruction` tells first, from the boxes
      alone, with libjxl's rules (one `jbrd` box before the codestream
      ends; a second one after it is never read, two before it are
      refused). A `jbrd` box placed inside the first frame isn't told
      apart; libjxl's encoder never puts it there.
    - **Expected size:** `width` × `height` is the JPEG's size as the
      caller knows it apart from `src`: the stored tile's (DZI and SZI edge
      tiles are smaller than the level's tile size) or one recorded when
      archiving, never the JPEG XL header's. A codestream declaring another
      is refused before libjxl runs: libjxl allocates for the size a header
      declares, partly outside its memory budget, and a 2.8 KB file
      declaring 8192 × 8192 took 1 GB.
    - **Marker sizes:** reconstruction data declaring more marker bytes
      than the JPEG may hold (16 bytes per pixel, plus 16 per input byte,
      plus 1 MiB) is refused before libjxl too. libjxl allocated a 24 KB
      file's 8,000 declared 64 KiB markers (500 MB) before reading on. The
      count is read as libjxl 0.11 and 0.12 read it and matched the real
      APP and COM sizes of 30 test files (ICC, EXIF, XMP, COM, progressive
      and gray JPEGs, two encoders). Metadata that compresses more than
      16:1 is refused (a 2 MB ICC profile of zeros on a 64 × 64 image);
      none of 2,418 sample tiles came near. libjxl then runs under
      `Decode`'s budget, with the allocations #161 describes outside it.
    - **Versions:** libjxl 0.11 and 0.12 rebuild another JPEG, with no
      error, from a 4:4:4 JPEG that libjxl 0.13 recompressed with its
      defaults.
      - **Why:** 0.13's defaults leave adaptive LF smoothing on for 4:4:4
        JPEGs, and 0.11 and 0.12 apply it to the DC coefficients even while
        rebuilding a JPEG. 0.13 doesn't (libjxl#4931, #4932).
      - **Measured:** 120 tiles from 8 local slides, recompressed by cjxl
        0.13. libjxl 0.12 rebuilt all 72 of the 4:4:4 tiles (Aperio SVS,
        ImageScope, NDPI) wrongly; `aperio.jpg` came back as 25,673 bytes
        instead of 25,668. It rebuilt the 4:2:0 ones exactly. libjxl 0.13
        rebuilt them all exactly.
      - **The fix, for archivers:** recompress with smoothing off: libjxl
        0.13's `JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS` = 0, or `cjxl
        --jpeg_reconstruction_lfs=0`. Encoders before 0.13 always did.
        Every tile then rebuilt exactly on 0.12 and 0.13, for one byte more
        per 4:4:4 tile.
      - **Not a default yet:** 0.11 and 0.12 refuse a subsampled JPEG
        recompressed with smoothing on.
      - **No marker:** nothing in the file shows which libjxl encoded it.
    - **JPEG digest:** `jpegxl.AddJPEGDigest(jxl, jpeg)` records the
      JPEG's length and SHA-256 in a 65-byte `uuid` box before the
      codestream, which JPEG XL readers skip. `ReconstructJPEG` checks it
      when it is there and returns the new `jpegxl.ErrJPEGDigestMismatch`
      rather than a JPEG other than the one it names. A container with no
      digest before 65 or more bytes that can't be read as boxes is
      refused, as one might be hidden there (fewer can't hold one; DICOM
      pads 6 of the 13 `.111` sample frames with a zero byte). Archivers
      should add it too: it catches a wrong JPEG whatever the cause. It
      guards against version skew and accidental damage, not tampering:
      it isn't keyed, and a container whose digest was taken out
      reconstructs unchecked.
    - **DICOM:** every frame of the JPEG XL JPEG Recompression sample
      series (`.111`) rebuilds the JPEG series' frame exactly.
  - **`decoder.CodestreamInfo.JPEGReconstruction`:** `Inspect` reports
    `HasJPEGReconstruction`.
  - **`wsireader.UnspliceJPEGTile(prefix, jpeg)`:** undoes
    `SpliceJPEGTile`, byte for byte.
  - **`wsireader.ReferencedJPEGTables(prefix, tile)`:**
    - **What it returns:** the level's prefix, with only the DQT and DHT
      tables the tile's frame and scans use and the tile doesn't define
      before its frame header; of a table defined twice, the last.
    - **Why:** libjxl can't keep reconstruction data for a JPEG that
      defines an unused quantization table differing from the used one.
      Philips TIFF, ImageScope SVS and some other writers' JPEGTables do.
    - **Measured:** on the local samples, libjxl 0.12 reconstructed 776 of
      1,052 tiles (263 JPEG levels) spliced with all their tables, and all
      1,052 spliced with the referenced ones. Taking those back out gave
      every stored tile.
    - **Restoring:** a tile and the JPEG spliced from it give the same
      tables, so they can be computed again from the reconstructed JPEG.
      This holds when the tile's first FF DA bytes are its SOS marker,
      where `SpliceJPEGTile` splices, as in every local sample.
  - **C API 2.8:** `wr_jpeg_splice`, `wr_jpeg_unsplice`,
    `wr_jpeg_referenced_tables`, `wr_jpegxl_reconstruct` (with the expected
    width and height), `wr_jpegxl_add_digest` and
    `wr_jpegxl_has_reconstruction`. They take no handle. No reconstruction
    data, or a JPEG over the limit, is `WR_ERR_UNSUPPORTED`; a digest
    mismatch or another size is `WR_ERR_CORRUPT`; a width or height outside
    1 to 65535 is `WR_ERR_ARG`.
  - **Python:** `wsireader.jpeg_splice`, `jpeg_unsplice`,
    `jpeg_referenced_tables`, `jpegxl_reconstruct(src, width, height)`,
    `jpegxl_add_digest` and `jpegxl_has_reconstruction`.

### Changed

- **libjxl 0.13.0 in the release libraries, the wheels and Windows CI**
  (vcpkg; was 0.12.0). It rebuilds exactly the JPEGs that libjxl 0.13
  recompresses with LF smoothing on. 0.12 rebuilt those wrongly (4:4:4) or
  refused them (4:2:0); see the JPEG XL archive entry above.
  - **Only libjxl moves:** the vcpkg baseline is now vcpkg's libjxl 0.13.0
    commit, with libjpeg-turbo, zlib and meson pinned back by overrides.
    brotli, which only libjxl uses, moves from 1.2.0 to 1.2.1 with it;
    libjxl 0.13.0's changelog names a CVE fix.
  - **Measured:** the local JPEG XL data, decoded and rebuilt with both
    versions: the DICOM `.110`, `.111` and `.112` series, the test files,
    and 240 recompressions of 120 sample tiles.
    - Every pixel decode came out the same, apart from three subsampled
      files with smoothing on that 0.12 refused.
    - Every rebuilt JPEG came out the same, apart from the 80 files made
      with smoothing on. 0.13 rebuilds all 80 exactly.
  - **Go builds** that link a system libjxl are unchanged. CI links
    Ubuntu's 0.11.1 and Homebrew's 0.13.0.
  - **Local Windows builds:** check vcpkg out at the new baseline and run
    `wr_vcpkg_install` again (`docs/windows-dev.md`).

### Fixed

- **DICOM JPEG XL transfer syntaxes were read as JPEG** (#155). A level in
  JPEG XL Lossless (`1.2.840.10008.1.2.4.110`), JPEG XL JPEG Recompression
  (`.111`) or JPEG XL (`.112`) was reported as `CompressionJPEG`, and its
  tiles failed to decode. They are now `CompressionJPEGXL` and decode
  through libjxl, on levels and associated images alike; a frame may be a
  bare codestream or a container, and a `.111` frame decodes to pixels like
  any other. Tested on samples wsitools made for this (WSILabs/wsitools#185):
  one 3DHISTECH-1 area in each syntax. Against the JPEG series they came
  from, `.110` decodes exactly, `.111` within 3 (libjxl decodes the JPEG's
  coefficients with its own transform, not libjpeg-turbo's), and lossy
  `.112` within 22.
- **JPEG XL tiles and associated images are bounded by their header**
  (#155), as JPEG, PNG and JPEG 2000 ones are (#137, #142). libjxl
  allocates the size a JPEG XL header declares before decoding: a
  2,361-byte frame declaring 4096 × 4096 decoded to 50 MB, and a header can
  declare 2^31 × 2^30. A tile whose header declares more than twice its
  level's tile size per side is now `ErrCorruptTile`, and an associated
  image past its declared size `decoder.ErrDestinationSize`, before
  decoding. This was already reachable through generic-TIFF JPEG XL tiles;
  the DICOM fix above made it reachable from DICOM, whose JPEG XL frames
  used to fail the JPEG header check. On the local samples every JPEG XL
  header (1,161 tiles and images) reads as libjxl's decoded size and fits
  its tile.
  - **Containers:** the header is read from a bare codestream or from a
    container's `jxlc` box or `jxlp` boxes. `jxlp` boxes must come in index
    order and a `jxlc` can't follow them: libjxl 0.12 joins `jxlp` boxes by
    index, so a decoy box first in the file would otherwise be checked in
    place of the real header. No writer is known to produce either.
  - **Not covered:** WebP and AVIF headers are still unchecked. For what
    libjxl allocates beyond the header's size, see #158 below.
- **libjxl decodes within a memory budget** (#158). A JPEG XL codestream
  could make libjxl allocate far more than its image size. It can declare
  up to 4,096 extra channels, and frames larger than the image, which libjxl
  decodes in full before blending them onto it. An 11.7 KB file with an
  8 × 8 header took 656 MB. Generic-TIFF and COG-WSI JPEG XL tiles were
  affected, and DICOM ones once the fix above made them decode.
  - **The budget:** `decoder/jpegxl` now gives libjxl a memory manager. Past
    the budget, the decode fails with the new `decoder.ErrMemoryLimit` (C
    API: `WR_ERR_UNSUPPORTED`). The budget is the sum of:
    - 32 MiB;
    - 16 bytes per pixel and channel of the image. Gray counts as 3
      channels, since libjxl decodes lossy gray in 3; extra channels count
      too.
    - 16 bytes per byte of input, for an embedded ICC profile. A 13 MB Leica
      profile took 50 MiB on a 256 × 256 image.
  - **Measured:** on libjxl 0.12, every local JPEG XL tile and image, and
    encoder output up to 4096 × 4096 in every mode tried, peaked below 40%
    of its budget. The modes were lossless; lossy VarDCT and modular;
    progressive; JPEG recompression; resampling; noise; patches; 8-bit,
    16-bit and float; RGB, gray and RGBA.
  - **Not covered (#161):** what libjxl allocates outside its memory
    manager. It keeps splines and MA trees in `std::vector`s, which can
    take hundreds of MB for a crafted file of about 100 bytes.
  - **Checked after libjxl reads the header, before it allocates the
    image:**
    - The image size must match the one wsireader read from the header and
      checked against the tile or image. Width and height may be swapped,
      since libjxl applies the codestream's orientation. So a codestream
      that reads one way to wsireader and another to libjxl is refused,
      whoever calls the decoder.
    - At most 4 extra channels, JPEG XL Level 5's limit. More is
      `decoder.ErrUnsupportedPixelFormat`. Level 10 allows 256, and libjxl's
      encoder picks Level 10 by itself for some files. But wsireader decodes
      RGB or RGBA only, and the local samples have no extra channel (RGBA
      images have one).
    - A caller's `Dst` must match. This used to be checked only after
      decoding.
- **A DICOM transfer syntax wsireader doesn't decode is no longer guessed
  to be JPEG** (#155). A level in RLE, JPEG 2000 Part 2 or any other
  syntax without a decoder reports `CompressionUnknown`, as associated
  images already did: its raw tiles read, and decoding it fails. JPEG-LS
  (`.80`, `.81`) is now one of them, on levels and associated images: it
  shares JPEG's markers but is a different codec, which libjpeg-turbo
  doesn't decode, and `Validate`'s JPEG marker walk (#88) no longer covers
  JPEG-LS associated images. None of the local DICOM samples (about 970
  files) uses such a syntax. A syntax the DICOM parser doesn't know at all
  (Deflated Image Frame, Encapsulated Uncompressed) is still skipped at
  open, as before.
- **Decoding a level or associated image of `CompressionUnknown` fails
  with `ErrUnsupportedCompression`**, in every reader (DICOM, bare DZI and
  SZI with an unrecognized tile format, and TIFF readers with an unknown
  compression tag). It used to fail with `ErrCodecNotRegistered` or
  `decoder.ErrCodecUnavailable`, which pointed at a missing codec import or
  build tag. The C API's code is unchanged (`WR_ERR_CODEC`); its header
  comment now says so.
- **Closing a slide with a `StripIterator` still open could crash**
  (#157). The iterator's decode workers kept reading tiles after
  `Slide.Close` closed or unmapped the file: an access violation with the
  default mmap backing.
  - **The fix:** `Slide.Close` now closes every iterator still open first
    and waits for its workers to finish the tile each is decoding. The
    iterator's `Next` then returns `io.ErrClosedPipe`, as does that of an
    iterator made after `Slide.Close`.
  - **Repeated and concurrent closes:** `Slide.Close` runs once; a second
    call, concurrent or later, waits for the first and returns its error.
    `StripIterator.Close` also waits for the workers when another `Close`
    is already running.
  - **Found by** the no-cgo test suite run with the local samples, which
    crashed in 4 of 6 runs on v0.95.0 and 5 of 6 on main: two tests
    skipped before closing their iterator. They now close it on every
    path.
- **`StripIterator.Close` could hang** (#157, found by the independent
  review; older than #157). It happened when the strip cache held no more
  tiles than the decode queue (2 × workers): large tiles, a small
  `WithMemoryBudget`, or many cores. After the cancel, the workers exited
  while the lookahead kept queuing tile requests, until the cache held
  only requests no worker would decode. The lookahead then waited forever
  for room, and `Close` waited for the lookahead. `Close` now shuts the
  cache down: nothing new is cached or waited for.
- **The decoder pool could panic when a slide closed** (#157):
  `send on closed channel` when a decode returned its decoder while
  `Slide.Close` drained the pool. The return now happens under the pool's
  lock.
- **`ScaledStrips` could panic in its tile cache** (#159, a fuzz find).
  The lookahead and `Next`, both waiting for room in a full cache, could
  insert the same tile twice. That corrupted the cache, and a later
  eviction dereferenced a missing entry. The cache now checks again for
  the tile after every wait.

## [0.95.0] — 2026-12-24

### Added

- **`Pyramid.Regions`: the areas the scanner imaged** (#145, #154), as
  rectangles in level-0 pixels, in the file's order. A multi-region Leica
  SCN reports its main scans and a BIF its scanned areas of interest; the
  rest of level 0 was never imaged, and region reads return background
  there. Every pyramid has at least one: a slide scanned as one area, and
  every other format, report one covering level 0.
  - **At another level,** scale each axis by the level's `Size` over level
    0's: on the local samples every region's edges then land within 1 px
    of where the level draws them. `Downsample` alone is the width's ratio;
    Leica-2's heights scale differently (1039.4 against 1021.7 at level 5),
    which puts regions there 3 px off.
  - **Leica SCN:** each main scan's offset and size at level 0, as the
    stitched levels place it (#152). They match OpenSlide's
    `openslide.region[i]`, less its bounds offset, within a pixel.
  - **BIF:** each scanned AOI's bounding box of placed tiles. On OS-2
    OpenSlide's `openslide.region[i]` rectangles are 940 and 3,700 px from
    where OpenSlide itself draws the AOIs; wsireader's regions agree with
    that drawing, within 2 px for one AOI and 192 px for the other (the
    known cross-axis drift of legacy BIF hulls).
  - **C API 2.7:** `wr_pyramid_info.region_count` (at offset 56, after
    `reserved0`, which names 2.6's tail padding) and
    `wr_region_info_get` with the new `wr_region_info`. The metadata JSON's
    pyramids gain `"regions"`; Python `Pyramid.regions`, a list of
    `Region(x, y, width, height)`.
  - For wsitools' `sparsify` (wsitools#144), which refuses slides of
    several regions: since #152, the cells between a multi-region SCN's
    regions are empty (`ErrSparseTile`) rather than synthesized, so
    `TileLocation` no longer tells them apart. `len(Regions) > 1` does, for
    SCN and BIF alike.

- **`CheckEmptyLevel` (`empty-level`), a `Validate` Warning** for a level
  with no stored tile, every cell empty (#148, #151). A sparse level
  leaves out its background tiles, so one that leaves out every tile is
  more likely damage. Like `TilesInFileOrder`, it visits only the cells a
  reader lists as stored (DICOM, MRXS, Leica SCN), not the grid a file
  declares. The report is unchanged on every local sample (266 slides and
  DICOM folders).

### Changed

- **A TIFF tile with offset and byte count 0 reads as empty, not
  corrupt** (#138, #148, #151). It is how GDAL stores a block it leaves out
  (`SPARSE_OK`), and how wsitools' `sparsify` will store background tiles.
  wsireader called such a tile corrupt, so a region read over it failed.
  In the generic TIFF, COG-WSI, SVS, OME-TIFF, Leica SCN and QPTIFF readers
  it is now `ErrSparseTile` from every raw read, `DecodedTile`,
  `StitchedTile` and `TileLocation` (C API `WR_ERR_SPARSE`).
  `TilesInFileOrder` and `TileOrder` leave it out, and
  region reads and `ScaledStrips` fill it with background. A byte count of
  0 at another offset is still `ErrCorruptTile`. In SVS, such a tile on the
  right or bottom edge of a reduced level also reads as empty, as in
  tifffile and OpenSlide; upstream opentile rebuilds it from the level
  above as Aperio's corrupt-edge bug (#1). No local sample of these
  formats has an empty tile (142 TIFF-family files scanned). On wsitools'
  sparse-probe files (SVS, TIFF, OME-TIFF, COG-WSI with 58 of 130 tiles
  empty), the empty tiles read white and every other pixel as in the
  original.

### Fixed

- **Multi-region Leica SCN slides place each region at its own offset at
  every level** (#152, #153). The reader snapped each region's offset down to
  the level's tile grid, at every level, and at level k that moves a
  region by up to one tile of that level. On Leica-2 (four regions,
  512 × 512 tiles) region 0 was drawn 363 px above its place at level 0,
  and its y offset at levels 2 to 5, 1527, 382, 95 and 23, became 1024,
  0, 0 and 0: at level 3 region 1 disappeared under it, and at levels 4
  and 5 all four regions landed at (0, 0), so those levels and the
  thumbnail showed region 0 and its tile's padding.
  - **Region reads** (`ReadRegion`, `ReadRegionScaled`, `ScaledStrips`,
    `StitchedTile`, thumbnails) now draw each region at the offset its
    `<view>` gives, rounded at each level, without the padding of its last
    tiles; where two regions overlap the first is drawn, and the gaps read
    as background.
  - **The levels are stitched**, as BIF and MRXS levels are
    (`OverlapStitched`). `Size` is unchanged. `Grid` stacks the regions'
    own tile grids, one band of rows per region (Leica-2 level 0: 77 × 194,
    was 88 × 273), and each cell is a stored tile byte for byte, so every
    region's tiles can be read at every level (Leica-2 level 5: 4 tiles,
    was 1). A cell past its region's width is `ErrSparseTile`; no blank
    tile is synthesized. `Validate` doesn't hold a stitched grid to
    covering the level, so BIF and MRXS reports are unchanged (0 findings
    on the 3 BIF and 9 MRXS samples, as before).
  - **Measured on Leica-2:** counting the pixels that aren't pure white in
    each twentieth of a level's height, the 9th to 12th twentieths (between
    regions 0 and 2) are now empty at levels 2 to 5; before, they were full
    at levels 4 and 5. The stacked grid is row-major at every level.
    Against OpenSlide 4.0.1 as a black-box oracle, a patch from inside
    each region at each level matches its rendering pixel for pixel at a
    shift of at most 1 px (2 px for two regions at level 4, where the
    regions' own pyramids scale slightly differently from the level); on
    the old placement no patch matched within ±12 px.
  - **Single-region slides are unchanged:** on Leica-1, Leica-Fluorescence-1
    and the synthetic channel scan, every tile and tile location, sampled
    region reads and display tiles, the thumbnail, scaled strips and the
    `Validate` report are identical before and after. CI covers the change
    with a new synthetic file, `regions.scn`: three regions placed off the
    tile grid, one overlapping another.
  - **Empty tiles and repeated IFDs:** an empty tile in a region (offset
    and byte count 0) reads as background in every region read of a
    stitched level, as on any other level. And since a region read now
    draws every region, a file whose main scans name the same IFD twice is
    refused (`ErrUnsupportedSCN`): a crafted repeat would multiply the work
    of every read. No real file repeats one.
- **`TilesInFileOrder` and `TileOrder` follow the stored tiles, not the
  declared grid** (#136). They visited every cell of a level's grid, which a
  file can declare far larger than it is: a 6 KB fuzzed DICOM file declaring
  23 million sparse cells took 12 s and 2.2 GB, and a 7.6 KB NDPI declaring
  8.4 million cells 4 s and 804 MB. A reader without tile locations (NDPI,
  bare DZI) now answers `ErrTileNotStored` at once. DICOM, MRXS and Leica
  SCN list the cells holding stored tiles, and OME-TIFF and QPTIFF levels
  wsireader builds list none, so only those cells are visited. Results are
  identical on every local sample (878 levels), about as fast overall, and
  ten times faster on 3DHISTECH-2. Found by the fuzz targets.
- **A codestream can't make an associated-image decode allocate far more
  than its image** (#137). A decoder allocates the size the codestream's own
  header declares: a fuzzed 790-byte JPEG in a 48×32 BIF overview declared
  about 3 million pixels (9 MB per decode), and JPEG allows 65535×65535
  (13 GB). Associated images, and the PNG and BMP tiles of bare DZI, SZI
  and MRXS, now have their JPEG, PNG or JPEG 2000 / HTJ2K header read
  first. Each side may be at most twice the image's declared side, or that
  side plus 1024 (Leica SCN stores a 101×291 overview in a 512×512 tile).
  A larger header is refused with `decoder.ErrDestinationSize`. JPEG XL,
  WebP and AVIF headers aren't read; no sample has such an associated
  image. Every associated image of the local samples decodes as before.
- **A decoded tile smaller than its place in the level can't make a read
  panic** (#139). `ReadRegion` copied an edge tile's pixels by the level's
  geometry without checking the decoded image: a fuzzed Philips edge tile
  whose codestream declared fewer pixels made the copy run past them (a
  slice-bounds panic). The pixel copy every read goes through
  (`ReadRegion`, `StitchedTile`, `ScaledStrips`, `RenderMacro`) now checks
  both rectangles and returns an error wrapping `ErrCorruptTile`, naming
  the tile.
- **A Leica SCN file naming a directory it doesn't have is refused, not a
  panic** (#140). The SCN XML gives each level's directory numbers. The first
  channel's number was used before it was checked, so a fuzzed file naming
  directory 1 in a one-directory file panicked at open. Every number is
  now checked first.
- **A Leica SCN tile size can't make opening allocate without bound**
  (#141). A cell of a level that its scanned region doesn't cover reads
  as a blank white JPEG, built when a slide opened by filling a raster of
  the declared tile size: a fuzzed 20 KB file declaring
  2,863,311,530 × 64 tiles asked for 733 GB. As BIF does since #118, the
  blank tile is now encoded from a uniform image (the same bytes, no
  raster), at most 4096 × 4096 pixels, and cached per slide instead of
  for the process. It is built when first needed, so a larger tile size
  still opens and only its gap cells fail. Since #152, only a level of
  one region has such cells: the gaps of a level of several regions are
  empty (`ErrSparseTile`). This fix left every tile, `TileMaxSize` and
  `TileBodyMaxSize` of the local SCN samples unchanged.
- **A tile's codestream can't make a decode allocate far more than its
  tile** (#142). A decoder allocates the size the codestream's own header
  declares, which only associated images were checked against (#137): a
  fuzzed 726-byte JPEG tile of a legacy BIF level with 32×40 tiles
  declared 18464×184, so `DecodedTile` and `ReadRegion` allocated 10 MB a
  decode, and JPEG allows 65535×65535 (13 GB). OpenJPEG allocates what
  the header declares even into a caller's buffer. JPEG, JPEG 2000 and
  HTJ2K tile headers are now read first, and a side more than twice the
  level's tile size is refused with `ErrCorruptTile`; so is a header that
  can't be read. No local tile comes close: 152,579 tiles of 871 levels
  were checked, none refused, and none declares more than its level's
  tile size. WebP, AVIF and JPEG XL tile headers aren't read.
- **`TileReader` checks a tile's byte range as `Tile` does** (#143). `Tile`
  and `TileInto` check that a tile lies inside the file before reading it
  (#106), but `TileReader`, which streams a tile without copying it, didn't.
  In SVS, generic-TIFF, OME-TIFF and BIF, a BigTIFF tile offset of 2⁶³ or
  more turned negative, and reading the stream panicked (found by fuzzing a
  BIF file). A tile running past the end of the file, there and in IFE,
  streamed short without an error. `TileReader` now fails as `Tile` does,
  with an error wrapping `io.ErrUnexpectedEOF`. IFE's `Tile` and `TileInto`
  check the range before reading too, so a tile past the end fails with that
  error instead of `io.EOF`. SZI's `TileReader` now refuses the entries
  `Tile` refuses (#107) when it is called, instead of failing partway
  through the stream. A BIF tile with a byte count of 0 and an offset past
  the end of the file now reads empty from `TileInto`, as it does from
  `Tile` and `TileReader`, instead of failing.
- **`TileLocation` is checked as `Tile` is, and the raw reads agree**
  (#144). These were found by reviewing the `TileReader` fix:
  - **`TileLocation` was unchecked.** In generic-TIFF, SVS, OME-TIFF, BIF,
    Philips and Leica SCN it reported a tile's stored offset and byte count
    as they are. A crafted offset or count of 2⁶³ or more came back
    negative, and a range past the end of the file was reported for a tile
    that `Tile` refuses. IFE and SZI likewise reported tiles that `Tile`
    refuses. `TileLocation` now fails as `Tile` does, with an error wrapping
    `io.ErrUnexpectedEOF` (SZI: the #107 entry error).
  - **SZI `Tile` and `TileInto` skipped the CRC.** They returned a tile
    whose CRC-32 is wrong; `TileReader` failed at the end of its stream.
    They now check it too.
  - **IFE `Tile` and `TileInto` failed on some readers.** An `io.ReaderAt`
    passed to `Open` may return `io.EOF` with a read that fills the buffer
    at the end of the source, and the last tile failed then.
  - **A bare DZI tile must be a regular file.** On Windows, a directory in
    place of a tile file read as an empty tile from `TileInto`, while
    `Tile` failed.

  The fuzz harness now checks, at every tile it reads, that `TileReader`
  and `TileInto` return `Tile`'s bytes or fail where it fails, and that a
  location lies inside its source and holds those bytes.
- **An SZI tile's location must lie in the file** (#146). A tile entry's local
  header can place its data past the end of the file while the entry's
  sizes still fit in it. `Tile` and `TileReader` then failed, but
  `TileLocation` reported the range. It now fails too, with an error
  wrapping `io.ErrUnexpectedEOF`. Found by the fuzz harness's new location
  check. `TileLocation` still doesn't check an entry's CRC-32, since that
  needs the tile's bytes; `Tile` and `TileReader` do.
- **MRXS layer counts are checked** (#149). A negative value count in
  Slidedat.ini's `[HIERARCHICAL]` section made opening panic (index out of
  range), found by `FuzzOpenMRXS`. Counts are now refused when negative, and
  when they declare more values than the index file could list. Before,
  a count of 2³¹ in a 200-byte Slidedat.ini meant billions of lookups
  before the open failed. Every local MRXS sample opens as before.
- **A DICOM file's meta group must state its length and transfer
  syntax** (#150). The dataset parser reads the file meta group as far as its
  group length (0002,0000) says. With no Transfer Syntax UID there, it
  guesses the syntax by reading an element under each one, allocating the
  value's declared length first. A group length that didn't match the
  group did the same, which #133's header-walk checks didn't cover: 6 KB of
  input allocated 67 MB, found by `FuzzOpenDICOM`. A file is now refused
  when the group length is missing or isn't the group's size, or when the
  Transfer Syntax UID is missing; PS3.10 requires both. All 980 local DICOM
  files have both, and every local DICOM folder opens as before.

### Tests

- **A fuzz worker that dies leaves what it printed** (#147). `go test -fuzz`
  discards its workers' output. A fatal error outside a failing test
  (running out of memory, a data race, a panic on another goroutine) left
  only "fuzzing process hung or terminated unexpectedly", and the saved
  input can pass when replayed alone. Each worker of the `tests/fuzz`
  targets now sends its crash output to a log in
  `WSIREADER_FUZZ_CRASHDIR` (default: `wsireader-fuzz-crashes` in the
  temp folder). The failing fuzz test names the log, and empty logs are
  removed.

## [0.94.0] — 2026-12-21

### Added

- **OME-TIFF Z-stacks without `PhysicalSizeZ` open, their spacing marked
  unknown** (#125, #135). The schema makes `PhysicalSizeZ` optional, and
  Bio-Formats writes none when it converts a DICOM Z-stack, so such a file
  was refused (#122). It now opens with every focal plane's
  `OffsetMicrons` 0 and the new `Pyramid.FocalPlaneSpacingUnknown` set:
  the planes' order is known, their distance isn't, so tell them apart by
  `Z`. A writer that needs the spacing (DICOM's Spacing Between Slices)
  must refuse or ask for it. A `PhysicalSizeZ` the file gives but that
  can't be used (0, negative, an unconverted unit) is still refused.
  A caller that doesn't check the flag, including a C caller built
  against API 2.5 or older, now gets such a Z-stack with every offset 0
  instead of a refusal.
  - **C API 2.6:** `wr_pyramid_info.focal_plane_spacing_unknown`, appended
    (a 2.0–2.5 caller's struct doesn't get it); the metadata JSON gains
    `"focal_plane_spacing_unknown"` (a boolean, never NaN).
  - **Python:** `Pyramid.focal_plane_spacing_unknown`.
  - Measured on Bio-Formats 9.0.0's conversion of the DICOM Z-stack crop
    as written: the Z-stack opens with 5 planes, nominal 2, spacing
    unknown, and all 245 raw tiles of its planes equal those of the same
    conversion with `PhysicalSizeZ` added.

### Fixed

- **SZI `TileMaxSize` is the level's largest tile** (#134). It was
  tileSize² × 4, an uncompressed RGBA tile, but a tile with overlap
  holding noisy RGBA PNG is larger (1,314 bytes against 1,024 on a
  16-pixel grid), so `TileInto` into a `TileMaxSize` buffer failed. Every
  SZI tile is a ZIP entry whose size the central directory gives, so the
  bound is now exact, found on the first call (73 ms for the 61,458 tiles
  of the Grundium sample; nothing at open).

## [0.93.0] — 2026-12-21

### Security

- **File names read from a slide stay in its folder** (#127).
  - **Bare DZI:** the manifest's `Format` became the tiles' file
    extension unchecked. A crafted `Format="jpeg/../../../../x"` opened,
    and `Level.Tile` returned the bytes of a file outside the slide
    folder. `Format` must now be ASCII letters and digits (DZI and SZI).
  - **MRXS:** the index and data file names in `Slidedat.ini` were checked
    to be one path element, which still let `..` and Windows device
    names through. On Windows, `<folder>\NUL` opens the NUL device
    (measured), so `CON` or `COM1` would open the console or a serial
    port. Names must now also pass `filepath.IsLocal`. Every `[DATAFILE]`
    name is checked at open, since `Slide.Sources` lists them all: an
    unused `../Other.dat` used to be listed as a source.

### Added

- **Fuzz targets for the formats opened from a path** (`tests/fuzz`, #132):
  `FuzzOpenDICOM`, `FuzzOpenMRXS` and `FuzzOpenDZI` write three fuzzed byte
  strings as the format's files into a new folder, open it with `OpenFile`
  and make every read `FuzzOpen` makes, under the same allocation limit.
  Every slide's `Sources` must stay inside its folder. `make fuzz` takes
  `FUZZTARGET`.
- **The harness checks `TileInto` against `Tile`** (#132): a buffer one
  byte short gets `io.ErrShortBuffer`; a stored tile fits `TileMaxSize`,
  and a buffer of that size gets `Tile`'s bytes. `Level.TileMaxSize` now
  documents where it is an estimate (tiles wsireader builds, bare DZI
  tile files). Every tile of the 878 levels of the local samples fits it.

### Changed

- **`OpenFile` errors name each piece once** (WSILabs/wsitools#142, #126,
  #128).
  - **A file that isn't a slide** used to read `wsireader: <path>: wsireader:
    unknown format`; it now reads `<path>: wsireader: unknown format`. A
    reader's refusal reads `<path>: <reader>: …` the same way.
  - **A file that can't be opened** used to give its path twice
    (`wsireader: open "<path>": open <path>: …`); it now reads `wsireader:
    open <path>: …`.
  - **A Leica SCN layout the reader refuses** named the reader twice
    (`leicascn: leicascn: unsupported SCN layout: …`, e.g. Leica-3); it
    now names it once.
  - Only the wording changes: `errors.Is` matches the same errors
    (`ErrUnknownFormat`, `ErrUnsupportedFormat`, `os.ErrNotExist`, …).

### Fixed

- **Philips sparse tiles read the same through `TileInto` as through
  `Tile`** (#129). `Tile` serves a sparse position's blank tile with the JPEG
  tables spliced in a second time, as upstream opentile does; `TileInto`
  served it without them. On Philips-4, all 16,840 sparse tiles came back
  from `TileInto` with different bytes (4,654 against `Tile`'s 5,224).
  `TileMaxSize` and `TileBodyMaxSize` now count the blank tile too: they
  covered only stored tiles, and on a level of small tiles the blank one
  can be larger (1,197 bytes against 743 on the fuzz seed). Found by a new
  fuzz check that `TileInto` matches `Tile`.
- **DICOM `TileInto` reports a short buffer as `io.ErrShortBuffer`**
  (#130), as every other reader does; it returned a plain `dicom: dst too
  small` error. Found by a new fuzz check.
- **A level without a positive size and tile size fails at open** (#131).
  Every read divides by the tile size: a DICOM instance with `Columns` 0
  opened, and `ReadRegion` panicked dividing by zero (found by the new DICOM
  fuzz target). The check is in the Slide's own structure checks, so it
  covers every format; the error wraps `ErrUnsupportedFormat` and names
  the level. Every local sample opens as before.
- **A DICOM file can't make the parser allocate more than it holds**
  (#133). The dataset parser allocates each value at its declared length
  before reading it, and the header walk checked only top-level lengths: an
  element inside a defined-length sequence could declare up to 4 GB (a
  6 KB fuzzed file allocated 32 MB). The walk now descends into
  defined-length sequences and items and checks every length against its
  container. A file the walk can't follow to its end, such as Big Endian
  or Deflated, is refused instead of parsed whole; its pixels were never
  located. All 936 local DICOM files parse as before. Found by the new
  DICOM fuzz target.

## [0.92.0] — 2026-12-20

### Added

- **OME-TIFF brightfield Z-stacks: RGB focal planes** (#122, for
  wsitools' `convert --to ome-tiff --z all`). An RGB Image with
  `SizeZ` > 1, one 3-sample directory per focal plane, opens as one
  pyramid with an RGB plane per focal plane. Offsets come from
  `PhysicalSizeZ`, and the middle plane is nominal, as for gray focal
  planes.
  - The sample is Bio-Formats 9.0.0's OME-TIFF of the DICOM Z-stack crop
    (5 planes 1 µm apart, plus the EDF image as a second pyramid).
  - Every level of every plane must hold 3 unsigned 8-bit samples, or the
    Image is refused naming the plane.
  - Bio-Formats writes no `PhysicalSizeZ` when it converts DICOM, and a
    Z-stack without one stays refused, since its offsets would be
    unknown. The test copy has it added with Bio-Formats' `tiffcomment`.
  - Gates:
    - every raw tile and decoded level of both pyramids, and each
      associated image, equal tifffile's;
    - plane z decodes identically to the DICOM series' plane z wherever
      Bio-Formats copied the tiles (levels 0–2). So Bio-Formats keeps
      DICOM's order from the glass, as #104 assumed.
  - The sample is public in wsi-fixtures v18, as
    `ome-tiff/3DHISTECH-ZSTACK-crop.ome.tiff`. #125 proposes opening
    Z-stacks without `PhysicalSizeZ`.

### Fixed

- **OME-TIFF associated images stored in tiles** (#122). Bio-Formats
  tiles the label, overview and thumbnail when it writes a tiled
  OME-TIFF. The reader read associated images from strips only, so such a
  file failed to open. JPEG tiles are now decoded and assembled, and the
  edge tiles are cut at the image's size. `Bytes` returns an error for
  these images (they are several JPEGs, not one stream), and `Encoding`
  reports `ok=false`.
  - Each tile decodes into one tile-sized buffer, as level tiles do: a
    tile whose JPEG has another size fails before that size is allocated.
  - Every associated-image decode now refuses a declared size whose
    raster overflows `int`. A crafted size used to panic, and the strip
    paths shared the flaw.
- **OME-TIFF `Level.MPP` ignored `PhysicalSizeXUnit`/`PhysicalSizeYUnit`**
  (#122). Level MPP took the number as µm while `Metadata.MPP` converted
  it, so Bio-Formats' conversions of DICOM, which give mm, had level MPPs
  1000× too small. Every earlier sample gives µm and is unchanged.

## [0.91.0] — 2026-12-20

### Added

- **A fuzz harness for files from untrusted sources** (#114).
  `tests/fuzz`'s `FuzzOpen` opens fuzzed bytes with `wsireader.Open`
  and makes the reads a caller would: metadata, TIFF tags, `Validate`,
  raw and decoded tiles, regions, scaled reads, strips, thumbnails,
  composites and associated images.
  - An input fails when a call panics, or allocates more than the input
    and the pixels it decodes explain: a fixed 8 MiB, plus 1,100 bytes
    per input byte (Deflate's ratio), plus 32 bytes per decoded pixel.
    Decoded reads run only for images of at most a megapixel, so a file
    that may legitimately declare a huge image is still opened and read
    raw.
  - Seeds: a small synthetic file of every format `Open` reads from
    bytes (SVS, generic TIFF, COG-WSI classic and BigTIFF, NDPI stripped
    and one-frame, Philips, BIF DP 200 and legacy, QPTIFF brightfield and
    fluorescence, IFE, SZI), written by each format package's
    `TestFuzzSeeds` (`make fuzz-seeds`), plus the committed OME-TIFF and
    Leica SCN test files.
  - `make fuzz` runs it (`FUZZTIME`, default 10m; `FUZZPARALLEL`,
    default 2). On Windows each worker is capped at 2 GiB
    (`WSIREADER_FUZZ_MEMLIMIT_MB`), so a memory bomb fails its input
    instead of taking the machine with it. `WSIREADER_FUZZ_TRACE=1`
    logs each call's allocation, time and error; `WSIREADER_FUZZ_ONLY`
    keeps the seeds whose name contains a string.
  - The seeds run with every `go test`, as do the failing inputs the
    fuzzer finds (`tests/fuzz/testdata/fuzz/FuzzOpen`), once committed
    with their fix.
- **`wsireader.Formats()` lists the formats a build can open** (#109, for
  wsitools' capabilities report). Each `FormatInfo` gives the `Format`
  that `Slide.Format` reports, whether only `OpenFile` can open it from a
  path (DICOM, bare DZI, MIRAX), and whether it is the fallback tried last
  (generic TIFF). The order is the order `OpenFile` tries them. The list
  comes from the registrations themselves, so it reflects the format
  packages actually imported; formats now register under their public
  `Format` value.
- **`wsireader.ErrUnknownFormat`** (#109). `Open` and `OpenFile` already
  returned it when no format claims a file, but from an internal package,
  so callers outside wsireader could only match its message. It is now
  exported, keeps its message (`wsireader: unknown format`), and also
  matches `ErrUnsupportedFormat` under `errors.Is`, so one check still
  catches every file that can't be opened.

### Fixed

- **The C API reports a file that isn't a slide as `WR_ERR_FORMAT`** (#109).
  `wr_open` returned the generic `WR_ERR` (−1) for a file no format claims,
  though `WR_ERR_FORMAT` (−6) is documented as "not a readable whole-slide
  image"; only a file a format recognized and refused got it. Python is
  unaffected: `WSIReaderError` carries the message, not the code.
- **BIF pyramid levels must be numbered 0 to N−1** (#116, found by
  fuzzing). A pyramid IFD whose ImageDescription said `level=-1` panicked
  at open, and a repeated or missing level number indexed levels by the
  wrong number. Now the levels must be numbered 0 to N−1, each once, in
  any IFD order, or the file is refused. All six local BIF samples number
  their levels so.
- **BIF blank tiles are bounded and cached per slide** (#118, found by
  fuzzing). An empty (unscanned) BIF tile entry reads as a white JPEG of
  the level's tile size, and that size comes from the file:
  - Encoding it filled a raster of that size first: a 222-byte file with
    4096 × 4096 tiles allocated 135 MB on the first read of an empty
    tile, and 65535 × 65535 tiles would have needed about 33 GB.
  - The tiles were cached in a package-level map, so each size a file
    declared stayed in memory after the slide closed.

  Now blank tiles are encoded without a raster. The bytes are identical;
  a 1024 × 1360 tile takes 69 ms and 66 KB instead of 136 ms and 10 MB.
  A blank tile may have at most 4096 × 4096 pixels, about 12 times the
  largest real BIF tile. Reading an empty tile larger than that fails with
  a `TileError`, and the file still opens. Each slide keeps its own blank
  tiles. None of the six local BIF files has an empty tile, so their
  output is unchanged.

### Documentation

- **Which way focal-plane offsets point** (#104). A positive
  `FocalPlane.OffsetMicrons` is farther from the glass, toward the
  coverslip, as DICOM defines it. For DICOM the file states the direction.
  For OME-TIFF it is assumed: OME gives Z no physical direction, and
  wsireader's existing reading (offsets grow with the Z index) matches
  Bio-Formats, whose DICOM reader and writer both map the glass-side plane
  to Z 0. Documented on `FocalPlane`, `wr_focal_plane_info`, Python's
  `FocalPlane`, and in the OME-TIFF and DICOM format notes. No reading
  changes; `<Plane PositionZ>` stays unread until a sample has it.

## [0.90.1] — 2026-12-20

### Fixed

- **Strip-stored associated images decode within their size** (#105).
  Labels, thumbnails, overviews and NDPI map pages stored in strips
  (SVS, generic-TIFF, BIF, OME-TIFF, QPTIFF, NDPI; uncompressed DICOM
  associated images) took as much memory as their file chose:
  - An LZW or Deflate strip was inflated to the end of its stream: a
    50 KB strip for a 1×1 label inflated to 64 MiB and allocated 158 MiB,
    and the decode still succeeded.
  - The image was allocated at its declared size before any strip decoded:
    8192 × 8192 over a 3-byte strip allocated 192 MiB.
  - A size past an `int` panicked: in `Decode`, in the re-encoders behind
    `Bytes()`, at open for a planar generic-TIFF image, in DICOM before
    reaching the strip code, and on 32-bit builds for a RowsPerStrip far
    past the height.

  Now each strip decodes only as far as the rows it holds. The image is
  reserved up front at its size, or at what its strips could decode to if
  that is less (Deflate's limit is about 1032:1), so a valid image is still
  allocated once. Out-of-range sizes are refused. The same applies to the SVS and
  generic-TIFF LZW re-encoders behind `Bytes()`. Output is unchanged on
  every local sample: 19,978 strip decodes, each exactly its rows, and
  every associated image hashed before and after. Decode time and
  allocation for valid images are unchanged too. Two cases now behave
  differently:
  - Strips past the image's height aren't decoded, so a damaged one no
    longer fails the read.
  - Data past a strip's rows isn't read, so damage there (a Deflate
    checksum) goes unnoticed, as it already did for tiles.
- **Sizes read from a TIFF are checked against the file before they are
  allocated** (#106). The TIFF readers (SVS, NDPI, Philips, OME-TIFF, BIF,
  Leica SCN, generic-TIFF, COG-WSI, QPTIFF) allocated a tile's or strip's
  byte count as the file stated it, then read. A 1,436-byte SVS whose label
  claimed 256 MiB allocated 256 MiB on every read, and a 64-bit BigTIFF
  count could crash the process. Now:
  - A tile or strip whose byte range runs past the end of the file fails
    when read, before anything is allocated, with an error wrapping
    `io.ErrUnexpectedEOF`. A truncated file still opens; only its damaged
    tiles fail, as before. `TileMaxSize` and `TileBodyMaxSize` count only
    tiles inside the file.
  - Reading all of an image's strips, or all of an NDPI frame's, refuses
    strips that together hold more than the file. One image's strips don't
    share bytes, so more means overlapping ranges: a 15 KB SVS label of
    1,024 overlapping strips allocated 16.8 MB per read. None of the 867
    strip and tile tables in the local samples totals more than its file.
    Tiles are still read one at a time, so legacy BIF files whose tiles
    share data are unaffected.
  - Tag values (ImageDescription, offset tables, ICC profiles…) whose
    count runs past the file aren't allocated: a 26-byte TIFF claiming a
    64 MiB ImageDescription allocated 64 MiB. A BigTIFF count whose byte
    size overflows is an error, where it used to pass as an inline value
    and panic.
  - Generic-TIFF's 32 MB limit on an associated image no longer wraps
    around on 64-bit counts.
  - IFE associated images check their size (up to 4 GiB) before
    allocating it.
  - `WarmLevel` stops at the end of the file, where it used to step page
    by page through a huge range.

  Output is unchanged on every local sample: every tile, level size and
  associated image hashed before and after. Behavior differs only for
  damaged files: an out-of-file tile read through `TileInto` or
  `TileBodyInto` returns the range error instead of `io.ErrShortBuffer`.
- **SZI entries are read within what the ZIP can hold** (#107).
  - `Open` read the manifest and scan-properties.xml in full, however far
    they inflated: a 131 KB SZI allocated 315 MiB at open.
  - Tiles and associated images were allocated at the size the ZIP
    declared: a tile declaring 256 MiB over 3 stored bytes allocated
    256 MiB, and a declared size past an `int` could panic in `TileInto`.

  Now an entry's declared size must be possible. A stored entry holds
  exactly its stored bytes, which lie in the file, and a deflated one
  holds at most about 1032 times its compressed size. The manifest and
  scan-properties.xml may hold up to 16 MiB; the Grundium sample's are
  190 bytes and about 1 KB. Whole-entry reads still check the ZIP CRC.
  Output is unchanged on the local SZI sample.
- **`Open` reads each piece of a file once, however often it is
  referenced** (#110). Each read was already bounded by the file, but
  repeated references multiplied them.
  - **TIFF IFDs:** `File` caches pages by IFD offset, so a SubIFD offset
    repeated N times is parsed once. IFD entry tables that together
    exceed the file fail to open: 200 IFDs at distinct offsets over one
    14 KB entry table used to parse without error. The local samples'
    IFDs take at most 0.73% of their file.
  - **Tag values:** a page's tag values (`TIFFTags`, which associated
    images keep from `Open`) are decoded up to the file's size in total.
    A tag past that keeps its number, type and count but no values: 200
    tags pointing at one 8 KiB value in a 10.6 KB file decoded 9.9 MB.
    The samples' pages use at most 0.86%.
  - **IFE:** associated images, read and kept at `Open`, may total no
    more than the file, so entries naming one block no longer hold it
    once each.

  Output is unchanged on every local sample: every TIFF tag of every
  directory, every tile and every associated image hashed before and
  after.

## [0.90.0] — 2026-12-19

### Added

- **Akoya (PerkinElmer) QPTIFF reader** (#13), `wsireader.FormatQPTIFF`
  (`"qptiff"`), the 14th format: Vectra whole-slide scans, brightfield and
  multiplex fluorescence, in classic TIFF or BigTIFF. Detected by the first
  directory's `Software` tag (`PerkinElmer-QPI`). Clean-room, from
  PerkinElmer's format note and the OME sample scans, with tifffile as
  reference reader and pixel oracle.
  - Every directory's XML description names its `ImageType`. The reader
    checks that they come in the order the format note gives and every
    sample follows, and refuses a file that departs from it rather than
    guess roles from sizes.
  - A brightfield scan opens as one RGB8 plane. A fluorescence scan opens
    as one Gray8 plane per band, named and colored from the band's `Name`
    and `Color`, with its exposure time as the `qptiff.exposure_time`
    channel property (LuCa-7color: `DAPI`, `FITC`, `CY3`, `Texas Red`,
    `CY5`). Composites and composite thumbnails work as for OME-TIFF
    channels.
  - Tiled levels (JPEG, LZW or uncompressed) return their stored tiles,
    with byte locations. The coarsest level is stored in strips: it is
    assembled through `internal/striplevel` (moved out of the OME-TIFF
    reader) and served in level 0's tile size; its raw tiles are
    re-encoded, and `TileLocation` reports `ErrTileNotStored`.
  - Thumbnail, overview and label. `MPP` from `XResolution` in cm (the
    scanner's calibrated pixel size), `Magnification` from `ScanProfile`'s
    scan resolution (20 in every sample; the objective, 10x for LuCa, is in
    the properties), scanner software and `Writer`, acquisition date, and
    the first directory's description elements as `qptiff.*` properties.
  - `Validate` runs the TIFF offset checks and flags a
    `DescriptionVersion` other than 2 as `unverified-version`.
  - Refused with an error wrapping `ErrUnsupportedFormat` that names the
    directory and what doesn't fit: inForm component exports (unmixed
    float32 components: analysis output, not slides), and layouts, sample
    kinds and codecs no sample shows. Broken TIFF structure wraps
    `ErrInvalidTIFF`.
  - Gates: every tile of every band and level of the three OME sample
    scans (two H&E, JPEG and LZW; LuCa-7color, 5 bands), and every
    associated image, decode identically to tifffile (31,013 hashes).
    LuCa's 22,460 tiles are identical to wsireader's reading of
    Bio-Formats' OME-TIFF conversion of the same scan. The four inForm
    exports are refused. CI runs on two crops from wsi-fixtures v17: the
    JPEG H&E scan with the scanner's tiles byte for byte, and LuCa, which
    matches the OME-TIFF crop pixel for pixel. Every tile of both is
    checked against tifffile.
- **C API 2.5:** `WR_FORMAT_QPTIFF` (14). No layout changes.

### Changed

- **Brightfield QPTIFF files open as `qptiff`.** They used to open as
  generic-TIFF: missing their strip-stored coarsest level, with the
  thumbnail reported as a label and the overview untyped. The fluorescence
  scan didn't open at all.

### Fixed

- **BigTIFF rationals stored inline** (found by the QPTIFF reader, #13).
  A BigTIFF IFD entry holds one RATIONAL in its 8-byte cell, which the TIFF
  parser read as a file offset, so `XResolution`/`YResolution` read as
  missing. The two Grundium BigTIFF generic-TIFF samples now report MPP
  0.2506 µm (was 0), and `RenderMacro` works for them instead of failing;
  `TIFFTags` lists those rationals on BigTIFF directories (BIF, OME-TIFF,
  Leica SCN, BigTIFF SVS). Nothing else read differs on the 147 local
  samples. A mistyped resolution tag (two SHORTs, say) now reads as missing.

## [0.89.0] — 2026-12-19

### Added

- **`Validate` reports a DICOM EDF image that doesn't say how it was
  made** (follow-up to #96). PS3.3 C.8.12.4 requires Number of Focal
  Planes (0048,0013) and Distance Between Focal Planes (0048,0014) when
  Extended Depth of Field is YES (Type 1C). An instance that says YES
  without one of them, a level or a label, overview or thumbnail, is a
  `missing-metadata` Warning naming the file and what it lacks (several at
  one level, or several associated images, roll up into one finding with a
  count, naming the first). Reading is unchanged; `EDFFocalPlanes` or
  `EDFFocalPlaneSpacingMicrons` stays 0 when not every level records it.
  Only presence is checked: the standard gives no range for the values.
  Every EDF instance in the local DICOM samples (the 3DHISTECH Z-stack and
  its crop) records both, so none gets a finding.

## [0.88.0] — 2026-12-18

### Added

- **How an extended-depth-of-field image was made** (#96, for wsitools).
  `Pyramid.EDFFocalPlanes` and `Pyramid.EDFFocalPlaneSpacingMicrons` give
  the number of focal planes the scanner combined into an EDF pyramid and
  the distance between them in µm. A writer copying the image into DICOM
  as EDF needs both: PS3.3 C.8.12.4 requires them when Extended Depth of
  Field is YES.
  - **DICOM:** Number of Focal Planes (0048,0013) and Distance Between
    Focal Planes (0048,0014), read from every instance of the pyramid's
    levels. Each is 0 unless all of them record the same usable value. The
    3DHISTECH Z-stack's EDF pyramid: 5 planes, 1 µm apart.
  - **Combined, not stored:** `FocalPlanes` still lists the planes a
    pyramid stores, one for an EDF image.
  - **0** on a pyramid that isn't EDF, and in other formats. No other local
    DICOM sample records either attribute.
  - **C API 2.4** (additive): `wr_pyramid_info` gains `edf_focal_planes`
    and `edf_focal_plane_spacing_microns`, appended past the 2.2 layout.
    The metadata JSON's pyramids gain `edf_focal_planes` and
    `edf_focal_plane_spacing_microns`; Python's `Pyramid` gains the same
    two attributes.

### Changed

- **NDPI focal planes are refused at open** (#94). An NDPI with two or
  more level pages (`Magnification` > 0) of one size would open as a
  pyramid with extra, bogus levels, one per focal plane, and nothing would
  report it; wsitools' `convert` would write them out as levels. tifffile
  makes such pages (one shape and encoding) a Z axis; the guard refuses at
  least wherever it would. Until a sample shows how NDPI stores focal planes (#12),
  open now fails with an error wrapping `ErrUnsupportedFormat` that names
  the size and each page's ZOffsetFromSlideCenter (65424). A nonzero
  offset on its own isn't refused. All 22 NDPI files measured (4 scanner
  models) store one level page per size and open unchanged.

## [0.87.0] — 2026-12-18

### Added

- **Advisory display rotation** (#37). `Metadata.SlideRotation` is the
  turn, in degrees clockwise, that shows the slide landscape with its label
  on the left, as Aperio stores it. `Metadata.LabelRotation` is the turn
  that makes the label's text upright. Each carries a `Source`:
  `RotationSourceFile` (what the file records), `RotationSourceConvention`
  (the format's usual layout) or `RotationSourceNone`.
  - **Never applied:** pixels, sizes, coordinates and associated images
    stay as stored. A viewer decides whether to turn its view, so every
    consumer no longer has to know MIRAX's layout.
  - **MIRAX:** the slide is stored portrait. Its `VIMSLIDE_SLIDE_ROTATION`
    gives the slide rotation when present (Mirax2.2-1: 90; Mirax2.2-4:
    360, which is 0, so it stays portrait), else 90 by convention (CMU-1,
    -2, -3, the quick saves, the SlideMaster export). The label is 180 by
    convention: 4 of the 5 sample labels are stored upside down, but
    Mirax2.2-4's is upright, so a text-orientation detector (openscope-qt's)
    knows better. The rules are the ones openscope-qt applies today.
  - **Other formats:** 0, `RotationSourceNone`.
  - **C API 2.3** (additive): `wr_slide_info` gains `slide_rotation`,
    `slide_rotation_source`, `label_rotation` and `label_rotation_source`
    (`WR_ROTATION_SOURCE_NONE`/`FILE`/`CONVENTION`), appended past the 2.0
    layout. The metadata JSON gains `slide_rotation` and `label_rotation`.
    Python adds `Rotation` and `Slide.slide_rotation` / `label_rotation`.
  - **Tests:** the rules on every local MIRAX sample. The public quick save
    is pinned in Go and Python CI; the C API test runs locally (CI builds
    the library without the fixtures).

### Tests

- **The C API's fixture tests run in CI, on all five platforms.** The
  libwsireader workflow ran the capi Go tests before it fetched any slide,
  and without `WSIREADER_TESTDIR`, so every test that opens a fixture
  skipped there: the channel, 16-bit and focal-plane tests (since
  v0.82.0–v0.84.0) and the DICOM Z-stack and thumbnail tests (v0.85.0,
  v0.86.0). The v0.85.0 notes' claim that the C API tests pin the Z-stack
  crop in CI was wrong until now. The workflow now fetches those slides
  from wsi-fixtures v16 first: `svs.tar` whole, and only the needed files
  streamed out of the OME-TIFF, DICOM and MIRAX tarballs.

## [0.86.0] — 2026-12-17

### Added

- **`Validate` flags a damaged JPEG label, overview or thumbnail** (#88).
  One of the two complete copies in the 3DHISTECH Z-stack folder, the one
  it opens by default, has an overview whose JPEG starts over from its
  first byte after 1 MiB: a second SOI marker and no EOI. It failed to
  decode while `Validate` reported nothing. Every JPEG associated image,
  in every format, now has its markers walked (no pixel decode, so it
  stays fast and works under `nocgo`); a missing SOI or EOI, a second SOI,
  or a segment running past the end is reported under the new
  `CheckCorruptData` code (`corrupt-data`, an Error) at pyramid and level
  −1. An image whose bytes the reader can't produce (a missing codec, a
  layout it doesn't assemble) is skipped. Pyramid tiles aren't walked. Of
  155 local samples (92 JPEG associated images in 45 slides, 12 formats),
  only that overview is flagged.

### Changed

- **A DICOM label, overview or thumbnail in a transfer syntax wsireader
  doesn't know** (RLE, JPEG XL, Deflated Image Frame, ...) reports
  `CompressionUnknown`, not JPEG (#88), so the marker walk doesn't call it
  damaged. It didn't decode either way. Pyramid levels keep the
  best-effort JPEG.
- **A DICOM folder holding several complete copies of a scan opens one
  whose label, overview and thumbnail are intact** (#89). The 3DHISTECH
  Z-stack folder holds two complete copies that tie at 20 levels; the tie
  went to the first Series Instance UID, …672926, whose overview is
  damaged (#88). Among series tied on levels, the first whose JPEG
  associated images pass `Validate`'s marker walk now wins, so that folder
  opens …770079; failing that, the first UID, as before. `OpenFile` and
  `ListWSMSeries` (`Dominant`, C `wr_dicom_list_series`) still agree.
  Those images are read only on a tie, so a folder with one series, or a
  clear winner, still reads only headers.

### Fixed

- **A DICOM label, overview or thumbnail whose one frame spans several
  fragments reads whole** (#88). PS3.5 §A.4 allows it; only the first
  fragment was read, so the image didn't decode, and the marker walk
  would have called it damaged. No local sample has one.
- **A DICOM label, overview or thumbnail reports the size it decodes to**
  (#87). The size came from the instance's Total Pixel Matrix, which
  3DHISTECH writes swapped for its thumbnail: 2024 × 896 for an
  896 × 2024 JPEG. `AssociatedImage.Size()`, `wr_associated_info` and
  Python's `associated_info` said 2024 × 896 while the image decoded to
  896 × 2024; a C caller that kept the stride from a size query got
  `WR_ERR_BUFFER`. When a single-frame associated image's Total Pixel
  Matrix doesn't fit in its frame, the frame's size (Columns × Rows) is
  now used, and `Validate` reports it (`non-conformant-format`, at pyramid
  and level −1): other readers that trust it get the wrong size. A frame
  larger than the Total Pixel Matrix (a padded tile, which is legal) keeps
  the Total Pixel Matrix, as before. Pinned on the wsi-fixtures
  v16 crop in the Go, C API and Python tests.

## [0.85.0] — 2026-12-17

### Added

- **DICOM focal planes (Z) and extended-depth-of-field images** (#85, #42
  step 6). A series whose levels store several focal planes in one
  TILED_FULL instance (or concatenation) opens with one plane per focal
  plane: `Pyramid.Plane(0, z)`. A 3DHISTECH Pannoramic MIDI scan (DICOM
  WG-26 2025 Connectathon, 5 planes 1 µm apart) used to be refused at
  open.
  - **Two pyramids:** 3DHISTECH stores every level twice, as the Z-stack
    and as its extended-depth-of-field (EDF) image, at the same size. The
    EDF image opens as pyramid 0 (what `Default()` and the thumbnail show;
    sharper than any single plane), the Z-stack as pyramid 1. The series
    splits only where EDF and other levels share a size; otherwise it is
    one pyramid as before, marked EDF when every level is.
  - **`Pyramid.ExtendedDepthOfField`** marks an EDF image. **C API 2.2**
    (additive) adds `wr_pyramid_info.extended_depth_of_field` and the
    metadata JSON key `extended_depth_of_field`; Python adds
    `Pyramid.extended_depth_of_field`.
  - **Focal planes:** the frames of a TILED_FULL level run through the
    focal planes from the glass toward the coverslip (PS3.3 C.7.6.17.3),
    and no instance gives a plane's Z offset, so `OffsetMicrons` is
    `(z − nominal) × Spacing Between Slices`. The nominal plane is the
    middle one, `(Z − 1) / 2`, as for OME-TIFF: on the sample it is the
    sharpest.
  - **Refused at open,** wrapping `ErrUnsupportedFormat` and naming what is
    missing, until a sample shows them: TILED_SPARSE focal planes (per-frame
    Z offsets), levels with different numbers of planes, frames that aren't
    planes × tiles, a missing or differing Spacing Between Slices, focal
    planes with several optical paths, and fluorescence focal planes.

### Changed

- **The DICOM folder's default series counts EDF and Z-stack levels apart,
  and skips a level missing part of its concatenation** (#85).
  `SeriesInfo.LevelCount` (`volume_level_count`) counts the levels of every
  pyramid: an EDF pyramid and a Z-stack of 10 levels each count 20. The
  Z-stack sample's folder holds a partial copy of the series, missing the
  first part of level 0's Z-stack, whose UID sorts first; it tied at 10
  levels and was opened, then refused. The complete series now wins, 20
  to 17. Brightfield and fluorescence series count as before.

### Fixed

- **A TILED_FULL DICOM concatenation missing its last part is refused**
  (#85). Without In-concatenation Total Number, which 3DHISTECH doesn't
  write, only the frame count shows the loss. Such a level used to open
  with its last tiles reading blank; now it fails to open, wrapping
  `ErrUnsupportedFormat` ("a part is missing?"), and doesn't count in
  series selection. Sparse concatenations were already checked.

### Tests

- **The 3DHISTECH Z-stack against pydicom** (local only, 6.8 GB): all
  25,494 raw tiles of each complete series (50,988 in all), every plane
  and level of both pyramids, equal the frames pydicom reads from each
  instance's items, placed by the TILED_FULL order; that includes level
  0's Z-stack, split across two instances inside plane 3. At level 3 the EDF image and the
  middle plane show the same place.
- **Synthetic Z-stack series** cover the two-pyramid layout, a
  concatenation splitting a plane, shared open files, each refusal, and
  series ranking with a partial copy.
- **New public fixture:** `dicom/3DHISTECH-ZSTACK-crop` (wsi-fixtures v16,
  CC BY 4.0): 8192 × 4096 px of level 0, every focal plane of every level
  of both images, structure kept: level 0's Z-stack in two parts split
  inside a plane, and 3DHISTECH's canned blank tile (a progressive JPEG
  under the baseline transfer syntax). Levels 0–4 keep the source's
  frames; levels 5–9 are re-encoded. All 294 raw tiles equal pydicom's
  frames; Go, C API and Python tests pin them in CI.

## [0.84.0] — 2026-12-16

### Added

- **OME-TIFF focal planes (Z)** (#42 step 5). An OME Image stored as one
  1-sample directory per (channel, focal plane) opens as one pyramid with a
  plane per pair: `Pyramid.Plane(c, z)`. retina_large (a confocal stack of
  2 channels × 64 planes 0.2 µm apart, with Imaris' second resolution level
  as a second Image of 2 × 32) used to fail at open; both pyramids now read
  bit-exact against tifffile, every plane and level.
  - **Focal planes:** `FocalPlanes[z].OffsetMicrons` is `PhysicalSizeZ`
    per plane from the nominal plane. OME marks no plane in focus, so the
    nominal plane is the middle one, `(Z − 1) / 2` (31 of 64), following
    BIF's convention. `Default()` and the composite thumbnail show it:
    retina_large's red channel is empty at plane 0.
  - **Mapping:** planes come from each `<TiffData>` in `DimensionOrder`
    (XYZCT and XYCZT alike). `<Plane PositionZ>` isn't read: no sample has
    one.
  - **Palette channels:** a palette directory (PhotometricInterpretation 3)
    whose ColorMap maps every index to itself in the components it lights
    (index × 256 or × 257, the rest 0) reads as Gray8 indices, the tint
    left to the channel's color. retina_large stores every plane so, red or
    green. Any other palette is indexed color and is refused.
  - **Channel and Z pyramids stored only in strips** get virtual tiles of
    the caller's `WithTileSize`, else 512 × 512, wherever they sit in the
    file, raw tiles re-encoded as LZW (`TileLocation`: `ErrTileNotStored`).
    They used to fail at open ("no TileWidth"), as a brightfield OME stored
    only in strips still does.
  - **Refused at open,** wrapping `ErrUnsupportedFormat` and naming what is
    missing, until a sample shows them: focal planes without a finite,
    positive `PhysicalSizeZ` or in a unit not converted to µm (pixel, Å, …),
    RGB focal planes, channels × focal planes without a `DimensionOrder`,
    and palettes of 16-bit samples. Time points stay refused (no time
    axis).

### Changed

- **Assembled strip levels are cached within the memory budget.** An OME
  level stored in strips is assembled whole before its first tile is
  served, and each used to keep its pixels as long as the slide was open.
  They now share a least-recently-used cache of 1/4 of `WithMemoryBudget`
  (256 MiB by default), so a viewer focusing through retina_large's 128
  planes (538 MB assembled) stays within it; an evicted level is assembled
  again when next read. Every other sample's stripped levels still fit
  whole (LuCa-7color 88 MB, Leica-2 48.5 MB).

### Fixed

- **An OME Image claiming more planes than the file has directories** is
  refused at open. A tiny file with a huge `SizeC` (since step 1) or
  `SizeZ` made the reader allocate a plane table of that size: a panic
  (`makeslice: len out of range`) that ended a C or Python caller's
  process, or gigabytes before a refusal.

### Tests

- **retina_large against tifffile** (local): every decoded tile and every
  whole level of all 192 planes (both pyramids) matches tifffile bit for
  bit, at 512- and 200-pixel tiles (3,200 and 15,680 hashes).
  `DisplayDefaults` and level-0 composites (add and max) at four focal
  planes of each pyramid match a NumPy reference, including plane 0, where
  the red channel is empty.
- **Synthetic Z-stacks** (`formats/ometiff/testdata/make_zstack.py`) cover
  gray and palette stacks, both `DimensionOrder` mappings, palettes in
  tiles, `WithTileSize`, a strip-only Z pyramid after a tiled one, and the
  indexed-palette and too-many-planes refusals. The strip cache has unit
  tests, including that `WithMemoryBudget` reaches it.
- **New public fixture:** `ome-tiff/retina_large_crop.ome.tiff`
  (wsi-fixtures v15, CC BY 4.0): a 576 × 384 crop of every plane and level
  of retina_large, reproducible from the full file. Per-level digests over
  all planes, composites, the C API and the Python binding are pinned to
  tifffile and NumPy on it.

## [0.83.0] — 2026-12-16

### Added

- **Fluorescence Leica SCN: channels as planes** (#42 step 3). A
  fluorescence main scan whose channels are stored as separate tiled JPEG
  directories of one 8-bit gray sample, one per (level, channel), opens as
  one pyramid with one Gray8 plane per channel. Leica-Fluorescence-1 (3
  channels, 4 levels) used to open as one RGB plane (see Changed).
  - **Channels:** `Pyramid.Channels` gives each channel's name and display
    color from `<channelSettings>` (`rgb="#0000ff"`), `Samples` 1 and
    `BitsStored` 8. The filter settings are in `Properties`:
    `leica.excitation_filter`, `leica.dichromatic_mirror`,
    `leica.suppression_filter`, `leica.exposure_time` and `leica.ccd_gain`.
    Exposure and gain are the XML's values verbatim; no document gives the
    exposure's unit.
  - **Raw tiles** are each channel's stored JPEG. `Tile`, `TileLocation`
    and `TIFFDirectories` are per plane, and each channel's directory is a
    `DirLevel` of its plane.
  - **Composites and thumbnails** work as for OME-TIFF channels.
  - **Refused at open,** wrapping `ErrUnsupportedFormat` and naming what
    is missing, until a sample shows them: channels in several regions, a
    `<dimension z>` (focal planes) on any main scan, and a channel
    directory that isn't one 8-bit BlackIsZero sample in JPEG. A (level,
    channel) the XML doesn't list fails with `leicascn.ErrUnsupportedSCN`.
    The reader used to take IFD 0, the collection photo, for it, though
    nothing read it then.
- **JPEG decodes to Gray8** from a 1-component (grayscale) JPEG: the
  component as stored. Gray8 from a color JPEG would drop color, so it
  fails with `decoder.ErrUnsupportedPixelFormat`. OME-TIFF JPEG channels
  stay refused, since no OME sample has them.
- **Fluorescence DICOM: one plane per optical path** (#42 step 4, fixes
  #41). A series whose every optical path is epifluorescence (Illumination
  Type DCM 111743), stored one instance per (level, optical path) as every
  IDC fluorescence collection is, opens as one pyramid with one Gray8 or
  Gray16 plane per path, even with a single path. Series of several paths
  were refused at open; 16-bit native frames didn't decode.
  - **Order:** by Optical Path Identifier as numbers when every identifier
    is a non-negative integer (`"0"` … `"39"` in IDC), else as strings.
  - **Channels:** `Name` is the Optical Path Description (else the
    identifier), `BitsStored` is Bits Stored, and `Color` is nil (no file
    gives one; the default palette applies). `Properties` carry
    `dicom.optical_path_id` and `dicom.illumination_wavelength_nm`.
  - **Pixels:** native frames decode as Gray8 or Gray16, JPEG 2000 frames
    too, 8-bit JPEG baseline frames as Gray8. Raw tiles are each instance's
    frames.
  - **Refused at open,** wrapping `ErrUnsupportedFormat` and naming what is
    missing, until a sample has them: several optical paths or focal planes
    in one instance, signed samples, fewer bits stored than allocated, mixed
    bit depths, a photometric other than MONOCHROME2, a transfer syntax that
    doesn't decode to gray (HTJ2K, JPEG-LS, RLE), paths whose levels differ,
    and a series mixing epifluorescence and other paths. A single-path
    series that fails these checks opens as one plane, as before.
  - **Unchanged:** brightfield DICOM, including gray (MONOCHROME2) brightfield,
    which stays one RGB plane.
- **JPEG 2000 decodes gray codestreams.** A 1-component codestream of
  unsigned samples decodes as stored: Gray8 up to 8 bits, Gray16
  (little-endian) for 9 to 16 bits. On request it widens to RGB8 or RGBA8
  (from 8 bits) or RGB16. Signed or wider samples fail with
  `decoder.ErrUnsupportedPixelFormat`. Such codestreams used to fail as
  corrupt.

### Changed

- **A single-path fluorescence DICOM series opens as a channel plane**
  (#42 step 4).
  - **Before:** one RGB plane. 8-bit reads returned the gray value in R, G
    and B, and 16-bit frames didn't decode.
  - **Now:** one Gray8 or Gray16 channel plane, as in a multichannel
    series. Ask for `decoder.RGB8` to get the old 8-bit pixels.
  - **Unchanged:** a single-path series that fails the channel checks (for
    example 12 of 16 bits stored) still opens as before.
- **DICOM listing counts levels, not instances.** `SeriesInfo.LevelCount`
  is the number of distinct VOLUME sizes: a fluorescence series' optical
  paths count once (IDC-HTAN-OHSU: 5, not 60). A folder opens its series
  with the most levels (`Dominant`), so a fluorescence series of many paths
  no longer outranks a brightfield one with more levels. Brightfield-only
  folders choose as before.
- **Leica SCN fluorescence opens as channel planes.**
  - **Before:** one RGB8 plane, channel 0's gray copied into R, G and B.
  - **Now:** `s.Default()` is channel 0 as Gray8, with the same raw tile
    bytes. Reads default to Gray8, and the thumbnail is the composite of
    the channels. `WithSRGB` is a no-op on it.
  - **Unchanged:** brightfield SCN, and a fluorescence scan with a single
    channel, which still opens as one RGB plane (no sample has one).

### Fixed

- **`OpenFile` reports DICOM refusals.**
  - **Before:** an error from the DICOM reader that wrapped
    `ErrUnsupportedFormat` made `OpenFile` try the other formats and
    report "unknown format". That covered a sparse level without frame
    positions, a broken concatenation, and step 4's refusals.
  - **Now:** only "not a DICOM WSM file or folder" falls through to the other
    formats; everything else is reported as the DICOM reader says it, and
    still wraps `ErrUnsupportedFormat`.
- **Bilinear upscaling no longer darkens or wraps the top and left edges**
  (#77).
  - **Before:** an upsample's first row and column sample the source at
    −0.25. The kernel took a weight of 1.25 on the edge pixel and −0.25
    on its neighbor, extrapolating. 8-bit values then wrapped: a white top
    row came out 63, and `[0, 255]` upscaled to 4 pixels came out
    `193 64 191 255`. The 16-bit kernel clamped only the extremes, so
    `[100, 200]` gave 75 at the edge.
  - **Now:** sample coordinates are clamped to the image, so the edge
    takes the edge pixel (`0 64 191 255`).
  - **Who sees it:** upscaled bilinear reads only (`WithResampleKernel(
    resample.Bilinear)` past level 0). Downscaling never sampled outside
    the image and is byte-identical, and so are the other kernels.
- **Box covers every source pixel** (#79).
  - **Before:** box edges were computed in floating point, and at some
    fractional ratios the last box stopped one pixel short. At 15 → 11,
    11 × (15/11) came out just under 15, so the last source column (or
    row) was dropped.
  - **Now:** the edges are ⌊d·n/out⌋ in exact integers, in every Box
    kernel (RGB, gray, 16-bit).
  - **Who sees it:** Box reads at the ratios where the float edges were
    off. Integer ratios, such as Box's usual 2× and 4×, are unchanged.
- **`DecodedTileInto` into a destination with padded rows on JPEG, JPEG 2000
  and the other compressed codecs.** Found during #42 step 3.
  - **Before:** the codecs wrote packed rows over the padding, so every row
    after the first landed in the wrong place. NDPI did too on edge tiles
    and scaled reads, where its fast path falls back to the codec. v0.82.0
    fixed only LZW, Deflate and uncompressed tiles.
  - **Now:** a padded destination is never handed to a decoder. The tile is
    decoded into a packed buffer, then copied row by row.
- **The JPEG decoder checks a caller's `Dst`** (for direct users of the
  `decoder` package; reads through a `Slide` always passed a matching one).
  - **Before:** only its size was checked. A `Dst` of another format was
    filled and kept its label, and one with a short `Pix` was written past
    its end.
  - **Now:** a `Dst` whose `Format` differs from the decoded format fails
    with `decoder.ErrUnsupportedPixelFormat`, and one too small with
    `decoder.ErrDestinationSize`. A padded `Dst` gets its rows at its own
    `Stride`.

### Tests

- **Leica-Fluorescence-1 against tifffile:** every tile of every channel
  and level (432) and every whole-level read (12) matches tifffile bit for
  bit (local only). The tests pin interior and edge tiles of each channel.
- **Composites against NumPy:** `DisplayDefaults` and `RenderComposite` of
  Leica-Fluorescence-1 match a NumPy reference computed from tifffile's
  level arrays, byte for byte: at two level sizes, add and max, default and
  custom displays.
- **Synthetic SCN files** (`formats/leicascn/testdata/make_channel_scn.py`)
  cover the channel path in CI: a two-channel scan, every tile against
  tifffile, and each refusal. Leica-Fluorescence-1 isn't in wsi-fixtures.
- **DICOM fluorescence against wsidicom and pydicom:** every channel and
  level of IDC-HTAN-OHSU (60, 8-bit), IDC-HTAN-WUSTL (27, 16-bit), and the
  two coarsest levels of an htan_hms (72, 16-bit) and an htan_tnp_sardana
  series (80, 16-bit JPEG 2000) match byte for byte. wsidicom 0.38 shows
  only OHSU's level 0, so OHSU's other levels were checked against frames
  assembled with pydicom.
- **16-bit DICOM composites against NumPy:** `DisplayDefaults` and
  `RenderComposite` of IDC-HTAN-WUSTL (27 channels) match a NumPy reference
  computed from pydicom's frames, byte for byte.
- **Gray JPEG 2000:** lossless 8-, 12- and 16-bit test codestreams
  (`decoder/jpeg2000/testdata/make_gray.py`) decode to exactly the
  encoded samples.
- **New public fixtures:** `dicom/IDC-HTAN-WUSTL` and
  `dicom/IDC-HTAN-TNP-SARDANA` (wsi-fixtures v14, CC BY 4.0): 27 channels
  of 16-bit uncompressed, and the coarsest level (40 channels, 16-bit JPEG
  2000) of a CyCIF series.

## [0.82.0] — 2026-12-16

### Added

- **Fluorescence OME-TIFF: 8-bit channels as planes** (#42 step 1). An OME
  Image whose channels are stored as separate 1-sample 8-bit directories,
  with one focal plane and one time point, opens as one pyramid with one
  plane per channel. LuCa-7color (5 channels, 2.09 GB) was refused at open
  before.
  - **Channels:** `Pyramid.Channels` gives each channel's OME name and
    color (`Channel.Color`, from the signed RGBA `Color` int), `Samples` 1
    and `BitsStored` 8. `pyr.Plane(c, pyr.NominalFocalPlane)` is channel
    `c`, with its own levels; `s.Default()` is channel 0.
  - **Mapping:** planes are numbered in `DimensionOrder` and mapped to
    directories through `<TiffData>` (`IFD`, `FirstC`/`FirstZ`/`FirstT`,
    `PlaneCount`), as tifffile does.
  - **Still refused** at open, with an error wrapping `ErrUnsupportedFormat`
    that names what is missing: more than one focal plane (#42 step 5), more
    than one time point (wsireader has no time axis), pixel types other than
    `uint8` and `uint16` (16-bit channels: step 2, below), palette
    directories, and planes stored in
    another file. Also refused: channels compressed with JPEG or JPEG 2000
    (gray decodes only from LZW, Deflate or uncompressed data so far; those
    come with #42 steps 3 and 4), and a single-directory image with one gray
    sample per pixel in one of those raw codecs. Such an image used to open
    as RGB and fail every tiled read; with no sample of it at hand, it is
    refused clearly. A single 1-sample JPEG image still opens, as RGB.
- **OME-TIFF stripped levels in LZW, Deflate or no compression** (#42).
  LuCa-7color stores levels 3–5 of each channel in strips of one row each
  (level 3: 4,320 strips).
  - **Assembled once:** such a level (8-bit, 1 sample or 3 interleaved,
    Predictor 1 or 2, any rows per strip) is assembled and served as virtual
    tiles at the pyramid's tile size (512 px on LuCa). Decoded reads crop it
    exactly.
  - **Raw tiles:** `Level.Tile` returns the crop, padded to the full tile
    (0 on a gray level, white on RGB), re-encoded losslessly as TIFF LZW. The
    level reports `CompressionLZW`, and a tile decodes to exactly that.
    `TileLocation` returns `ErrTileNotStored`.
  - **Unchanged:** JPEG strip levels (Leica-1/-2, v0.78.0) are
    byte-identical.
- **Gray8 pixels.** A fluorescence channel plane's native format is
  `decoder.Gray8` (`Plane.Format()`), and every read of it returns Gray8
  unless asked for another format.
  - **Conversions** are lossless only. `decoder.CanConvert(from, to)` is the
    rule: Gray8 → RGB8 or RGBA8 (gray replicated), RGB8 → RGBA8 (alpha
    0xFF), Gray16 → RGB16, and the identity. RGB → gray and 16 → 8 bits
    fail with `decoder.ErrUnsupportedPixelFormat`.
  - **New:** `decoder.CanConvert`, `decoder.ResolveFrom(requested, native)`
    (zero means native), `decoder.ConvertInto(src, dst)`, and
    `Plane.ResolveFormat(f)`, the format a read of that plane returns when
    `f` is asked for.
  - **Resampling:** the `resample` kernels (and the internal box halver)
    take Gray8 images, so scaled reads, `ScaledStrips` and
    `Plane.RenderThumbnail` work on channel planes. Source and destination
    must have the same format. RGB8 and RGBA8 output is byte-identical. The
    public `resample` package now refuses a zero-format image with
    `decoder.ErrUnsupportedPixelFormat`; it used to treat one as RGB8. Set
    the image's `Format`, as `decoder.NewImageFormat` does.
- **Composites of channels.** `Pyramid.RenderComposite(z, src, out, d,
  mode)` renders the channels at focal plane `z` as one RGB8 image: the
  level-0 rectangle `src`, resampled to `out`, each visible channel tinted
  through its display window.
  - **Display settings:** `ChannelDisplay` (`Channel`, `Color`, the window
    `Start`/`End` in stored units, the data range `Min`/`Max`, `Visible`)
    and `Combine` (`CombineAdd`, OMERO's sum; `CombineMax`, "lighten").
  - **Math:** each visible entry's plane is read with
    `Plane.ReadRegionScaled(src, out)` (Lanczos, 0 outside the image). Then
    for each output pixel and component k (R, G, B), in float64:

    ```
    acc[k] = 0
    for each visible entry e of d, in d's order:
        x = the entry's plane's Gray8 value at the pixel
        v = clamp((x − e.Start) / (e.End − e.Start), 0, 1)
            (when e.End ≤ e.Start: v = 1 if x ≥ e.End, else 0)
        c = v × e.Color[k]
        CombineAdd: acc[k] = acc[k] + c
        CombineMax: acc[k] = max(acc[k], c)
    output[k] = uint8(min(255, floor(acc[k] + 0.5)))
    ```

    An empty or all-invisible `d` renders black. The window is linear, `Min`
    and `Max` aren't used, and the slide's ICC profile doesn't apply.
  - **Defaults:** `Pyramid.DisplayDefaults(z)` gives one entry per channel.
    `Color` is the file's color, else a fixed palette by channel index
    (blue, green, red, cyan, magenta, yellow, white, cycling). `Start` and
    `End` are the 0.1st and 99.9th percentiles (nearest rank) of the
    channel's coarsest level, with `End = Start + 1` when they meet. `Min`
    and `Max` are the type's range (0 and 255), and `Visible` is true. The
    result is cached per pyramid and focal plane.
  - **Checks:** `Pyramid.CheckComposite` runs every check `RenderComposite`
    makes before it reads pixels, with the same errors.
  - **Thumbnails:** `Pyramid.RenderThumbnail`, and so
    `Slide.RenderThumbnail`, renders the default composite (combined as
    `ThumbnailCombine` says, below) of a pyramid with more than one channel
    or a 1-sample channel. It is
    RGB8, or RGBA8 on request. `Pyramid.RendersComposite` reports which
    pyramids do. `Plane.RenderThumbnail` still renders one plane (Gray8 for
    a channel), and brightfield thumbnails are unchanged.
- **C API 2.1** (additive; no struct layout changes).
  - **`wr_channel_display`** (48 bytes, `struct_size` first): `channel`,
    `color_rgb[3]`, `visible`, `start`, `end`, `min`, `max`. In an array,
    every element carries the same `struct_size`.
  - **`WR_COMBINE_ADD`** (0) and **`WR_COMBINE_MAX`** (1).
  - **`wr_display_defaults(s, pyramid, z, out, cap, &count)`**:
    `Pyramid.DisplayDefaults`. `out == NULL` is a size query, and
    `cap < count` is `WR_ERR_BUFFER` with `count` set.
  - **`wr_render_composite(s, pyramid, z, x, y, w, h, out_w, out_h, d, n,
    mode, &px)`**: `Pyramid.RenderComposite` into an RGB `wr_pixels`, with
    the size query and capacity rules of `wr_read_region_scaled`.
  - **Gray reads:** a channel plane reads through `wr_pixels` as `samples`
    1, `bits` 8, or widened to RGB or RGBA when asked.
  - **`wr_thumbnail`** of a fluorescence slide is the default composite,
    RGB. **`WR_DECODE_SRGB`** is a no-op on gray planes and composites
    (`color_managed` 0, no error).
  - `wr_api_version` reports 2.1; the metadata and DICOM-series JSON report
    `"api_version": [2, 1]`.
- **Python:**
  - **`Pyramid.display_defaults(z=None)`** returns a list of
    `ChannelDisplay` (`channel`, `color`, `start`, `end`, `min`, `max`,
    `visible`), one per channel.
  - **`Pyramid.render_composite(x, y, w, h, *, out_w, out_h, display=None,
    mode="add", z=None)`** returns an `(out_h, out_w, 3)` `uint8` array.
    `display=None` uses the defaults, `mode` is `"add"` or `"max"`, and
    `z=None` is the nominal focal plane.
  - **Reads:** channel planes read as `(H, W)` `uint8` arrays, and
    `Slide.thumbnail` of a fluorescence slide is the RGB composite.
  - **Library:** any 2.x library still loads; the two new calls need 2.1
    and raise `WSIReaderError` on 2.0.
- **Fluorescence OME-TIFF: 16-bit channels** (#42 step 2). Channel
  directories may hold 16-bit unsigned samples as well as 8-bit. XT375 (22
  channels, 5712 × 4779, 682 MB, written by palom; Zenodo 19355873, CC BY
  4.0) was refused at open before. It now opens as one pyramid of 22 Gray16
  planes.
  - **What opens:** every channel directory, at every level, holds one
    unsigned 16-bit sample with black as zero, in LZW, Deflate or
    uncompressed tiles, in a little-endian file, without a predictor. All
    channels have the same bit depth. Every level is checked before any is
    built. The OME `Type` `uint16` is accepted.
  - **Channels:** `Channel.BitsStored` is the OME `SignificantBits` when
    the file gives one that fits (9–16 for 16-bit channels), else the
    directories' bits (16 on XT375, which gives none).
  - **Still refused** at open, with an error wrapping `ErrUnsupportedFormat`
    that names what is missing: 16-bit samples in a big-endian file,
    Predictor 2 on 16-bit samples, and 16-bit stripped levels (no sample has
    any of these); channels of different bit depths; `SignificantBits` of 8
    or fewer in 16-bit channels; and a channel directory without
    `BitsPerSample`, which counts as 1, the TIFF default (step 1 took it as
    8).
- **Gray16 pixels.** A 16-bit channel plane's native format is
  `decoder.Gray16`: one little-endian `uint16` per pixel, in the file's
  units. Every read returns it unless asked for another format: tiles,
  `Into` reads, regions, stitched tiles, scaled reads, strips and
  thumbnails. Pixels outside the image read 0.
  - **Conversions:** Gray16 widens to RGB16 (gray replicated). 16 → 8 bits
    fails with `decoder.ErrUnsupportedPixelFormat`: the composite is the way
    to 8-bit display pixels.
  - **Resampling:** every `resample` kernel, and the internal box halver,
    takes Gray16 and RGB16. Samples are computed wide, rounded half up and
    clamped to 0–65,535, so a Lanczos overshoot clamps instead of wrapping.
    Each RGB16 channel resamples exactly as a Gray16 image would. 8-bit
    output is byte-identical (the golden hashes are unchanged).
- **Composites of 16-bit channels.** `RenderComposite`, `CheckComposite`
  and `DisplayDefaults` take Gray16 channels.
  - **Math:** the same as above, with `x` a 16-bit sample and the window in
    stored 16-bit units (0–65,535). A 16-bit channel computes each pixel with
    the same float64 operations, in the same order. 8-bit channels keep
    their 256-entry table, and their composites are unchanged.
  - **Defaults:** `Start` and `End` are the 0.1st and 99.9th percentiles of
    the coarsest level, as for 8-bit. `Min` and `Max` are that level's
    actual minimum and maximum, since 16-bit signal rarely spans the type:
    XT375 reaches 65,074, but its 99.9th percentiles run from 406 to 16,095
    across channels. 8-bit channels keep 0 and 255. For a constant channel,
    `End = Start + 1` can sit one above `Max` (an 8-bit channel constant at
    255 gets `End` 256); rendering is unaffected, but a slider over `[Min,
    Max]` should allow for it.
- **`Pyramid.ThumbnailCombine()`**: how a composite thumbnail combines the
  channels. It is `CombineAdd` for up to 7 channels, where each default
  color differs, and `CombineMax` for more. Added, XT375's 22 channels made
  a thumbnail that was 98% white; their maximum is 0.7% white. LuCa-7color's
  thumbnail (5 channels) is unchanged, and so is `RenderComposite`.
- **C API, 16-bit channels** (still API 2.1; no new calls or struct
  layouts).
  - **Reads:** a 16-bit channel plane reads through `wr_pixels` as
    `samples` 1, `bits` 16 (little-endian, `stride` in bytes), or as RGB
    `3 × 16` with the gray value replicated. 8-bit requests and `4 × 16` fail
    with `WR_ERR_UNSUPPORTED`, for a size query too.
  - **Info:** `wr_plane_info` reports `bits` 16, and
    `wr_channel_info.bits_stored` and the metadata JSON's `bits_stored`
    report the significant bits.
  - **`wr_macro`** is RGB at the default plane's bit depth: `3 × 16` on a
    16-bit slide.
  - **Composites:** `wr_display_defaults`, `wr_render_composite` and
    `wr_thumbnail` take 16-bit pyramids. Composites and thumbnails stay RGB
    `3 × 8`, and `wr_thumbnail` combines as `ThumbnailCombine` does.
- **Python, 16-bit channels:** 16-bit planes read as `(H, W)` `uint16`
  arrays (`<u2`), and `rgba=True` on one raises `WSIReaderError`.
  `Slide.macro` is `(H, W, 3)` `uint16` on a 16-bit slide.
  `Pyramid.display_defaults`, `Pyramid.render_composite` and
  `Slide.thumbnail` take 16-bit pyramids, and `Slide.thumbnail` uses
  `mode="max"` beyond 7 channels.

### Changed

- **Reads default to the plane's native format.**
  - **Before:** a read with no `WithFormat`, or into a destination with a
    zero `Format`, returned RGB8.
  - **Now:** it returns the plane's native format, `Plane.Format()`: RGB8
    for brightfield, as before, and Gray8 for a fluorescence channel. This
    covers `DecodedTile`, `ReadRegion`, `StitchedTile`, `ReadRegionScaled`
    (and their `Into` forms), `ScaledStrips`, `Plane.RenderThumbnail` and
    `RenderMacro`. Associated images stay RGB8.
- **Out-of-image pixels follow the plane.** Areas outside the image,
  stitched gaps and empty sparse cells read white on RGB planes, as before,
  and 0 (no signal) on a single-sample plane. A widened read widens the 0:
  an RGBA8 read of a gray plane is opaque black there. `RenderMacro` of a
  fluorescence slide draws channel 0 on a 0 background.
- **`WithSRGB` is a no-op on single-sample planes**, whatever the output
  format, and on composite thumbnails. A channel's samples are signal, not
  colors the slide's ICC profile describes, so nothing is converted and
  nothing fails (`ColorManaged` is false). `RenderComposite` takes no
  options.
- **Planar strip images decode** (PlanarConfiguration 2: every strip of
  sample plane 0, then plane 1, and so on).
  - **Before:** strip images were always decoded as interleaved. DICOM
    native associated images with Planar Configuration 1 (color by plane)
    came out with the planes read as interleaved pixels.
  - **Now:** each plane's strips are decoded in turn, the predictor
    reversed per plane, and the planes interleaved. LuCa-7color's
    thumbnail, Overview and Label (RGB, planar, LZW, one row per strip)
    match tifffile. OME's `Bytes()` on planar pages still returns strip 0,
    as upstream opentile does.
- **Generic TIFF: planar strip images open.**
  - **Before:** a multi-strip LZW associated image with PlanarConfiguration
    2 failed the open.
  - **Now:** the file opens and `Decode` returns the image. `Bytes()` is
    one LZW stream of the planes back to back, and `Encoding` reports
    `ok=false`, since `AssociatedEncoding` has no PlanarConfiguration (as for
    OME).
- **OME associated-image names match case-insensitively**, and "overview"
  is the overview type.
  - **Before:** only an exact "label", "macro" or "thumbnail" was an
    associated image, so LuCa-7color's "Overview" and "Label" would have
    been read as main pyramids.
  - **Now:** the trimmed name is matched case-insensitively, and "macro" or
    "overview" gives `AssociatedOverview`.

### Fixed

- **Reads into an RGBA destination on JPEG levels** (#69).
  - **Before:** `DecodedTileInto`, `ReadRegionInto` and `StitchedTileInto`
    with an RGBA8 destination and no `WithFormat` returned scrambled pixels
    on JPEG levels. The JPEG codec followed the requested format (RGB8 by
    default) and packed 3-byte pixels into the 4-byte buffer, while JPEG
    2000 followed the destination. `ReadRegionScaledInto` failed with an
    internal error instead, and a `WithFormat` that contradicted the
    destination was accepted.
  - **Now:** with no `WithFormat`, the destination's `Format` decides. A
    zero `Format` still means the plane's native format, RGB8. A
    `WithFormat` that differs from the destination's `Format` fails before
    decoding with the new `ErrFormatMismatch`.
  - **Unchanged:** reads that pass a matching `WithFormat`, or none with an
    RGB8 or zero-format destination, return the same pixels as before.
- **RGBA8 reads of LZW, Deflate and uncompressed levels.**
  - **Before:** they failed with a destination-size error, for example
    `DecodedTile(…, WithFormat(RGBA8))` on an ImageScope LZW export. These
    codecs copy the stored RGB samples verbatim, and the read allocated
    their destination in the requested format.
  - **Now:** they decode into the stored layout and add alpha, matching
    the RGB8 read.
- **`ReadRegionScaledInto` into a destination with padded rows.** Found
  during #42 step 2.
  - **Before:** it copied the pixels as one block and ignored the
    destination's `Stride`. In a destination whose rows are wider than its
    pixels (a view into a larger buffer), every row after the first landed
    in the wrong place.
  - **Now:** it copies row by row, at each image's stride.
- **`DecodedTileInto` on LZW, Deflate and uncompressed tiles into a
  destination with padded rows.** Found during #42 step 2.
  - **Before:** it failed with `ErrDestinationSize`. These codecs fill a
    tightly packed buffer.
  - **Now:** the tile decodes into a packed buffer and is copied row by
    row.

### Tests

- **LuCa-7color against tifffile:** every plane and every level of
  LuCa-7color (2.09 GB, 5 channels) matches tifffile exactly: the public
  crop in full, the original sampled (local only).
- **Composites against NumPy:** `RenderComposite` and `DisplayDefaults`
  match a NumPy reference computed from tifffile's planes with the math
  above, byte for byte: on the crop at two levels (one tiled, one stripped),
  add and max, default and custom displays; on the original at level 4.
- **Brightfield is byte-identical:** every read, hashed on 147 local
  samples after step 1 and 149 after step 2, is the same before and after
  this work.
- **New public fixture:** `ome-tiff/LuCa-7color_crop.ome.tiff`
  (wsi-fixtures v12, CC BY 4.0), cut from every level of LuCa-7color with
  its structure kept: 5 LZW channels, tiled and one-row-strip levels,
  SubIFDs, and the planar RGB associated images.
- **XT375 against tifffile:** every tile of every channel and level of
  XT375 (968 tiles) matches tifffile bit for bit (local only). The tests
  pin level 3 of every channel, interior and edge tiles at every level, the
  RGB16 reads and the raw Deflate tiles at tifffile's offsets.
- **16-bit composites against NumPy:** `DisplayDefaults` and
  `RenderComposite` of the XT375 crop match a NumPy reference computed from
  tifffile's level arrays with the math above, byte for byte: at two level
  sizes, add and max, default and custom displays (windows above 255, an
  empty, an inverted and a fractional window).
- **16-bit refusals:** tiny synthetic files
  (`formats/ometiff/testdata/make_16bit_refusals.py`) cover a big-endian
  file, Predictor 2, a stripped 16-bit level and mixed bit depths.
- **New public fixture:** `ome-tiff/XT375_crop.ome.tif` (wsi-fixtures
  v13, CC BY 4.0), cut from every level of XT375 with its structure kept:
  22 Deflate channels of 16 bits, 1024 × 1024 tiles, SubIFD levels.

### Notes

- **Bilinear upscaling darkens the top and left edges** (#77). Found while
  adding Gray8 to the resamplers. It is on `main` too, and the Gray8 path
  shares the kernel. It is tracked separately and not fixed here, since the
  fix changes RGB output of upscaled bilinear reads. Downscaling, which
  nearly every scaled read, strip and thumbnail does, isn't affected.
  Step 2 found that the 8-bit kernel can also wrap there: upscaling
  `[0, 255]` from 2 to 4 pixels gives `193 64 191 255`, where the first
  pixel should be about 0. The new 16-bit kernel clamps correctly; the
  8-bit one is left as is, so 8-bit output doesn't change in this release.
- **Box drops the last source column or row at some ratios** (#79). Found
  while adding 16-bit resampling: at 15 → 11, the last output pixel leaves
  out the last source pixel. Integer ratios are probably unaffected. The
  16-bit Box kernel computes its box edges as the 8-bit one does, so it has
  the same behavior. Not fixed here, since the fix changes Box output.

## [0.81.0] — 2026-12-15

### Changed (breaking)

- **Slide → Pyramid → Plane → Level** (#42 step 0). Navigation changes so
  that fluorescence channels and focal planes can come next without another
  break. **Output is identical:** every tile, region, scaled read, strip,
  stitched tile, tile location and associated image matches v0.80.0 byte
  for byte. This was checked by hashing every read on 147 local samples,
  86 of them IDC DICOM series. Migration guide:
  `docs/migrations/2026-12-14-planes-step0.md`.
  - **Pyramid** is now a container of **planes**, one per (channel, focal
    plane), in DICOM's sense of the word. New fields and methods:
    `Channels`, `FocalPlanes`, `NominalFocalPlane`, `Planes`, `Plane(c, z)`,
    `LevelCount()`, `Size()`.
  - **Plane** holds the levels and the cross-level reads that were on
    `Pyramid`: `ReadRegionScaled(Into)`, `ScaledStrips`,
    `BestLevelForDownsample`, `RenderThumbnail`, `ThumbnailSize`, plus
    `Format()`.
  - **`Slide.Default()`** is pyramid 0, channel 0, the nominal focal plane:
    the brightfield shortcut. `Slide.Levels()` and `Slide.Level(i)` are
    gone; `Slide.Pyramid(i)` now returns an error (`ErrPyramidOutOfRange`).
  - **Level:** `PyramidIndex` and `FocalPlane` are replaced by
    `Level.Plane()`.
  - **Removed:** the unused v0.7 `TileCoord`, `Level.TileAt` and
    `ErrDimensionUnavailable`. There is no time axis.
  - **Every reader reports one plane per pyramid for now.** Fluorescence and
    Z-stacks are still refused at open.
- **`decoder.PixelFormat` is samples × bits**: `struct{Samples, Bits
  uint8}`, with `RGB8`, `RGBA8`, `Gray8`, `Gray16` and `RGB16`
  (`PixelFormatRGB`/`RGBA` are gone).
  - The zero value means the plane's native format, which is RGB8 for every
    slide today.
  - A format the plane can't produce fails before decoding with
    `decoder.ErrUnsupportedPixelFormat`, which replaces
    `decoder.ErrUnsupportedFormat`. That old name was easy to confuse with
    `wsireader.ErrUnsupportedFormat`.
  - An unknown format used to fall through to RGB in some paths; it now
    fails.
- **C API 2.0:**
  - **Handles:** `wr_plane` and `wr_level` handles come from
    `wr_default_plane`, `wr_plane_get` and `wr_level_get`. They are owned by
    the slide and invalid after `wr_close`.
  - **Signatures:** per-level calls take a `wr_level`, and
    `wr_read_region_scaled` takes a `wr_plane`.
  - **New calls and fields:** `wr_channel_info_get`,
    `wr_focal_plane_info_get` and `wr_plane_info_get`; `wr_pyramid_info`
    gains the channel and focal-plane counts, the nominal plane and the
    level-0 size.
  - **Pixels:** `wr_image` is renamed `wr_pixels`. `pixel_format` becomes
    `samples` + `bits` in it and in `wr_decode_opts`, and `WR_PIXEL_*` is
    removed.
  - **Removed fields:** `wr_level_info.focal_plane`.
  - **Struct sizes:** the minimum struct sizes are the 2.0 layouts.
- **Python:**
  - **New:** `Slide.pyramids`, `Slide.pyramid(i)` and `Slide.default`;
    `Pyramid.plane(c, z)`; channel and focal-plane info.
  - **New reads:** `Plane.read_region_scaled` and `Level.stitched_tile`,
    which the binding didn't have before. The scaled read's output size is
    keyword-only: `read_region_scaled(x, y, w, h, out_w=512, out_h=384)`.
  - **Removed:** `Slide.levels`; use `slide.default.levels`.
  - **Library:** the binding requires libwsireader 2.x.

### Changed

- **NDPI raw tiles decode each frame once.** NDPI stores a level as strips
  8 rows tall and up to 4096 pixels wide. wsireader builds each raw tile by
  cropping it, losslessly, out of a frame of strips, and libjpeg-turbo's crop
  decoded the whole frame for every tile. A frame often holds several tiles
  (8 on Hamamatsu-1's level 0 at the default 480-px tiles, 16 at 240 px), so
  one frame was decoded up to 16 times.
  - **Now:** a frame's DCT coefficients are decoded once into a per-slide
    cache, and each tile is cropped from them (`internal/jpegturbo` `Frame`,
    through the libjpeg API). Output is **byte-identical**: every raw tile
    of 7 NDPI files, at three tile sizes, hashes the same as before. Tiles
    that cross the image edge, frames holding one tile, and anything that
    fails take the old path.
  - **Speed** (Hamamatsu-1 level 0, 480-px tiles):
    - A row-by-row walk, as in raw-tile copies such as wsitools' lossless
      conversions: 56 → 280 tiles/s. A full walk of all 7 files took 760 →
      126 s at 240-px tiles.
    - 8 concurrent requests for one frame: p50 24.6 → 20.7 ms.
    - 16 workers panning like viewers: 501 → 614 tiles/s with the default
      cache, about 1,370 with a 1 GiB cache.
    - 16 workers reading random tiles, with no locality: about 4% slower
      (≈476 → ≈456 tiles/s), the cost of keeping frames that are never
      reused.
  - **Memory:** the cache holds 1/16 of the read memory budget
    (`WithMemoryBudget`, `WSIREADER_READ_MEMORY_BUDGET`, the C API's
    `memory_budget`): 64 MiB by default. A decoded frame takes about 6 bytes
    per pixel, 10.5 MiB for 3840×480, so 64 MiB holds about six level-0
    frames of Hamamatsu-1. A tile server with many concurrent viewers can
    raise the budget. Decoded-pixel reads (`DecodedTile`, `ReadRegion`,
    `ScaledStrips`) are unchanged: they already decode each strip once.
  - **Build:** `internal/jpegturbo` now also uses libjpeg-turbo's libjpeg
    API (`jpeglib.h`, pkg-config `libjpeg`). Linux builds need the
    libjpeg-turbo development package (`libjpeg-turbo8-dev` on Ubuntu).
  - **License:** the crop repeats libjpeg-turbo's own `tjTransform` steps,
    so it is credited in `NOTICE`, with its license in
    `third_party/libjpeg-turbo/`.

## [0.80.0] — 2026-12-15

### Changed

- **COG-WSI v0.2: any `BLOCK_ORDER`** (wsitools#86). The COG-WSI spec now
  lets a level's tiles be stored row-major, column-major, or along a Hilbert
  or Morton curve. The ghost area's `BLOCK_ORDER` names the order
  (`ROW_MAJOR`, `COLUMN_MAJOR`, `HILBERT`, `MORTON`). Readers must open the
  file whatever the value, since tiles are found through `TileOffsets`.
  - **Before:** the COG-WSI reader refused any `BLOCK_ORDER` but
    `ROW_MAJOR`.
  - **Now:** it accepts any value, and the key must still be present.
    `Level.TileOrder` still measures the real order.
  - **Spec:** the vendored copy (`docs/specs/2026-05-20-cog-wsi-format.md`)
    is updated to v0.2. Its new §4.3 defines each order exactly.

## [0.79.0] — 2026-12-14

### Added

- **Tile order in the file** (#66, requested by wsitools).
  - **`tileorder` package:** public, moved from wsitools
    `internal/tiff/tileorder` so the reader and the writer share one
    definition. It provides `RowMajor`, the new `ColumnMajor`,
    `HilbertCurve` and `Morton`, plus `ByName`, `Known` and `InOrder`.
  - **`Level.TilesInFileOrder(ctx)`:** lists the stored tiles sorted by
    source, then offset, so a file can be read front to back in any order.
  - **`Level.TileOrder(ctx)`:** the strategy the stored tiles follow
    exactly, or nil when none does. It is measured, not taken from the
    format, and cached per level.
  - **Measured on the local samples:**
    - Aperio level 0 and MIRAX quick saves are column-major.
    - Leica GT450 DICOM stores the bottom row first.
    - Philips, both BIF generations (the DP 200 in serpentine swaths) and
      Iris follow no fixed order.
  - **Docs:** each `docs/formats/` page now has a "Tile order in the file"
    section with these results.
  - **Not yet:** a declared-order marker (the planned TIFF tag 65088 / IFE
    attribute) isn't read until wsitools defines it.

## [0.78.0] — 2026-12-13

### Fixed

- **OME-TIFF levels stored as JPEG strips now read correctly** (#60).
  - **What was wrong:** Leica-1/-2.ome.tiff store their small levels
    (2 and up) as planar JPEG strips, one per row per color plane. wsireader
    read only strip 0, as upstream opentile does, so those levels showed
    one row over gray.
  - **How it surfaced:** with libjpeg-turbo 3.x, one such level (Leica-1
    level 3) failed outright with "Transform is not perfect".
  - **Now:** every strip is decoded and the level assembled. Decoded reads
    are pixel-identical to tifffile on every such level of both files.
    `Level.Tile` re-encodes each tile as JPEG (quality 95), and
    `TileLocation` reports `ErrTileNotStored`.
  - **Tests:** the Leica parity snapshots, which pinned the gray output,
    now pin the real tiles (levels 2+ only). The Python oracle skips these
    levels, as it skips labels.
  - **Related fix:** single-strip one-frame levels now compare the JPEG's
    own SOF size, not the page size, before padding.

- **OME-TIFF: multichannel and Z-stack files are refused clearly** (#42).
  - **Before:** they failed with unrelated errors. LuCa-7color (5
    fluorescence channels) gave "associated thumbnail StripOffsets: tag 273
    missing", and retina_large (2 channels × 64 Z) gave "no TileWidth".
  - **Now:** a main image stored as more than one plane fails at open with
    an error wrapping `ErrUnsupportedFormat` that names what it has.
    Channel planes are counted from the TIFF directory's samples per pixel,
    because CMU-1-Small-Region.ome.tiff lists three 1-sample channels for
    plain RGB.
  - **Image mapping:** OME Images are now mapped to TIFF directories by
    `<TiffData IFD>` rather than by position, which picked the wrong page
    once an image took several. Every brightfield file we hold maps the same
    either way.

### Tests

- **MRXS: CMU-2 and CMU-3 measured.** Both are version 1.9 full scans like
  CMU-1. Level 0 is bit-exact against OpenSlide (24 more golden regions), and
  every level registers with OpenSlide within 0.31 px.
  - The adjacent-level registration gate now skips blank-glass regions
    (luminance standard deviation below 2), where the shift estimator has
    nothing to lock onto. It drifted to its ±3 px window edge on three
    CMU-3 regions (texture ≤ 0.3).

## [0.77.0] — 2026-12-13

### Added

- **MRXS: BMP and PNG images, and exported slides** (#40). Three
  openslide-testdata samples that had never been measured now read, each
  checked against OpenSlide 4.0.1 as a black box:
  - **BMP24 images** (`Mirax2.2-4-BMP`) were refused. They are plain
    uncompressed 24-bit Windows bitmaps with rows stored bottom-up, now
    decoded in pure Go. This adds `wsireader.CompressionBMP` (C
    `WR_COMPRESSION_BMP` = 12, **C API 1.5**), available in every build.
  - **PNG images** (`Mirax2.2-4-PNG`) already read; the pixels are now
    confirmed.
  - **Version 2.3 exports** (`CMU-1-Exported`, 3DHISTECH SlideMaster's MRXS
    export that eliminates overlaps) were refused for lacking a camera layout.
    They are the stitched slide re-tiled into 256×256 images edge to edge,
    now placed on that grid.

  Level 0 is bit-exact against OpenSlide on all three (36 more golden
  regions). Higher levels register within 0.51 px, and the export is
  identical on every level. The 1/16 quick save's canvas, 3–8 px larger
  than OpenSlide's, is documented as blank margin: no single rule fits all
  three CMU-1 variants.

- **NDPI AuthCode and format version** (#9, #11). `ndpi.Metadata` gains
  `AuthCode`/`AuthCodeTag` (tag 65428, or 65429; level 0) and `FileFormat`
  (tag 65420), also as `Properties["hamamatsu.AuthCode"]` and
  `["hamamatsu.FileFormat"]`. `Validate` warns about a level with a McuStarts
  table but no AuthCode (`missing-metadata`) and about a FileFormat other
  than 1 (new `CheckUnverifiedVersion`, `unverified-version`). The basis is
  20 NanoZoomer files from 4 scanner models: every McuStarts level carries 65428 (an
  opaque code, different on each level), 65429 is on none, and FileFormat is always 1. None of
  them gets a finding. `docs/formats/ndpi.md` gains a table of the vendor tags
  on each page type. Reading is unchanged.

## [0.76.0] — 2026-12-13

### Changed

- **An Aperio SVS thumbnail now takes the slide's ICC profile** (#53).
  `AssociatedColor` reports it as `ColorSourceSlide` (C
  `WR_COLOR_SOURCE_SLIDE`, Python `"slide"`, `icc_size` the slide's), and
  `WithSRGB` / `WR_DECODE_SRGB` convert it with the slide's transform, as
  for `wr_thumbnail`. No document says the thumbnail is built from the
  pyramid, so this rests on measurement: on 25 files written by Aperio
  software (Aperio Image Library v8.0.19–v12.4.7, FS90, ImageScope exports),
  the thumbnail registers with a pyramid render at zero offset and differs
  only by resampling, with no color shift. Grundium SVS thumbnails are recolored
  (green +30–39 on tissue), so they stay `ColorSourceNone`, as do labels,
  overviews, IFE thumbnails and every other writer. Readers opt in through
  the new optional `SlideColorer` interface. `ColorSourceSlide` was
  reserved and unreported before, so C and Python callers that only expected
  `NONE`/`OWN` should accept it.

### Fixed

- **Color management builds one lcms2 transform per profile** (#53). RGB and
  RGBA each built their own (~120–180 ms apiece), so `wr_srgb_check` (RGB)
  followed by RGBA decodes paid twice. RGBA now converts through the RGB
  transform (packed per chunk, alpha untouched), which is byte-identical to
  lcms2's RGBA transform: checked on all 16.7 M colors for four profiles.
  CMU-2.svs, RGBA, release DLL: first `wr_tile_decoded` 182 → 7 ms.
- **RGBA scaled reads take the codec-scaled fast path** (#53). It was RGB
  only, so RGBA thumbnails and `ReadRegionScaled` fell back to a full decode
  plus Lanczos: a 64-px RGBA `wr_thumbnail` of CMU-2 took ~300 ms on every
  call, with or without color management (11 ms in RGB). RGBA now equals the
  RGB result plus opaque alpha (it was a slightly different resample before).

## [0.75.0] — 2026-12-13

### Added

- **Leica SCN: a synthesized `label` associated image** (#8), the bottom
  third of the brightfield collection photo at its largest stored size
  (1616×1556 on every sample), so SCN can answer "where is the label" like
  BIF and NDPI. Measured on all four OpenSlide Leica samples: the label sits
  at the bottom of the photo, not the top as the issue assumed. Leica-1 and
  Leica-2 are bit-identical to OpenSlide's `macro` image. `overview` is
  unchanged.

- `Level.Predictor`: the level's TIFF Predictor (tag 317) for svs, generic
  TIFF, OME-TIFF and Philips TIFF. Decoded reads already apply it; it matters
  to callers that copy raw tiles (`RawTile` / `TileInto`) into another TIFF,
  which must then carry the same tag.

### Fixed

- **Leica SCN: `overview` decoded to its padded 512×512 tile** instead of
  the 101×291 it reports. `Decode` now crops to `Size`.

- **Tiled LZW / Deflate / uncompressed levels with Predictor = 2 decode to
  pixels** (#50). The tile path returned the horizontally differenced samples
  as-is, so every predictor-compressed pyramid (Aperio ImageScope LZW exports;
  libtiff / GDAL / libvips output written with `predictor=2`) read back as a dark,
  edge-like image through `DecodedTile`, `DecodedTileInto` and `ReadRegion`.
  Associated images already reversed it. Predictor = 3 (floating point) now
  returns `ErrUnsupportedCompression` instead of wrong pixels.

- **MRXS parallel raw-tile reads scale** (#39): data files are now
  memory-mapped, following `WithBacking` like single-file slides
  (`BackingAuto` maps and falls back to `ReadAt`). They were read with
  `(*os.File).ReadAt`, which on Windows holds a per-file lock, so
  parallel `Tile` calls got slower with more goroutines. CMU-1 on Windows:
  67k → 213k tiles/s on one goroutine, 47k → 250–350k on eight. New
  `mrxs.OpenBacking` and `wsireader.SetMRXSPathOpenHookBacking` (the old
  hook setter still works).

## [0.74.0] — 2026-12-12

### Added

- **Tile byte locations** (#24): `Level.TileLocation(tx, ty)`,
  `Level.TileLocations(ctx)` and `Slide.Sources()` report where a stored
  tile's bytes live, so a tile server can fetch it with one range read. The
  bytes, spliced with `TilePrefix()` (or as they are when it is nil), equal
  `Tile`. Reported for SVS, generic TIFF, COG-WSI, tiled OME-TIFF, Leica
  SCN, Philips (stored tiles), BIF, IFE, SZI, DICOM (encapsulated and
  native frames) and MRXS. Tiles wsireader builds (every NDPI level,
  one-frame OME-TIFF levels, blank fills) and bare DZI return the new
  `ErrTileNotStored`; empty cells return `ErrSparseTile`. `Sources()` paths
  are relative to the opened path. Design and measurements:
  `docs/superpowers/specs/2026-12-12-tile-locations-design.md`.
- **C API 1.4**: `wr_tile_location_get`, `wr_tile_prefix`, `wr_source_count`,
  `wr_source_path`, the `wr_tile_location` struct and status
  `WR_ERR_NOT_STORED` (-12). Python: `Level.tile_location(x, y)` (a
  `(source, offset, length)` tuple, or `None`), `Level.tile_prefix()` and
  `Slide.sources`.
- **DZI metadata from a `scan-properties.xml` sidecar** (#7). A bare DZI now
  reads the SZI scan-properties file beside its `.dzi`, so `Metadata()`
  reports MPP, magnification, scanner identity and the writer (it was always
  empty). The `.dzi` stays standard Deep Zoom. The sidecar is used only when
  its image size matches the manifest, or it gives none and the `.dzi` is
  alone in its directory; otherwise `Validate` reports why it was ignored.
  The scan-properties parser moved to `internal/dzi`, shared with the SZI
  reader (output unchanged).

### Fixed

- **DICOM: an empty cell of a sparse level returns `ErrSparseTile`** (wrapped
  in `TileError`), as IFE and MRXS do, instead of a plain "tile absent"
  error. C callers get `WR_ERR_SPARSE`. Found while measuring tile locations
  for #24.
- **Empty cells read as white in `ReadRegion`, `ReadRegionScaled` and
  `ScaledStrips`** instead of failing the whole read. Any region or strip
  that touched an empty cell of a DICOM sparse level or an IFE null tile
  returned `ErrSparseTile`, so such slides couldn't be viewed past an empty
  cell or converted to DZI. An empty cell is now background, like the area
  outside the level (MRXS already rendered its gaps this way). Only
  `ErrSparseTile` is treated so: a broken tile still fails the read.
  `Level.Tile` and `DecodedTile` still return `ErrSparseTile`.

## [0.73.0] — 2026-12-12

### Added

- **DICOM: uncompressed (native) pyramid levels.** Levels stored with
  Explicit VR Little Endian pixel data used to fail to open ("Pixel Data is
  not encapsulated"). Frames are now located by computed offset. 8-bit RGB
  (either planar configuration) and 8-bit MONOCHROME2 (expanded to gray RGB)
  decode; more than 8 bits, MONOCHROME1 and YBR return
  `decoder.ErrUnsupportedFormat`, with raw tiles still readable. Measured on
  NCI Imaging Data Commons (IDC) series: htan_vanderbilt now opens
  (pixel-identical to wsidicom).

### Changed

- **DICOM: multichannel, Z-stack and duplicate-level series are refused**
  instead of mis-assembled. A fluorescence series that stores one channel per
  instance (IDC HTAN: 12 channels × 5 levels) became 60 one-channel levels in
  arbitrary order; it now fails to open, naming the channels. So do instances
  holding several optical paths or focal planes, and series with two
  different instances of one level size. Multichannel reading isn't designed
  yet.
- **DICOM: a VOLUME instance covering a different extent than level 0 is
  left out of the pyramid**, and `Validate` warns `inconsistent-pyramid`.
  IDC tcga_hnsc has a 144×54 VOLUME instance imaging half of level 0's
  height at 14.17× its pixel spacing, which wsireader listed as level 1.

### Fixed

- **MRXS: white stripes through the tissue at low power.** At the deepest
  levels a camera's piece is under 3 px wide, and rounding piece sizes and
  positions separately left 1-px columns between adjacent cameras uncovered
  (CMU-1 level 9: 254 such pixels in the tissue; seen in openscope-qt on
  CMU-2). A piece that stops short of an adjacent scanned camera by at most
  2 px now reaches it. Only uncovered pixels change; level 0 stays
  bit-identical to OpenSlide. The registration gates couldn't see a 1-px
  seam; a new gate checks that every adjacent scanned camera pair touches.

### Tests

- wsi-fixtures v11 adds four IDC DICOM series (CC BY): two PixelMed
  conversions (JPEG, JPEG 2000) in the tile-hash snapshot suite, the
  tcga_hnsc stray instance, and the 12-channel htan_ohsu fluorescence
  series (checked to be refused). All four are required in CI.

## [0.72.0] — 2026-12-11

### Added

- **3DHISTECH MIRAX (`.mrxs`) reader** (#6), `wsireader.FormatMRXS`, the
  13th format. Open the `.mrxs` file with `OpenFile`; its sibling folder
  (Slidedat.ini, index, data files) is found from it. Brightfield only:
  fluorescence slides are refused with an error wrapping
  `ErrUnsupportedFormat`, and BMP-tiled slides aren't supported yet.
  Clean-room, from OpenSlide's format description and measurements of the
  openslide-testdata samples, with OpenSlide 4.0.1 as a black-box oracle.
  - Levels are stitched from the measured camera positions (like BIF):
    `OverlapMode` is `OverlapStitched`, and `ReadRegion`, `ScaledStrips` and
    `StitchedTile` composite the slide. `Level.Tile` returns the stored
    images on the level's image grid; cells without one return
    `ErrSparseTile`.
  - Level 0 matches OpenSlide's `read_region` bit for bit (48 regions on four
    samples, including both quick saves and a v2.2 slide). Above level 0
    OpenSlide draws at fractional positions with antialiasing; ours round to
    the nearest pixel and register with it to within 0.51 px (mean 0.1).
    Level sizes equal OpenSlide's (a few pixels more on the 1/16 quick save).
  - Label, overview and thumbnail associated images; magnification, MPP,
    scanner model and software, scan date and time, and every `[GENERAL]`
    and scan-data key as `mrxs.<SECTION>.<KEY>` properties.
  - `Validate` reports index entries past the end of their data file and
    data files that are missing or belong to another slide.
- **C API 1.3:** `WR_FORMAT_MRXS` (13). No layout changes.

## [0.71.0] — 2026-12-11

### Added

- `resample.ImageIntoContext`: `ImageInto` that stops when its context is
  done (it checks every 16 rows).

### Fixed

- **`ScaledStrips` honors cancellation, and is exact and ~20× faster at
  scale 1** (#14). Cancelling a strip read's context (`WithStripContext`)
  could take seconds or not be seen at all; wsitools' `convert --to dzi`
  ignored Ctrl-C on NDPI. Three causes, each measured on CMU-1.ndpi
  (51,200-px strips):
  - `Next` noticed the context only while waiting for a tile, and here the
    workers had decoded every tile first. It now checks on entry and before
    resampling, and resamples with `resample.ImageIntoContext`.
  - At scale 1 each strip was resampled from one extra source row: 2.2 s of
    Lanczos per strip, and not the source pixels. Lanczos (the default)
    changed ~10% of bytes, Bilinear and Box a row. Identity strips are now
    copied: exact with every kernel, ~120 ms per strip. Downscaled strips are
    unchanged.
  - `fillWhite` set one byte at a time (~0.2 s per 40 MB strip); it now
    fills with doubling copies. `ReadRegion` uses it too.

  A cancel now ends a strip read within ~0.1 s at scale 1, and within
  ~0.3 s for a 2/3-scale read with 2,048-row strips. The NDPI
  `ScaledStrips` memory gate holds (CMU-1 peak heap 1,965 MiB, limit 2,300).

## [0.70.0] — 2026-12-11

Raw associated-image bytes change on purpose in this release (see the
`AssociatedImage.Bytes()` and OME-TIFF Predictor entries under Fixed); pyramid
tiles of existing slides are unchanged. The C API stays 1.2.

### Added

- **DICOM: concatenations** (#28). A pyramid level stored as several
  instances sharing a Concatenation UID (0020,9161) now opens as one level:
  parts are ordered by In-concatenation Number and their frames joined.
  - Each part's Concatenation Frame Offset Number must equal the frames
    before it, the parts must match in size, tiling, transfer syntax and
    series, and In-concatenation Total Number (when present) must equal the
    parts found. Otherwise the series doesn't open (an error wrapping
    `ErrUnsupportedFormat`) rather than showing a missing part as blank.
  - Listing's `volume_level_count` and the dominant-series rule count a
    concatenation once.
  - Verified on openslide-testdata's 3DHISTECH-2 (CC0, 2.4 GB, local-only):
    level 0 is 41,382 frames in two parts. Tiles from both parts register
    with level 1 (mean difference ≤4 vs 6–59 one tile over).
- **DICOM files are found by their DICM preamble, whatever their name**
  (#28). Folders were scanned for `*.dcm` only; DICOM files often have no
  extension (3DHISTECH SlideMaster writes `4_1`, `4_2`, …).

### Fixed

- **DICOM: a sparse level without the `TILED_SPARSE` token is no longer
  scrambled** (#28). An absent Dimension Organization Type was read as
  raster order, laying sparse frames out in the wrong places. Every type but
  `TILED_FULL` now takes frame positions from the per-frame Plane Position
  (Slide), as wsidicom and libdicom do. Every DICOM fixture declares its
  type, so their output is unchanged (byte-identical).
  - A sparse level without a position for every frame, which the standard
    requires (PS3.3 A.32.8.4), no longer falls back to raster order: the
    series doesn't open (an error wrapping `ErrUnsupportedFormat`, naming the
    file) instead of guessing where the frames go.
- **`AssociatedImage.Bytes()` is a decodable JPEG for stripped associated
  images** (WSILabs/wsitools#59, #61). `Decode()` was always right; `Bytes()`,
  which consumers copy verbatim (wsitools' DICOM writer, `wr_associated_raw`),
  wasn't:
  - **SVS:** the restart interval for joining a thumbnail's strips was
    `floor(W×H / MCU area)`, one MCU short whenever the width isn't an MCU
    multiple (CMU-1's 574-px thumbnail: 143 instead of 144). Decoders then
    met each restart marker early. It is now the strip's MCU count,
    `ceil(W/mcuW) × ceil(H/mcuH)`. **This departs from Python opentile's
    bytes**, which have the same bug.
  - **Generic TIFF / COG-WSI:** a multi-strip JPEG was returned as the raw
    strips concatenated, without its JPEGTables, so one-JPEG-per-strip images
    (Aperio-style, and what wsitools writes) had no quantization or Huffman
    tables. The strips are now joined into one frame with the tables spliced
    in, the same stream `Decode()` uses.
  - **OME-TIFF:** a chunky multi-strip JPEG returned strip 0 alone (a
    574×16 JPEG for a 574×768 thumbnail). It is now joined at full size.
    Planar (PlanarConfiguration 2) pages keep their documented strip-0
    behavior.

  New `internal/jpeg` helpers `StripRestartInterval` and `JoinStrips` hold
  the shared logic. The affected associated-image SHA-256s in
  `tests/fixtures` were re-pinned, and `TestAssociatedBytesStandalone` decodes
  each JPEG associated image's `Bytes()` with stdlib `image/jpeg` and compares
  it with `Decode()`.
- **OME-TIFF: `AssociatedImage.Encoding()` now reports the Predictor.** It
  returned an LZW label's strips without its Predictor (317), unlike the SVS,
  generic-TIFF, Philips and BIF readers, so a consumer that re-emits the
  strips verbatim wrote a label without horizontal differencing and got
  garbage (WSILabs/wsitools#60: an OME-TIFF label converted to svs/tiff/
  ome-tiff/cog-wsi decoded at 5 dB PSNR). `Decode()` was unaffected.
  `TestAssociatedEncodingRoundtrip` now covers an OME-TIFF fixture.
- **DICOM: large TILED_SPARSE instances list and open ~9× faster** (#27).
  The Leica GT450 series Leica-4 took ~285 ms for each of
  `ListWSMSeries` / `wr_dicom_list_series` and `OpenSeries` / `wr_open`; it
  now takes ~33 ms. Almost all of the time went to the DICOM library building
  a generic element for every nested attribute of the Per-Frame Functional
  Groups Sequence: 8,004 frames on level 0. The header walk now records where
  that sequence is, the library parses the header without it, and a small
  parser reads each frame's Plane Position (Slide) Column/Row directly.
  Frame positions are unchanged: they match the library's on every fixture
  and on synthetic defined/undefined-length, explicit/implicit-VR sequences,
  and Leica-4's tiles are byte-identical.

## [0.69.0] — 2026-12-11

### Added

- `wsireader.CheckUnverifiedIndex` (`"unverified-index"`), a Warning-level
  validation code: a frame index the file's specification allows but the
  reader couldn't verify and so didn't use. The slide reads correctly.

- **DICOM: duplicate and conflicting instances** (#15). Files in a folder
  that share a SOP Instance UID were each counted, so a folder holding two
  copies of a series listed doubled counts and assembled each level twice.
  - Copies of the same image are reduced to one. "Same image" means
    the same series, total and tile size, frame count and samples per pixel;
    transfer syntax and Photometric Interpretation are storage, so a JPEG 2000
    copy and its HTJ2K re-encoding are duplicates. The copy kept is one this
    build can decode, then one with a usable offset table, then the first by
    path. `SeriesInfo.DuplicateCount`, `duplicate_count` in the
    `wr_dicom_list_series` JSON and the slide property
    `dicom.duplicate_count` report how many were dropped.
  - Files that share a UID but describe different images are a conflict:
    nothing says which is right, so opening that series fails with the new
    `wsireader.ErrDICOMConflict` (C: `WR_ERR_FORMAT`), naming the files.
    Listing still succeeds and reports them in `SeriesInfo.Conflicts` /
    `conflicts`.
  - The C API stays 1.2; the two JSON keys are new.

### Fixed

- **DICOM: opening and listing read only headers; tiles are read from the
  files on demand** (#21). Before, opening a series copied every pyramid
  level's file into memory and kept it there, and listing read every file to
  the end. On the CMU-2 DICOM conversion (352 MB level-0 instance), from the
  disk cache: `OpenSeries` / `wr_open` ~1.4–1.9 s → ~10 ms,
  `ListWSMSeries` / `wr_dicom_list_series` ~1.4–2.3 s → ~5 ms, and memory
  allocated by the open ~400 MB → 4 MB. Output is byte-identical (every raw
  tile, tile max size and associated image of the 5 local DICOM series).
  - A header walk (`internal/dicom/header.go`) finds the Pixel Data element
    without reading values; the attribute parse sees only the bytes before
    it. Files it can't walk (Deflated or Big Endian) are parsed whole as
    before.
  - Each level keeps an open file and reads a frame with `ReadAt`. Frame
    positions come from the Extended Offset Table, else the Basic Offset
    Table, else a one-time walk of the item headers on the first tile read
    (~0.1 s for 36,000 frames). A table that fails a consistency check is
    ignored; some writers leave the Basic Offset Table zero-filled.
  - Associated images read only their first frame.
  - `Validate` now walks the item headers of every level. It reports:
    - a walk error as `offsets-out-of-bounds`;
    - an offset table that breaks PS3.5 §A.4 as `non-conformant-format`, an
      Error, so `Report.OK()` is false. That covers zero-filled, not starting
      at 0, not increasing, an entry not at a fragment item, wrong Extended
      lengths, and mismatched Extended table sizes;
    - a valid table the reader can't verify, and so doesn't use (a last frame
      spanning several fragments), as the new Warning
      `CheckUnverifiedIndex` (`unverified-index`).

    Either way the slide still reads correctly. The findings are for writers
    checking their output (WSILabs/wsitools#49) and for readers that trust
    the table. `CheckNonConformantFormat` is no longer reserved.

## [0.68.0] — 2026-12-10

### Changed

- **Renamed: opentile-go is now wsireader.** This release continues
  `github.com/wsilabs/opentile-go` v0.67.0 under a new name, with no change
  in behavior or pixel output. Every public name moved; see
  [the migration guide](docs/migrations/2026-12-10-opentile-go-to-wsireader.md).
  - Go module `github.com/wsilabs/wsireader`, package `wsireader`; the
    capi module is `github.com/wsilabs/wsireader/capi`, and the test helper
    package is `github.com/wsilabs/wsireader/wsireadertest`.
  - C library `libwsireader`, header `wsireader.h`, prefix `wr_` / `WR_`
    (was `libopentile`, `opentile.h`, `ot_` / `OT_`). The C API version stays
    1.2 and every struct layout is unchanged.
  - Python package `wsireader` (was `opentile_go`); its exception is
    `WSIReaderError` (was `OpenTileError`).
  - Environment variables `WSIREADER_*` (was `OPENTILE_*`, e.g.
    `WSIREADER_READ_MEMORY_BUDGET`). The old names are no longer read.
  - Error messages start with `wsireader:` (was `opentile:`).
- The 16 open opentile-go issues moved to this repository (opentile-go#1–3
  kept their numbers; the rest became #4–#16).

### Fixed

- CI: the Linux jobs install the codec packages directly when
  `cache-apt-pkgs-action` reports success without installing them (#18).

## [0.67.0] — 2026-12-10

### Changed

- **Behavior change: associated images are no longer converted with the
  slide's ICC profile (opentile-go#147).** The slide's profile describes the pyramid,
  not labels or overviews (separate cameras), and no format is known to
  derive a stored thumbnail from the pyramid. `OT_DECODE_SRGB` on
  `ot_associated_decode` used to run the slide's transform on every
  associated image; it now converts only an image with **its own** profile
  (a DICOM associated instance's ICC Profile (0028,2000), or a TIFF
  associated IFD's tag 34675, which no fixture has) and returns the rest
  unconverted with `color_managed = 0`, never failing on them even when the
  slide's profile is unusable. An own profile that can't be applied fails
  like the slide rule (`ErrColorManagementUnavailable` /
  `ErrICCProfileUnusable`, C `OT_ERR_UNSUPPORTED`). Go callers that ran
  `Slide.ToSRGB` on associated images (as the opentile-go#130 entry suggested) should
  use `Slide.DecodeAssociated(a, WithSRGB())` instead; `ToSRGB` keeps its
  meaning (the slide's profile, for pyramid pixels).
- **Behavior change: `RenderMacro` / `ot_macro` with `WithSRGB` /
  `OT_DECODE_SRGB` converts only the tissue** (from the pyramid, with the
  slide's profile) before compositing, so the synthetic white background
  stays exactly 255 instead of going through the profile.
- ICC→sRGB transforms are cached per slide by profile content: images whose
  profiles have identical bytes share one transform; all are freed by
  `Close`.
- **DICOM: `OpenSeries` scans like `ListWSMSeries`.** Opening a folder (or a
  `.dcm`) now goes through the same filtered, parallel scan as the listing:
  only `.dcm` files with the DICM preamble that are WSM instances with a
  positive total pixel matrix count, and both pick the dominant series with
  one function, so `Dominant` is exactly the series a folder open picks.
  Before, `OpenSeries` parsed every `.dcm` without the DICM pre-filter and
  counted VOLUME instances without a pixel matrix toward the dominant pick.
  A `.dcm` with the DICM preamble that isn't a WSM instance now returns an
  error wrapping `ErrUnsupportedFormat` from `OpenSeries`, so `OpenFile`
  tries the other readers on it.
- **DICOM: `ListWSMSeries` output is deterministic.** The scan's results are
  sorted by path (they came back in worker completion order), and a series'
  manufacturer, model and magnification now come from its level-0 VOLUME
  instance instead of whichever VOLUME instance was parsed first.
- **`WithScale` is ignored by `ReadRegionScaled`, `ReadRegionScaledInto`,
  `RenderThumbnail` and `RenderMacro` (opentile-go#146)**, and so by
  `ot_decode_opts.scale` on `ot_read_region_scaled`, `ot_thumbnail` and
  `ot_macro`. Their output size is fixed by the caller, and the codec-domain
  scale is already chosen automatically.
- **Behavior change: stitched `ReadRegion` with scale > 1 now returns
  `decoder.ErrUnsupportedScale`** (C: `OT_ERR_UNSUPPORTED`), as `StitchedTile`
  already did. This covers `ReadRegion` / `ReadRegionInto` on formats that
  composite through a stitched layout (BIF, DZI/SZI). Before, such reads either
  failed with a size-mismatch decode error or composited half-size tiles at
  full-resolution origins. Use `ReadRegionScaled` for scaled reads.
- **Behavior change: `ReadRegion` with scale > 1 returns
  `decoder.ErrUnsupportedScale` on every format (opentile-go#153)**, not only stitched
  ones. On regular-grid formats it failed anyway: tiles decoded at the reduced
  size didn't fit the full-`TileSize` scratch (SVS: `decoder/jpeg: dst
  240x240 != decoded 120x120`). It now fails up front with a recognizable
  error (C: `OT_ERR_UNSUPPORTED` from `ot_read_region`).

### Added

- **Go: per-image color for associated images (opentile-go#147).** `ColorSource`
  (`ColorSourceUnknown`/`None`/`Own`/`Slide`; `Slide` is reserved, not
  reported today), the optional `ICCProfiler` interface (`ICCProfile()
  []byte`) an `AssociatedImage` may implement (DICOM's does; not a new
  `AssociatedImage` method, so other implementations keep compiling),
  `Slide.AssociatedColor(a) (ColorSource, []byte)`,
  `Slide.CheckAssociatedSRGB(a) error` and
  `Slide.DecodeAssociated(a, opts...)` honoring `WithFormat`, `WithScale`
  and `WithSRGB` with the per-image rule.
- **C API 1.2 (opentile-go#147):** `ot_associated_info` gains `color_source`
  (`OT_COLOR_SOURCE_UNKNOWN`/`NONE`/`OWN`/`SLIDE` = 0–3) and `icc_size`,
  appended after the 1.0 layout (a 1.0/1.1 caller's 48-byte struct still
  works and is written only up to its `struct_size`);
  `ot_associated_icc_profile` and `ot_associated_srgb_check` mirror
  `ot_icc_profile` / `ot_srgb_check` per image; `ot_metadata_json`'s
  `associated_images[]` entries gain `"color_source"` and `"icc_size"`.
- **Python:** `Slide.associated_image(name, rgba=False, srgb=False)`,
  `Slide.check_associated_srgb(name)` and `Slide.associated_info`
  (`color_source`, `icc_size` from the metadata). `srgb=True` on associated
  images needs libopentile API 1.2 and raises on an older library. The
  `associated_images` mapping stays unconverted.
- **DICOM: list a folder's series and open one by UID (opentile-go#148).** A folder
  of `.dcm` files from several slides is a set of WSM series;
  `dicom.ListWSMSeries` now reports, per series, the Study and Frame of
  Reference UIDs, Container Identifier, Specimen Identifiers, Accession
  Number, Series Description and Series Number (taken from the level-0
  VOLUME instance), the roles present, an `OpenPath` that opens the series,
  and `Dominant` — the series `OpenFile(folder)` picks.
  `opentile.WithDICOMSeriesUID(uid)` (and `dicom.OpenSeriesUID`) opens a
  series by UID: a missing series, or a `.dcm` of another series, fails with
  the new `opentile.ErrDICOMSeriesNotFound`; a non-DICOM path fails with
  `ErrUnsupportedFormat` instead of falling through to the other readers.
  Also `Config.DICOMSeriesUID`, `SetDICOMSeriesOpenHook` and
  `dicom.Metadata.SeriesCount`. An opened DICOM slide's `Properties` gain
  `dicom.SeriesInstanceUID`, `dicom.StudyInstanceUID`,
  `dicom.ContainerIdentifier`, `dicom.AccessionNumber`,
  `dicom.SeriesDescription`, `dicom.SeriesNumber` (when non-empty) and
  `dicom.series_count`, the number of series in the folder. See
  `docs/formats/dicom.md`.
- **C API 1.2 (opentile-go#148):** `ot_dicom_list_series` (a JSON object
  `{"api_version":[1,2],"series":[...]}`) and `ot_open_opts.dicom_series_uid`,
  appended after the 1.0 layout; API 1.0/1.1 callers keep working (their
  `struct_size` ends before it, so it reads as NULL, the default).
  `ErrDICOMSeriesNotFound` maps to
  `OT_ERR_RANGE`.
- **Python:** `opentile_go.dicom_list_series(path)`,
  `opentile_go.open(path, series_uid=None)` and `Slide(path, series_uid=None)`.
  The Python CI job now also fetches the `3DHISTECH-JP2K` DICOM fixture.
- **`ThumbnailSize` / `MacroSize` (opentile-go#146).** `(*Slide).ThumbnailSize`,
  `(*Pyramid).ThumbnailSize` and `(*Slide).MacroSize` return the size
  `RenderThumbnail` / `RenderMacro` would produce for given bounds without
  decoding anything, with the same errors (a slide with neither MPP nor
  magnification still fails `MacroSize`). The render functions use them, so
  the two can't drift.
- **NDPI: X/Y offset from the slide center (opentile-go#142).** Tags 65422/65423 (signed
  nm) are now read into `ndpi.Metadata.XOffsetFromSlideCenterNM` /
  `YOffsetFromSlideCenterNM` (with `HasSlideCenterOffset`) and surfaced as the
  `hamamatsu.XOffsetFromSlideCenter` / `hamamatsu.YOffsetFromSlideCenter`
  properties (nm; written even when 0, omitted only when the tag is absent),
  so they also reach `ot_metadata_json`. With `Size` and `MPP` they place
  Hamamatsu NDPA annotations, which are stored in nm from the slide center.
  CMU-1.ndpi: X = 4876667, Y = −2340000.

### Fixed

- **C API: structs can now grow without breaking older callers.** The
  library rejected any `struct_size` smaller than its own `sizeof`, so the
  first struct to gain a field would have made every caller built against an
  older header fail with `OT_ERR_ARG`. It now accepts any size from the
  struct's API 1.0 size up, as the design always promised: input structs are
  read through a zeroed copy of the caller's prefix (absent fields take their
  0 default), and output structs are written only as far as the caller's
  struct reaches. The 1.0 layouts are frozen in `capi/internal.h` with
  compile-time prefix checks. `ot_associated_info` is the first struct to
  grow (API 1.2, below); callers built against the 1.0/1.1 header keep
  working.
- **`ot_thumbnail` / `ot_macro` size queries no longer render (opentile-go#146).** A
  `data == NULL` query used to run the whole render just to report the size,
  so a size-query-then-decode caller paid twice. It now answers from
  `ThumbnailSize` / `MacroSize`. The slow legacy-BIF thumbnail itself (about
  60 s on OS-1 in v0.65.0) was fixed in v0.66.0 by opentile-go#140.
- **`WithScale(n > 1)` scaled reads were slow and wrong on stitched BIF, and
  failed elsewhere (opentile-go#146).** The caller's scale was forwarded into the level
  read, which bypassed the strip fast path and the frame cache. On stitched
  BIF that re-decoded the stored tile once per L0 frame (an OS-1 320 px
  thumbnail took 43 s, now 45 ms) and placed half-size tiles at
  full-resolution origins (wrong pixels on Ventana-1). On regular grids such
  as SVS it failed with `dst 240x240 != decoded 120x120`. The output is now
  byte-identical to the default.
- **DICOM: out-of-grid tiles return `ErrTileOutOfBounds`.** A position past
  the tile grid missed the frame map and returned an unwrapped "absent"
  error, so callers couldn't recognize it and the C API's `ot_tile_raw`
  didn't return `OT_ERR_RANGE` (the smoke test's tile-OOR check failed on
  DICOM). Image and level indexes out of range now wrap
  `ErrImageIndexOutOfRange` / `ErrLevelOutOfRange`, as in the other readers.

## [0.66.0] — 2026-12-09

### Changed

- **License: PolyForm Noncommercial 1.0.0**, from Toby C. Cornish, with
  commercial licenses by agreement ([WSILabs licensing](https://github.com/WSILabs/.github/blob/main/LICENSING.md)).
  v0.65.0 and earlier stay under Apache 2.0. Material derived from opentile (Apache
  2.0) and tifffile (BSD 3-Clause) is credited in `NOTICE`, with their license texts in
  `third_party/opentile/` and `third_party/tifffile/`; binary packages carry them as
  `licenses/opentile/LICENSE` and `licenses/tifffile/LICENSE`.

### Fixed
- **Legacy BIF: no more 1-px white seams on the coarsest stitched levels
  (opentile-go#137).** Reduced-level subtiles were sized `TileSize >> level`, rounded
  down. Legacy iScan frames are 1360 px tall, so at L9 a frame is 2.66 px but
  was drawn 2 px tall, while frame rows sit up to 2.52 px apart: every
  frame-row boundary showed a white row (56 rows on OS-1 L9, 43 on OS-2 L9),
  and L7/L8 had occasional short white dashes. Subtiles are now rounded up,
  and the compositors (`ReadRegion`, `StitchedTile`, `ScaledStrips`) clip
  them to the decoded tile. DP BIF and every other format are byte-identical.
- **Stitched `ReadRegion` no longer re-decodes the stored tile per frame
  (opentile-go#140).** On stitched levels (BIF; DZI/SZI with overlap), `ReadRegion` and
  `ReadRegionInto` at scale 1 now decode through the per-slide frame cache that
  `StitchedTile` uses. Before, a BIF reduced level decoded its stored tile
  once per L0 frame: a whole-level read of OS-1 L9 took 51 s, Ventana-1 L5
  3.7 s; both now take about 10 ms. Output is byte-identical.

## [0.65.0] — 2026-11-27

### Changed
- **ICC → sRGB color management moved from the C API into the core
  library (opentile-go#130).** `capi/icc.c` and its Go glue are gone; libopentile's
  `OT_DECODE_SRGB` now uses the core's lcms2 transform (built lazily per
  slide and pixel format, `cmsFLAGS_NOCACHE`, perceptual intent, alpha
  copied), with the same output.
- **`OT_DECODE_SRGB` fails when a slide's ICC profile can't be applied.**
  Before, a build without lcms2 or a profile lcms2 couldn't use returned the
  pixels unconverted (`color_managed = 0`), which aren't sRGB. Such calls
  now return `OT_ERR_UNSUPPORTED` before decoding, and the new
  `ot_srgb_check` (API 1.1) reports it once per slide. A slide with no
  profile still passes through unconverted, taken as sRGB.
  **lcms2 is now a cgo dependency of `decoder/all`**, like the optional
  codecs: install `liblcms2-dev` / `little-cms2`, or build with
  `-tags nolcms2`. vcpkg builds get it by default; `--x-feature=capi` is
  kept and now adds nothing.
- **`OpenFile` falls back to pread by default when mapping fails (opentile-go#132).**
  Code that relied on the default returning `ErrMmapUnavailable` should pass
  `WithBacking(BackingMmap)`. `Config.Backing()` reports the backing the file
  was opened with (`BackingMmap` or `BackingPread`).

### Added
- **`opentile.WithSRGB()` and `Slide.ToSRGB` (opentile-go#130).** `WithSRGB` converts
  decoded pixels from the slide's ICC profile to sRGB for the Level reads
  (`DecodedTile`, `ReadRegion`, `StitchedTile` and their `Into` forms),
  `Pyramid.ReadRegionScaled[Into]` and `RenderThumbnail` / `RenderMacro`
  (converted once, after compositing). `Slide.ToSRGB(img)` converts any other
  image in place, such as associated images or `ScaledStrips` strips. The new
  `decoder.Image.ColorManaged` field reports whether a conversion was
  applied. A slide with no ICC profile is taken as sRGB and returned as
  decoded. One whose profile can't be applied fails a `WithSRGB` read
  before decoding, with the new `ErrColorManagementUnavailable` (no lcms2
  in the build; see `opentile.ColorManagementAvailable()`) or
  `ErrICCProfileUnusable`, and `Slide.CheckSRGB()` reports that up front.
  The Python binding's `decoded_tile`, `read_region`, `thumbnail` and
  `macro` take `srgb=False`, raising `OpenTileError` in the same cases;
  `Slide.check_srgb()` and `opentile_go.color_management_available()` are
  new.
- **`BackingAuto`, now `OpenFile`'s default (opentile-go#132).** `OpenFile`
  memory-maps the file and, when it can't be mapped (some FUSE and network
  mounts, platform limits), reopens it with the os.File + pread path. Go
  callers no longer need to catch `ErrMmapUnavailable` and retry. Explicit
  `WithBacking(BackingMmap)` still fails with `ErrMmapUnavailable`, and
  `BackingPread` is unchanged. The C API's `OT_BACKING_DEFAULT` now uses it,
  and capi's own retry is gone; the C ABI is unchanged.
- **`opentile.CodecAvailable(Compression) bool` (opentile-go#133).** Reports whether this
  build can decode a compression, so Go callers can check before decoding
  instead of waiting for an error wrapping `decoder.ErrCodecUnavailable`. It
  answers from the same places a decode dispatches through (the decoder
  registry, and the standard library for PNG). The stub decoders that cgo
  codecs register when built out (`nocgo`, `no<codec>`) now implement
  `decoder.AvailabilityReporter` and report false; the new
  `decoder.AvailableByCompressionTag` combines the lookup and that check.

### Fixed
- **`OpenFile` with `BackingMmap` reports a missing or unreadable file as
  that open error,** not `ErrMmapUnavailable`. Before, any failure inside the
  mmap open was labeled an mmap problem.
- **`ot_codec_available` no longer reports built-out codecs as available.**
  It looked only for a registered decoder, and a codec built out with a
  `no<codec>` tag (or `nocgo`) registers a stub, so the C API reported, for
  example, HTJ2K as available in a `nohtj2k` build whose decodes then
  failed. It now calls `opentile.CodecAvailable`, and its own list of
  pure-Go codecs is gone. The release libraries have all six codecs and were
  not affected; the C smoke test now checks every compression code.

## [0.64.1] — 2026-11-24

### Changed
- **The Python binding now runs on libopentile (opentile-go#120 step 4).** `opentile_go`
  calls the C API (`capi/opentile.h`) through ctypes, and `python/cshim`, its
  separate Go shim, is gone. The Python API is unchanged; the TIFF-tag dicts
  gain `type`, `count`, `rationals` and `raw_b64` keys. Wheels now bundle the
  libopentile release build (`capi/scripts/build-release.sh`): the same
  library as the GitHub release archives, with all six codecs and lcms2
  linked in statically and only OS dependencies, plus its third-party
  notices in `opentile_go/licenses/`. The Windows wheel is built the same
  way and is no longer allowed to fail. Dev builds (`python/build_dev.sh`)
  now also need lcms2.

### Added
- **The Python binding's pytest suite now runs in CI (opentile-go#127).** A Linux job
  runs it on every pull request against a dev build. The `Wheels` workflow
  runs it against each installed, repaired wheel on all five platforms,
  including the byte-parity test against the Go reader; it fails if the
  tests load the source tree instead of the installed wheel. Before this,
  CI only checked that a wheel imports.
- **libopentile release binaries (opentile-go#120 step 3).** A new `libopentile`
  workflow builds the C API as a self-contained shared library for
  linux-x86_64 / aarch64, macos-arm64 / x86_64 and windows-x86_64, and
  attaches the archives plus a `SHA256SUMS` file to each `v*` GitHub release.
  The six codecs and lcms2 are linked in statically (vcpkg static triplets
  plus `pkg-config --static`), so each library depends only on the OS. The
  Windows archive has the DLL (MinGW runtime linked in), the `.def` and an
  MSVC import `.lib`. Every build checks its dependencies and exports, then
  runs the C smoke and close-race tests on a real slide; on Windows, MSVC
  compiles the smoke test, which runs with only the DLL and `System32` on
  `PATH`. Pull requests touching `capi/` or its build inputs run the same
  build and tests (opentile-go#120 step 5 for the C API). `vcpkg.json` gains a `capi`
  feature (lcms2, no GPL plugins). Build script: `capi/scripts/build-release.sh`.
- **AVIF now decodes through dav1d instead of aom in every vcpkg build**
  (Windows CI, the Python wheels and the libopentile release libraries).
  opentile only decodes, and dav1d is decode-only, so no AV1 encoder is linked
  in; the release build fails if one is. Linux and macOS CI use the system
  libavif and are unchanged.

### Fixed
- **libopentile can be loaded at run time on Linux.** `dlopen` of
  `libopentile.so` (Python ctypes, plugin loaders) failed with "cannot
  allocate memory in static TLS block". The per-thread last error was a
  4 KB `__thread` buffer, and because the Go runtime uses initial-exec TLS,
  glibc must fit the library's whole TLS segment into its small reserve for
  dlopen'd modules. POSIX builds now keep the error in a heap block per
  thread behind a pthread key. Programs linking the library at startup were
  unaffected. The v0.64.0 release libraries have this bug. A new
  `capi/test/dlopen.c` check runs in the libopentile workflow.
- **`ot_thumbnail` / `ot_macro` accept a single-axis fit box.** They
  required both `max_w` and `max_h` to be positive, stricter than
  `RenderThumbnail` / `RenderMacro`, where 0 leaves an axis unconstrained;
  the Python binding's `thumbnail(width=...)` relies on that.
- **nocgo builds: every "needs a codec" failure now matches
  `decoder.ErrCodecUnavailable` (opentile-go#104).** NDPI stripped / one-frame raw tiles,
  the NDPI label crop and Philips sparse-tile fill go through the internal
  libjpeg-turbo crop, whose nocgo error was an internal sentinel. Library users
  could not detect it with `errors.Is`. It now wraps the public
  `decoder.ErrCodecUnavailable`. Message text gains that suffix; nothing else
  changes, and cgo builds are unaffected.
- **`opentile.ErrCGORequired` now matches the errors it documents.** It was a
  separate value that nothing ever returned, so
  `errors.Is(err, opentile.ErrCGORequired)` never matched. It is now the same
  value as `decoder.ErrCodecUnavailable` and matches every "codec not in this
  build" failure. Under a cgo build with a `no<codec>` tag that includes the
  disabled codec. Its `Error()` text is now `decoder: codec not available in
  this build`. README corrected: NDPI stripped / one-frame, the NDPI label,
  Philips sparse tiles and OME-TIFF one-frame levels need cgo even for raw
  tiles (it claimed raw reads and NDPI-stripped passthrough were pure Go).
- **Tests skip cleanly under nocgo with fixtures present (opentile-go#104).** 33 tests in
  six packages failed on a local `CGO_ENABLED=0 -tags nocgo` run with
  `OPENTILE_TESTDIR` set; CI never saw it because its nocgo step has no
  fixtures. A shared `internal/testutil.SkipIfNoDecode` helper skips them
  (associated-image checks log and continue instead, so pure-Go PNG / LZW /
  uncompressed images are still checked).

## [0.64.0] — 2026-11-24

### Added
- **`capi/` — libopentile, a C API for non-Go consumers (opentile-go#120 steps 1–2).** A
  separate Go module (`github.com/wsilabs/opentile-go/capi`) built with
  `-buildmode=c-shared` / `c-archive` behind a hand-written, MSVC-compatible
  `opentile.h` (25 `ot_*` functions, API version 1.0). Opaque `uint64` slide
  handles with a blocking `ot_close` that waits for in-flight calls;
  thread-local last-error (`ot_last_error_code` / `ot_last_error`); frozen
  `int32` status codes and enums; `struct_size`-versioned structs; a
  size-query buffer convention (`dst, capacity, out_len`) so the library
  never allocates memory the caller must free. Covers metadata (structs plus
  a JSON superset), raw / decoded / stitched tiles, `read_region` and
  `read_region_scaled`, thumbnail / macro / associated images, ICC profiles
  and raw TIFF tags. Optional per-call ICC→sRGB color management via lcms2
  (`OT_DECODE_SRGB`; `nolcms2` build tag to drop it). `make capi` /
  `make capi-smoke SLIDE=…`; C smoke and thread tests in `capi/test/`.
  Design: `docs/superpowers/specs/2026-11-23-capi-design.md`. No change to
  the Go API. Release binaries per platform are opentile-go#120 step 3 (not yet
  shipped).
- **`python/` — `opentile_go` Python binding (preview, not on PyPI).** A
  numpy-first `Slide` / `Level` facade over a Go `c-shared` shim (raw /
  decoded tiles, `read_region`, associated images, thumbnail / macro, TIFF
  tags), byte-parity tested against the Go reader. A `Wheels` workflow
  builds static wheels for linux-x86_64 / aarch64, macos-arm64 / x86_64 and
  windows-x86_64 (one `py3-none` wheel per platform, CPython ≥ 3.10). It
  publishes only on a `py-v*` tag (PyPI) or a manual dispatch with
  `publish` on (TestPyPI); Go `v*` tags never publish. Package version stays
  `0.1.0.dev0`. Per opentile-go#120 the binding will move onto `capi/` and drop
  `python/cshim`.

### Changed
- **Windows CI is blocking again.** The `integration-windows` job (winlibs
  GCC 15.3 + vcpkg `x64-mingw-static`) passes the full suite with all six
  codecs. Two fixes got it there: winlibs' `bin` is prepended to PATH ahead
  of Git Bash's `/mingw64/bin`, whose `libstdc++-6.dll` shadowed the
  toolchain's (`0xc0000139`); and a vcpkg overlay triplet plus `CGO_CFLAGS`
  add `-Wa,-muse-unaligned-vector-move` against GCC bug 54412 (aligned AVX
  stack stores that crashed libjxl decode and openjph encode with
  `0xc0000005`). openjph is pinned to 0.30.1 in `vcpkg.json` (0.32.0's
  encoder crashes on Windows). `docs/windows-dev.md` updated.

### Fixed
- `formats/ife`: recover ICC profiles whose `ICC_PROFILE` length was written
  truncated to 16 bits by Iris encoders before upstream `c7e3070`
  (2026-08-08) (opentile-go#121). The public
  `cervix_2x_jpeg.iris` stores 6,064 bytes for a 13,113,264-byte profile, so
  `ICCProfile()` returned an unusable fragment that lcms2 could not link. The
  reader now uses the profile's own size field when it proves truncation (ICC
  `acsp` signature, declared size larger by an exact multiple of 64 KiB, fits in
  the file). Spec-correct files are unaffected. `ICCProfile()` on cervix now
  returns the full profile, which costs about 12 ms more at open and 13 MB
  resident. Files converted from such slides before this fix (e.g. with
  wsitools) carry the truncated profile.

## [0.63.0] — 2026-07-24

### Added
- **Windows support (x86-64).** opentile-go now builds and its full test suite
  passes on Windows with all six cgo codecs — jpeg, jpeg2000, htj2k (openjph),
  jpegxl, avif, webp. A new push-only `integration-windows` CI job provisions
  the codec libraries via vcpkg's `x64-mingw-static` triplet + a MinGW-w64
  toolchain and runs the fixture-backed suite (HTJ2K included). New
  `docs/windows-dev.md` documents the local Windows build. No API or behavior
  change; Linux/macOS builds are unaffected.

### Fixed
- `formats/dzi`: the bare-DZI reader now builds filesystem tile paths with
  `filepath.Join` (OS-native separators) instead of the forward-slash
  ZIP-entry helper, so DZI directory pyramids read correctly on Windows.
  Byte-identical on Linux/macOS.

## [0.62.0] — 2026-07-19

### Added

- `decoder.CodestreamInfo.DecodedColorSpace` (`ColorEncoding`) — the colorspace
  of the component planes the decode library hands back, *before* opentile's
  reader-side YCbCr→RGB normalization; the decoded-pixel counterpart to the
  stored `ColorEncoding`. Populated by all four codestream-inspecting codecs
  (jpeg, jpeg2000, htj2k, jpegxl). JPEG 2000 MCT / JPEG / JPEG XL / htj2k color
  tiles report `RGB`; an sYCC or unsignaled Aperio-33003 raw JP2K codestream
  reports `YCbCr`; single-component tiles report `Grayscale`. Additive; no
  behavior change to any existing field or `Decode` output. (opentile-go#112)

### Changed

- Internal: the jpeg2000 decode-time `decodeIsYCbCr` decision and the new
  inspect-time `DecodedColorSpace` now share one build-tag-free rule in
  `decoder/jpeg2000/color.go`, so they cannot drift. No decode output changes.

## [0.61.0] — 2026-07-12

Reader metadata + codec-tag fixes: JP2K Aperio 33005 on the pyramid path,
OME-TIFF `<Microscope>` scanner identity, and generic-TIFF acquisition-time
preservation.

### Added

- **JPEG 2000 Aperio code 33005 (JP2K RGB) on the pyramid path (opentile-go#110).** The
  decoder + pyramid classifiers recognized 33003 (Aperio YCbCr) and 34712, but
  not 33005 (Aperio JP2K RGB) — so a pyramid whose tiles are tagged 33005 was
  undecodable/unclassifiable (33005 was handled only for associated images).
  33005 is now registered in `decoder/jpeg2000` `TIFFCompressionTags`, the
  generic-TIFF + OME-TIFF tiled compression mapping, and `internal/tiff`
  pyramid-compression validation. Color (RGB vs YCbCr) is decided from the
  codestream, not the tag, so an RGB/MCT 33005 codestream decodes as RGB with no
  color-logic change. Unblocks wsitools emitting 33005 for RGB J2K.
- **OME-TIFF scanner identity from the typed `<Microscope>` element (opentile-go#106).**
  The reader now parses `<Instrument><Microscope Manufacturer/Model/SerialNumber>`
  and the image's `<InstrumentRef>`, resolving the primary image's instrument
  (or the sole instrument) to populate `ScannerManufacturer` / `ScannerModel` /
  `ScannerSerial`. New public `ometiff.OMEInstrument` type,
  `OMEMetadata.Instruments`, and `OMEImage.InstrumentRefID`. Typed-element
  counterpart to the existing Leica StructuredAnnotations path.

### Fixed

- **generic-TIFF: date-only provenance no longer zeroes the acquisition time
  (opentile-go#108).** A wsitools provenance `date=` parsed as date-only overrode the full
  `DateTime`(306) tag, truncating `HH:MM:SS` to midnight. The reader now parses
  `date=` as a full timestamp (RFC3339 / `2006-01-02T15:04:05`) when present, and
  a date-only value never overrides a more-precise 306 tag.

## [0.60.2] — 2026-07-07

### Fixed

- **JPEG-XL decode never worked.** The `decoder/jpegxl` decode path subscribed to
  `JXL_DEC_NEED_IMAGE_OUT_BUFFER` via `JxlDecoderSubscribeEvents`. That constant
  is a *return-only* status (value `5`), not a subscribable bit-flag event (those
  are the power-of-two `JXL_DEC_BASIC_INFO` / `JXL_DEC_FULL_IMAGE`); passing it
  made libjxl reject the entire subscription (`JXL_DEC_ERROR`), so every decode
  failed with "corrupt input data" — even for valid tiles that `djxl` decodes.
  It went unnoticed because the package had no decode test (only registration +
  header-`Inspect`, which subscribes to `BASIC_INFO` alone and worked). Now
  subscribes to `JXL_DEC_BASIC_INFO | JXL_DEC_FULL_IMAGE` only; `Decode` /
  `DecodedTile` / `ReadRegion` work for JPEG-XL tiles (generic-TIFF Compression
  50002). Added a real end-to-end decode gate (`TestDecodeSampleTile`) that
  decodes a committed 240×240 `.jxl` tile and asserts real pixels come back.

## [0.60.1] — 2026-06-27

### Fixed

- **BIF `Level.OverlapMode` was `OverlapNone` on stitched levels.** v0.60.0 added
  the `OverlapMode` field and wired DZI/SZI to set it, but the BIF reader was not
  updated — it set only the (correct) `Overlapping` bool, leaving `OverlapMode` at
  its zero value. So a stitched BIF level reported `Overlapping=true` but
  `OverlapMode=OverlapNone`, violating the documented invariant
  `Overlapping == (OverlapMode != OverlapNone)` and mis-reporting BIF as
  non-overlapping via the new enum. BIF now derives both fields from one source:
  overlapping levels report `OverlapStitched`, non-overlapping report
  `OverlapNone`. The `Overlapping` bool value is unchanged (it was already
  correct), so consumers gating on `!Overlapping` are unaffected; only the
  `OverlapMode` enum value is corrected. New `TestOverlapModeInvariant`
  (cross-format) and a BIF-specific `OverlapStitched` assertion guard it.

## [0.60.0] — 2026-06-26

DZI/SZI `Overlap > 0` support — clean composited output, new `OverlapMode` /
`TileContentRect` API, and a pre-existing bare-DZI/SZI edge-tile `ReadRegion` fix.

### Added

- **DZI/SZI `Overlap > 0` support.** Bare DZI (`formats/dzi`) and SZI (`formats/szi`)
  pyramids whose manifest declares a tile overlap now read correctly:
  `ReadRegion` / `ReadRegionScaled` / `ScaledStrips` / `StitchedTile` return clean,
  overlap-free composited pixels, while raw `Tile()` / `DecodedTile()` return the
  on-disk padded tile. New `opentile.OverlapMode` enum (`OverlapNone` /
  `OverlapBordered` / `OverlapStitched`) on `Level`; `Level.Overlapping` is now the
  derived convenience `OverlapMode != OverlapNone` (value unchanged for every
  previously readable slide). New `Level.TileContentRect(col,row) (Region, bool)`
  returns the per-tile content crop within a decoded tile. `Overlap = 0` reads are
  byte-identical. Validated against libvips overlap_0/overlap_1 DZIs of the same
  slide (region MAD ≈ JPEG noise) plus synthetic lossless PNG fixtures.

### Changed

- `Level.Overlapping` / `Level.Grid` / `Level.TileOverlap` field docs reworded to
  distinguish "padded tiles" (`OverlapBordered`) from "compacted grid"
  (`OverlapStitched`); the "Grid does not tile Size" property now belongs to
  `OverlapMode == OverlapStitched`.

### Fixed

- **Bare DZI/SZI `ReadRegion` on right/bottom edge tiles.** Bare DZI/SZI store edge
  tiles unpadded at their actual clipped size (unlike TIFF's zero-padded edge
  tiles); the region compositor decoded each tile into a fixed `TileSize` scratch,
  which the strict decoder rejected for a sub-`TileSize` edge tile
  (`dst 256x256 != decoded 176x256`), so `ReadRegion` failed on any region touching
  a right/bottom edge tile. The compositor now decodes unpadded edge tiles into a
  natural-size buffer; byte-identical for padded-tile formats (TIFF/BIF). Pre-existing
  since the v0.52 bare-DZI reader.

## [0.59.1] — 2026-06-26

Precise subtile crop origin — fixes deep-zoom cross-level drift on legacy
iScan BIF's non-square tiles (opentile-go#68 follow-up).

### Fixed

- **Deep-level cross-level registration on legacy BIF (non-square tiles).** The
  reduced-level subtile model (v0.56.0) computed a subtile's crop origin within
  its stored tile as `q·(Dim>>i)`, which floors the per-subtile size. A stored
  tile packs `2ⁱ` subtiles per axis across its full `TileW`/`TileH`, so flooring
  accumulates a crop-origin error of up to `(2ⁱ−1)·frac` px when the dimension
  is not a multiple of `2ⁱ`. Legacy iScan tiles are **non-square** `1024×1360`:
  `1024` is a power of two (exact), but `1360/32 = 42.5` first loses precision
  at **L5**, drifting the vertical crop up to ~15 px at the bottom of each
  stored tile — a content shift that appeared as level-to-level "drift" when
  zooming out past L4. The crop origin now uses the precise `round(q·Dim/2ⁱ)`.
  Cross-level registration measures **≤ 1 px at every level** (was +6…+15 px at
  L5–L6); X was always clean (power-of-two width). DP-generation BIF (square
  `1024×1024` tiles) and the other 10 formats are byte-identical.

### Notes

- No API, `Level.Size`, placement, `Grid`, or tile-byte changes — only the
  pixel content sampled at deep reduced levels of non-square-tile legacy BIF.
  No fixture/geometry-pin changes. New `TestReducedDeepLevelRegistration`
  (local-only) + `TestSubtileSourcePreciseCrop` (CI-safe synthetic) gate it.

## [0.59.0] — 2026-06-25

Cross-axis drift in legacy iScan BIF stitching — model the per-column vertical
(and per-row horizontal) scanner-stage skew the joints record (closes opentile-go#68).

### Fixed

- **Legacy iScan BIF per-column/per-row drift (opentile-go#68).** Adjacent camera frames
  are captured at a small *cross-axis* offset — horizontally-adjacent frames at
  a slight vertical shift, vertically-adjacent frames at a slight horizontal
  shift — a faint scanner-stage skew the scanner records as the `<TileJointInfo>`
  join's cross-axis overlap. The previous *separable* layout placed every tile
  in a grid row at the same Y (and every tile in a column at the same X),
  discarding that component; it accumulated into a visible per-column vertical
  shear on zoom (the "slightly wonky tile placement" symptom) and a ~0.05%
  height residual. `buildLegacyLayout` now integrates the full 2-D join
  displacement vectors — `(tw−OverlapX, −OverlapY)` horizontally,
  `(−OverlapX, th−OverlapY)` vertically — which separates into in-axis
  `X[col]`/`Y[row]` plus cross-axis `yCol[col]`/`xRow[row]` baselines, placing
  tile `(c,r)` at `(X[c]+xRow[r], Y[r]+yCol[c])`. The cross-axis sign and
  magnitude are pixel-validated against OS-2 cross-correlation and locked by a
  new seam-MAD gate (the modeled offset lowers the overlap-band MAD on all four
  legacy fixtures — AC1.592 21.2→6.6, 1_19 15.8→6.8). Clean-room: derived from
  the file's own joint overlaps, not a translation of openslide/bio-formats.

### Notes

- Honoring the skew makes the stitched grid a faint parallelogram, so a legacy
  L0's reported `Level.Size` (and the floor-halved reduced levels) is slightly
  **larger** than openslide's nominal de-sheared extent by the integrated drift
  span (OS-1 +123×+174 px on a 105936×94125 hull; OS-2 115060×76560). openslide
  is the lower bound. Per-tile raw/decoded bytes and `Grid` are unchanged.
- DP-generation BIF (which uses the `<Frame>`-node layout, not
  `buildLegacyLayout`) and the other 10 formats are untouched.
- All legacy fixtures (OS-1/OS-2/AC1.592/1_19/S12-18199-1A) are PHI/local-only;
  the cross-axis pixel gate and dims/geometry pins skip cleanly in CI.

## [0.58.0] — 2026-06-25

Multi-AOI legacy iScan BIF stitching — place every scanned Area of Interest at
its own slide anchor (closes opentile-go#67).

### Fixed

- **Legacy iScan BIF multi-AOI placement (opentile-go#67).** A legacy iScan slide may carry
  several Areas of Interest (AOIs) — separate scanned tissue regions, each a
  sub-grid of the global tile grid placed at its own origin (OS-2 has three
  `AoiOrigin` nodes, one unscanned). `buildLegacyLayout` previously stitched the
  whole frame grid as a single AOI, which overlaid the disjoint regions and left
  a visible seam through the large AOI on zoom. Following openslide's Ventana
  reader, the layout now pairs `ImageInfo[i]` with `AoiOrigin[i]` by document
  order, skips `AOIScanned=false` AOIs, and places each scanned AOI's local
  `NumCols×NumRows` grid at its own `(Pos-X, Pos-Y)` anchor (Pos-Y is measured
  from the AOI bottom, so it is Y-flipped into image space). Within each AOI the
  existing separable per-gap-average overlap model (opentile-go#63) is reused. Single-AOI
  slides (OS-1: one AOI at origin 0) are the degenerate case and remain
  **byte-identical**. OS-2 L0 now reports the union hull across scanned AOIs
  (114951×76389) with the inter-AOI seam removed; reduced levels floor-halve.

### Notes

- Per-tile raw/decoded bytes and `Grid` are unchanged (raw frame addressing).
  Only the stitched placement (`Level.Size`, `ReadRegion`/`ReadRegionScaled`/
  `ScaledStrips`/`StitchedTile` output) changes, and only for multi-AOI legacy
  slides. The other 10 formats and DP-generation BIF are untouched.
- OS-2.bif is a PHI/local-only fixture (gitignored); its committed
  `OS-2.bif.json` snapshot and the `TestBIFGeometry`/`TestSlideParity` pins are
  SHA/geometry-only and skip cleanly in CI when the slide is absent.

## [0.57.0] — 2026-06-25

Caller-chosen display tile size — render uniform/square display tiles from
formats that store non-square tiles (legacy BIF).

### Added

- **`Level.StitchedGridFor(tile Size) Size`** — `StitchedGrid` for a caller-chosen
  display tile size (`ceil(Size/tile)`), so a viewer can render uniform/square
  display tiles independent of the stored `TileSize`.
- **`Level.StitchedTileInto` now uses the dst's dimensions as the display tile
  size** on **overlapping** levels (stitched BIF). The composite is region-based,
  so dst may be any size — a viewer can render e.g. 512×512 display tiles even
  though legacy BIF stores **non-square 1024×1360** tiles (which choke renderers
  that assume square). The result is pixel-identical to `ReadRegion` over
  `[tx*dst.W, ty*dst.H, dst.W, dst.H]`, and the per-source-tile decode-once frame
  cache still applies. Pair it with `StitchedGridFor(dstSize)`. Existing callers
  passing a `TileSize`-sized dst are unchanged.

### Notes

- Scoped to **overlapping** levels (BIF). Non-overlapping formats store square
  tiles and keep the existing fast path: `StitchedTileInto` there still behaves
  like `DecodedTileInto` (dst must equal `TileSize`); use `ReadRegion` for an
  arbitrary rectangle. `StitchedTile` / `StitchedGrid` (the `TileSize`-default
  convenience forms) are unchanged.

## [0.56.0] — 2026-06-25

BIF reduced pyramid levels are stitched via the openslide subtile model — DP
**and** legacy iScan, correctly this time (opentile-go#83, opentile-go#80).

### Fixed

- **BIF reduced levels (L1+) now composite via the openslide Ventana *subtile*
  model** (opentile-go#83 DP + opentile-go#80 legacy). A stored reduced tile is the downsample of a
  2ⁱ×2ⁱ block of L0 camera frames, with the inter-frame overlap baked *inside*
  its pixels. The earlier whole-tile placement (v0.55.0) could only remove
  overlap at tile *boundaries*, so it over-compacted the dense legacy case
  ("very broken on zoom", reverted in v0.55.1). Reading openslide's
  `openslide-vendor-ventana.c` showed the correct approach: decompose each
  reduced tile into per-L0-frame **subtiles** and place each subtile at that
  frame's own compacted position (`L0 origin >> i`), sourced from stored tile
  `(col>>i, row>>i)` cropped to its `(col%2ⁱ, row%2ⁱ)` quadrant. Every frame
  lands at its stitched spot, removing *all* overlap (internal + boundary) →
  an exact 2× pyramid that matches L0 downsampled (validated: Ventana-1 L1
  content MAD 3.8 vs L0÷2; OS-1 legacy L1 MAD **2.7**, vs the broken whole-tile
  layout's 33). DP and legacy now share one path. `Size` = L0 hull
  floor-halved; `Grid` + tile bytes unchanged.
- **Legacy iScan reduced-level `Size` / `Downsample` are stitched again** (the
  v0.55.1 revert to the raw frame grid is superseded): OS-1 L1 `52909×46962`
  (= L0 hull ÷ 2, the openslide content extent), inter-level ratio ~2.0.

### Added

- **`subtileLayout`** — an internal optional extension of the `regionLayout`
  capability: `UnitSize(level)` + `SubtileSource(level, col, row)`. The shared
  compositors (`ReadRegion` / `StitchedTile` and the `ScaledStrips` iterator)
  decode the mapped source tile and blit its cropped quadrant, so all three
  pixel-reassembly paths handle subtiles uniformly.

### Changed

- **BIF reduced levels report `Level.Overlapping = true`** for both DP and
  legacy iScan (whenever L0 was overlap-compacted). Consumers on the opentile-go#71
  `Overlapping` contract route reduced-level reads through the region API and
  get the stitch-aligned output. Tile bytes and `Grid` are unchanged.

## [0.55.1] — 2026-06-25

Revert legacy iScan reduced-level stitching (opentile-go#80) — it mis-registered on zoom.

### Fixed

- **Reverted the legacy-iScan half of opentile-go#80** (v0.55.0). Compositing legacy reduced
  pyramid levels via the downsample-L0 layout **mis-registers them** ("very broken
  on zoom", reported on OS-1/OS-2 in openscope). Root cause: the `downsampleLayout`
  *over-compacts* the dense legacy case. Legacy reduced tiles are clean and overlap
  at their *boundaries* (measured ~49px at L1, ~25px at L2 — roughly halving per
  level), so they are stitchable by placement — but `downsampleLayout` derives the
  placement from the L0 *frame* positions, so a level-1 tile (spanning 2 L0 frames)
  removes **both** the internal and boundary L0 overlaps (`(121+121)/2 = 121px/gap`)
  when the reduced tiles only overlap ~49px. The ~72px/gap over-compaction squishes
  legacy ~8% horizontally. DP is unaffected because its overlap is sparse (internal
  term 0 → `(0+24)/2 = 12px`, correct). The correct fix is the same placement
  mechanism with the reduced level's *actual* per-level overlap — **opentile-go#80 is
  reopened**. Legacy reduced levels revert to naive (`Size` = raw frame grid,
  `Overlapping=false`); only **L0** is stitched for legacy (unchanged since v0.46).
  `Size`/`Downsample`/`Overlapping` for legacy reduced levels return to their
  v0.54.x values.
- **DP-BIF reduced-level stitching (opentile-go#83) is unaffected.** DP overlap is sparse, so
  reduced DP tiles rarely contain an internal frame boundary; their downsample-L0
  composite stays correct (Ventana-1 renders acceptably). Reduced DP levels keep
  `Overlapping=true` and the floor-halved `Size`.

## [0.55.0] — 2026-06-24

BIF reduced pyramid levels (DP **and** legacy iScan) are stitch-aligned with L0
(opentile-go#83, opentile-go#80).

### Fixed

- **BIF reduced levels (L1+) now composite stitch-aligned with L0** (opentile-go#83 DP, opentile-go#80
  legacy iScan). The scanner stores reduced levels as the raw (un-compacted) frame
  grid downsampled, so their pixels carried the frame overlap (DP: `~overlap/2ⁱ`
  residual at the frame-join seams — ~60px at L1 on Ventana-1, halving each deeper
  level; legacy iScan: dense ~11%). v0.53.0 corrected only DP's reported
  `Level.Size`; the layout stayed naive (and legacy `Size` stayed the raw frame
  grid), so a region / `StitchedTile` read crossing the L0↔L1 boundary still showed
  a content shift. Reduced levels now build their stitch layout by **downsampling
  the L0 compacted layout** (reduced tile `(col,row)` inherits L0 frame
  `(col<<i, row<<i)`'s compacted origin, scaled by `1/2ⁱ`) and report
  `Level.Overlapping = true`, so the existing `regionLayout` / `compositeStitchedLoop`
  path composites them with no compositor change. Legacy reduced `Size` now derives
  from the L0 stitched hull (floor-halved) too — matching openslide's L1 content
  extent within ~0.1% (OS-1 L1 `52909` vs openslide `~52907`), closing the
  opentile-go#78-legacy deferral. `Grid` and tile bytes are unchanged.

### Changed

- **BIF reduced levels now report `Level.Overlapping = true`** (was `false`) for DP
  and legacy iScan slides whose L0 was overlap-compacted. Consumers that gate
  per-tile fast paths on `Overlapping` (the documented opentile-go#71 contract) automatically
  route reduced-level pixel reassembly through the region API and get the
  stitch-aligned output. Consumers that ignored `Overlapping` and iterated `Grid` on
  reduced levels were already mis-stitching; they should adopt the contract.
- **Legacy iScan reduced-level `Level.Size` / `Downsample` changed** to the stitched
  (floor-halved-hull) content extent (e.g. OS-1 L1 `59392×51000` → `52909×46962`).
  This is the openslide-matching value (within ~0.1%); the prior raw-frame-grid
  dimensions overstated the content. Tile bytes and `Grid` are unchanged.

## [0.54.1] — 2026-06-24

IFE Magnification/MPP read the Iris scale-relative convention — verified against the
Iris-Codec encoder source, with no per-vendor override (opentile-go#81 follow-up).

### Fixed

- **IFE `Metadata.Magnification` / `Metadata.MPP` read the Iris resolution convention.**
  v0.54.0 mis-framed the root cause as "an encoder stamped a downsampled level's value
  into the header" and special-cased `aperio.AppMag` / `aperio.MPP`. The actual Iris
  convention — confirmed against the Iris-Codec **encoder source**
  (`Iris-Codec/src/IrisCodecEncoder.cpp`, `READ_OPENSLIDE_METADATA`, which writes
  `micronsPerPixel = MPP_finest × max_scale` and `magnification = objective / max_scale`,
  `front().downsample == max_scale`) — is that the `METADATA` header stores
  **scale-relative** quantities: `magnification` is a coefficient and `micronsPerPixel`
  is anchored at the lowest-resolution layer. opentile-go inverts that:
  `Magnification = magnification × max_scale` and `MPP = micronsPerPixel / max_scale`
  (`max_scale` = the finest layer's scale). The raw header values stay in
  `MagnificationFromHeader` / `MPPFromHeader`.

### Removed

- **The `aperio.*` override is gone.** v0.54.0/first-cut-v0.54.1 special-cased the
  source scanner's `aperio.AppMag` / `aperio.MPP` (or `ImageDescription` banner) to
  "correct" a header that disagreed with the convention. That existed solely to prop up
  one fixture (`cervix_2x_jpeg.iris`) whose header is stale — computed for a 4-layer
  `max_scale = 64` pyramid but the file ships a 9-layer `max_scale = 256` ladder, so the
  convention at its real `max_scale = 256` would give an impossible `160×`. The
  convention is the spec; a disagreeing header is a bug in the **file**, so the override
  (`aperioL0Resolution` + helpers) was removed and the fixture's header is corrected at
  the source instead (see Added). `aperio.*` values remain available via
  `Properties["iris.aperio.*"]`.

### Added

- **`cmd/ifefixheader`** — a small utility that rewrites an `.iris` METADATA header's
  scale-relative resolution fields to be conformant with the file's own pyramid. It
  reads `max_scale` from `LAYER_EXTENTS` and writes
  `magnification = appmag / max_scale`, `micronsPerPixel = mpp × max_scale` from the
  supplied true L0 objective / MPP. Used to fix the public `cervix_2x_jpeg.iris`
  fixture's stale header: `go run ./cmd/ifefixheader -appmag 40 -mpp 0.262968 …`.

### Documentation

- **`docs/formats/ife.md`** — documents the reversed Iris layer numbering, the
  scale-relative header semantics, the `× / ÷ max_scale` derivation (cited to the
  encoder source), the no-override stance + `cmd/ifefixheader` workflow, and corrects an
  earlier "cervix is a 2× downsample of a 253,952 × 177,152 original" note (the embedded
  Aperio metadata reports native `126940×88416` @ `0.262968` = the finest layer). The
  public `425248_JPEG/AVIF.iris` references carry no resolution metadata at all. The
  local `sample_files/ife/ife-format-spec-for-opentile-go.md` reference gains a matching
  note.

## [0.54.0] — 2026-06-24

IFE Magnification/MPP report the true L0 value, not a downsampled level (opentile-go#81).

### Fixed

- **IFE `Metadata.Magnification` / `Metadata.MPP` now report the source scanner's
  true level-0 value** (opentile-go#81). Some encoders (observed on GT450-sourced `.iris`)
  stamp a *reduced* level's resolution into the L0 `METADATA` header — e.g. header
  MPP `16.835` = `2⁶ × 0.262968` (the true GT450 scan), magnification `0.625` =
  `40/64`. When the passed-through `ATTRIBUTES` carry the authoritative L0 values
  (`aperio.AppMag` / `aperio.MPP`, or the Aperio `ImageDescription` banner
  `…|AppMag = 40|MPP = 0.262968|…`), opentile-go now prefers those for the
  cross-format `Magnification` / `MPP`. Non-Aperio IFE (no such attributes) keeps
  the header value unchanged. The per-field override is independent (MPP can be
  corrected while magnification isn't, and vice-versa).

### Added

- **`ife.Metadata.MPPFromHeader`** — the raw `METADATA`-header MPP (before the opentile-go#81
  L0 correction), parallel to the existing `MagnificationFromHeader`. Callers that
  want the header value rather than the Attributes-derived L0 value can read it.
True-content-extent pyramid for DP-BIF + IFE (opentile-go#78).

### Fixed

- **Pyramid `Level.Size`/`Downsample` now report true content extent for DP-BIF
  and IFE** (opentile-go#78). Previously these two formats reported a tile-grid-padded (BIF
  reduced levels) or overlap-compacted-only-at-L0 extent, so the inter-level
  scale wasn't exactly ~2× and a consumer building a pyramid from `Level.Size`
  (e.g. `downsample = Size[0]/Size[i]`) mis-registered content across the L0/L1
  boundary (BIF) or at coarse levels (IFE). DP-BIF reduced levels now derive from
  the L0 stitched hull (floor-halving, matching bio-formats); IFE derives from the
  per-layer `scale` anchored to `TILE_TABLE.x_extent/y_extent`. `Grid` (the stored
  tile grid) is unchanged; tile bytes are byte-identical; the padded raster extent
  remains recoverable as `Grid × TileSize`. **Legacy iScan BIF is unchanged** (its
  reduced levels carry frame overlap — tracked in opentile-go#80); the IFE Magnification/MPP
  issue is separate (opentile-go#81).

  ⚠️ **Consumer note:** DP-BIF reduced-level and IFE `Level.Size`/`Downsample`
  values change to the corrected ones. Consumers that built pyramids from the old
  padded values (e.g. wsitools DZI output dims) will see shifted — now correct —
  output.

## [0.52.0] — 2026-06-24

Bare DZI reader (12th format) + shared Overlap>0 guard.

### Added

- **Bare DZI reader (`FormatDZI`)** — reads filesystem Deep Zoom Image slides: a
  `.dzi` XML manifest + sibling `<name>_files/<level>/<col>_<row>.<ext>` tile
  tree (OpenSeadragon / Microsoft Deep Zoom). opentile-go's 12th format and the
  filesystem sibling of SZI; reuses `internal/dzi` for pyramid math. Opened via
  `OpenFile` — the `.dzi` file or a directory containing exactly one — through a
  path-aware hook (the DICOM mechanism); `Open(io.ReaderAt)` is unsupported (no
  path to locate tiles). Clean grid (`Overlapping=false`); no metadata or
  associated images (a bare manifest carries neither). Closes the long-parked
  R19. `Overlap=0` only.

### Changed

- **`Overlap>0` DZI/SZI manifests are now rejected at open** with
  `internal/dzi.ErrOverlapNotSupported`, instead of being silently treated as
  `Overlap=0` (which mis-placed every interior tile). Applies to both the new
  bare-DZI reader and the existing SZI reader. `Overlap=0` files (all current
  fixtures/consumers) are byte-for-byte unaffected. Full `Overlap>0` support
  (per-tile border cropping) is deferred.

## [0.51.0] — 2026-06-24

### Added

- **`(*Level).StitchedTileInto`** — the allocation-free form of `StitchedTile`:
  composites the display tile into a caller-provided `dst` (must be `TileSize`),
  in `dst`'s own pixel format, white-filling first. Reuse one `dst` across a
  display-grid traversal to avoid a per-tile allocation (mirrors
  `DecodedTileInto` / `ReadRegionInto`). Delegates to `DecodedTileInto` for
  non-overlapping levels. `StitchedTile` now allocates and delegates to it, so
  the two share one composite path. Additive.

## [0.50.0] — 2026-06-24

`StitchedTile` — clean display tiles for overlapping-tile formats.

### Added

- **`(*Level).StitchedTile` + `(*Level).StitchedGrid`** — a clean,
  non-overlapping display-tile surface for overlapping-tile formats. For a
  stitched BIF level, `StitchedTile(x, y)` composites the stitched image so the
  returned tile is a true partition of `Size`, iterated over
  `StitchedGrid()` (`ceil(Size/TileSize)`); for every other format it equals
  `DecodedTile`, so viewers can call it uniformly without format-specific code.
  Backed by a new per-`Slide` byte-bounded decoded-frame cache
  (decode-once-blit-many; bounded by the read memory budget), so adjacent
  display tiles sharing an overlapping source frame decode it once — throughput
  matches the region API. Built generically over the existing `regionLayout`
  capability, so future overlapping formats (MRXS, DZI/SZI `Overlap>0`) gain
  display tiles by implementing a layout, contributing no compositing code.
  Additive; `Tile` / `DecodedTile` / `Grid` / `Overlapping` and the raw-tile
  surface are unchanged. (Design:
  `docs/superpowers/specs/2026-06-23-stitched-display-tile-path-design.md`.)

## [0.49.0] — 2026-06-23

IFE PNG associated-image decode.

### Added

- **IFE PNG associated images now decode** (opentile-go#74) — IFE stores its label /
  thumbnail associated images with their own `ImageEncoding` enum
  (`PNG=1`, `JPEG=2`, `AVIF=3` per `IrisDigitalPathology/Iris-Headers`
  `include/IrisCodecTypes.hpp`), distinct from the tile `Encoding` enum
  where `1` means `IRIS`. `compressionFromImageEncoding` previously mapped
  `PNG=1` to `CompressionUnknown`, so PNG associated images couldn't be
  decoded. They now map to `opentile.CompressionPNG` and decode through
  `internal/assocdecode`, which gained a pure-Go `image/png` branch
  (PNG is not a TIFF codec — no compression tag — so it bypasses the cgo
  decoder registry and works under `nocgo`). Honors `DecodeOptions.Format`
  (RGB/RGBA) and `Scale` (1/2/4/8 via box downscale). Additive; JPEG/AVIF
  IFE associated images are unchanged.

## [0.48.0] — 2026-06-18

`Level.Overlapping` — stitched-tile contract signal for re-tiling consumers.

### Added

- **`Level.Overlapping bool`** (opentile-go#71) — explicit signal that a level's stored
  tiles overlap, so `Grid` does **not** tile `Size` (`Grid.W × TileSize.W >
  Size.W`). True only for stitched BIF levels (opentile-go#60); false for every other
  format and for non-overlapping BIF levels. Consumers that re-tile / reassemble
  pixels must route through the region API (`ReadRegion` / `ReadRegionScaled` /
  `ScaledStrips`) when `Overlapping` is true, and gate any verbatim per-tile-copy
  fast path on `!Overlapping` — the per-tile accessors (`Tile` / `DecodedTile` /
  `Grid` iteration) return the raw overlapping tiles, not a partition of the
  stitched image. Documented the contract on `Level.Grid` / `Level.Overlapping`
  and in `docs/formats/bif.md`. Additive; no behavior change.

## [0.47.1] — 2026-06-18

### Fixed

- **`ScaledStrips` / `ReadRegionScaled`: spurious "tile missing from cache"
  race.** The strip iterator's per-tile read did `reserve()` then `waitGet()` in
  two separate cache-lock holds; between them a concurrent reservation (lookahead
  prefetch) or `put()` (decode worker) could `evictLocked` the just-produced,
  unpinned entry, so `waitGet()` reported the tile missing and the read failed.
  The consumer now reserves-and-pins atomically (`reserveOrAcquire`) and holds
  the pin through `waitGet` + blit, so the entry can't be evicted out from under
  it. Pre-existing intermittent CI flake; no API change. The cache's
  `acquire`/`release` refcount pin (previously unused by the read path) now
  guards the read.

## [0.47.0] — 2026-06-18

Rendered slide-preview APIs — `RenderThumbnail` and `RenderMacro`.

### Added

- **`RenderThumbnail`** — `Slide.RenderThumbnail(bounds Size, opts...)` and
  `Pyramid.RenderThumbnail(...)` render a whole-slide thumbnail/overview from the
  image pyramid (a thin, aspect-preserving convenience over `ReadRegionScaled`).
  A zero axis in `bounds` is unconstrained, so one `Size` expresses fit-box
  (`{256,256}`), fit-width (`{256,0}`), and fit-height (`{0,256}`). Never
  upscales past L0; best-level-sourced + Lanczos-resampled; for BIF the render is
  correctly stitched. It is a *rendered* image — distinct from the embedded
  `AssociatedThumbnail`/`AssociatedOverview` on `AssociatedImages()`. Additive.
- **`RenderMacro`** — `Slide.RenderMacro(bounds Size, opts...)` synthesizes a
  macro-style orientation image: a slide-shaped canvas (the non-label scan area,
  ~50×25 mm) with the whole-slide tissue composited at its **true physical size**
  (from `Metadata.MPP`, falling back to `10/Magnification` — 40×→0.25, 20×→0.5;
  error if neither) and centered. For slides that don't embed a macro/overview.
  Centered only (true on-slide position is a future enhancement). Additive.

## [0.46.0] — 2026-06-18

BIF overlap-aware tile stitching — DP-generation (opentile-go#60) and legacy iScan (opentile-go#63).

### Added

- **BIF: overlap-aware tile stitching** (opentile-go#60). New `formats/bif/stitch.go` pure
  stitch engine computes per-tile placed layout from the `<EncodeInfo>` XMP joints
  (whitepaper-derived; bio-formats is a black-box dimension oracle only). For
  spec-compliant DP slides (VENTANA DP 200 / DP 600) `Level.Size` now reports the
  stitched content hull; `ReadRegion`, `ReadRegionScaled`, and `ScaledStrips` (DZI)
  composite correctly stitched output via a new internal `regionLayout` capability
  interface. Level 0 is the only overlapping level; higher pyramid levels use the
  naive regular-grid layout (whitepaper page 16).

### Changed

- **BIF: `Level.Size` at L0 is now the stitched content extent** (opentile-go#60). For
  Ventana-1 (DP 200) this changes 24576×21504 → 23432×21504. `Level.Grid` and
  all per-tile APIs are unchanged. See
  [docs/migrations/2026-06-18-bif-level-size-stitched.md](migrations/2026-06-18-bif-level-size-stitched.md).
- **Validate: `tile-grid-mismatch` relaxed to flag only under-coverage** (opentile-go#60).
  The check now requires `Grid >= ceil(Size/Tile)` (the grid must cover the image);
  a larger grid is allowed (it is padding). BIF's phantom extra column no longer
  triggers a false-positive validation finding.

### Fixed

- **BIF: `ReadRegion` / `ReadRegionScaled` / `ScaledStrips` seam artifacts** (opentile-go#60).
  For DP-generation slides the raw frame-grid boundary (24×21 grid, 1024 px pitch)
  produced visible seam lines in region/DZI output because adjacent frames were
  placed at their naive grid positions without overlap compaction. The stitching
  engine eliminates these artifacts; output is now pixel-exact vs bio-formats.

- **BIF: legacy iScan (Coreo / HT) overlap-aware stitching** (opentile-go#63). `buildLegacyLayout`
  reconstructs per-tile placement from the `TileJointInfo` overlap graph using a
  separable per-column/row-gap-average model: X[col] and Y[row] accumulate per-gap
  average overlaps (Confidence ≥ 98 joins; global-mean fill for empty gaps). The
  implementation is clean-room — derived from the whitepaper geometry and the file's
  own `TileJointInfo` data; bio-formats and openslide are black-box dimension oracles
  only. Validated by placement-fidelity gates (`TestLegacyPlacementResidual`,
  `TestLegacySeamContinuity`, `TestLegacyDimsVsOpenslide`). Width is clean-room-exact
  for all 4 tested fixtures; height carries a ~0.05% residual (the per-column
  `columnYAdjust` Y-baseline used by openslide is GPL-shaped and not replicated).
  Multi-AOI untested (all 4 fixtures are single-AOI).

### Changed (legacy stitching)

- **BIF: legacy iScan L0 `Level.Size` is now the stitched content extent** (opentile-go#63).
  Was the naive raw-frame-grid extent (`Grid.W × TileSize.W`, `Grid.H × TileSize.H`),
  which over-stated the real content area by the cumulative overlap. Now matches the
  stitched hull consistent with the DP path. See
  [docs/migrations/2026-06-18-bif-level-size-stitched.md](migrations/2026-06-18-bif-level-size-stitched.md).
  `ReadRegion`, `ReadRegionScaled`, and `ScaledStrips` now produce stitched legacy
  output; per-tile raw/decoded APIs are unchanged.

## [0.45.3] — 2026-06-17

Fix: BIF tiles were placed serpentine, scrambling multi-tile levels.

### Fixed

- **BIF: `TILE_OFFSETS` is row-major, not serpentine** (opentile-go#57). The reader mapped
  image `(col,row)` → tile-offset index via a serpentine (boustrophedon,
  bottom-up) remap, but real VENTANA DP 200 *and* legacy iScan files store tiles
  **row-major, top-left** — the order the `<Frame>` nodes declare. The remap
  vertically scrambled every multi-tile level (single-tile top levels looked
  fine, hiding it). `indexOf` now maps row-major, honoring the `<Frame>` nodes
  when they form a complete per-tile permutation. Verified against bio-formats
  ground truth. Serpentine is kept (`serpentine.go`) as the `TileJointInfo`
  stitch-graph numbering it actually is, scoped out of pixel-storage indexing.
- **BIF: spatial placement oracle** (opentile-go#59). Added `TestBIFTilePlacementSpatial`,
  which checks tile *placement* against bio-formats (the property the old
  per-index byte-parity test never verified, which is why opentile-go#57 shipped). The
  tifffile oracle now maps row-major too; the `Ventana-1`/`OS-1` parity fixtures
  were regenerated.
- **BIF: docs/comments corrected** (opentile-go#58) — `docs/formats/bif.md` and the
  `level.go`/`detection.go`/`serpentine.go` comments now state `TILE_OFFSETS` is
  row-major and that serpentine is the `TileJointInfo` numbering only.

A separate L0 grid/width discrepancy (padded `ImageWidth` → phantom tile column)
is tracked as opentile-go#60.

## [0.45.2] — 2026-06-17

Fix: `Validate`'s missing-metadata check no longer false-positives on slides
whose MPP is slide-level only.

### Fixed

- **`Validate`: evaluate MPP at the slide level, not per-`Level`** (opentile-go#55). The
  `missing-metadata` check tested `Level.MPP` per level, so it fired on every
  level of ndpi, leica-scn, dicom, cog-wsi/generic-tiff, ife, and szi — readers
  that populate the slide-level `Metadata.MPP` but leave per-level `Level.MPP`
  zero. The check now consults the slide-level `Metadata.MPP` (or any per-level
  MPP) and emits at most one `missing-metadata` finding per pyramid, only when
  the slide carries no MPP anywhere; a genuinely resolution-less slide still
  flags. (The per-level `Level.MPP` data gap is a separate, deferred follow-up.)

## [0.45.1] — 2026-06-16

Fix: JPEG 2000 decoder no longer misreads RGB codestreams as YCbCr.

### Fixed

- **`decoder/jpeg2000`: decide RGB vs YCbCr from the codestream** (opentile-go#53). The
  decode shim assumed any 3-component codestream with `color_space != SRGB` was
  YCbCr. A raw J2K codestream (`FF4F`) carries no colorspace (it lives in JP2
  boxes), so OpenJPEG reports `UNSPECIFIED` and the heuristic misclassified every
  raw 3-component J2K as YCbCr — including standard RGB / RGB-MCT codestreams that
  OpenJPEG had already decoded to RGB, applying a spurious YCbCr→RGB step and
  producing wrong colors (e.g. wsitools' JP2K-encoder output). The decoder now
  decides from the codestream via the pure-Go `internal/j2kheader` parser: COD
  MCT flag set → already RGB (no conversion); explicit sRGB box → RGB; sYCC box →
  YCbCr; ambiguous (no MCT, no decisive box — the Aperio 33003 convention) →
  YCbCr. Aperio 33003 decoding is byte-identical to before; `nojp2k`/`nocgo`
  builds unaffected.

## [0.45.0] — 2026-06-16

Additive: a structural WSI validator. New, no breaking changes.

### Added

- **`Validate` API** (`opentile.ValidateFile`, `opentile.Validate`,
  `(*Slide).Validate`) — structural WSI validation (tiers 0 + 1: openability and
  no-decode structural integrity). Returns a findings-as-data `Report`
  (`Finding`/`Severity`/`CheckCode`, `report.OK()`/`Worst()`), rolling repeated
  problems up by category with a count. Active checks: unopenable, out-of-bounds
  tile/strip/frame offsets (64-bit-correct: classic TIFF, BigTIFF, NDPI),
  tile-grid mismatch, inconsistent pyramid, and missing metadata. Wired for all
  11 format readers (TIFF formats share `internal/tiffvalidate`; IFE/SZI/DICOM
  check their own byte ranges; COG-WSI delegates to the inner TIFF reader).
  Decode-free (nocgo-safe). The `orphan-ifd` and `non-conformant-format` check
  codes are defined but reserved (not emitted in v1 — see `docs/validate.md`).
  Pixel-correctness and full spec-conformance are explicitly out of scope. Tier 2
  (pixel-decode checks) is reserved via the `ValidateOption` seam, not built.
  Also adds `opentile.FormatUnknown` (the named `Format` zero value).

## [0.44.1] — 2026-06-16

Maintenance: the DICOM metadata parser moves to the maintained `WSILabs/dicom`
fork, retiring the HTJ2K SIGSEGV workaround. Transitive dependency change only —
no opentile-go public API or behavior change.

### Changed

- **DICOM dependency migrated to `github.com/WSILabs/dicom`** (a maintained
  pure-Go fork of `github.com/suyashkumar/dicom`, replacing the now-unmaintained
  upstream). Transitive only — no opentile-go public API change, and the
  one-cgo-dep invariant is unaffected (the fork remains pure Go). A consumer's
  module graph now pulls `WSILabs/dicom v1.1.0-wsilabs.1` instead of
  `suyashkumar/dicom v1.1.0`.

### Removed

- **HTJ2K transfer-syntax SIGSEGV workaround** (`internal/dicom/htj2k_compat.go`).
  Upstream `suyashkumar/dicom v1.1.0` crashed (nil `ByteOrder`) on the unknown
  HTJ2K transfer syntaxes (`1.2.840.10008.1.2.4.201`–`.203`), so opentile-go
  proxy-substituted the meta-header UID before parsing and restored it after.
  The fork recognizes HTJ2K directly, so `ParseInstance` is now a plain
  `dicom.ParseFile`. The `recover()` guard stays as general defense (backed by
  the parser fuzz test).

## [0.44.0] — 2026-06-16

Additive: WebP gains codec-domain scaled decode (opentile-go#11), completing the feasible
codec set under the `DecodeOptions.Scale` contract.

### Added

- **WebP codec-domain scaled decode** (opentile-go#11). The webp decoder now honors
  `DecodeOptions.Scale ∈ {1,2,4,8}` (→ `ceil(dim/Scale)`) via libwebp's internal
  rescaler (`WebPDecoderConfig.use_scaling`), giving a faster, anti-aliased,
  seam-free downscale instead of full-decode-then-box — matching the jpeg /
  jpeg2000 / htj2k contract. Other factors return `ErrUnsupportedScale` (the
  consumer falls back to spatial reduction). Scale=1 output is byte-identical to
  before. JPEG XL stays spatial-fallback by design: its only header-level
  reduced-resolution path is the 1/8 VarDCT DC image, whose libjxl API is
  deprecated/removed and yields only Scale=8 (documented at the decode site).

## [0.43.0] — 2026-06-15

Additive: the codestream inspector (opentile-go#41) gains `CodestreamInfo.ChromaSubsampling`.

### Added

- **`CodestreamInfo.ChromaSubsampling`** (opentile-go#41 follow-up, on wsitools feedback).
  The codestream inspector now reports chroma subsampling (`4:4:4` / `4:2:2` /
  `4:2:0` / `4:4:0` / `4:1:1`, `none` for grayscale, `unknown` where unavailable),
  so a frame-copy consumer can distinguish DICOM YBR_FULL_422 (4:2:2) from
  YBR_FULL (4:4:4) — a dciodvfy conformance distinction — letting wsitools retire
  both its `jp2kmeta` and `jpegmeta` raw-byte parsers. JPEG reads it from the SOF
  component sampling factors (`tjDecompressHeader3`, previously discarded);
  JPEG 2000 / HTJ2K from the SIZ per-component XRsiz/YRsiz (verified: a 4:2:2
  J2K codestream reports `Subsampling422`); JPEG XL reports
  `SubsamplingUnknown`. Additive — a new field + `ChromaSubsampling` enum.

## [0.42.1] — 2026-06-15

Pre-adoption rename of the v0.42.0 codestream-inspection API (opentile-go#41). Marked
breaking for discoverability, but the API was one release old with no consumers.

### Changed (BREAKING)

- **Renamed the opentile-go#41 codestream-inspection API** for self-documentation:
  `decoder.Prober` → `decoder.CodestreamInspector` and its method `Probe` →
  `Inspect`. The `CodestreamInfo` / `Lossless` / `ColorEncoding` types are
  unchanged. This corrects the name introduced one release earlier in v0.42.0,
  before any consumer adopted it; the consumer path is now
  `f.(decoder.CodestreamInspector)` → `insp.Inspect(src)`.

## [0.42.0] — 2026-06-15

Two additive features — a header-only decoder codestream `Probe` (opentile-go#41, new
public `decoder.Prober` API) and a synthesized BIF `label` associated image
(opentile-go#19). No breaking changes.

### Added

- **Decoder codestream `Probe` — header-only codec metadata** (opentile-go#41). New
  optional `decoder.Prober` interface (`Probe(src) (CodestreamInfo, error)`)
  implemented by the jpeg, jpeg2000, htj2k, and jpegxl factories. It returns
  components, bit depth, reversibility, color encoding, and boxed-vs-raw from a
  codestream **header alone**, without decoding the frame — so a frame-copying
  consumer (e.g. wsitools `convert --to dicom`) can derive a DICOM
  TransferSyntax + PhotometricInterpretation per tile without re-decoding or
  re-shipping a codestream parser (notably for JPEG XL). `CodestreamInfo.Lossless`
  is tri-state because libjxl exposes no header-only reversibility flag, so JXL
  reports `LosslessUnknown` while J2K/HTJ2K report it from the COD transform.
  Codecs without a meaningful header (none/lzw/deflate/webp/avif) don't
  implement `Prober`. J2K/HTJ2K share a pure-Go `internal/j2kheader` SIZ/COD/box
  parser; `Probe` respects the `nojp2k`/`nohtj2k`/`nojxl`/`nocgo` build tags
  (a compiled-out codec's factory simply isn't a `Prober`). Verified end-to-end
  on the 3DHISTECH DICOM HTJ2K/JP2K frames.

- **BIF: synthesized `label` associated image** (opentile-go#19). BIF exposed only the whole
  `Label_Image` as `overview`, with no `label` — unlike NDPI, which synthesizes a
  macro-crop label. BIF now also exposes `AssociatedImage.Type() == "label"`: the
  **top 1/3** of the overview (the printed-label band; the Roche whitepaper
  reserves the top 25 mm of every 75 mm slide for the label). The crop is
  pixel-domain (the overview can be uncompressed RGB on DP 200 or tiled JPEG on
  legacy iScan), so the label reports `Compression() == none` and is synthesized
  (`Encoding()`/`TIFFTags()`/`IFDOffset()` → false). `overview` is unchanged (the
  full Label_Image), giving BIF and NDPI a consistent "where is the label"
  answer. Verified on Ventana-1 (DP 200) + OS-1 / legacy classic-TIFF iScan
  slides; the label crop visually captures the printed ID + barcode band.

## [0.41.3] — 2026-06-15

BIF legacy-slide read fix. No public API changes.

### Fixed

- **BIF: detect legacy classic-TIFF iScan slides** (opentile-go#37). Legacy iScan scanners
  (Coreo / HT, ~2010-2012, XMP `BuildVersion="3.x"`) wrote BIF as *classic*
  (non-BigTIFF) little-endian TIFF. Detection required BigTIFF in addition to the
  `<iScan` XMP marker, so these slides weren't claimed by the BIF reader — most
  fell through to the generic-TIFF reader, which reads tiles row-major while BIF
  stores them serpentine + vertically flipped (`TileOffsets[0]` = bottom-left,
  odd stage rows right-to-left), producing the scrambled "corrupt BIF" symptom in
  viewers; some failed to open entirely. `Detect()` now keys on the `<iScan` XMP
  marker alone (matching openslide's `INITIAL_XML_ISCAN` rule), with no BigTIFF
  requirement. The reader's serpentine / blank-tile / associated-image machinery
  is container-agnostic, so it reads classic-TIFF iScan slides once detected
  (verified end-to-end on real legacy slides). No false positives across the
  non-BIF fixtures.

## [0.41.2] — 2026-06-15

OME-TIFF associated-image + strip-level read fixes. No public API changes.

### Fixed

- **OME-TIFF associated images decode for non-JPEG + multi-strip codecs** (opentile-go#23).
  The OME reader mis-decoded associated images two ways, while the generic-TIFF
  / SVS readers handled the same on-disk IFDs correctly — surfaced by wsitools'
  faithful associated-image writes (verbatim multi-strip strips +
  Predictor/JPEGTables): (1) an LZW associated reported `Compression() = unknown`
  → `Decode` failed (`tiffCompressionToOpentile` mapped only None/JPEG); now maps
  LZW / Deflate / JP2K, mirroring `formats/generictiff`; (2) a multi-strip
  associated truncated to its first strip — `Decode()` routed through the
  strip-0-only `Bytes()` (a Python-parity quirk for the Leica planar=2 macro), so
  a multi-strip JPEG thumbnail/overview decoded to only `RowsPerStrip` rows.
  `Decode()` now dispatches like generictiff (`tiffstrip.Decode` for
  LZW/None/Deflate; concat+SOF-patch or per-strip-stack for multi-strip JPEG);
  the Leica planar=2 and single-strip JPEG paths are unchanged, so existing OME
  behavior and parity are byte-for-byte preserved. Verified byte-identical to the
  generic-TIFF reader.

### Tests / Docs

- **OME-TIFF strip-based (OneFrame) level coverage + boundary docs** (opentile-go#24). Added
  a synthetic in-tree fixture (tiled JPEG base + strip-based JPEG SubIFD level)
  exercising the OME OneFrame dispatch end-to-end, plus a negative test pinning
  that a *pure* strip-based OME (non-tiled base) is rejected (the OneFrame tile
  size derives from the base page's `TileWidth`). `docs/formats/ometiff.md` gains
  a "Strip-based (non-tiled) levels — the OneFrame boundary" section (the
  whole-frame-per-tile memory caveat; the JPEG-only + mixed-vs-pure-strip
  boundary; the deliberate non-goal that bare non-OME strip-only TIFFs return
  `ErrUnsupportedFormat`).
- New CC0 fixture `ome-tiff/CMU-1-Small-Region.ome.tiff` published in
  WSILabs/wsi-fixtures release v7 (wired into the parity + associated-decode
  gates as the opentile-go#23 regression case).

## [0.41.1] — 2026-06-14

Bug-fix release. No public API changes. Fixes two decode paths that
broke on Aperio ImageScope export files (which re-encode the pyramid
and associated images in non-Aperio codecs), plus an internal-spelling
cleanup and public CI fixtures for both.

### Fixed

- **Tiled LZW / uncompressed / Deflate levels now decode via `DecodedTile`** (opentile-go#28).
  The allocating `DecodedTile` path didn't hand the decoder a sized `Dst`, so
  tile codecs that carry no intrinsic dimensions (LZW, uncompressed, Deflate)
  errored with "Dst is required" — while `RawTile`, `ReadRegion`, and
  `DecodedTileInto` worked. A tiled TIFF tile is always `TileWidth×TileLength`,
  so the level's `TileSize` is now passed as the decode output size. Surfaced by
  ImageScope-exported SVS/TIFF files.
- **SVS associated images decode for non-JPEG thumbnails** (opentile-go#29). ImageScope
  re-exports a slide's associated images (thumbnail / label / overview) in
  whatever codec matches the pyramid, so an LZW or uncompressed thumbnail is
  routine — not just canonical Aperio JPEG. The associated-image dispatcher
  routed thumbnail/overview to the striped-JPEG reassembler by image *role*, so
  a non-JPEG thumbnail hit libjpeg ("Could not determine subsampling — corrupt
  input data"). Dispatch is now by the IFD's actual Compression tag (per-IFD, so
  a mixed-codec set — e.g. uncompressed thumbnail + LZW label + JPEG overview —
  is handled correctly); `Bytes()` multi-strip restitch extended to uncompressed
  alongside the existing LZW path.

### Changed

- **Internal `striped` → `stripped` spelling normalized** (no API change — every
  renamed identifier is unexported). The TIFF spec word is `strip`
  (`StripOffsets` / `StripByteCounts` / `RowsPerStrip`); `striped` derives from
  `stripe` (a color band) and was the legacy v0.2 misspelling the v0.12 rename
  retired. Also repaired stale `formats/ndpi/striped.go` doc/filename references
  (the file has been `stripped.go` since v0.12) and added a `CLAUDE.md`
  convention note so it stops recurring.

### Tests / CI

- CI now runs an integration job against the public WSILabs/wsi-fixtures corpus
  (opentile-go#25/opentile-go#26/#27); the macOS HTJ2K variant is push-only to keep PR turnaround fast.
- Four `590_crop` Aperio ImageScope export fixtures (JP2K / JPEG-q70 SVS;
  LZW / uncompressed TIFF) are published in wsi-fixtures release v6 (CC-BY-4.0)
  and wired into the parity suite — covering non-self-describing tiled levels and
  mixed-codec associated-image sets that the JPEG-only fixtures don't reach.

## [0.41.0] — 2026-06-13

### Changed (BREAKING) — v1.0 API restructure

See [docs/migrations/2026-06-12-v1-api-breaking-pass.md](docs/migrations/2026-06-12-v1-api-breaking-pass.md) for a full before/after table and migration instructions.

- **`opentile.Image` → `opentile.Pyramid`**: the multi-resolution image container type is renamed; `slide.Images()` / `slide.Image(i)` become `slide.Pyramids()` / `slide.Pyramid(i)`.
- **`slide.Associated()` → `slide.AssociatedImages()`**: the associated-image list accessor is renamed for consistency with `Pyramids`.
- **Reads moved to `*Level` and `*Pyramid`**: all tile-read and region-read methods (`RawTile`, `DecodedTile`, `ReadRegion`, `TileReader`, `Tiles`, `TileInto`, `TileBodyInto`, `TilePrefix`, `Warm`, `TIFFTags`) are now methods on `*Level`; cross-level reads (`ReadRegionScaled`, `ScaledStrips`, `BestLevelForDownsample`) are methods on `*Pyramid`. The corresponding `Slide.ImageRawTile` / `Slide.ImageDecodedTile` / `Slide.ImageReadRegion` / `Slide.LevelTIFFTags` / … twin methods are removed.
- **`AssociatedImage.Encoding()` / `.TIFFTags()` / `.IFDOffset()`**: these three accessors move from Slide-level methods (`slide.AssociatedEncoding(a)`, `slide.AssociatedTIFFTags(a)`, `slide.AssociatedIFDOffset(a)`) onto the `AssociatedImage` interface itself.
- **`AssociatedImage.Type()` returns `AssociatedType`** (string-underlying): callers that store or pass the result as a bare `string` need an explicit conversion; `==` comparisons against the exported constants (`opentile.AssociatedLabel`, `AssociatedOverview`, etc.) are unchanged.
- **MPP unified to microns**: `level.MPP` and `metadata.MPP` are now `opentile.MPP{X, Y float64}` (microns). The old `SizeMm`-typed `MPP` field and the `MicronsPerPixel` / `MicronsPerPixelX` / `MicronsPerPixelY` float64 fields on `Metadata` are removed.
- **Geometry unified**: `TilePos` is removed; the `Tiles` iterator now yields `Point`. `ReadRegion` takes an `opentile.Region` struct (`Origin Point`, `Size Size`) instead of loose `level, x, y, w, h int` parameters. The stdlib `image.Point` / `image.Rectangle` types no longer appear in the public surface.
- **`TIFFDirectoriesOf(s)` → `s.TIFFDirectories()`**: the package-level function becomes a method on `*Slide`.

## [0.40.0] — 2026-06-12

### Changed — `AssociatedSource` → `AssociatedEncoding` (pre-1.0 vocabulary)

- The type `AssociatedSource` (added v0.39.0) is renamed **`AssociatedEncoding`**,
  and the accessor `Slide.AssociatedSourceOf(a)` is renamed **`Slide.AssociatedEncoding(a)`**
  (the "Of" suffix is dropped — it was the only `*Slide` method carrying it;
  "Of" is reserved for package-level functions taking a `*Slide`). The name now
  pairs with `AssociatedImage.Decode` as the encode/decode duality. Breaking,
  but the type is one release old and no consumer depends on it yet. Fields and
  behavior are unchanged.

### Added — exported `AssociatedImage.Type()` constants

- `opentile.AssociatedLabel` / `AssociatedOverview` / `AssociatedThumbnail` /
  `AssociatedMap` / `AssociatedProbability` / `AssociatedMacro` /
  `AssociatedGeneric` — the standard `Type()` string values as named constants,
  so consumers can switch/compare without hardcoding literals. Untyped string
  constants (compare directly against `a.Type()`); the value set stays open.

### Notes

- Design record for the broader pre-1.0 API cleanup (receiver-method
  restructure, `opentile.Image`→`Pyramid`, multi-dimensional Z/C/T model):
  `docs/superpowers/specs/2026-06-12-v1-api-vocabulary-and-multidim-design.md`.

## [0.39.0] — 2026-06-12

### Added — `Slide.AssociatedSourceOf` (faithful no-re-encode source) (opentile-go#22)

- New type `AssociatedSource` and method `Slide.AssociatedSourceOf(a
  AssociatedImage) (AssociatedSource, bool)` expose an associated image's
  **on-disk encoded source** — the strip bytes in document order plus the TIFF
  tags (`Compression`, `Predictor`, `JPEGTables`, `RowsPerStrip`, `Samples`,
  `Photometric`) a consumer must set to re-emit them into a fresh standalone
  single-IFD TIFF with **no re-encode**. Unlike `Bytes()` (whose JPEG output is
  abbreviated and depends on the source IFD's `JPEGTables`) or `Decode()` (which
  decodes to pixels), this is a byte-identical copy path — for tools that want
  to extract a label/overview as its own TIFF without round-tripping pixels.
- `ok=false` for associated images with no faithful single-IFD strip
  representation: self-contained JPEGs (NDPI/Leica overview — use `Bytes()`),
  DICOM frames, OME planar (`PlanarConfiguration=2`) pages, tiled associated
  images, and NDPI's synthesized label. Implemented across SVS (LZW label +
  JPEG associated), generic-TIFF (and COG-WSI via delegation), BIF, Philips,
  OME-TIFF (strip, non-planar), and the NDPI map page.
- Discovered by type assertion on an unexported `associatedSourcer` capability
  — **additive, no breaking change** to the `AssociatedImage` interface.

## [0.38.1] — 2026-06-12

### Fixed — native DICOM associated images decoded RGB as grayscale (opentile-go#21)

- `AssociatedImage.Decode()` on a **native (uncompressed)** DICOM associated
  image inferred `SamplesPerPixel` from the frame byte-length, which breaks on
  the ≤1-byte even-length PixelData pad (PS3.5 §7.1.1): when `w*h*samples` is
  odd the modulo fails and it fell back to `samples=1`, collapsing interleaved
  RGB to grayscale. Now uses the instance's authoritative `SamplesPerPixel`
  (0028,0002) / `PhotometricInterpretation` (0028,0004), tolerates + trims the
  pad byte, and falls back to a pad-aware length inference. Encapsulated
  (JPEG / JP2K / HTJ2K) associated images are unaffected. This is the read-back
  path for wsitools' DICOM writer (LZW labels re-stored as native DICOM).

## [0.38.0] — 2026-06-12

### Added — `AssociatedImage.Decode` (faithful decoded associated images) (opentile-go#20)

- New interface method `AssociatedImage.Decode(opts decoder.DecodeOptions)
  (*decoder.Image, error)` returns faithfully-decoded RGB(A) pixels for every
  associated image (label / overview / thumbnail / macro / map / probability /
  associated) across every codec — JPEG, JPEG 2000, HTJ2K, WebP, AVIF, JPEG XL,
  and **LZW (incl. Predictor=2)**, Deflate, and uncompressed. Honors
  `Format` (RGB/RGBA); `Scale` on codec-backed images. Consumers no longer need
  to re-parse the source file (e.g. wsitools' DICOM writer for LZW labels).
  Additive: a new method on the public `AssociatedImage` interface.
- New `internal/tiffstrip` (strip decode + Predictor=2 + sample→RGB) and
  `internal/assocdecode` (codec-registry path); `tiff.Page.Predictor()`.

### Fixed

- **`internal/tifflzw` writer corrupted large LZW streams** (>~47 KB output):
  at the code-table-full point the TIFF off-by-one width bump fired before the
  Clear, writing the Clear at width 13 while readers cap at 12 — desyncing and
  truncating. Reorder to emit Clear before the width bump. This is the opentile-go#20
  "LZW decodes only a fraction for large images" bug (it was the writer; the
  reader and tifffile fail identically on streams it produced). Affects the
  multi-strip-LZW re-encode in `Bytes()` for large labels (SVS / generic-TIFF
  label fixtures' `associated` SHA regenerated to the now-valid bytes).
- Faithful decode of associated images that `Bytes()` couldn't deliver:
  generic-TIFF stripped JPEG (splice JPEGTables + concat-or-stack), BIF
  None/LZW (strip path), SVS thumbnail (per-strip decode + stack fallback for
  Aperio restart-marker layouts), OME planar (PlanarConfiguration=2 multi-strip
  JPEG reassembled per channel).

> NOTE: existing wsitools-generated `cog-wsi` fixtures carry a label encoded by
> the same LZW writer bug (wsitools' `cogwsiwriter` has its own copy) — it is
> objectively corrupt (tifffile rejects it too) and must be regenerated after
> the same fix lands in wsitools.

## [0.37.0] — 2026-06-06

### Changed — OpenJPEG/JPEG2000 decode is now optional (`nojp2k`) (opentile-go#17)

- `decoder/jpeg2000` gains a `nojp2k` build tag, mirroring the existing
  `nojxl`/`nowebp`/`noavif`/`nohtj2k` pattern: `-tags nojp2k` excludes the
  `libopenjp2` cgo file and falls back to the existing stub factory (JP2K tiles,
  TIFF compression 33003/34712, return `ErrCodecUnavailable`).
- **libjpeg-turbo is now the only codec linked under every cgo build.** JPEG2000
  is a legacy Aperio codec, rarely seen in modern WSI; making it opt-out enables
  JPEG-only minimal installs. Additive — default builds are unchanged.

## [0.36.0] — 2026-06-05

### Fixed — htj2k cgo build on non-macOS toolchains (opentile-go#16)

- `decoder/htj2k` hardcoded `#cgo LDFLAGS: -lc++` (Apple clang's libc++),
  which broke GNU-toolchain cgo builds (Linux gcc, Windows mingw-w64) with
  `ld: cannot find -lc++` — blocking the openscope Windows sidecar. Made
  the C++ runtime flag platform-conditional: `-lc++` on darwin, `-lstdc++`
  elsewhere. (Linux CI was masking it via `-tags nohtj2k`.)

### Added — `Slide.AssociatedIFDOffset` (opentile-go#15)

- `func (s *Slide) AssociatedIFDOffset(a AssociatedImage) (offset int64, ok bool)`
  maps a typed associated image back to its source IFD byte offset, for
  raw-TIFF in-place editing (wsitools' associated-image editor). Opt-in per
  format — implemented for **SVS** and **generic-TIFF**; other TIFF readers
  and formats with synthesized associated images (no on-disk IFD) return
  `ok=false`, as do non-TIFF slides. Additive; no API break.
- Internal: `internal/tiff` now retains each IFD's byte offset
  (`tiff.Page.IFDOffset()`), populated during the IFD walk.

## [0.35.0] — 2026-06-04

### Changed (breaking) — one "type" vocabulary for image classification

- Completed the v0.15 `Kind()`→`Type()` rename that the public TIFF-tag
  API (v0.31) had missed. The associated-image classification vocabulary
  is now uniformly **"type"**, never "kind".
- **Breaking (public API):** in the v0.31 `TIFFDirectoriesOf` surface —
  - `DirectoryKind` type → **`DirectoryType`**
  - `TIFFDirectory.Kind` field → **`TIFFDirectory.Type`**
  - `TIFFDirectory.Associated` field → **`TIFFDirectory.AssociatedType`**
  - Value names (`DirOther` / `DirLevel` / `DirAssociated`) are unchanged.
  - **Consumer migration:** `d.Kind` → `d.Type`, `d.Associated` →
    `d.AssociatedType`. Only affects code using `TIFFDirectoriesOf`
    (added v0.31, ~3 days prior); no other public symbol changed.
- Non-breaking: the `AssociatedImage.Type()` godoc no longer calls the
  values "kinds"; internal naming (`associated.go` fields/params, the
  `kindFromIFDRole`/`normaliseAssociatedKind` helpers) and format/README
  docs now say "type". NDPI's internal `pageKind` page-role enum is left
  as-is — it classifies pages, not associated images.

## [0.34.1] — 2026-06-04

### Fixed — strips: corrupted output at between-level downsamples

- **`ScaledStrips` / `ReadRegionScaled` produced squished/gapped output**
  whenever the codec-domain scale factor (`idctScale`) was > 1 — which
  `autoIDCTScale` auto-selects for any source whose target downsample falls
  *between* pyramid levels (a common case for DZI generation). Decoded tiles
  are `ceil(TileSize/scale)`, but the strip region, intermediate, and blit
  positions were computed in **full-level** coordinates, so scaled tiles were
  dropped at full-level positions covering only `1/scale` of their footprint.
  Fixed by running all strip geometry on an effective `scale`-times-coarser
  virtual level. (Regression: strip scale-2 vs scale-1 mean abs diff
  8.26 → 0.07.)

### Added — strips + regions: codec-domain Scale for JP2K/HTJ2K

- **`ScaledStrips` and `ReadRegionScaled` now use codec-domain downscale for
  JP2K and HTJ2K sources**, not just JPEG. `autoIDCTScale`'s gate widened from
  `CompressionJPEG` to a scale-capable predicate (`jpeg | jpeg2000 | htj2k`),
  riding the `DecodeOptions.Scale` contract those decoders gained in v0.33/
  v0.34. `ReadRegionScaled` (which previously did full-level read + spatial
  resample for every codec) now routes the common case through the strip
  machinery. Faster + anti-aliased downsampling on SVS-JP2K and DICOM
  JP2K/HTJ2K. `WithScale` / `WithStripIDCTScale` docs corrected (no longer
  "JPEG only").

## [0.34.0] — 2026-06-04

### Added — dicom: JPEG 2000 + HTJ2K transfer-syntax decode (v0.34)

- **DICOM WSM levels in JPEG 2000 (`.90` / `.91`) now decode.** Mapped the
  JP2K transfer syntaxes to `CompressionJP2K` in `compressionForSyntax`;
  `DecodedTile` dispatches to the OpenJPEG decoder. Frame extraction was
  already codec-agnostic (the mmap fragment-offset-walk returns the raw J2K
  codestream), so this was a one-line mapping on top of the decoder hardening
  from opentile-go#7/opentile-go#8/#10. Color is handled by OpenJPEG from the codestream (no
  `PhotometricInterpretation` plumbing) — verified within 1 LSB against the
  original JPEG via a lossless `gdcmconv --j2k` transcode fixture.
- **DICOM WSM levels in HTJ2K (`.201` / `.202` / `.203`) now decode** (subject
  to the `nohtj2k` build tag). Same one-line `compressionForSyntax` mapping to
  `CompressionHTJ2K` → openjph decoder. Required a parser fix: `suyashkumar/`
  `dicom` v1.1.0 (latest) doesn't know the HTJ2K syntaxes and **SIGSEGVs** (it
  derives a nil byte order), which blocked reading *any* HTJ2K DICOM. Since
  HTJ2K data sets use Explicit VR Little Endian — the same encoding as JPEG
  2000 `.91` — `internal/dicom` substitutes a `.91` proxy UID in the meta
  header for the cold-path parse and records the real syntax. `ParseInstance`
  also gained a `recover` guard so malformed DICOM returns an error instead of
  crashing. Color verified within 5 LSB vs the original JPEG (ojph_compress +
  pydicom lossless transcode fixture).

## [0.33.0] — 2026-06-04

### Added — dicom: `ListWSMSeries` series enumeration (opentile-go#13)

- **`dicom.ListWSMSeries(path) ([]SeriesInfo, error)`** enumerates the WSM
  series under a path **without opening a slide**, returning one `SeriesInfo`
  (`SeriesUID`, `LevelCount`, `InstanceCount`, `Manufacturer`, `Model`,
  `Magnification`) per distinct series, sorted by `SeriesUID`. A single `.dcm`
  path returns one anchored entry. Lets a caller (CLI) detect a multi-series
  directory (`len() > 1`) and refuse with an actionable error instead of
  trusting `OpenSeries`' silent dominant-pick (which is unchanged). The scan is
  metadata-only with a DICM-magic pre-filter and a bounded worker pool; it does
  not truncate (correctness over a partial fast answer). `DICOMDIR` fast-path
  deferred. Docs now recommend single-`.dcm` open as the precise, unambiguous
  entry point.

### Added — decoder/jpeg2000 + decoder/htj2k: codec-domain scaled decode (opentile-go#10, opentile-go#12, opentile-go#11)

- **`DecodeOptions.Scale ∈ {1,2,4,8}` now honored** by the JPEG 2000 and
  HTJ2K decoders via DWT resolution-level decode (1/2^log2(Scale)),
  matching the `jpeg` decoder's contract (output `ceil(srcDim/Scale)`,
  else `ErrUnsupportedScale`). Decoding to a lower wavelet resolution
  skips the high-frequency subbands — **faster** than a full decode,
  **anti-aliased** (the wavelet low-pass is a real reconstruction filter,
  not a box average), and **seam-free** (per-tile). JP2K uses OpenJPEG
  `cp_reduce`; HTJ2K uses openjph `restrict_input_resolution`. When a
  codestream has fewer decomposition levels than requested (the lib then
  *fails* rather than clamps), the decoder reduces to the max available
  and **box-finishes** the residual factor to land on exact dims (new
  `internal/boxhalve`). Measured ~5× (JP2K) / ~4× (HTJ2K) faster than
  full-decode-then-box at 2×. Composes with the opentile-go#7 chroma-subsampling
  fix. Unblocks wsitools' codec-agnostic `downsample` (try `Scale:N`,
  fall back to full-decode + spatial reduce). The umbrella opentile-go#11 remains
  open for the later `webp` / `jpegxl` items.

## [0.32.2] — 2026-06-03

### Changed — resample/lanczos: separable + weight-cached (perf, output-equivalent) (opentile-go#9)

- **Lanczos resampling is now separable.** `lanczosInto` was a naive
  non-separable 2-D convolution — `O(out·scale²)` with two `math.Sin` per
  source pixel in the hot loop, too slow to be a default downsample kernel.
  Rewritten as two 1-D passes (horizontal then vertical) over a float
  intermediate, with per-axis weight tables precomputed once and
  pre-normalized to sum 1 (mathematically identical to the old 2-D `wSum`
  normalization). All `sin()` calls now happen once per output position,
  never in the resample loops. **Output-equivalent to within 1 LSB per
  channel** (RGB/RGBA, integer and non-integer ratios, edge clamping,
  upsampling — see `TestLanczosSeparableEquivalence`). Public API,
  `Kernel` constants, and `WithResampleKernel`/`WithStripKernel`
  unchanged. Measured ~27× faster at 2× and ~33× at 4× downsample;
  unblocks `lanczos3` as a default `downsample` kernel downstream.

## [0.32.1] — 2026-06-02

Consumer-reported decoder fixes (wsitools + openscope), all memory-safety
or output-contract bugs in the JPEG 2000 / HTJ2K decode paths.

### Fixed — decoder/jpeg2000: heap OOB read on chroma-subsampled tiles (opentile-go#7, opentile-go#8)

- **Out-of-bounds read on 4:2:2 / 4:2:0 codestreams.** The RGB packing
  loop indexed all three component planes with a single luma index
  `i ∈ [0, w·h)`, but subsampled chroma planes hold fewer than `w·h`
  samples. For Aperio SVS JP2K (`Compression=33003`, 4:2:2) this read
  2× past the end of each chroma plane — intermittent SIGBUS and silent
  color corruption (nondeterministic under a concurrent decode pool).
  Now each component is indexed by its own geometry
  (`(y/dy)·w + (x/dx)`), nearest-neighbor upsampling subsampled planes
  (mirrors OpenJPEG's own `opj_decompress`). Added guards: require ≥3
  components, floor `dx/dy` at 1, clamp the per-plane index. The YCbCr→RGB
  color math is unchanged, so 4:4:4 / RGB output is bit-identical.
  Regression test decodes a real 4:2:2 tile and matches an independent
  `opj_decompress` reference (max per-channel diff 1/255 over the tile).

### Fixed — decoder/jpeg2000: honor `opts.Format` (RGBA output) (opentile-go#8)

- **`PixelFormatRGBA` now accepted** by the JPEG 2000 decoder. Previously
  `Decode` always returned `PixelFormatRGB` regardless of `opts.Format` —
  the lone codec ignoring it. It now allocates `NewImageFormat(w, h,
  opts.Format)` and writes opaque alpha (`0xFF`) when RGBA is requested.
  RGB path byte-identical. Brings `decoder/jpeg2000` to parity with the
  other codecs.

### Fixed — decoder/htj2k: subsampling-safe component read

- **Defensive bound against a latent OOB on subsampled HTJ2K.** The decode
  packing loop read `w` samples from each pulled component line, correct
  only for 4:4:4. A horizontally-subsampled line (`line->size < w`) would
  over-read. Not reachable today (wsi-tools emits 4:4:4) but possible for
  subsampled DICOM HTJ2K. Reads are now bounded by openjph's authoritative
  `line->size` (`sx = x·size/w`): identity when `size == w` (4:4:4
  unchanged), in-bounds horizontal upsample when `size < w`. Full
  subsampled-decode correctness (incl. 4:2:0 vertical) is validated with a
  real fixture in the planned DICOM JP2K/HTJ2K milestone.

## [0.32.0] — 2026-06-02

DICOM WSI reader (opentile-go's 11th format and first multi-file format)
plus an HTJ2K RGBA-output fix.

### Fixed — decoder/htj2k: RGBA output support

- **`PixelFormatRGBA` now accepted** by the HTJ2K decoder. Previously
  `Decode` with `opts.Format == PixelFormatRGBA` returned
  `ErrUnsupportedFormat`; it now decodes RGB via the C shim (`wsi_htj2k_decode`,
  which always emits packed RGB888) into a scratch buffer, then expands
  RGB→RGBA in Go with opaque alpha (`0xFF`). The `opts.Dst` path is
  also supported — a caller-provided `*decoder.Image` is validated
  (dimensions must match) and filled in place. The existing RGB path is
  byte-identical to before. Brings `decoder/htj2k` to parity with the
  other codec decoders (`jpeg`, `jpeg2000`, `webp`, `avif`, `jpegxl`)
  which all support RGBA.

### Added — DICOM WSI reader (the 11th format)

- **First multi-file format** opentile-go reads. `OpenFile` accepts a
  directory (scans all WSM `.dcm` instances) or any single `.dcm`
  (bounded sibling-scan within the same directory for the same
  `SeriesInstanceUID`). The standard `Open(io.ReaderAt, size)` entry
  point cannot reach DICOM.
- **TILED_FULL + TILED_SPARSE** both supported. FULL: raster frame-index
  (`ty*tilesAcross + tx`). SPARSE: per-frame `ColumnPosition /
  RowPosition` map built at Open from the Per-Frame Functional Groups
  Sequence. TILED_FULL is the common case (3DHISTECH + Grundium);
  TILED_SPARSE is Leica's organization.
- **JPEG Baseline levels** (libjpeg-turbo via the existing decoder pool)
  and **JPEG + uncompressed associated images** (label/overview/thumbnail
  keyed by `ImageType` LABEL/OVERVIEW/THUMBNAIL tokens). Mixed encoding
  within one series is handled (Leica GT450 label is uncompressed native
  RGB; JPEG for all other instances).
- **`internal/dicom`** wraps `github.com/suyashkumar/dicom` (pure Go —
  no new cgo) for cold-path attribute parsing (preamble + `DICM` magic,
  group-0002 meta header, nested undefined-length SQ traversal for
  functional-group sequences, encapsulated PixelData fragment header).
  The hot path uses an own **mmap fragment-offset-walk** (~16 bytes/frame
  overhead), building a frozen byte-offset table at Open — byte-identical
  to the library on all three scanner types.
- **Verified on Leica GT450 / 3DHISTECH / Grundium** (all three fixture
  scanners). Series hygiene: non-WSM instances and zero/missing
  `TotalPixelMatrix` entries (present in 3DHISTECH series) are filtered.
- **`opentile.FormatDICOM`** added. Full `Levels()` / `Metadata()` /
  `RawTile` / `DecodedTile` / `ReadRegion` / `ScaledStrips` available.
  `TIFFDirectoriesOf` returns `ok=false` (DICOM is not TIFF).
- **Deferred:** concatenations, multi-fragment-per-frame, JP2K / HTJ2K /
  JPEG-LS / RLE transfer syntaxes, multi-optical-path / Z-stack /
  multi-pyramid series, DICOMweb / PACS, raw DICOM-attribute API.

## [0.31.1] — 2026-06-02

Documentation + internal-structure release. **No code, public API, or
behavior change** — the exported surface is identical to 0.31.0
(`make test` green under `-race`; `RawTile` / `DecodedTile` /
`ReadRegion` / `ScaledStrips` / TIFF-tag APIs all byte-stable).

### Changed — documentation / positioning

- Repositioned the project framing in `README.md`, `CLAUDE.md`, and
  `NOTICE`: opentile-go is no longer described as a "direct port of
  opentile" but as having **begun as a Go port of opentile and grown
  into a superset that incorporates openslide-like decoded-region
  reading** (`ReadRegion` / scaled-strip DZI, associated images,
  memory-budget control, raw vendor TIFF-tag access) across 10 WSI
  formats. The Sectra AB Apache-2.0 attribution in `NOTICE` is retained
  (a license obligation); algorithmic provenance comments are unchanged.
- Corrected the stale "one cgo dependency" description. cgo now spans
  **libjpeg-turbo + OpenJPEG (required under any cgo build)** plus
  **optional libjxl / libwebp / libavif / openjph** (each
  `no<codec>`-disableable; CI builds `nohtj2k`) and **libopenslide**
  (benchmark-only, `openslidebench` tag). Raw-tile reads remain pure Go;
  `nocgo` / `CGO_ENABLED=0` builds return `ErrCGORequired` for decode
  paths only.
- Dropped the v1.0 / API-freeze ceremony from `CLAUDE.md` (the "public
  API frozen / requires a major-version bump" invariant, the v0.3
  "frozen" milestone phrasing, the "v1.0 cut pending" note). Replaced
  with a lighter practical-compat note: don't gratuitously break the
  exported surface because `wsitools` + `openscope` import it directly —
  no version ceremony, refactor freely.

### Changed — internal structure (no API impact)

- Reorganized the flat root `package opentile`. Renamed the mislabeled
  `slide_*` files so the `slide_` prefix means *core Slide* only —
  `slide_region.go` → `region.go`, `slide_region_scaled.go` →
  `region_scaled.go`, `slide_decoded_tile.go` → `decoded_tile.go`,
  `slide_scaled_strips.go` → `strips.go`, plus `opentile.go` →
  `open.go`, `format_types.go` → `format.go`, `tiff_tags.go` →
  `tifftags.go` (and matching `_test.go` files). Split the 523-line
  `strip_iterator.go` into `strip_iterator.go` (the `StripIterator` type
  + `Next`/`Strips`/`Close`), `strip_workers.go` (decode-worker pool),
  and `strip_geometry.go` (resample + sizing/level-selection helpers).
  All `git mv` + verbatim relocation — no exported symbol renamed or
  moved, no logic changed. 39 packages green under `-race`.

## [0.31.0] — 2026-06-01

Raw TIFF tag exposure (the headline, public API), plus a standing
cross-format benchmark suite and the restored byte-parity oracle.

### Added — raw TIFF tags (public)

Consumers can read raw TIFF tags — including vendor/private tags not
surfaced as typed `Metadata` fields — anchored to the semantic level or
associated image they already hold:

- `TIFFTag{Number, Name, Type, Count, Raw []byte}` with typed getters
  `ASCII()` / `Uints()` / `Rationals()`; `TIFFType` constants;
  `Rational`. `TIFFTags` with `Tag(number)` / `ByName`.
- Entity-anchored access, keyed by the same `(image, level)` coordinates
  as `ImageRawTile`: `Slide.LevelTIFFTags(level)`,
  `Slide.ImageLevelTIFFTags(image, level)`,
  `Slide.AssociatedTIFFTags(a)`.
- `TIFFDirectoriesOf(s) ([]TIFFDirectory, bool)` — completeness view over
  every IFD with structured identity (`DirLevel` / `DirAssociated` /
  `DirOther`), reaching orphan IFDs (NDPI Map page, OME SubIFDs, SCN
  region/XML IFDs).

Implemented for all 8 TIFF-based formats (SVS, NDPI, Philips, OME-TIFF
multi-image, BIF, generic-TIFF, Leica-SCN, COG-WSI). Lazy (decoded on
call, nothing at `Open`) via a type-assertion provider through the
`UnwrapReader` chain; COG-WSI inherits it for free via its delegation to
the inner generic-TIFF reader. Pixel-pointer tags
(`StripOffsets`/`StripByteCounts`/`TileOffsets`/`TileByteCounts`) are
excluded; the tag-name dictionary is best-effort (`Number` is always
authoritative). Non-TIFF formats (IFE, SZI) return `ok=false`.
`internal/tiff.Page` gains a generic `RawTags()` enumerator.

### Added — benchmark suite (internal/tooling)

Standing cross-format benchmark suite (`bench/`): `go test ./bench/
-bench BenchmarkRead` over all 10 formats × Tile/DecodedTile/ReadRegion ×
single/parallel (Mpix/s + allocs/op); `make bench-all` per-format
throughput gate; `make bench-compare` competitive report vs **openslide**
(in-process via a build-tagged in-house cgo shim, `//go:build
openslidebench`) and **python opentile** (subprocess). The shipping
library keeps its single cgo dependency. Measured: opentile-go ReadRegion
3–12× openslide; RawTile fetch 5–17× python opentile.

### Fixed — byte-parity oracle

`tests/oracle` (`-tags parity`) builds again after Level/Image struct API
drift (method-style → field access; `Level.Tile` → `Slide.RawTile`/
`ImageRawTile`). Full parity suite green on Python ≤3.12 (3.14 breaks
ome-types/xsdata OME-XML parsing); opentile-go verified byte-identical to
tifffile (raw TIFF) and python opentile across formats. The `-tags
bfparity` Leica/Bio-Formats oracle remains separate (uses the removed
`Image.SizeC`).

### Public API

- **Additions:** `TIFFTag`, `TIFFType` (+constants), `Rational`,
  `TIFFTags`, `TIFFDirectory`, `DirectoryKind`, `TIFFDirectoriesOf`,
  `Slide.LevelTIFFTags`, `Slide.ImageLevelTIFFTags`,
  `Slide.AssociatedTIFFTags`. All additive.
- **No breaking changes.** RawTile / DecodedTile / ReadRegion /
  ScaledStrips unchanged.

### Tests

- `TestTIFFTagsAllFormats` — cross-format sufficiency gate over all 8
  TIFF formats; `TestTIFFTagsNonTIFFExcluded`; `TestTIFFTagFidelity`.
  Per-format provider tests. `make test` green under `-race`.

### Design / Plans

- `docs/superpowers/specs/2026-05-31-tiff-tag-exposure-design.md`
- `docs/superpowers/plans/2026-05-31-tiff-tag-exposure.md` (+ `-all-readers.md`)
- `docs/superpowers/specs/2026-05-30-comprehensive-benchmark-suite-design.md`

## [0.30.0] — 2026-05-30

Read-path memory-budget milestone. Bounds NDPI `ScaledStrips` (the DZI
conversion path) peak memory to ~2 GB regardless of slide width,
closing a `wsitools convert --to dzi` out-of-memory that drove a 16 GB
Mac into a system memory panic on wide Hamamatsu NDPI slides. The OOM
predates and is independent of v0.29 (verified: v0.26 and v0.29 had
statistically identical peaks).

### Corrected root cause (heap-profiled, not geometry)

An in-tree `inuse_space` profile (`cmd/bench/ndpi-strips`) falsified the
original geometry-based hypothesis. The dominant consumer is **C1, the
per-iterator `StripIterator` decoded-tile cache** (~2 GB on CMU-1,
~6 GB on OS-2) — its capacity was a tile *count* that grew with slide
width. The NDPI `pixelCache` (C2), originally suspected as the OS-2
dominator, is empirically the *smallest* term (~0.1–0.7 GB); the earlier
"OS-2 = C2" reading was an artifact of measuring total wsitools RSS,
which also includes wsitools' own DZI level-builder cascade (a separate
width-proportional consumer outside this library).

### Measured peak HeapInuse (worst case, `GOMEMLIMIT=2GiB`)

| Fixture           | before    | after     |
|---|---|---|
| CMU-1 @ dziTile 256  | 2633 MiB | **1948 MiB** |
| OS-2  @ dziTile 256  | 6643 MiB | **2037 MiB** |
| OS-2  @ dziTile 1024 | 7852 MiB | **2751 MiB** |

OS-2 (2.5× wider than CMU-1) now peaks at ~the same level — peak is
slide-width-independent at the default tile size. ScaledStrips
throughput is unchanged-to-improved (OS-2 @256: 157 → 241 Mpix/s).
`bench-ndpi` (ReadRegion path) unchanged at ~293 Mpix/s.

### Added

- **`WithMemoryBudget(bytes int64) Option`** (public) — per-Slide
  read-path live-memory budget; governs the C1 decoded-tile cache.
  Default 1 GiB.
- **`OPENTILE_READ_MEMORY_BUDGET`** env var (bytes) — same knob without
  recompiling. Precedence: option > env > default.
- `cmd/bench/ndpi-strips` peak-memory gate (asserts `HeapInuse`) +
  `make bench-ndpi-mem` target
  (runs the no-backpressure worst case under `GOMEMLIMIT=2GiB`,
  CMU-1 + OS-2 at dziTile 256/1024). The regression guard for this
  class of issue.

### Changed

- **C1** — `StripIterator` tile-cache capacity is now byte-derived
  (`budget / bytesPerTile`, floored at `max(workers, 8)`, capped at the
  original count formula) instead of an unbounded width-proportional
  count. Accounts for `idctScale`.
- **C3** — NDPI `framesByKey` (previously an **unbounded** assembled-
  JPEG-frame map) is now a 128 MiB byte-bounded LRU (`frameByteLRU`).
  On the single-pass DZI traversal it provided ~zero benefit while
  retaining most of the compressed level.
- Default budget now **honors `GOMEMLIMIT`**: when set and no explicit
  budget was given, the default shrinks to ≤ half the limit (floor
  128 MiB) so live set + GC headroom fit under the runtime ceiling. The
  library never *sets* `GOMEMLIMIT`.
- `tileCache.evictLocked` no longer evicts **in-flight** entries
  (`ready != nil`) — only produced, unpinned ones. The smaller cache
  exposed a latent deadlock: an evicted in-flight entry orphaned a
  concurrent `waitGet` waiter on a `ready` channel that never closed
  (reliably deadlocked `TestScaledStripsCrossFormat/SVS`).
- `StripIterator.tileReqs` is never closed; workers shut down via the
  cancel context. Removes a send-on-closed-channel race on shutdown.

### Public API

- **One addition:** `WithMemoryBudget` (additive, non-breaking).
- **No breaking changes.** `RawTile`, `DecodedTile`, `ReadRegion`, and
  `ScaledStrips` outputs are byte-identical to v0.29.

### Tests

- `formats/ndpi/frame_cache_test.go` (NEW): 4 byte-LRU tests.
- `options_budget_test.go` (NEW): 6 budget-resolution tests incl.
  `GOMEMLIMIT` shrink + explicit-verbatim.
- `strip_iterator_budget_test.go` (NEW): 4 capacity-helper tests.
- `ScaledStrips` suite green under `-race -count=3` (the deadlock
  reproducer); full `opentile` + `ndpi` packages green under `-race`.

### Deferred forward

- **C2** (`pixelCache`) byte-budgeting — already count-bounded and the
  smallest term; threading the per-Slide budget through the
  format-dispatch bridge wasn't worth it for v0.30 (design doc §1.4).
- **C4** — the irreducible full-width output strip buffer scales with
  width × DZI-tile-size. At dziTile 1024 on very wide slides it is the
  residual term (Hamamatsu-1, 188160 wide, peaks ~3.5 GB @1024 — still
  far below the OOM threshold and completes cleanly). The reported OOM
  used the default 256 tiles, now ~2 GB.
- `StripIterator.Next` does not `acquire`-pin tiles around `waitGet`, so
  a produced tile evicted in the `reserve→false`→`waitGet` window can
  surface a spurious "tile missing" error (pre-existing; not observed in
  any `-race` run). Fix: pin via `acquire`/`release` or re-reserve.
- Workers now strictly require `Close()` to exit (was: exited on the old
  channel close). `Close()` is contractually mandatory.
- wsitools' DZI level-builder cascade is co-dominant on wide slides and
  outside this library fix — tracked in wsitools (design doc §2).

### Design / Plan

- Design: `docs/superpowers/specs/2026-05-30-opentile-go-v30-ndpi-memory-budget-design.md`
- Plan: `docs/superpowers/plans/2026-05-30-opentile-go-v30-ndpi-memory-budget.md`

## [0.29.0] — 2026-05-29

ReadRegion allocation-elimination perf milestone — Layers 1 + 2 of
the v0.29 spec's three-layer design. Layer 3 (NDPI pixelCache
scratchPool) was implemented and then reverted within v0.29:
surfaced a real race when buffers shared via the scratch pool got
evicted while a cache-hit reader still held the pointer. Deferred
to a future milestone pending refcounting or a different cache
topology.

### Measured throughput (Apple Silicon, 13 cores)

| Bench               | v0.28          | v0.29          | Delta |
|---|---|---|---|
| bench-ndpi (single) | 251 Mpix/s     | ~300 Mpix/s    | +19% |
| bench-ndpi-mt       | 539 Mpix/s     | 593 Mpix/s     | +10% |
| bench-svs (single)  | 596 Mpix/s     | ~577 Mpix/s    | noise |
| bench-svs-mt        | 2121 Mpix/s    | 2117 Mpix/s    | noise |

bench-svs is unchanged because it calls `Slide.DecodedTile` directly
(bypassing `ReadRegion`); Layers 1 and 2 only optimize the
`ReadRegion` path.

### Allocation reduction (bench-ndpi-mt, alloc_space)

| Source                                 | v0.28    | v0.29    |
|---|---|---|
| Per-tile output (Layer 2)              | 22 GB    | ~0       |
| pixelCache frame (Layer 3 — abandoned) | 11.4 GB  | 11.4 GB  |
| Total `decoder.NewImageFormat`         | 38.7 GB  | ~17 GB   |

57% allocation reduction; the remaining 11 GB is in the NDPI
pixelCache and remains for a future milestone.

### Added (internal only)

- `borrowTileScratch(w, h int, format decoder.PixelFormat) *decoder.Image`
  — module-level `sync.Pool` accessor; lazy per-(W, H, Format).
- `returnTileScratch(img *decoder.Image)` — paired return; nil-safe.

### Changed

- **Layer 1** — `Slide.imageReadRegionImpl`: clip-to-bounds
  computation moved ahead of `fillWhite`; fillWhite gated on
  `!fullyInBounds || edgeTileX || edgeTileY`. Saves ~5% on multi-
  thread and ~16% on single-thread NDPI ReadRegion calls.
- **Layer 2** — `Slide.imageReadRegionImpl` borrows a scratch tile-
  Image once per call and uses `ImageDecodedTileInto` across the
  tile loop. `Slide.ImageDecodedTileInto` fast-path dispatch passes
  `Dst: dst` into the decoded-tile call; skips `copyImageInto` when
  the fast path wrote directly into `dst`.
  `formats/ndpi.strippedImage.DecodedTile` honors `opts.Dst` when
  caller-provided dimensions+format match.
- `Makefile`: `MIN_NDPI_MPIXS` tightened from 220 to 270 Mpix/s
  (~90% of measured v0.29 single-thread baseline).

### Public API

- **No additions.** No new exported types, functions, or methods.
- **No breaking changes.** RawTile, DecodedTile, ReadRegion,
  ScaledStrips, and every format reader behave bit-identically.

### Tests

- `decoded_tile_scratch_test.go` (NEW): 5 pool unit tests under
  `-race -count=3`.
- `slide_region_layer1_test.go` (NEW, package `opentile`): 2 Layer 1
  tests with synthetic `knownPixelReader`.
- `formats/ndpi/stripped_decodedtile_test.go` (extended): 2 NDPI
  prereq tests.

### Layer 3 abandonment

Layer 3 — NDPI `pixelFrameCache` scratchPool — was implemented and
then reverted within v0.29. The race: when a cached frame's
`*decoder.Image` is recycled to the pool on eviction, a goroutine
still holding the pointer (from a previous cache hit) can read the
buffer concurrently with a new decoder writing into it. Caught by
an aggressive new concurrent test; not by existing parity tests
(small race window, low contention). Path forward (deferred):
refcount each cached entry with explicit `release()` callback, or
adopt an immutable-frames + per-blit-owned-scratch topology. Layer
3's allocation target (~11 GB of pixelCache frames) remains
available for a future milestone.

### Out of scope (deferred forward)

- **Layer 3** (NDPI pixelCache scratch pool) — abandoned with race
  detected; needs refcount design or alternative.
- **`Slide.DecodedTile` allocation reduction** — direct callers
  receive user-owned `*decoder.Image`; would require API changes.
- **`ScaledStrips` allocation profile** — has its own internal tile
  cache + worker pool; not profiled in v0.29.

### Pre-existing issues out of scope

- `tests/oracle/` build break (v0.24 Level API drift). Same as
  v0.27 / v0.28; not v0.29-introduced.

## [0.28.0] — 2026-05-29

Cross-format decoder-handle pool. Eliminates per-tile
`decoder.Factory.New() / dec.Close()` churn across every format
routing through `Slide.ImageDecodedTile`. Introduces a fixed-size
pool of long-lived `decoder.Decoder` instances per `(Slide, codec)`,
sized `min(NumCPU, 8)`. NDPI's v0.27 per-`strippedImage` handle
migrates to the same shared primitive, gaining multi-core parallelism
on `Slide.DecodedTile` calls.

### Measured throughput (Apple Silicon, 13 cores)

| Bench               | Mode           | Throughput     | Notes |
|---|---|---|---|
| bench-ndpi          | single-thread  | 251.0 Mpix/s   | v0.27 was 243; ~3% diff is run-to-run noise |
| bench-ndpi-mt       | multi-thread   | 539.5 Mpix/s   | ~2.15× single-thread |
| bench-svs           | single-thread  | 595.8 Mpix/s   | new bench in v0.28 |
| bench-svs-mt        | multi-thread   | 2121 Mpix/s    | ~3.56× single-thread |

NDPI single-thread is unchanged (v0.27 already used a long-lived
handle). NDPI multi-thread shows 2.15× because the bench uses
`ReadRegion`, where Go-side `fillWhite` allocation dominates wall
time. SVS multi-thread shows 3.56× — a cleaner test of the pool's
deliverable because the SVS bench calls `DecodedTile` directly and
SVS routes through the v0.26 slow path (no v0.27 fast-path
optimization), so every call exercises the new pool.

CPU profile shape: pre-v0.28 the slow path showed `tjDestroy`
(240 µs/call) + `tjInit` (~50 µs/call) as significant hot spots.
Post-v0.28 both are gone from per-tile cost; `tjDecompress2`
remains the dominant cgo function.

### Added (internal only)

- `internal/decoderhandle.Pool` — fixed-size pool of long-lived
  decoder.Decoder instances. Lazy member creation; mutex-guarded
  outstanding counter; channel-based borrow/return. Replaces
  v0.27's `formats/ndpi.decoderHandle`. 8 unit tests covering
  sequential reuse, concurrent fanout, lazy creation, Close races,
  double-close, factory-returns-nil.
- `(*Slide).decoderFor(tag uint16)` (unexported) — Slide-level pool
  cache accessor under `Slide.handlesMu`.
- `(*Slide).HandleCountForTest()` (test-only via export_test.go) —
  exposes pool-cache map length for integration tests.
- `cmd/bench/svs/` — single-thread + multi-thread SVS tile-decode
  benchmark plus README.

### Changed

- `(*Slide).ImageDecodedTile` and `(*Slide).ImageDecodedTileInto`
  slow paths replaced `fac.New() / dec.Close()` with
  `pool.Borrow() / pool.Return()`. v0.27 NDPI fast-path dispatch
  unchanged in shape (also migrated to the shared pool type).
- `(*Slide).Close` drains every cached decoder pool before
  delegating to `s.r.Close`. First-error semantics; idempotent.
- `formats/ndpi/strippedImage.decHandle` retypes from
  `*decoderHandle` to `*decoderhandle.Pool`. NDPI fast-path code
  switches from direct `dec.Decode` to `pool.Borrow() /
  pool.Return()`. NDPI single-thread bench unchanged; NDPI
  multi-thread now lifts the v0.27 single-mutex cap.
- `formats/ndpi/decoder_handle.go` and `decoder_handle_test.go`
  **deleted** — superseded by the shared package.
- `cmd/bench/ndpi/main.go` gained `-goroutines N` flag.
- `Makefile`: `MIN_NDPI_MPIXS` tightened from 130 to 220 Mpix/s
  (catches the regression class the prior loose gate hid). New
  `MIN_SVS_MPIXS=566` (95% of measured 596 baseline). New targets:
  `bench-ndpi-mt`, `bench-svs`, `bench-svs-mt`.

### Public API

- **No additions.** No new exported types, functions, or methods.
- **No breaking changes.** RawTile, ScaledStrips, ReadRegion,
  DecodedTile, and every format reader behave identically.

### Tests

- `internal/decoderhandle/handle_test.go` — 8 pool unit tests under
  `-race -count=3`.
- `slide_handle_test.go` (`opentile_test` package) — Slide-level
  integration: handle reuse, Close releases handles, 32-goroutine
  fanout safety.
- `export_test.go` — test-only `HandleCountForTest` accessor for
  pool-cache map shape.

### Out of scope (deferred forward)

- **NDPI handle instance consolidation** (sharing one Slide-level
  pool across all NDPI levels) — would require `formats/ndpi`
  knowing about `Slide`. Deferred indefinitely.
- **sync.Pool migration** — fixed-channel pool gives deterministic
  teardown; revisit if memory pressure surfaces.
- **NDPI oneframe fast path** — confirmed during v0.28 brainstorm
  that oneframe fires only on tiny levels (<1 MB RGB; only CMU-1
  L3 at 4 tiles total). Not worth a perf milestone.
- **`tests/oracle/`** build break (v0.24 Level API drift) — still
  pre-existing, still out of scope.

## [0.27.0] — 2026-05-28

NDPI striped fast pixel path (decode-once-per-strip + blit). Closes
the ~5× per-thread perf gap between opentile-go and openslide on
NDPI tile decode by adding a decoded-pixel-frame LRU cache plus a
reusable decoder handle inside `formats/ndpi/strippedImage`, dispatched
from `Slide.ImageDecodedTile` via an unexported `decodedTiler`
interface.

### Measured throughput (Apple Silicon, CMU-1.ndpi L0, 29,800 tiles, single-thread)

| Build           | Wall    | Throughput   | vs openslide |
|-----------------|---------|--------------|--------------|
| openslide 4.0.0 | 8.38 s  | 233.0 Mpix/s | 1.00×        |
| v0.26           | 44.25 s | 44.1 Mpix/s  | 5.28× slower |
| **v0.27**       | **8.03 s** | **243.1 Mpix/s** | **0.96× (faster)** |

CPU profile: v0.26 spent 78.5% in `tjTransform` (lossless JPEG crop)
+ 16.9% in `tjDestroy` (per-tile decoder-handle churn) + 3.3% in
actual decode. v0.27 eliminates both: each strip is decoded once via
a long-lived decoder handle, and per-tile requests blit a region out
of the cached pixels. The new path's hot spots are pixel `memmove`
(20.4%) and Go-side blit (2.8%).

### Added (internal only)

- `internal/fastpath.ErrUnsupported` — dispatch sentinel signaling
  slow-path fallback. Tiny shared package; not exposed publicly.
- `formats/ndpi.pixelFrameCache` — bounded LRU of decoded RGB frames,
  capacity = `max(runtime.NumCPU(), 16)`. Promise pattern: concurrent
  goroutines for the same key share one decode.
- `formats/ndpi.decoderHandle` — single long-lived `decoder.Decoder`
  per `strippedImage`, serialized by mutex.
- `(*strippedImage).DecodedTile` — fast pixel path with edge-tile
  fallback to the existing `CropWithBackgroundLuminanceOpts` path.
- `(*tiler).ImageDecodedTile` — NDPI reader dispatch; returns
  `fastpath.ErrUnsupported` for non-striped levels (oneframe,
  associated images).
- `cmd/bench/ndpi/` — committed bench programs (Go subject + C
  openslide reference) for regression tracking. `make bench-ndpi`
  enforces ≥130 Mpix/s on CMU-1.ndpi.

### Changed

- `(*Slide).ImageDecodedTile` and `(*Slide).ImageDecodedTileInto`
  now type-assert on `decodedTiler` and dispatch to the fast path
  when supported. Non-NDPI formats, non-striped NDPI levels, and
  `WithScale != 1` calls keep the v0.26 behavior exactly.
- `(*fileCloser).ImageDecodedTile` and `(*mmapCloser).ImageDecodedTile`
  — delegation methods so the type assertion succeeds on the
  reader-wrapper types `Slide.r` points at.
- `formats/ndpi.tiler.Close` — releases each `strippedImage`'s
  long-lived decoder handle. Was a no-op `return nil` in v0.26.

### Public API

- **No additions.** No new exported types, functions, or methods on
  any v0.3+ public surface.
- **No breaking changes.** RawTile (compressed bytes API) is bit-for-
  bit unchanged; `ScaledStrips`, `ReadRegion`, and all format readers
  inherit the speedup transparently.

### Tests

- `formats/ndpi/stripped_pixel_parity_smoke_test.go` — foundational
  v0.27 design-gate test.
- `formats/ndpi/stripped_decodedtile_test.go` — end-to-end fast-path
  pixel parity (`TestNDPIFastPathPixelParity`) + 32-way concurrency
  stress (`TestNDPIFastPathConcurrent`).
- `formats/ndpi/pixel_cache_test.go` — cache hit/miss/eviction/
  promise/error/thrash unit coverage.
- `formats/ndpi/decoder_handle_test.go` — handle lifecycle +
  concurrent decode + double-close.
- `tests/ndpi_decodedtile_parity_test.go` — cross-fixture DecodedTile
  parity over CMU-1.ndpi, OS-2.ndpi, Hamamatsu-1.ndpi (all levels,
  including the oneframe-path fixture which exercises the slow-path
  fallback).

### Out of scope (deferred forward)

- **NDPI oneframe path** (`internal/oneframe`) — same algorithmic
  opportunity, structurally similar. Hamamatsu-1.ndpi still uses the
  v0.26 slow path through the dispatch fallback. Likely v0.28 if
  benched real-world workloads justify continuing.
- **Tactical decoder-handle pooling for the RawTile path** —
  ~7s of `tjTransform`/`tjDestroy` churn remains on RawTile-driven
  workloads (wsitools splice template path). v0.27 didn't touch
  RawTile; mostly invisible to current consumers.
- **`ScaledStrips` decoder-handle pool** — current implementation
  uses one mutex-serialized handle per `strippedImage`; under heavy
  NumCPU fanout this could become a bottleneck. Estimated ~210 ms of
  queue time per worker on the CMU-1 bench.
- **JPEG-frame cache bounding** — unchanged from v0.26. Pre-existing
  unbounded growth (~200 MB on CMU-1 L0); CLAUDE.md `stripped.go`:67-73
  documents as acceptable.
- **`WithScale != 1` integration with the pixel cache** — currently
  falls through to the slow path for that single call. Not blocking;
  flagged for v1.0 API review.

### Pre-existing issues out of scope

- `tests/oracle/` (Python opentile parity oracle) has stale code
  referring to v0.24-removed Level methods. Was already broken on
  `main` before v0.27; not a regression. The snapshot-based
  `tests/parity/` suite continues to pass over the full 40-fixture
  set.

## [0.26.0] — 2026-05-26

Adds high-throughput strip iterator to `*Slide`. The libvips-speed
primitive that dzsave / tile-server / region-extract tools consume.

### Added

- `(*Slide).ScaledStrips(l0Rect, outSize, stripHeight, opts ...StripOption) *StripIterator` —
  iterate a slide's L0 rectangle scaled to outSize, in horizontal
  strips. Internally manages parallel decode workers + per-iterator
  tile cache + lookahead pre-fetch.
- `*StripIterator` with `Next()`, `Close()`, `Strips()` methods.
- `StripOption` functional-options type:
  - `WithStripWorkers(n int)` — parallel decode workers (default NumCPU).
  - `WithStripLookahead(strips int)` — pre-fetch depth (default 2).
  - `WithStripIDCTScale(scale int)` — JPEG IDCT override (default auto).
  - `WithStripKernel(k resample.Kernel)` — resample kernel (default Lanczos).
  - `WithStripContext(ctx context.Context)` — external cancellation.
- Auto-select source pyramid level via `BestLevelForDownsample` +
  auto IDCT scale (1/2/4/8) for JPEG sources, minimizing wasted
  decode work.

### Unchanged

- All v0.25 APIs (ReadRegion, ReadRegionScaled, BestLevelForDownsample,
  DecodedTile, RawTile, splice-prefix family).
- Format readers (purely additive; no internal changes).

### Out of scope (deferred)

- Public `*Cache` type for cross-iterator sharing (per-iterator
  cache only in v0.26). v0.27+ if a tile-server consumer needs it.
- Multi-image variant `ImageScaledStrips(image, ...)`. Future
  release.
- Go 1.23 range-over-function adapter. Trivial to add later.
- Benchmarks vs libvips dzsave. Follow-up after the first
  working implementation.

## [0.25.0] — 2026-05-25

Adds arbitrary-rectangle region reads to `*Slide`. The
openslide-equivalent decoded-pixel surface most pathology consumers
expect. Purely additive over v0.24 — no breaking changes.

### Added

- `(*Slide).ReadRegion(level, x, y, w, h int, opts ...DecodeOption) (*decoder.Image, error)` —
  decoded pixels for an arbitrary rectangle at the given level. ALL
  FOUR coords/dims at the level's own resolution. Out-of-bounds areas
  filled with white (0xFF, 0xFF, 0xFF).
- `(*Slide).ReadRegionInto(level, x, y int, dst *decoder.Image, opts ...DecodeOption) error` —
  fill caller-provided Image.
- `(*Slide).ImageReadRegion`, `(*Slide).ImageReadRegionInto` —
  multi-image variants for OME-TIFF.
- `(*Slide).ReadRegionScaled(l0x, l0y, l0w, l0h, outW, outH int, opts ...DecodeOption) (*decoder.Image, error)` —
  read an L0 rectangle and resample to target output dimensions.
  Picks the best source pyramid level automatically.
- `(*Slide).ReadRegionScaledInto`, `(*Slide).ImageReadRegionScaled`,
  `(*Slide).ImageReadRegionScaledInto` — variants.
- `(*Slide).BestLevelForDownsample(downsample float64) int` —
  level selection helper matching openslide.best_level_for_downsample
  semantics.
- `(*Slide).ImageBestLevelForDownsample` — multi-image variant.
- `WithResampleKernel(k resample.Kernel) DecodeOption` — kernel
  selection for ReadRegionScaled (default Lanczos). No-op on
  ReadRegion.
- `ErrRegionEmpty` sentinel — returned when the requested rectangle
  has no in-bounds pixels.
- `Level.Downsample float64` field — populated at Open time as L0
  Size.W / level Size.W. Used by BestLevelForDownsample and
  ReadRegionScaled.

### Coordinate convention

opentile-go diverges from openslide.read_region's mixed-coord
convention (L0 origin + level-resolution size). Instead:

- `ReadRegion` uses **uniform level coords**: all four args at the
  requested level's resolution.
- `ReadRegionScaled` uses **uniform L0 coords + arbitrary output
  resolution**: the actual openslide use case in cleaner shape.

Translating from openslide-python:

```python
# Old: slide.read_region((l0_x, l0_y), level, (w, h))
# New (opentile-go):
slide.ReadRegion(level, l0_x // int(level.Downsample), l0_y // int(level.Downsample), w, h)
```

The division is intentional — explicit at the call site rather than
buried in mixed-convention parameters.

### Unchanged

- All v0.24 APIs (RawTile, DecodedTile, splice-prefix family).
- Format readers (no changes — region reads compose over DecodedTile).
- File output bytes from format readers — region reads are decode-only.

## [0.24.0] — 2026-05-25

**BREAKING:** Level and Image are now value-type structs. Tile reads
moved to *Slide. New DecodedTile methods dispatch through the decoder/
package.

### Removed (BREAKING)

- Level interface — replaced by value-type struct.
  - `Level.Tile(tx, ty int) ([]byte, error)` — use `*Slide.RawTile`.
  - `Level.TileInto(tx, ty int, dst []byte) (int, error)` — use `*Slide.RawTileInto`.
  - `Level.TileAt(coord TileCoord) ([]byte, error)` — use `*Slide.RawTile`.
  - `Level.Size() Size` — use field `level.Size`.
  - `Level.TileSize() Size` — use field `level.TileSize`.
  - `Level.Grid() Size` — use field `level.Grid`.
  - `Level.Compression() Compression` — use field `level.Compression`.
  - `Level.Index() int` — use field `level.Index`.
  - `Level.PyramidIndex() int` — use field `level.PyramidIndex`.
  - `Level.MPP() SizeMm` — use field `level.MPP`.
  - `Level.FocalPlane() float64` — use field `level.FocalPlane`.
  - `Level.TileOverlap() image.Point` — use field `level.TileOverlap`.
  - `Level.TileMaxSize() int` — use `*Slide.TileMaxSize`.
  - `Level.TilePrefix() []byte` — use `*Slide.TilePrefix`.
  - `Level.TileBodyMaxSize() int` — use `*Slide.TileBodyMaxSize`.
  - `Level.TileBodyInto(tx, ty int, dst []byte) (int, error)` — use `*Slide.TileBodyInto`.
  - `Level.TileReader(tx, ty int) (io.ReadCloser, error)` — use `*Slide.TileReader`.
  - `Level.Tiles(ctx context.Context) iter.Seq2[TilePos, TileResult]` — use `*Slide.RangeTiles`.
- Image interface — replaced by value-type struct.
  - `Image.Name() string` — use field `image.Name`.
  - `Image.Index() int` — use field `image.Index`.
  - `Image.Levels() []Level` — use field `image.Levels`.

### Added

- Value-type `opentile.Level` struct with inspection fields (Index,
  PyramidIndex, Size, TileSize, Grid, Compression, MPP, FocalPlane,
  TileOverlap).
- Value-type `opentile.Image` struct (Name, Index, Levels).
- `(*Slide).RawTile(level, tx, ty int) ([]byte, error)` — raw tile
  bytes at the given level.
- `(*Slide).RawTileInto(level, tx, ty int, dst []byte) (int, error)` —
  fill caller-provided buffer with raw tile bytes.
- `(*Slide).ImageRawTile(image, level, tx, ty int) ([]byte, error)` —
  multi-image variant.
- `(*Slide).ImageRawTileInto(image, level, tx, ty int, dst []byte) (int, error)` —
  multi-image fill variant.
- `(*Slide).DecodedTile(level, tx, ty int, opts ...DecodeOption) (*decoder.Image, error)` —
  raw tile → decoded RGB (or RGBA) pixels via the v0.22 decoder
  registry. Requires a blank-import of one of the decoder subpackages
  (e.g., `decoder/jpeg`) or `decoder/all`.
- `(*Slide).DecodedTileInto(level, tx, ty int, dst *decoder.Image, opts ...DecodeOption) error` —
  decode into caller-provided destination Image.
- `(*Slide).ImageDecodedTile` and `(*Slide).ImageDecodedTileInto` —
  multi-image variants.
- `opentile.DecodeOption` functional-options type with `WithFormat` and
  `WithScale` helpers.
- `opentile.ErrCodecNotRegistered` sentinel error returned when
  DecodedTile is called and no decoder is registered for the level's
  Compression. Error message includes the rebuild diagnostic.

### Migration guide

| Before (v0.23)                              | After (v0.24)                            |
|---------------------------------------------|------------------------------------------|
| `slide.Levels()[i].Tile(tx, ty)`            | `slide.RawTile(i, tx, ty)`               |
| `slide.Levels()[i].TileInto(tx, ty, dst)`   | `slide.RawTileInto(i, tx, ty, dst)`      |
| `slide.Levels()[i].Size()`                  | `slide.Levels()[i].Size`                 |
| `slide.Levels()[i].Compression()`           | `slide.Levels()[i].Compression`          |
| (and similar for TileSize, Grid, MPP, etc.) | field access                             |
| (no v0.23 equivalent)                       | `slide.DecodedTile(i, tx, ty)` — new     |

To enable DecodedTile, blank-import a decoder subpackage:

```go
import _ "github.com/wsilabs/opentile-go/decoder/all"  // or specific codecs
```

### Unchanged

- `*Slide` construction (OpenFile, Open).
- Format detection and dispatch (no format-package public surface
  change beyond the Reader interface in `internal/format`).
- Raw tile bytes — byte-identical to v0.23 output (verified by parity
  tests).
- pre-v0.24 binaries continue to function; only source-level
  migration is required.

### Why this change

Per the strategic-direction sketch (wsitools/docs/strategic-direction.md
§1), Level-as-value-type lets *Slide grow new methods (DecodedTile,
ReadRegion, ScaledStrips) without requiring every format package to
implement them. This is the second installment of the v1.0 redesign;
v0.25 will add ReadRegion, v0.26 ScaledStrips with parallel decode +
cache + lookahead.

## [0.23.0] — 2026-05-24

**BREAKING:** Replaced the public `Tiler` interface with a `*Slide` struct.

### Removed (BREAKING)

- `opentile.Tiler` interface — gone entirely; no deprecation shim.
- `opentile.OpenTiler(path string) (Tiler, error)` — use
  `opentile.OpenFile(path string) (*Slide, error)`.
- `opentile.FormatFactory` interface — format packages no longer
  implement this; registration is via `format.Register` in `init()`.
- `opentile.Register(f FormatFactory)` — replaced by
  `internal/format.Register(name, match, opener)`.
- `opentile.RawUnsupported` struct (and its `SupportsRaw` / `OpenRaw`
  methods) — the raw-vs-TIFF dispatch distinction is gone; every
  format registers a single `Match + Opener` pair.
- `opentile.Formats() []Format` — no replacement; iterate
  `(*Slide).Format()` on open slides.

### Fixed

- `*opentile.Config` accessor methods (`TileSize`, `CorruptTilePolicy`,
  `NDPISynthesizedLabel`, `Backing`) are now nil-safe on the zero
  `&Config{}` — they previously panicked on the nil internal pointer.
  Pre-existing latent bug surfaced by v0.23's dual-registration
  refactor.

### Added

- `opentile.Slide` struct — new canonical handle for an open slide.
- `opentile.OpenFile(path) (*Slide, error)` — open by path.
- `opentile.Open(r io.ReaderAt, size int64, opts ...Option) (*Slide, error)`
  — open from any ReaderAt; identical option set to old `OpenTiler`.
- `(*Slide).Close() error`
- `(*Slide).Format() Format`
- `(*Slide).Metadata() Metadata`
- `(*Slide).Levels() []Level`
- `(*Slide).Level(i int) (Level, error)`
- `(*Slide).Images() []Image`
- `(*Slide).Associated() []AssociatedImage`
- `(*Slide).ICCProfile() []byte`
- `(*Slide).WarmLevel(i int) error`
- `internal/format` package — unexported `Reader` interface, `Register`,
  `OpenAny`, `ErrUnknownFormat`; consumed by format packages and
  `opentile.Open` / `opentile.OpenFile`.

### Migration guide

The shape of the API is unchanged — method signatures on `*Slide`
mirror the previous `Tiler` interface exactly. Migrating a consumer
is a mechanical rename:

| Before                                  | After                                |
| --------------------------------------- | ------------------------------------ |
| `opentile.Tiler`                        | `*opentile.Slide`                    |
| `opentile.OpenTiler(path)`              | `opentile.OpenFile(path)`            |
| `t.RawTile(level, tx, ty)`              | unchanged                            |
| `t.Levels()`, `t.Metadata()`, etc.      | unchanged                            |
| `t.Close()`                             | unchanged                            |

For each consumer, the migration is:
1. Bump opentile-go to v0.23.0.
2. Search-and-replace `opentile.OpenTiler(` → `opentile.OpenFile(`.
3. Search-and-replace declared types `opentile.Tiler` →
   `*opentile.Slide`.
4. Compile; fix any straggler references.

### Why this change

The old `Tiler` interface forced every format implementer to grow in
lockstep with the public API. Adding decoded-tile methods, region
reads, or a strip iterator would require every format to implement
them or break the interface contract. Collapsing to `*Slide` with a
format reader as an unexported interface lets future methods land on
`*Slide` without touching format implementations.

This is the first installment of the v1.0 redesign sketched in
`docs/strategic-direction.md`. v0.24+ will add decoded-tile access;
v0.25+ adds region reads; the strip iterator with parallel decode +
cache + lookahead is the v1.0 milestone.

## [0.22.1] — 2026-05-24

Patch release fixing `decoder/htj2k` cgo compilation against openjph 0.27+.

### Fixed

- `decoder/htj2k` cgo path now properly compiles against openjph 0.27+. v0.22.0
  inlined C++ headers in cgo's C preamble, which failed with "cstdlib not found"
  when openjph was present. Moved C++ decode logic to a separate `shim.cpp` with
  proper Go build constraint and `CXXFLAGS`/`LDFLAGS` configuration. Decode is now
  real and pixel-correct (lossless round-trip tested). The `nocgo` and `nohtj2k`
  opt-out stubs are unchanged.

## [0.22.0] — 2026-05-23

Decoder + resample lift from wsitools. Adds the read-side codec layer
that opentile-go v1.0's `*Slide` decoded-pixel methods will consume.
Pure addition — no public API change, no behavior change for existing
consumers.

### Added

- New `decoder/` package: public `Decoder` interface, `DecodeOptions`,
  `Factory` interface, registry (`Register`, `Get`, `GetByCompressionTag`,
  `Registered`), and `Image` + `PixelFormat` value types.
- 9 codec subpackages registering against the registry at `init()`:
  - Pure-Go: `decoder/none`, `decoder/lzw`, `decoder/deflate`.
  - cgo: `decoder/jpeg` (libjpeg-turbo, with IDCT-time scale factor),
    `decoder/jpeg2000` (openjp2), `decoder/jpegxl` (libjxl),
    `decoder/avif` (libavif), `decoder/webp` (libwebp), `decoder/htj2k`
    (openjph).
- `decoder/all` — blanket side-effect import for "every codec
  available."
- `resample/` package: pure-Go Nearest, Bilinear, Lanczos, and Box
  (area-averaging) resamplers operating on `decoder.Image`.
- Per-codec build-tag opt-outs (`nojxl`, `noavif`, `nowebp`, `nohtj2k`)
  + master `nocgo`. Disabled codecs register a stub that returns
  `decoder.ErrCodecUnavailable` with a precise rebuild diagnostic.

### Unchanged

- All format readers (`formats/svs/`, `formats/philipstiff/`, etc.) and
  the public `Tiler` interface.
- `internal/jpegturbo/`, `internal/tifflzw/`, `internal/jpeg/` —
  untouched.

## [0.21.0] — 2026-05-23

Relocation release: repository moved from `github.com/cornish/opentile-go`
to `github.com/wsilabs/opentile-go`. No behavior change; this release
exists so consumers can update their import paths. The old path
continues to redirect at the HTTPS layer for existing clones, but Go
module consumers must update their `go.mod` and import statements:

```diff
- github.com/cornish/opentile-go
+ github.com/wsilabs/opentile-go
```

Minor bump (rather than patch) reflects that this is a source-breaking
change for module consumers, even though the binary behavior is
unchanged.

Active limitations after v0.21.0: same as v0.20 (no new L items in
either v0.20.x patch or this relocation release). See
`docs/deferred.md` §11 consolidated backlog.

## [0.20.1] — 2026-05-20

Closes R23. Surgical fix to scanner attribution for Grundium-source
COG-WSI files. Pre-fix the cogwsi reader read the standard TIFF
Make tag verbatim (`"Aperio"` — preserved from the source SVS's
format-vendor label) and missed the writer-vendor info encoded in
the comma-suffix of the preserved Software tag (`"Aperio Image,
Grundium Ocus"`). v0.18's SVS reader already parses this for
direct SVS opens; v0.20.1 reuses that detection for COG-WSI.

### Fixed

- Grundium-source COG-WSI fixtures (`scan_617_cog-wsi.tiff`,
  `scan_620_cog-wsi.tiff`, `svs_40x_bigtiff_cog-wsi.tiff`) now
  correctly report `ScannerManufacturer = "Grundium"`, `ScannerModel
  = "Ocus"`. Pre-fix they reported `ScannerManufacturer = "Aperio"`
  (the format-vendor label, not the writer-vendor).
- Fixture JSONs for the 3 affected COG-WSI fixtures updated to
  match.

### Changed

- `svs.WriterVendor` (struct with `Manufacturer` / `Model` /
  `Softwares` fields) and `svs.DetectWriter(firstLine string)
  WriterVendor` are now **exported** from `formats/svs`. The
  cogwsi reader imports and reuses them. Internal SVS callers
  updated for the new export-cased identifiers.

### Notes

- Future-proof: any future SVS writer-vendor pattern `svs.
  DetectWriter` learns automatically applies to COG-WSI files
  with `Properties["cog-wsi.source-format"] == "svs"`.
- Canonical Aperio COG-WSI files (`CMU-1_cog-wsi.tiff`,
  `CMU-1-Small-Region_cog-wsi.tiff`, `JP2K-33003-1_cog-wsi.tiff`)
  are untouched — first-line pattern `"Aperio Image Library
  v..."` still detects as Aperio.
- Non-SVS-source COG-WSI files (`Leica-1_cog-wsi.tiff`,
  `Philips-1_cog-wsi.tiff`, `Ventana-1_cog-wsi.tiff`,
  `cervix_2x_jpeg_cog-wsi.tiff`) are untouched — the SVS
  detection path only triggers on `source-format == "svs"`.
- cgo footprint unchanged.

## [0.20.0] — 2026-05-20

Cross-format Writer typed field — closes R22. Adds `Writer string`
to `opentile.Metadata` carrying the file-producer identifier.
Pure-additive; no API breakage; no behavior changes for existing
consumers.

### Added

- **`opentile.Metadata.Writer string`** — typed field for the file
  producer (the software that wrote the file). Distinct from:
  - `ScannerManufacturer` (scanner OEM — who made the hardware)
  - `ScannerSoftware []string` (broader software stack — may include
    both writer and scanner software)
- Per-format Writer population:
  - **SVS Aperio canonical**: `"Aperio Image Library v11.2.1"` (full
    SoftwareLine; preserves version)
  - **SVS Grundium / non-canonical**: `"Grundium Ocus"` (comma-suffix
    writer from v0.18 detection)
  - **NDPI**: format-specific Model identifier (e.g. `"NanoZoomer"`)
  - **Philips TIFF**: raw `DICOM_SOFTWARE_VERSIONS` field (may include
    surrounding double-quotes)
  - **OME-TIFF**: `"OME Bio-Formats X.Y.Z"` (Creator attribute
    promoted from `Properties["ome.creator"]`)
  - **Leica SCN**: primary image's `<device version>`
  - **BIF**: iScan `BuildVersion`
  - **IFE**: ImageDescription first line (Iris encoder identifier)
  - **SZI**: `"<SoftwareName> <SoftwareVersion>"` combined (empty when
    SoftwareName absent — e.g., Grundium SZI)
  - **Generic-TIFF (no wsi-tools)**: TIFF `Software` tag value
  - **Generic-TIFF (wsi-tools)**: `"wsitools/<version>"` (overrides
    Software-derived value when wsi-tools parser triggers)
  - **COG-WSI**: `"wsitools/<WSIToolsVersion>"` from private tag 65084
    (file producer; source scanner stays in ScannerManufacturer per spec)
- `TestCrossFormatMetadata` extended with per-fixture `wantWriterContains`
  substring assertions.

### Notes

- **Backward-compat**: Properties keys (`ome.creator`,
  `cog-wsi.wsitools-version`) continue to populate as before. The
  new typed `Writer` field is the primary surface; Properties keys
  remain accessible at zero extra cost.
- **Q5 semantics**: for converted files (OME-TIFF via Bio-Formats;
  COG-WSI via wsitools; wsi-tools-converted generic-TIFF), Writer
  is the converter and ScannerManufacturer/Model/Software preserve
  the source scanner attribution per format spec.
- **R23 derived bug**: Grundium-source COG-WSI files report
  `ScannerManufacturer = "Aperio"` (pre-v0.18 attribution leaked
  through the wsitools-preserved TIFF Make tag). Filed as R23 in
  the deferred backlog for a separate fix; out of v0.20 scope.
- v1.0 cut still pending.
- cgo footprint unchanged.

## [0.19.1] — 2026-05-20

Coverage cleanup patch. No API changes; no behavior changes. Three
previously sub-80%-coverage packages brought above the
`make cover` gate via targeted test additions.

### Changed

- `formats/cogwsi` coverage 77.5% → 91.2%. Targeted tests for
  `Factory.Format`, `Tiler.Level`, `Tiler.WarmLevel`,
  `Tiler.UnwrapTiler`, plus error branches in `openCOGWSI`.
- `formats/szi` coverage 76.8% → 92.8%. New `factory_test.go` +
  `errors_test.go` + `image_test.go`. Synthetic SZI byte payloads
  via `archive/zip.Writer` exercise the missing-manifest /
  missing-scan-properties / malformed-XML / multi-root-folder
  error branches.
- `internal/oneframe` coverage 70.4% → 93.1%. **New
  `internal/oneframe/oneframe_test.go`** — this internal package
  previously had no dedicated tests; coverage flowed entirely
  through NDPI striped + OME OneFrame integration. v0.19.1 T3
  adds focused unit tests for v0.13 splice stubs (TilePrefix /
  TileBodyInto / TileBodyMaxSize), error branches
  (OOB / dimension-unavailable / short-buffer), tile iterator,
  and constructor validation.

### Notes

- `internal/oneframe.warm()` is defined but never called in the
  current codebase. Flagged as a dead-code candidate for a future
  cleanup OR intentional reservation for a future warm-strategy
  feature.
- All 22 packages now ≥80% per CLAUDE.md's `make cover` gate.
- Side benefit: `formats/generictiff` coverage jumped 83.0% →
  87.6% because new cogwsi tests exercise the generictiff-
  delegated path.
- cgo footprint unchanged.

## [0.19.0] — 2026-05-20

COG-WSI support — closes user's two GH issues (opentile-go#5 + opentile-go#6). New
`formats/cogwsi/` package + `internal/cog/` ghost-area parser +
WSI private tag readers in `internal/tiff`. Extends `formats/
generictiff/` to honor WSI tags as authoritative + accept clean
integer-multiple pyramid ratios (Issue opentile-go#5 standalone benefit).

### Added

- New `opentile.FormatCOGWSI = "cog-wsi"` enum value.
- New `formats/cogwsi/` reader with ghost-area dispatch + spec
  validation + canonical metadata via WSI private tags.
- New `cogwsi.ErrNotConformantCOGWSI` sentinel returned at `Open`
  on spec violations (ghost-area / IFD-ordering / WSI-tag).
- New `internal/cog/` package: GDAL ghost-area parser
  (`GhostArea`, `ParseGhostArea`, `ParseCOGWSIVersion`,
  `ErrGhostAreaMalformed`). Designed for COG-WSI's primary use +
  plain-COG forward-compat.
- New `internal/tiff` WSI private tag readers (tag IDs 65080-65087
  per COG-WSI spec §5.2). 8 typed accessors on `*tiff.Page`;
  added `Page.doubleTag` helper (mirrors the existing Float32
  accessor pattern).
- `formats/generictiff/` extended: WSIImageType-aware
  classification (Issue opentile-go#5 part A; wrapper function
  `ClassifyAssociatedFromPage` preserves the existing signature)
  + integer-multiple pyramid ratio acceptance (Issue opentile-go#5 part B;
  `isIntegerMultipleRatio` predicate).
- `cogwsi.Tiler.UnwrapTiler() opentile.Tiler` — exposes the inner
  generic-TIFF Tiler so callers that use type-asserted format-
  specific helpers (e.g., `generictiff.MetadataOf`) work through
  the wrapper.
- 10 new test fixtures wired into TestSlideParity
  (30 → 40 fixtures): wsitools-converted from every source
  format opentile-go reads (5 SVS, 1 Philips TIFF, 1 OME-TIFF,
  1 BIF, 1 IFE, 1 SZI). `CMU-1-Small-Region_cog-wsi.tiff`
  full-walk; the other 9 sampled by default.
- `tests/parity/cogwsi_geometry_test.go` per-fixture geometry pin.
- Cross-fixture parity gate: each `<source>_cog-wsi.tiff` vs the
  original `<source>` confirms writer preserves bit-exact
  geometry + tile bytes per spec.
- `docs/formats/cogwsi.md` — full format doc.

### Changed

- `internal/tiff/classify_pyramid.go::buildPyramidChain` now
  accepts clean integer-multiple step ratios (1×, 2×, 4×, 8×,
  16×, …). Pre-v0.19 the strict drift check rejected mixed-ratio
  chains. Standalone benefit: Aperio / Grundium SVS-style
  4×/2×/2× chains transcoded through wsi-tools now read cleanly
  via generic-tiff when no vendor reader claims them.
- `formats/generictiff/classifier.go` gains
  `ClassifyAssociatedFromPage(*tiff.Page) Kind` wrapper for WSI-
  tag dispatch (existing `ClassifyAssociated` signature
  preserved).
- `formats/all/all.go` registers `cogwsi.Factory` AFTER `szi`
  and BEFORE `generictiff.Factory` (format-specific detector wins
  over generic catch-all).
- Fixture catch-ups (no reader-side regressions):
  - `scan_620_grundium_TIFF.tiff` geometry expectation flipped
    from buggy 3-level (v0.10 pin) to real 4-level. Surfaced by
    the integer-multiple ratio relaxation.
  - `Hamamatsu-1.ndpi` + `OS-2.ndpi` gained `scanner_serial`
    fields (stale since v0.17's NDPI metadata expansion).
  - `Leica-1.ome.tiff` + `Leica-2.ome.tiff` gained
    `acquisition_rfc3339` fields (stale since v0.17's OME-TIFF
    metadata expansion).

### Removed / retired

- R21 (general COG first-class support) — **fully retired**.
  COG-WSI shipped in v0.19 covers the WSI-context demand; general
  COG awareness is permanently YAGNI for opentile-go (we're WSI-
  domain, not geospatial). Generic COG files continue to read via
  `generic-tiff` as structurally-valid pyramid TIFFs.

### Notes

- **Spec-validation strictness:** COG-WSI files that fail
  conformance return `cogwsi.ErrNotConformantCOGWSI`. The spec is
  the contract; we don't bend.
- **Cross-format parity:** the writer (user's wsitools) and our
  reader agree on byte-passthrough semantics — confirmed by the
  cross-fixture parity gate across all 10 fixtures.
- **v0.18 SVS writer detection** carries through COG-WSI: when a
  COG-WSI file's source was Grundium SVS, `ScannerManufacturer`
  reports "Grundium" (via the preserved Make/Model TIFF tags).
- **Future `COG_WSI_VERSION` ≥ 0.2** rejects with
  `ErrNotConformantCOGWSI` until version-aware extensions ship.
  Defensive — better to fail loudly than silently misread.
- v1.0 cut still pending.
- cgo footprint unchanged.

## [0.18.0] — 2026-05-09

SVS writer-vendor detection — closes a misattribution bug where
SVS files written by non-Aperio scanners (Grundium observed)
incorrectly reported `ScannerManufacturer = "Aperio"`. v0.18
detects the actual writer from ImageDescription first-line + TIFF
Software/Make tags; namespaces Properties keys per detected writer.

### Added

- `formats/svs/metadata.go::detectWriter()` — heuristic parser
  for the SVS ImageDescription first-line writer marker.
- "Recognized SVS writers" documentation in `docs/formats/svs.md`
  listing the supported writer first-line patterns + their
  detected vendor/model + Properties namespacing + status.
- "OME-XML writer attribution" documentation in
  `docs/formats/ometiff.md` clarifying the separation between
  `ome.creator` (writer) and `ScannerManufacturer` (scanner OEM).

### Fixed

- **SVS misattribution bug:** Grundium-written SVS files
  (scan_620_.svs, svs_40x_bigtiff.svs) now correctly report
  `ScannerManufacturer = "Grundium"`, `ScannerModel = "Ocus"`.
  Properties keys namespace under `grundium.<key>` instead of
  the misleading `aperio.<key>`.
- `ScannerSoftware` for SVS files no longer jams the first-line
  banner into a single string when the comma-suffix pattern
  is present; now sensibly split (e.g., `["Aperio Image", "Grundium Ocus"]`).

### Changed

- Fixture JSON parity files updated for Grundium SVS:
  `tests/fixtures/scan_620_.json` and `tests/fixtures/svs_40x_bigtiff.json`
  metadata.scanner_manufacturer flipped from "Aperio" → "Grundium".

### Notes

- **Narrow break:** consumer code hardcoding "Aperio" expectations
  on Grundium SVS files now sees correct attribution and may need
  updating. This is a bug fix; consumers should read
  `ScannerManufacturer` rather than assuming.
- **Standardized SVS keys** (MPP, AppMag, ScanScope ID, User,
  Date, Time) continue to populate cross-format Metadata regardless
  of writer.
- **Vendor-specific keys** namespace under the writer's lowercase
  first word: `aperio.<key>` for Aperio-written, `grundium.<key>`
  for Grundium-written, `svs.<key>` for undetected fallback.
- **Future writers** (3DHistech via SVS export; others) follow the
  same pattern automatically — the fallback namespace ensures
  parsing doesn't break for unrecognized writers.
- **OME-TIFF** writer attribution unchanged (was already correct);
  documentation extended.
- v1.0 cut still pending.
- cgo footprint unchanged.

## [0.17.0] — 2026-05-09

Cross-format Metadata expansion — closes R20. Typed additions
(MicronsPerPixel + per-axis X/Y; ImageDescription) plus a flat
Properties map[string]string for opentile-go-canonical extensions
and vendor-namespaced passthrough. Mirrors OpenSlide's flat-
property convention where it's standard; falls back to typed
fields for the well-precedented WSI cross-cutting fields.

### Added

- 4 new typed fields on `opentile.Metadata`:
  - `MicronsPerPixel float64` (populated when X == Y; zero
    otherwise)
  - `MicronsPerPixelX float64`
  - `MicronsPerPixelY float64`
  - `ImageDescription string` (structured per-format description)
- `Properties map[string]string` for additional cross-format
  metadata. Two key conventions:
  - opentile-go-canonical (lowercase-with-hyphens): see new
    constants below
  - vendor-namespaced (`<format>.<key>`): vendor-specific fields
    surfaced as-is, e.g., `aperio.AppMag`, `philips.PIM_DP_*`,
    `ventana.<key>`, `hamamatsu.SourceLens`, `ome.creator`,
    `leica.barcode`, `iris.<key>`, `wsi-tools.codec`
- 5 canonical key constants:
  - `opentile.PropertyCaseNumber = "case-number"`
  - `opentile.PropertyUserName = "user-name"`
  - `opentile.PropertyScannedAreaMM2 = "scanned-area-mm2"`
  - `opentile.PropertyScanDurationSec = "scan-duration-seconds"`
  - `opentile.PropertyComments = "comments"`
- 2 helper methods:
  - `Metadata.SetMPPSymmetric()` — derives plain MPP from per-axis
    when X == Y (strict equality)
  - `Metadata.SetProperty(key, value string)` — nil-safe Properties
    setter (lazily initializes the map)
- New `tests/parity/cross_format_metadata_test.go` — cross-format
  metadata parity gate (12 fixtures across 9 formats; asserts the
  expected populated fields per probe-confirmed truth).

### Changed

- Every format reader (SVS, NDPI, Philips, OME-TIFF, BIF, IFE,
  Leica SCN, Generic TIFF, SZI) now populates the new typed fields
  + canonical Properties keys where source data is present.
- `leicascn.Tiler.Metadata()` now populates from SCN-XML view scale
  (was previously empty).
- Format-specific Metadata structs (`szi.Metadata`, `bif.Metadata`,
  `generictiff.Metadata`, `ife.Metadata`) lose cross-format-canonical
  duplicates per Q4 Option B; raw native representations preserved
  (e.g., SZI's `ElapsedTime` "XhYmZs" string + `VendorProperties`
  for SZI's spec-defined open-ended properties).
- Behavior change vs v0.16 SZI: anisotropic SZI now leaves
  `MicronsPerPixel = 0` (was averaging X / Y); per Q2 smart-MPP-only-
  when-X==Y. CMU-1.szi and Grundium fixture are both isotropic so
  observable behavior is unchanged on the wired fixtures.

### Notes

- **No break for existing consumers reading via Tiler.Metadata().**
  New fields default to zero values; existing typed fields
  (Magnification, ScannerManufacturer, etc.) unchanged.
- **Narrow break for struct-literal construction of format-specific
  Metadata structs.** E.g., `szi.Metadata{MicronsPerPixel: 0.4}` no
  longer compiles — set on the embedded opentile.Metadata instead
  (`szi.Metadata{Metadata: opentile.Metadata{MicronsPerPixel: 0.4}}`),
  or use `SetMPPSymmetric()` from the per-axis fields. Surface is
  narrow — mostly internal/test code.
- **Hybrid design rationale:** typed fields land at OpenSlide's
  precedent (MPP, comment); Properties map handles opentile-go
  originals (case-number, user-name, etc.). See spec §1 for the
  authority audit comparing OpenSlide / Python opentile.
- v1.0 cut still pending.
- cgo footprint unchanged.

## [0.16.0] — 2026-05-09

Smart Zoom Image (SZI) support — closes R18. New formats/szi/
package backed by new shared internal/dzi/ core (DZI manifest
parser + tile-coordinate math, designed for additive bare-DZI
support in v0.17+). Driven by user's wsi-tools / viewer pipeline
targeting Grundium-scanner output.

### Added

- **`opentile.FormatSZI`** new enum value (`"szi"`).
- **`opentile.CompressionPNG`** new enum value (`"png"`). DZI's
  Format attribute admits both jpeg and png; opentile-go now
  accurately reports the codec on PNG-tiled SZI/DZI files.
- **`internal/dzi/`** new package: pure DZI manifest XML parser
  (`Manifest`, `ParseManifest`) + tile-coordinate math (`MaxLevel`,
  `LevelDims`, `GridDims`, `TilePath`). No I/O; designed to underpin
  multiple storage backends.
- **`formats/szi/`** new package: SZI Tiler with eager ZIP
  central-directory parse, mmap-aliased tile fetch via SectionReader
  on uncompressed-stored entries, full pyramid (Image / Level / Tile
  / TileInto / TileReader / TilePrefix / TileBodyInto), and
  associated images (`macro.jpg` → `Type() == "overview"`;
  `label.jpg`; `thumbnail.jpg`).
- **`szi.Metadata`** struct + **`szi.MetadataOf(t)`** accessor for
  format-specific scan-properties.xml fields including
  `VendorProperties map[string]string` for open-ended `vendor.<key>`
  custom properties (mirrors v0.6+/Philips/OME/IFE/SCN precedent).
- 2 new fixtures wired into TestSlideParity:
  - `CMU-1.szi` (1.5 MB, from smartinmedia/SZI-Format spec repo)
  - `scan_618_grundium_SZI.szi` (709 MB, Grundium-produced)
- TestSlideParity total: **30 fixtures** (was 28).

### Notes

- **Sparse SZI files are not supported** per the spec page 4
  (verbatim: *"sparse images and collections are not supported in
  the SZI format"*). A missing tile in the addressable grid
  returns a corrupt-archive error. Breadcrumbs left for a future
  additive `ErrTileMissing` sentinel + opt-in lenient mode if a
  sparse-SZI fixture surfaces.
- **Bare DZI** (filesystem-backed, no ZIP wrapper) is deferred to
  v0.17+ pending consumer signal. The `internal/dzi/` extraction
  pre-pares this without compromise to SZI.
- **DZC collections** (Morton-laid-out shared thumbnails) are
  permanently out of scope — multi-image; opentile-go reads
  single-WSI files only.
- Optional `vendor/` folder content is not surfaced through the
  public API in v0.16; deferred until consumer signal.
- v1.0 cut still pending.
- cgo footprint unchanged.

## [0.15.0] — 2026-05-08

Naming-cleanup milestone — renames the `AssociatedImage.Kind()`
method to `Type()` (DICOM ImageType convention) and aligns every
format except Iris IFE on `"overview"` as the canonical name for
the wide-field slide image. Breaking change; pre-1.0; sole-consumer
sign-off granted.

### Breaking changes

- **`AssociatedImage.Kind()` renamed → `Type()`.** Every format
  reader's implementation, every test call site, and the public
  interface in `image.go` updated in lockstep.
- **`formats/generictiff` constants renamed:**
  `KindLabel` → `TypeLabel`, `KindMacro` → `TypeOverview`,
  `KindThumbnail` → `TypeThumbnail`, `KindAssociated` → `TypeAssociated`.
- **Generic-TIFF and Leica SCN emitted-value flip.** Pre-v0.15,
  these two readers emitted `Type() == "macro"` (drift introduced
  in v0.10 / v0.11). v0.15 flips them to `"overview"`, matching:
  - DICOM PS3.3 / Supplement 145 (Image Type 0008,0008 value 3 =
    `OVERVIEW`)
  - Upstream Python opentile (the project we directly port; uses
    `"overview"` everywhere, mapping native OME-XML `"macro"` to
    `"overview"` via the OME tiler)
  - opentile-go's own SVS / NDPI / Philips / OME-TIFF / BIF readers
    (which already emitted `"overview"` from v0.1 / v0.5 / v0.6 / v0.7)

  **Iris IFE is intentionally exempt** — the IFE spec defines
  `LABEL_MACRO` and `LABEL_OVERVIEW` as distinct kinds, and opentile-
  go's IFE reader preserves both.
- **README OME-TIFF row corrected.** Pre-v0.15 the row claimed the
  format emitted `"macro"`; in fact it emitted `"overview"` since
  v0.6. README was stale, now matches code.

### Consumer migration

```text
Method:
  a.Kind()                            → a.Type()

Constants (formats/generictiff):
  generictiff.KindLabel               → generictiff.TypeLabel
  generictiff.KindMacro               → generictiff.TypeOverview
  generictiff.KindThumbnail           → generictiff.TypeThumbnail
  generictiff.KindAssociated          → generictiff.TypeAssociated

Switch-statement values:
  case "macro":  // generic-TIFF      → case "overview":
  case "macro":  // Leica SCN         → case "overview":
  case "macro":  // Iris IFE          (UNCHANGED — IFE-spec-distinct)
  case "overview": // every other     (UNCHANGED)
```

### Notes

- v0.15 is rename-only. No format-support changes, no new fixtures,
  no perf changes, no behavioral changes for code that already used
  the right name.
- `TestSlideParity` 28 fixtures unchanged from v0.14.
- v1.0 cut still pending.
- cgo footprint unchanged.

## [0.14.0] — 2026-05-08

Novel-codec milestone — generic-TIFF reader recognizes four new
tile compression tag values produced by the user's wsi-tools
transcoder (WebP, JPEG XL, AVIF, HTJ2K). Plus opportunistic parsing
of the wsi-tools ImageDescription format to populate standard
Metadata fields. Additive — no breaking changes.

### Added

- **3 new `opentile.Compression` enum values:**
  - `CompressionWebP` (TIFF tag 50001 — libtiff convention)
  - `CompressionJPEGXL` (TIFF tag 50002 — wsi-tools convention)
  - `CompressionHTJ2K` (TIFF tag 60003 — wsi-tools convention).
    Distinct from `CompressionJP2K` because HTJ2K's FBCOT entropy
    coder is incompatible with standard JP2K decoders.
- **5 new TIFF compression tag mappings** in
  `formats/generictiff/tiled.go::tiffCompressionToOpentile`:
  34712 (registered JP2K), 50001 (WebP), 50002 (JPEG XL),
  60001 (AVIF — uses existing `CompressionAVIF`), 60003 (HTJ2K).
- **Validator whitelist** (`internal/tiff.validCompression`)
  accepts the 5 new tag values.
- **wsi-tools ImageDescription parser**
  (`formats/generictiff/wsitools.go`). When the level-0
  ImageDescription starts with `wsi-tools/`, parses the structured
  key=value form to populate Magnification / ScannerManufacturer /
  AcquisitionDateTime / MicronsPerPixel. Lenient on missing /
  malformed values; forward-compatible with future wsi-tools fields
  (unknown keys ignored). Non-wsi-tools ImageDescriptions are
  unaffected.

### Changed

- 4 new test fixtures wired into TestSlideParity:
  - `avif-out.tiff` (AVIF, 2220×2967)
  - `htj2k-out.tiff` (HTJ2K, 2220×2967)
  - `jxl-out.tiff` (JPEG XL, 2220×2967)
  - `webp-out.tiff` (WebP, 2220×2967)
  TestSlideParity total: 28 fixtures (was 24).

### Notes

- **Byte-passthrough contract.** Per the v0.8 IFE precedent for
  AVIF and Iris-proprietary codecs, opentile-go reports each
  tile's Compression() value but doesn't decode. Consumers bring
  their own libwebp / libjxl / libavif / OpenJPEG-HTJ2K decoder.
- **Tag value mappings are wsi-tools-specific** for AVIF (60001)
  and HTJ2K (60003) — not formally registered TIFF codes. Files
  produced by other tooling using different tag values for these
  codecs would not be recognized.
- v0.14 introduced no new active limitations.
- v1.0 cut remains pending.
- cgo footprint unchanged.

## [0.13.0] — 2026-05-08

Bandwidth-deduplication milestone — exposes the JPEG splice prefix
and on-disk tile body bytes separately so client-server consumers
can ship the prefix once per level instead of redundantly on every
tile. Motivated by personal-viewer profiling work; v0.13 implements
the public API + bench harness.

### Added (additive — no breaking changes)

- **`opentile.Level.TilePrefix() []byte`** — returns the constant
  per-level JPEG splice prefix bytes; nil when no shared JPEGTables
  apply.
- **`opentile.Level.TileBodyInto(x, y int, dst []byte) (int, error)`**
  — reads on-disk tile bytes WITHOUT applying the splice. For
  non-splice levels, equivalent to TileInto.
- **`opentile.Level.TileBodyMaxSize() int`** — upper bound on
  TileBodyInto output size (strictly less than TileMaxSize() when
  splice prefix is non-nil; equal otherwise).
- **`opentile.SpliceJPEGTile(prefix, body []byte) ([]byte, error)`**
  — top-level helper that reconstitutes a complete JPEG from a
  level's TilePrefix + one tile's TileBodyInto output. Inserts the
  prefix at the on-disk tile's SOS boundary. Algorithm documented
  for non-Go consumers (web viewer JS reimplementation).
- **`opentile.ErrBadJPEGSplice`** — sentinel error for malformed
  SpliceJPEGTile inputs (empty body, missing SOS marker).
- **`tests/parity/tilebody_bench_test.go`** (build tag `benchgate`)
  — Pattern A vs Pattern B bandwidth comparison harness.

### Changed

- Per-format Level implementations specialized to expose the
  splice prefix where applicable: SVS (T2 — with APP14), Philips
  / OME tiled / leicascn / generictiff (T3 — no APP14), BIF (T4
  — mixed shared / per-tile-embedded). NDPI / IFE / OneFrame
  levels stay at the v0.13 T1 no-op defaults (TilePrefix nil,
  TileBodyInto delegates to TileInto).

### Notes

- **Savings depend on fixture-author choice.** Slides with shared
  JPEGTables (tag 347) get bandwidth deduplication via Pattern B;
  slides with per-tile-embedded JPEGTables (e.g., Ventana-1 BIF,
  this Leica OME/SCN fixture) get 0% Pattern-B savings — Pattern A
  remains correct for those. Honest documentation in `docs/perf.md`.
- **Bench results from T6** (L0 full-walk):
  - CMU-1.svs: 4.3% savings (23,220 tiles, 301B prefix)
  - Philips-1.tiff: 1.5% savings (6,160 tiles, 570B prefix)
  - Leica-1.ome.tiff / Leica-1.scn: 0% (this fixture has no shared tables)
- v0.13 introduced no breaking changes; existing consumers using
  Tile / TileInto see no behavior change.
- v1.0 cut remains pending (sealed Q1 in v0.12). The interface
  evolution adds 3 methods; pre-v1.0 territory still allows
  additions without ceremony.
- TileBorrow zero-copy mmap aliasing remains parked (different
  axis from bandwidth deduplication).

## [0.12.0] — 2026-05-07

Naming-cleanup milestone — breaking-API rename pass consolidating
four deferred items from `docs/deferred.md §11`. No new format
support, no new features, no API additions. The renames pre-pay
the eventual v1.0 naming-cleanliness cost without committing to
v1.0 (per sealed Q1).

### Breaking changes

#### Format constants

| v0.11 | v0.12 | String value |
|---|---|---|
| `opentile.FormatPhilips` | `opentile.FormatPhilipsTIFF` | `"philips"` → `"philips-tiff"` |
| `opentile.FormatOME` | `opentile.FormatOMETIFF` | `"ome"` → `"ome-tiff"` |

Callers comparing against the old string values or identifiers
must update. Mirrors v0.10 / v0.11's `FormatGenericTIFF` /
`FormatLeicaSCN` naming convention. Philips has multiple file
formats (TIFF; iSyntax); OME has multiple file formats (OME-TIFF,
OME-Zarr, OME-NGFF). The bare names were ambiguous.

#### Package import paths

| v0.11 | v0.12 |
|---|---|
| `github.com/wsilabs/opentile-go/formats/philips` | `github.com/wsilabs/opentile-go/formats/philipstiff` |
| `github.com/wsilabs/opentile-go/formats/ome` | `github.com/wsilabs/opentile-go/formats/ometiff` |

The package qualifier follows: `philips.MetadataOf` →
`philipstiff.MetadataOf`; `ome.MetadataOf` → `ometiff.MetadataOf`.

#### NDPI public API

| v0.11 | v0.12 |
|---|---|
| `formats/ndpi.StripeInfo` | `formats/ndpi.StripInfo` |
| `StripeInfo.StripeOffsets` | `StripInfo.StripOffsets` |
| `StripeInfo.StripeByteCounts` | `StripInfo.StripByteCounts` |
| `StripeInfo.StripeW`, `StripeH` | `StripInfo.StripW`, `StripH` |
| `StripeInfo.StripedW`, `StripedH` | `StripInfo.GridW`, `GridH` |

TIFF spec uses bare singular "Strip" (tags 273 `StripOffsets`,
279 `StripByteCounts`); the v0.2 NDPI work used "stripe"
inconsistently. v0.12 renames to the spec-faithful form. The
strip-grid count fields (formerly `StripedW` / `StripedH`) are
renamed to `GridW` / `GridH` to mirror our existing `Level.Grid()`
API and avoid the awkward "Stripped width" reading.

### Changed

- File renames preserving git history:
  - `formats/ndpi/striped.go` → `stripped.go`
  - `formats/ndpi/striped_test.go` → `stripped_test.go`
  - `formats/ndpi/stripes.go` → `strips.go`
  - `formats/philips/*` → `formats/philipstiff/*`
  - `formats/ome/*` → `formats/ometiff/*`
  - `docs/formats/philips.md` → `philipstiff.md`
  - `docs/formats/ome.md` → `ometiff.md`
- Test fixture format strings: `Philips-{1..4}.tiff.json` and
  `Leica-{1,2}.ome.tiff.json` updated to record the new format
  strings.
- `docs/deferred.md` §8f new (v0.12 retirement audit); §11
  backlog rows for "Fix striped → stripped" and "Naming
  corrections" removed.

### Notes

- Public API is more consistent post-rename: every Format constant
  for vendor-disambiguated formats now follows
  `Format<Vendor><Tag>` (FormatGenericTIFF, FormatLeicaSCN,
  FormatPhilipsTIFF, FormatOMETIFF) plus unambiguous-vendor short
  forms (FormatSVS, FormatNDPI, FormatBIF, FormatIFE).
- v1.0 cut not committed (sealed Q1). v0.12 stays in pre-1.0
  territory.
- No new active limitations.
- cgo footprint unchanged.

## [0.11.0] — 2026-05-06

Leica SCN milestone — first format reader exercising `Image.SizeC() > 1`
on a real fixture (Leica-Fluorescence-1.scn's 3-channel separated
fluorescence data), and first multi-region "discontinuous scanning"
reader (Leica-2.scn's 4 disjoint tissue rectangles composited into one
slide canvas). Folded in: two `formats/generictiff` validator-cap
relaxations covering real Grundium scanner output (single-level tiled
TIFFs and mixed-ratio pyramid chains).

### Added

- **`formats/leicascn` package** — Factory + Detection + Tiler +
  Level + AssociatedImage covering all 3 openslide-testdata SCN
  fixtures. SCN is a BigTIFF dialect produced by Leica SCN400 /
  SCN400F scanners; production discontinued ~2015.
- **`opentile.FormatLeicaSCN = "leica-scn"`** — new Format constant.
- **SCN XML schema parser** (`formats/leicascn/scnxml.go`). Parses
  `<scn>/<collection>/<image>` mapping IFD indices to logical
  (image, level, channel) tuples. Hand-rolled walker over
  `xml.Decoder` tokens; mirrors `internal/bifxml`'s lenient style.
- **Multi-region composite Level** (`formats/leicascn/tiled.go`).
  Composites N main scans into one Image canvas with per-tile
  dispatch + cached blank-tile fill for inter-region gaps. Sealed
  Q4 + Q6: consumer never sees the discontinuous-scanning detail.
- **Multi-channel `TileAt`** support via the v0.7 multi-dim API.
  `Level.TileAt(TileCoord{C: c, X: x, Y: y})` reads from the per-
  channel IFD; `Image.SizeC()` + `Image.ChannelName(c)` populated
  from SCN's `<channelSettings>`.
- **`leicascn.Metadata` + `leicascn.MetadataOf`** — format-specific
  metadata: CollectionUUID, Barcode, per-Auxiliary illumination +
  objective, per-Region (main scan) slide-physical layout, per-
  Channel fluorescence filter / exposure / CCD-gain.
- **Bio-formats CLI parity oracle** (`tests/oracle/leicascn_bf_test.go`,
  build tag `bfparity`). Per sealed Q9: structural-equivalence parity
  (series count + per-series dims), NOT byte-equality (bio-formats
  decodes + re-encodes differently from our raw passthrough).
- **`docs/formats/leicascn.md`** — new format-doc page mirroring the
  bif.md / generictiff.md template.

### Changed

- **`internal/tiff.DefaultClassifyPyramidConfig`** relaxed (R1 + R2):
  `MinLevels: 3 → 1` (admits Grundium scan_619 single-level tiled
  TIFFs); `LeftoverTiledMaxAreaRatio: 0.01 → 0.05` (admits Grundium
  scan_620 mixed-ratio chains where the orphan IFD is 1.56% of
  baseline). Both cap-loosenings; v0.10 fixtures classify identically.
- **`docs/deferred.md`** — new §1a deviation entry for the SCN reader;
  new §2 L30-L34 active limitations; new §8e v0.11 retirement audit;
  §11 consolidated backlog extended.
- **README** — Supported-formats table gains a Leica SCN row;
  Format() example string lists `"leica-scn"`; Deviations table
  gets a v0.11 row.

### Deviations from upstream (additive)

One new v0.11 entry in `docs/deferred.md §1a`:

- Leica SCN reader for legacy SCN400 / SCN400F output.

### Test coverage

- `tests/integration_test.go::TestSlideParity` extended to **24
  fixtures** (was 19 post-v0.10): +2 Grundium + 3 SCN. Sample-tile
  SHA fixtures committed for all 5.
- `tests/parity/leicascn_geometry_test.go` — per-fixture geometry
  pinning + per-channel TileAt distinct-bytes check (3 distinct
  channel hashes on Fluorescence) + cross-backing parity (mmap
  default vs pread). Composite L0 union extent for Leica-2 pinned
  at 44956×139277 px.
- `tests/parity/generic_geometry_test.go` extended with rows for
  the two Grundium fixtures.
- `formats/leicascn/*_test.go` — unit tests for parser, classifier,
  composer, factory, AssociatedImage, tiledRegion, compositeLevel,
  blank-tile, Tiler.

### Active limitations

Five new L items, all design-Q-decisions sealed in the v0.11 spec
(see `docs/deferred.md` §2):

- **L30** — SCN multi-Z stack support deferred (no fixture in slate;
  XML schema supports it).
- **L31** — SCN AOI-cropped Tile variant deferred (YAGNI; consumers
  composite via `Metadata.Regions`).
- **L32** — SCN regions with mismatched objective / illumination /
  pyramid depth rejected via `ErrUnsupportedSCN` (fixture-driven).
- **L33** — SCN byte-equality oracle vs bio-formats not feasible
  (permanent; decode + re-encode divergence).
- **L34** — SCN 3-fixture coverage limit (permanent; production
  discontinued ~2015).

### Notes

- v0.11 retired no §2 L items — the milestone adds reader coverage
  rather than closing deferred work.
- Public API remains stable from v0.3: two new exported names
  (`opentile.FormatLeicaSCN`, the `leicascn` package). The v0.7
  multi-dim API is reused without additions. cgo footprint
  unchanged at `internal/jpegturbo/`.
- **Multi-region tile-alignment lesson**: SCN's `<view offsetX/Y>`
  values in nm don't generally tile-align in composite-pixel-space.
  Resolution: tile-snap region offsets DOWN to nearest tile boundary
  at construction. Cost: composite position error ≤ one tile (~128 µm
  at 250 nm/px) — pathology-rendering-acceptable. Surfaced during T8
  implementation; documented in `docs/formats/leicascn.md` and §8e of
  `docs/deferred.md`.
- **Generictiff scan_620 spec divergence**: v0.11 spec said the orphan
  IFD "surfaces as an AssociatedImage". In practice the orphan is
  tiled, and `formats/generictiff`'s associated reader doesn't handle
  tiled associated IFDs (silently dropped per the v0.10 §6 pattern).
  Documented in `docs/formats/generictiff.md`; multi-tile-associated
  remains out-of-scope until a fixture motivates implementation.

## [0.10.0] — 2026-05-05

Generic-TIFF milestone — first catch-all reader for tiled pyramidal
TIFFs without vendor metadata. Fills the gap upstream Python opentile
leaves (its factory list is enumerated vendor formats only). Activates
on any TIFF whose IFD layout passes the v0.10 pyramid validator and
whose IFDs sit on the photometric/sample/compression whitelist. Real-
world WSI authoring outside Aperio / Hamamatsu / Philips is common
(Grundium, Roche legacy iScan, vendor-stripped derivatives, libtiff-
encoded research outputs); a catch-all reader makes opentile-go consume
any structurally valid pyramid TIFF.

### Added

- **`formats/generictiff` package** — Factory + Detection + Tiler +
  Level + AssociatedImage. Registered LAST in the dispatch order
  so vendor format detectors (SVS, NDPI, Philips, OME, BIF) get
  first crack at any TIFF.
- **`opentile.FormatGenericTIFF = "generic-tiff"`** — new Format
  constant returned by the generic Tiler.
- **`opentile.CompressionDeflate`** — new Compression enum value
  for the Deflate (8) / Adobe Deflate (32946) compression types
  the generic reader accepts.
- **`internal/tiff.ClassifyPyramid`** — value-in / value-out
  pyramid validator. Greedy-chain algorithm with ±2% inter-axis
  + ±5% inter-level scale tolerance; multi-pyramid rejection via
  leftover count + area threshold. Exported for reuse by other
  format readers if needed.
- **`internal/tiff.PyramidLevelInfo`** + **`PyramidLevelInfoFromPage`** —
  the small subset of TIFF tags `ClassifyPyramid` needs from each
  IFD, plus a projection helper from `*tiff.Page`.
- **`generictiff.ClassifyAssociated`** — heuristic kind classifier for
  non-pyramid IFDs. LZW = label, wide-aspect JPEG = macro, smaller-
  square JPEG = thumbnail; fallback `KindAssociated`.
- **`generictiff.Metadata`** + **`generictiff.MetadataOf(opentile.Tiler)`** —
  format-specific metadata via the established pattern (mirrors
  `svs.MetadataOf` / `bif.MetadataOf`). `MicronsPerPixel` derived
  from `XResolution` (282) + `ResolutionUnit` (296);
  `ImageDescription` (270) verbatim.
- **`"associated"` AssociatedImage Kind value** — new fallback in
  the `AssociatedImage.Kind()` taxonomy used only by the generic
  reader. Documented in `image.go`'s interface docstring; existing
  vendor format readers continue using `"label"`, `"overview"`,
  `"thumbnail"`, `"macro"`, `"map"`, `"probability"`.
- **Multi-strip associated reader paths** — single-strip
  passthrough; multi-strip uncompressed concat; multi-strip JPEG
  concat (libtiff RST-marker layout); multi-strip LZW decode +
  re-encode (lifted from `formats/svs/lzwlabel.go` pattern).
  Multi-strip Deflate and tiled associated images silently
  dropped per spec §6 — IFD recognized but not exposed.
- **Cross-format `Tiler.Metadata()` via standard TIFF tags** —
  `Make` (271) → ScannerManufacturer; `Model` (272) → ScannerModel;
  `Software` (305) → ScannerSoftware (semicolon/newline-split);
  `DateTime` (306) → AcquisitionDateTime ("YYYY:MM:DD HH:MM:SS").
- **`docs/formats/generictiff.md`** — new format-doc page mirroring
  the bif.md / ife.md template.
- **`scripts/regen-generic-tiff.py`** — Python tifffile-based
  generator producing `CMU-1.stripped.tiff` (multi-level stripped-
  associated derivative of CMU-1.svs) and 4 synthetic test
  fixtures. Re-run when validator thresholds change.

### Changed

- **`opentile.OpenFile` now routes pyramidal TIFFs without vendor
  metadata to the generic reader.** Vendor detection order is
  unchanged (vendor factories run first); the generic factory
  activates only when no vendor factory claims the file.
- **`docs/deferred.md`** — new §1a deviation entries for the
  generic-TIFF reader and the `"associated"` Kind value; new §2
  L26-L29 active limitations; new §8d v0.10 retirement audit;
  §11 consolidated backlog extended.
- **README** — Supported-formats table gains a Generic TIFF row;
  detection paragraph mentions the catch-all dispatch ordering;
  Deviations table gets two new v0.10 rows.

### Deviations from upstream (additive)

Two new v0.10 entries in `docs/deferred.md §1a`:

- Generic-TIFF reader for non-vendor tiled pyramidal TIFFs.
- `"associated"` AssociatedImage Kind value addition.

### Test coverage

- `tests/integration_test.go::TestSlideParity` extended to 19
  fixtures (5 SVS + 3 NDPI + 4 Philips + 2 OME + 2 BIF + 1 IFE +
  2 generic). Full-walk SHA fixtures committed for both new
  generic files.
- `tests/parity/generic_geometry_test.go` — per-fixture geometry
  pinning + cross-backing byte parity (mmap default vs pread).
  Mirrors the existing `bif_geometry_test.go` / `ife_geometry_
  test.go` pattern.
- `formats/generictiff/*_test.go` — unit tests for the validator,
  classifier, factory, tiledImage Level, associatedImage
  AssociatedImage, and tiler. Real-fixture coverage on
  `CMU-1.tiff` + `CMU-1.stripped.tiff` (T2-generated derivative
  of CMU-1.svs).

### Active limitations

Four new L items, all design-Q-decisions sealed in the v0.10 spec
(see `docs/deferred.md` §2):

- **L26** — stripped pyramid IFDs deferred (fixture-driven; v0.11
  candidate).
- **L27** — multi-pyramid TIFFs reject as out-of-scope (permanent;
  OME's job).
- **L28** — multi-strip JPEG with `PlanarConfiguration=2`
  unsupported (permanent; OME-specific).
- **L29** — pluggable associated-image classifier deferred
  (YAGNI; first consumer ask).

Two additional v0.11 candidates surfaced mid-stream from real
Grundium fixtures (single-level tiled TIFFs and mixed-ratio
pyramid chains); both fixtures parked under
`sample_files/generic-tiff/` for the v0.11 investigation.

### Notes

- v0.10 retired no §2 L items — the milestone adds reader
  coverage rather than closing deferred work.
- Public API remains stable from v0.3: three new exported names
  (`opentile.FormatGenericTIFF`, `opentile.CompressionDeflate`, the
  `generic` package itself) and one new Kind value
  (`"associated"`). cgo footprint unchanged at
  `internal/jpegturbo/`.
- The validator's pyramid-classification logic is value-typed
  (PyramidLevelInfo in / ClassifyPyramidResult out); future
  formats can reuse it without coupling to `*tiff.Page`.

## [0.9.0] — 2026-05-01

Sole-focus performance milestone implementing the §A
recommendations from `docs/opentile-go-svs-perf.md` (the
project-internal SVS perf doc dropped 2026-05-01). Every TIFF
format and Iris IFE now ships with **memory-mapped tile reads**
and a **pool-friendly `TileInto` API** that achieves zero
allocations per tile on the hot path. Cumulative speedups range
from 8× (BIF) to 145× (Cervix IFE) for high-RPS callers; NDPI is
unchanged (CPU-bound libjpeg-turbo transcoding, not I/O).

### Added

- **`opentile.OpenFile` is mmap-backed by default.** Memory-maps
  the slide file via `golang.org/x/exp/mmap` (cross-platform
  Linux + macOS + Windows). Tile reads become userspace memcpy
  from the mapped region; no `pread(2)` syscall per call. The
  kernel page-fault handler brings tile data into the page cache
  lazily on first access; warm-cache reads hit RAM at memory-
  bandwidth speed.
- **`opentile.WithBacking(Backing)` Option** — `BackingMmap`
  (default) and `BackingPread` (the v0.8-and-earlier os.File +
  pread path). Use `WithBacking(BackingPread)` on filesystems that
  don't support mmap, or when you specifically need os.File
  truncation semantics.
- **`opentile.ErrMmapUnavailable`** — sentinel returned when
  `WithBacking(BackingMmap)` is in effect (default) but the
  underlying mmap call fails. Auto-fallback callers retry with
  `WithBacking(BackingPread)`.
- **`Level.TileInto(x, y int, dst []byte) (int, error)`** —
  pool-friendly tile-read API. Writes tile bytes directly into
  the caller's buffer with zero internal allocation on every TIFF
  format and IFE. Returns `io.ErrShortBuffer` if `len(dst) <
  Level.TileMaxSize()`. NDPI / OME OneFrame still allocate their
  internal scratch (per-page assembled frame), but the boundary-
  level allocation is eliminated.
- **`Level.TileMaxSize() int`** — cached upper bound for `Tile()`
  / `TileInto()` output. Sized for `len(largest_tile) + splice
  overhead`; callers use this to size sync.Pool buckets.
- **`Tiler.WarmLevel(i int) error`** — page-cache pre-warm hook.
  Touches one byte per OS page covering level i's tile-data
  ranges. Under mmap: forces kernel readahead. Under pread:
  pread(1) per page (slower; documented as best-effort). Returns
  `ErrLevelOutOfRange` on invalid i.
- **`internal/jpeg.BuildSplicePrefix`** + **`internal/jpeg.InsertPrefixInPlace`**
  — in-place JPEG splice template. Caches the per-level prefix
  (DQT + DHT + optional Adobe APP14) at level open; per-tile
  splice on `TileInto` is now zero-alloc. Byte-identical output
  to the legacy `InsertTables` / `InsertTablesAndAPP14`.
- **`tests/parity/perf_baseline_test.go`** — benchgate-tagged
  baseline harness that captures per-format `Tile()` RPS +
  allocations + MB/s (via `b.SetBytes`) across the parity slate.
  Four committed snapshots (`tests/fixtures/v0.9-{baseline,after-mmap,
  after-tileinto,after-splice}.txt`) document the cumulative
  optimization journey.
- **`docs/perf.md`** — performance-characteristics guide for
  high-RPS / desktop / pipeline consumers.
- **`golang.org/x/exp/mmap`** dependency. Cross-platform mmap;
  Go-team subrepo, single file, frozen API.

### Changed

- **`OpenFile` defaults to mmap-backed I/O.** Existing callers see
  the perf win automatically. SIGBUS on file truncation is the
  documented failure mode under the new default; opt out via
  `WithBacking(BackingPread)` if your storage allows truncation.
- **`Tiler` interface gains `WarmLevel(i)`** — additive.
- **`Level` interface gains `TileInto` + `TileMaxSize`** —
  additive. Existing `Tile()` is now a thin wrapper that
  allocates `TileMaxSize()` bytes and calls `TileInto` on no-
  splice formats; on splice formats `Tile()` retains the legacy
  alloc-per-call path for backward compat.
- **Concurrency-contract docs** on Tiler / Level updated to pin
  per-format lock characteristics, dst ownership rules for
  TileInto, mmap-aliasing semantics, and the
  SIGBUS-on-truncation contract.

### Deviations from upstream (additive)

Three new v0.9 entries in `docs/deferred.md §1a`:

- Default mmap-backed `OpenFile`.
- Pool-friendly `TileInto` + `TileMaxSize` API addition.
- `Tiler.WarmLevel(i)` page-cache pre-warm hook.

### Performance results

Pool-aware `TileInto` (the v0.9 hot-path API) on Apple M4
darwin/arm64 vs the v0.8 `Tile()` baseline:

| Fixture | v0.8 Tile() ns | v0.9 pool TileInto ns | Speedup | Allocs |
|---|---:|---:|---:|---:|
| Cervix IFE | 22,065 | 152 | 145× | 0 |
| Leica OME | 4,286 | 376 | 11× | 0 |
| **CMU-1.svs** | **1,583** | **99.7** | **16×** | **0** |
| **Philips-1** | **6,473** | **425** | **15×** | **0** |
| Ventana-1.bif | 26,003 | 3,225 | 8× | 0 |
| CMU-1.ndpi (par) | 182k | 185k | ~same | 4 |

NDPI is unchanged because the bottleneck is libjpeg-turbo's
DCT-domain crop work, not I/O — mmap doesn't help; pool doesn't
help. For high-RPS NDPI serving, a consumer-side LRU cache on the
spliced JPEG bytes is the right answer.

### Notes

- The plan deferred A.3 (in-place JPEG splice template) at T7
  per a CPU% gate (combined splice cost ~2.5%, below the 5%
  threshold). Reversed at owner review after a bytes/ns analysis
  showed the splice path running at 6× worse throughput-per-byte
  vs no-splice formats — alloc churn matters for tail latency
  under sustained load even when CPU% is modest. Lesson recorded
  in `docs/deferred.md §10a` for future profile-driven gates.
- v0.9 ships with no Python parity oracle changes — every existing
  fixture is byte-identical across both backings (verified by
  `TestOpenFileBackingsByteIdentical`) and across `Tile()` /
  `TileInto()` (verified by `tests/parity/tileinto_test.go`).
- Baseline benchmark JSON (text) snapshots committed for the v0.9
  retirement audit:
  - `tests/fixtures/v0.9-baseline.txt` — pre-mmap (v0.8 numbers)
  - `tests/fixtures/v0.9-after-mmap.txt` — after A.1
  - `tests/fixtures/v0.9-after-tileinto.txt` — after A.2 + pool
  - `tests/fixtures/v0.9-after-splice.txt` — after A.3 in-place splice

- **R4 / R9** ([opentile-go#1](https://github.com/wsilabs/opentile-go/issues/1)) —
  SVS corrupt-edge reconstruct + JP2K decode/encode. No local SVS slide
  exhibits the corrupt-edge bug; work parked until one motivates it.
- **R6** ([opentile-go#2](https://github.com/wsilabs/opentile-go/issues/2)) —
  3DHistech TIFF. Niche MRXS conversion target; never encountered in
  the wild. Trigger-driven park.
- **R15** ([opentile-go#3](https://github.com/wsilabs/opentile-go/issues/3)) —
  Sakura SVSlide. Trigger-driven park.

## [0.8.0] — 2026-05-01

Iris File Extension (IFE) v1.0 support — **the first non-TIFF format
opentile-go reads**, and the first format opentile-go ships with no
Python or external-binary parity oracle. One real fixture
(`cervix_2x_jpeg.iris`, 2.16 GB, JPEG-encoded) round-trips through
`opentile.OpenFile` cleanly: 9 levels native-first, 256×256 tiles,
JPEG SOI markers on every decoded tile.

The plumbing refactor (`FormatFactory.SupportsRaw` + `OpenRaw` +
`RawUnsupported` base) ships alongside; the existing five TIFF
factories embed `RawUnsupported` for backward-compat zero-cost.

### Added

- **Iris IFE format** — `formats/ife/`. Magic-byte sniff
  (`0x49726973` LE) via `Factory.SupportsRaw` runs *before*
  `tiff.Open` in the dispatch loop. FILE_HEADER (38 B) → TILE_TABLE
  (44 B) → LAYER_EXTENTS (16-B header + 12-B entries) →
  TILE_OFFSETS (16-B header + 8-B entries with 40+24-bit
  offset/size encoding) parsing in pure Go via stdlib
  `encoding/binary`. Layer ordering inverted at parse time
  (file is coarsest-first; API exposes native-first). Tile bytes
  are self-contained — no JPEGTables splice, distinct from
  SVS/BIF abbreviated-scan pattern.
- **`FormatFactory.SupportsRaw(io.ReaderAt, int64) bool`** +
  **`FormatFactory.OpenRaw(r, size, *Config) (Tiler, error)`** —
  additive interface evolution for non-TIFF dispatch.
  `RawUnsupported` zero-impl base struct provides
  `SupportsRaw → false` / `OpenRaw → ErrUnsupportedFormat`
  defaults; the existing five TIFF factories embed it. Dispatch
  reorder in `opentile.Open` walks `SupportsRaw` first, then
  falls through to the TIFF path.
- **`opentile.FormatIFE`** constant.
- **`opentile.CompressionAVIF`** + **`opentile.CompressionIRIS`**
  enum values. `CompressionAVIF`: tile bytes are an AVIF image;
  consumer decodes via libavif. `CompressionIRIS`: Iris-proprietary
  codec; opentile-go reports but does not decode (consumer embeds
  an Iris codec or 501s).
- **`opentile.ErrSparseTile`** sentinel (wrapped in `TileError`).
  Returned when a tile position falls within the level grid but
  the format encodes "absent" via a sentinel offset (IFE's
  `NULL_TILE = 0xFFFFFFFFFF` in the 40-bit offset field).
- **`tests/parity/ife_geometry_test.go`** — per-fixture geometry
  pinning (no build tag, runs in `make test`).
- **`tests/fixtures/cervix_2x_jpeg.ife.json`** — sampled-tile SHA
  fixture. `TestSlideParity` now passes 17/17 slides
  (5 SVS + 3 NDPI + 4 Philips + 2 OME + 2 BIF + 1 IFE).
- **Synthetic-IFE-writer test harness** (`formats/ife/synthetic_test.go`
  + `formats/ife/metadata_test.go`) — hand-rolled IFE byte buffers
  cover layer inversion, sparse tiles, IRIS / AVIF encoding mappings,
  iterator order, open-time error paths, and full METADATA round-trip
  with attributes / images / ICC, without depending on the real fixture.
- **IFE METADATA block parsing** — full reader for METADATA +
  ATTRIBUTES + IMAGE_ARRAY + ICC_PROFILE (skips ANNOTATIONS for
  v0.9+). `Tiler.Metadata()` populates `Magnification` from the
  header f32; `Tiler.ICCProfile()` returns the embedded color
  profile bytes; `Tiler.Associated()` exposes IMAGE_ARRAY entries
  with normalized `Kind()` ("label" / "overview" / "thumbnail" /
  "macro" / "map" / "probability"; unknown titles surface
  lowercased). New `ife.Metadata` struct + `ife.MetadataOf(tiler)`
  accessor for IFE-specific fields: `MicronsPerPixel`,
  `MagnificationFromHeader`, `CodecMajor/Minor/Build`,
  `AttributesFormat`, `AttributesVersion`, and the free-form
  `Attributes map[string]string`. Cervix surfaces 24 attributes
  (every `aperio.*` / `tiff.*` key its source GT450 SVS carried
  before the Iris re-encode) + a 6064-byte ICC profile + a
  1920×1337 JPEG thumbnail.

### Changed

- **`opentile.Open`** dispatch order: `SupportsRaw` walked before
  `tiff.Open`. Backward-compat verified — every existing fixture
  still routes through the TIFF path because every TIFF factory's
  `SupportsRaw` (via `RawUnsupported`) returns false.
- **`FormatFactory` interface** gains two methods (additive). Format
  packages whose files are TIFF-based embed `RawUnsupported`;
  non-TIFF packages override both methods.

### Deviations from upstream

Two new deliberate divergences (see
[`docs/deferred.md` §1a](docs/deferred.md) for full reasoning):

- **Non-TIFF dispatch path** — `FormatFactory.SupportsRaw` +
  `OpenRaw` + `RawUnsupported`. Backward-compatible via embedded
  defaults. The first table-driven non-TIFF dispatch in the
  module.
- **`TILE_TABLE.x_extent` / `y_extent` ignored** for level
  dimensions on IFE. Spec doc claims these are "image
  width/height in pixels at top resolution layer," but the
  cervix fixture stores tile counts (matching `LAYER_EXTENTS.x_tiles`).
  Reader derives image dims from `LAYER_EXTENTS × 256` instead.

### Deferred (v0.9+)

- **L23** — Cross-tool parity vs `tile_server_iris` HTTP output.
  v0.8 ships sample-tile SHA fixtures + synthetic-writer + per-
  fixture geometry as the correctness bar. Cross-language byte-
  equality oracle is a future follow-up.
- **L24** — AVIF + Iris-proprietary tile decode is consumer's
  responsibility (Permanent — design choice). opentile-go reports
  `CompressionAVIF` / `CompressionIRIS` so consumers know the
  codec; linking libavif or an Iris codec would expand the cgo
  footprint past `internal/jpegturbo/` and break the byte-
  passthrough contract.
- **L25** — IFE ANNOTATIONS block parsing. v0.8 validates the
  offset is in-bounds but doesn't parse contents. Cervix has
  `annotations_offset == NULL_OFFSET`, so this is fixture-driven —
  resolved when a real annotated IFE surfaces.

### Notes

- IFE has **no Python parity oracle**. v0.7's tifffile + opentile-py
  oracles can't read IFE; openslide doesn't either. Coverage is
  layered: sample-tile SHAs lock in opentile-go's own output across
  regressions; synthetic-writer tests catch reader bugs without
  depending on a real fixture; per-fixture geometry pinning catches
  dimension regressions. The first cross-tool divergence story we
  hit will be debugged from scratch — acceptable risk for a
  bleeding-edge format.
- The plumbing refactor is the second additive interface evolution
  in two milestones (v0.7 added `Level.TileOverlap` + `TileAt` +
  `Image.Size{Z,C,T}`; v0.8 adds `FormatFactory.SupportsRaw` +
  `OpenRaw`). Both paid for themselves — TileOverlap is non-zero
  on BIF level 0; SupportsRaw is what makes IFE possible.

## [0.7.0] — 2026-04-28

Ventana BIF (Roche / iScan) support — the first opentile-go format
beyond upstream Python opentile's coverage. Two real fixtures
(`Ventana-1.bif` spec-compliant DP 200 + `OS-1.bif` legacy iScan
Coreo) round-trip through `opentile.OpenFile` cleanly. Correctness
is anchored on **tifffile byte-equality** for the spec-compliant
path + **committed sample-tile SHA256 hashes** for both fixtures via
`TestSlideParity`.

### Added

- **Ventana BIF format** — `formats/bif/`. BigTIFF detection via
  `<iScan` substring match in any IFD's XMP. Generation
  classification by `strings.HasPrefix(scannerModel, "VENTANA DP")`
  (DP 200, DP 600, future DP scanners → spec-compliant path; else
  → legacy-iScan path). IFD classification by `ImageDescription`
  content. Pyramid levels sorted by parsed `level=N`. Per-tile
  serpentine remap (image-space (col, row) → physical-stage
  TileOffsets index). Empty-tile path returns a cached blank JPEG
  filled with `<iScan>/@ScanWhitePoint` luminance (default 255 when
  the attribute is absent). Shared JPEGTables (tag 347) spliced via
  `internal/jpeg.InsertTables` (no Adobe APP14 — BIF is YCbCr).
- **`internal/bifxml/`** — stdlib `encoding/xml` walkers for
  `<iScan>` and `<EncodeInfo>` XMP blocks. Lenient parsing; ordinal
  `<AOI<N>>` iteration; out-of-range `ScanWhitePoint` clamped;
  `<EncodeInfo>` Ver < 2 rejected per spec.
- **`Level.TileOverlap() image.Point`** interface method (additive).
  Returns the per-tile-step pixel overlap; non-zero only on BIF
  level 0. Both real fixtures carry non-zero overlap on level 0
  (Ventana-1=(2,0); OS-1=(18,26)) — contrary to the original v0.7
  design spec §10's "fixture-untested" claim. Other formats return
  `image.Point{}`.
- **`bif.MetadataOf(opentile.Tiler) (*Metadata, bool)`** — exposes
  Generation, ScanRes, ScanWhitePoint+Present, ZLayers,
  ImageDescription, AOIs, AOIOrigins, EncodeInfoVer. Walks
  `UnwrapTiler` chains.
- **`opentile.FormatBIF`** constant.
- **`internal/tiff.TagXMP`** (700) + `Page.XMP()`,
  **`TagImageDepth`** (32997) + `Page.ImageDepth()`,
  **`TagDateTime`** (306).
- **AssociatedImage `kind="probability"`** — new kind value joining
  the existing taxonomy. Spec-compliant DP 200 fixtures expose IFD 1
  as the LZW-compressed tissue probability map.
- **`formats/bif/blanktile.go`** — cached JPEG blank-tile generator.
- **Three parity oracles**: `tests/parity/bif_geometry_test.go` (no
  build tag, runs in `make test`); `TestTifffileParityBIF`
  (Ventana-1, byte-equality); `TestOpenslideBIFParity`
  (infrastructure-only in v0.7, `t.Skip`'d for v0.8 follow-up).
- Sampled-tile fixtures for both BIF fixtures. `TestSlideParity` now
  passes 16/16 slides (5 SVS + 3 NDPI + 4 Philips + 2 OME + 2 BIF).
- **Multi-dimensional addressing** —
  `Level.TileAt(TileCoord{X, Y, Z, C, T})` plus
  `Image.SizeZ/SizeC/SizeT/ChannelName/ZPlaneFocus`. Additive;
  2D formats inherit `SingleImage` defaults (`SizeZ/SizeC/SizeT == 1`)
  and `Tile(x, y) == TileAt(TileCoord{X: x, Y: y})` byte-identically.
  New `ErrDimensionUnavailable` sentinel discriminates "axis absent"
  (`SizeZ == 1` + `Z != 0`) from "axis index past size"
  (`ErrTileOutOfBounds`).
- **BIF multi-Z reading** via the `IMAGE_DEPTH` (32997) tag. BIF
  level 0 with `imageDepth > 1` exposes nominal + near + far focus
  planes through `TileAt(TileCoord{Z: z})`; `Image.ZPlaneFocus(z)`
  returns the per-plane Z-spacing offset (Z=0 nominal, Z=1..nNear
  near = negative offsets, Z=nNear+1..N-1 far = positive offsets)
  parsed from `<iScan>/@Z-spacing`. Synthetic fixture coverage in
  `formats/bif/multiz_test.go`; no real volumetric BIF in
  `sample_files/`.
- **OME-TIFF honest dimension reporting** — `Image.SizeZ/SizeC/SizeT`
  reflect `<Pixels SizeZ/SizeT>` and `<Channel>` element count
  (intentionally NOT `<Pixels SizeC>`, which describes per-pixel
  RGB sample count rather than separately-stored channels). Both
  Leica fixtures still report `SizeZ/SizeC/SizeT == 1`.
  `Level.TileAt(TileCoord{Z != 0})` returns
  `ErrDimensionUnavailable` until the per-IFD reader lands as a
  separate format-package milestone (sketched in
  `docs/formats/ometiff.md`).

### Changed

- **`Level` interface** gains `TileOverlap() image.Point` and
  `TileAt(TileCoord) ([]byte, error)` — additive evolution;
  existing concrete level types grow zero-returning /
  delegate-to-`Tile` impls. No caller change required for non-BIF
  formats.
- **`Image` interface** gains `SizeZ/SizeC/SizeT/ChannelName/
  ZPlaneFocus` — additive evolution; `SingleImage` provides
  defaults so 2D formats compile without changes.

### Deviations from upstream Python opentile

One new deliberate divergence (see
[`docs/deferred.md` §1a](docs/deferred.md) for full reasoning):

- **Multi-dimensional WSI API addition** — `TileCoord` +
  `Level.TileAt` + `Image.SizeZ/SizeC/SizeT/ChannelName/ZPlaneFocus`.
  Additive across all formats. Modern WSI consumers (fluorescence,
  focal-plane viewers, time series) need explicit multi-dim
  addressing; upstream Python opentile is 2D-only.

### Deferred (v0.8+)

- **L19** — openslide pixel-equivalence on BIF
  (infrastructure-only in v0.7; coordinate-system gap between
  opentile-go's padded TIFF grid and openslide's AOI-hull view).
- **L20** — DP 600 (and other future "VENTANA DP *") behavioral
  variance — unverified without a fixture.

### Retired (mid-v0.7)

- **L21** — Volumetric Z-stacks. The v0.7 multi-dim closeout
  introduced cross-format multi-dim addressing; BIF now reads
  the entire `IMAGE_DEPTH` Z-stack natively (Z=0 nominal + nNear
  near planes + nFar far planes). OME surfaces honest dimensions
  via `Image.SizeZ/SizeC/SizeT` and defers `TileAt(z != 0)` to a
  future format-package milestone — that work is not L21; it's
  a fresh OME-package work item gated on a real multi-Z OME
  fixture surfacing.

### Notes

- The original v0.7 design spec (§7) framed openslide
  pixel-equivalence as the primary correctness oracle.
  Mid-implementation we found openslide rejects spec-compliant DP
  200 BIFs (`Direction="LEFT"`) and uses an AOI-hull coordinate
  system that doesn't match opentile-go's padded TIFF view.
  Anecdotal community note: openslide is also believed to misread
  modern BIF generally. The v0.7 correctness bar is therefore
  tifffile + committed sample-tile SHAs, not openslide.
- v0.7 surfaced two correctness bugs caught only by writing the
  integration test (T19): `loadEncodeInfo` was silently swallowing
  the Ver<2 rejection; `bif.MetadataOf` didn't unwrap the file-
  closer Tiler. Both fixed in `49849a4`.

## [0.6.0] — 2026-04-27

OME-TIFF support — the fourth format opentile-go handles, closing the
upstream Python opentile 0.20.0 format set. Output is byte-identical to
**Python opentile 0.20.0 + tifffile** across every sampled tile and
every associated image we expose, on both Leica fixtures.

### Added

- **OME-TIFF format** — `formats/ome/`. Tiled levels with SubIFD-based
  pyramid traversal; OneFrame (non-tiled) levels via the new shared
  `internal/oneframe/` package; macro / label / thumbnail associated
  images; OME-XML metadata via stdlib `encoding/xml`. Two fixtures
  in the parity slate (`Leica-1.ome.tiff`, `Leica-2.ome.tiff`).
- **`Image` interface + `Tiler.Images() []Image`** (additive public API).
  Multi-image OME-TIFF files (Leica-2 carries 4 main pyramids) expose
  every pyramid via `Images()`. Single-image formats (SVS, NDPI,
  Philips) return a one-element slice via the new `opentile.SingleImage`
  helper. Existing `Tiler.Levels()` / `Level(i)` keep working as
  documented shortcuts to `Images()[0]`.
- **`opentile.FormatOME`** constant.
- **`internal/tiff.TagSubIFDs`** (TIFF tag 330) +
  **`Page.SubIFDOffsets()`** accessor.
- **`internal/tiff.File.PageAtOffset(off)`** for SubIFD traversal.
- **`internal/oneframe/`** package — factored from
  `formats/ndpi/oneframe.go` so OME (and later v0.7 BIF) reuse the
  same machinery. New `Options.FirstStripOnly` flag for OME's
  multi-strip planar pages.
- **`internal/jpegturbo` warning tolerance** — distinguishes
  `TJERR_WARNING` from fatal via `tjGetErrorCode`; treats warnings as
  success when `*dst` is populated. Required for OME OneFrame's
  truncated scan data; NDPI parity preserved.
- **`tests/oracle/tifffile_runner.py`** + **`tests/oracle/tifffile_session.go`** —
  new tifffile-based parity oracle covering every Image's tiled levels,
  including the 3 Leica-2 main pyramids opentile-py drops via its
  last-wins loop.
- **Per-format docs** under `docs/formats/` — one .md per format
  (svs, ndpi, philips, ome) with capability matrix, deviations, fix
  history, and upstream references.
- **Canonical `Deviations` section** in `docs/deferred.md` §1a.

### Changed

- **README rewritten** for public consumption. New format-support
  summary table; comprehensive API guide including the multi-image
  `Tiler.Images()` flow; "Deviations" subsection. Drops "Pure-Go"
  claim — opentile-go has one cgo dependency. Builds without cgo
  via `-tags nocgo` (SVS-only / NDPI-striped consumers unaffected).
- **Fixture schema** gained `Images []ImageFixture` for multi-image
  formats. Single-image fixtures unchanged.
- `internal/tiff.Page.scalarU32` falls through to `Values64` for
  BigTIFF LONG8/IFD8 scalar values — discovered while wiring SubIFD
  reads on the Leica fixtures, where `ImageWidth` / `ImageLength`
  were silently failing.

### Deviations from upstream Python opentile

Three new deliberate divergences (see
[`docs/deferred.md` §1a](docs/deferred.md) for full reasoning):

- **Multi-image OME pyramid exposure**: upstream's last-wins loop
  silently drops 3 of 4 main pyramids in `Leica-2.ome.tiff`; we
  expose all of them via `Tiler.Images()`. Use `Tiler.Levels()` for
  first-image-only behavior.
- **PlanarConfiguration=2 plane-0-only indexing**: matches Python's
  silent flat-indexing into per-channel-tripled offset arrays.
- **First-strip-only on multi-strip OneFrame**: matches Python's
  `_read_frame(0)` behavior on `rowsperstrip × samplesperpixel`
  planar pages.

### Retired

- **R7** (OME TIFF) — landed end-to-end. `docs/deferred.md §8` has
  the v0.6 retirement audit + the five JIT-gate outcomes (T1
  detection, T2 SubIFD parsing, T3 OneFrame factor decision, T4
  OME-XML schema, T5 tifffile splice-replication harness).

## [0.5.1] — 2026-04-26

### Fixed

- **Module path** — `go.mod` and every Go import statement renamed
  from `github.com/tcornish/opentile-go` to `github.com/wsilabs/opentile-go`,
  matching the actual GitHub repo location. v0.5.0's module path was
  wrong and `go get github.com/wsilabs/opentile-go@v0.5.0` failed for
  downstream consumers; pin to v0.5.1 or later. No public API changes;
  purely a packaging fix.

## [0.5.0] — 2026-04-26

Philips TIFF support — the third format opentile-go handles, paralleling
the v0.2 NDPI add. Output is **byte-identical to Python opentile
0.20.0** on every sampled tile and every associated image we expose,
across all 11 oracle slides (5 SVS + 2 NDPI + 4 Philips).

### Added

- **Philips TIFF format** — pyramid levels with sparse-tile
  blank-tile filling, label / macro / thumbnail associated images,
  DICOM-XML metadata extraction. Surface area: `formats/philips.New()`
  factory (registered by `formats/all`), `philips.MetadataOf(tiler)`
  for format-specific fields (PixelSpacing, BitsAllocated, etc.).
  4 sample fixtures (`Philips-{1,2,3,4}.tiff`, 277 MB to 3.1 GB; one
  is BigTIFF) in the integration + parity slates.
- `opentile.FormatPhilips` constant.
- `internal/jpegturbo.FillFrame` — new cgo entry point. tjTransform
  with an all-blocks CUSTOMFILTER overwriting every DCT coefficient
  to a luminance fill (DC = `LuminanceToDCCoefficient(luminance)`,
  AC = 0 on luma; chroma fully zeroed). Mirrors Python opentile's
  `JpegFiller.fill_image`. Used by Philips's sparse-tile blank-tile
  derivation.
- `internal/jpeg.InsertTables` — JPEGTables splice without APP14,
  sibling to `InsertTablesAndAPP14` used by SVS. Philips encodes
  standard YCbCr so no Adobe APP14 marker is needed.
- `internal/tiff.TagSoftware` constant + `Page.Software()` accessor
  (TIFF tag 305) used by Philips detection.

### Architecture

- DICOM-XML parsing via stdlib `encoding/xml` — first new use of
  the package in the codebase. Stack-based token decoder mirrors
  `ElementTree.iter('Attribute')`, descending into nested
  `<PIM_DP_SCANNED_IMAGES><Array><DataObject>...` wrappers that
  carry per-level Attributes in real fixtures.
- Per-level dimension correction via `formats/philips/dimensions.go`
  — direct port of `tifffile._philips_load_pages`. The first
  `DICOM_PIXEL_SPACING` entry calibrates the baseline mm scale; each
  subsequent entry produces a corrected size for the next tiled
  page, replacing the on-disk placeholder dimensions.
- Tile grid uses CORRECTED dims, not on-disk dims, matching Python's
  `image_size.ceil_div(tile_size)`. On-disk pages may carry more
  tile entries than `gx*gy`; trailing entries are unused but
  preserved for index parity with Python's
  `_tile_point_to_frame_index`.
- Sparse-tile blank tile is computed lazily on first sparse access
  (`sync.Once`); seed = first non-zero `TileByteCounts` entry, run
  through `InsertTables` → `FillFrame(luminance=1.0)`. Output
  byte-identical to Python's `Jpeg.fill_frame` on the same input.

### Retired

- **R5** (Philips TIFF) — landed end-to-end. `docs/deferred.md §7`
  has the v0.5 retirement audit + the three JIT-gate outcomes
  (T1 detection, T2 FillFrame determinism, T3 DICOM XML schema).

## [0.4.0] — 2026-04-26

NDPI completeness milestone. Output is **byte-identical to Python
opentile 0.20.0** on every sampled tile and every associated image we
expose, across all 7 fixtures in the parity oracle.

### Fixed

- **L12** — NDPI edge-tile OOB fill. Was misframed in v0.2 / v0.3 as
  "tjTransform CUSTOMFILTER non-determinism"; root cause re-diagnosed
  as a control-flow bug in `formats/ndpi/striped.go::Tile`. Pre-v0.4
  tried plain `Crop` first and silently returned mid-gray OOB fills
  (DC=0) on tiles where Crop succeeded despite extending past the
  image. Fix: dispatch geometry-first against image size, matching
  Python's `__need_fill_background` gate
  (`turbojpeg.py:839-863`). CMU-1 / OS-2 / Hamamatsu-1 NDPI fixtures
  regenerated; parity oracle's L12 `t.Logf` carve-out removed.
- **L17** — NDPI label `cropH` passes the full image height now,
  matching Python's `_crop_parameters[3] = page.shape[0]`. Pre-v0.4
  we floored the height to a whole-MCU multiple, dropping the last
  partial-MCU row. The pre-v0.4 deferred entry's "needs
  CropWithBackground" advice was wrong — libjpeg-turbo's
  `TJXOPT_PERFECT` accepts the partial last MCU row when the crop
  ends at the image edge.

### Added

- **L6 / R13** — NDPI Map pages (Magnification == -2.0) now surface
  as `AssociatedImage` entries with `Kind() == "map"`. Deliberate
  Go-side extension paralleling the v0.2 NDPI synthesized label
  (L14): upstream Python opentile chose not to surface Map pages
  even though tifffile classifies them as `series.name == 'Map'`
  one layer below.

### Deferred

- **R4** (SVS corrupt-edge reconstruct) and **R9** (JPEG 2000
  decode/encode) parked at
  [opentile-go#1](https://github.com/wsilabs/opentile-go/issues/1). None of
  our 5 local SVS slides exhibits the corrupt-edge bug; 12 tasks
  of new cgo (libopenjp2 + jpegturbo Decode/Encode) plus a Pillow
  byte-equivalent BILINEAR port plus reconstruct.go for a
  synthetic-fixture-only feature is speculation, not completeness.
  Issue captures the full upstream algorithm, dependency tree,
  byte-parity bar from the v0.4 T1 determinism gate, and trigger
  conditions.

## [0.3.0] — 2026-04-25

Polish milestone over v0.2. Closes the v0.2 review surface (16
limitations + 25+ reviewer suggestions). **Public API frozen** from
this point — every name in `go doc ./...` survives v0.3 → v0.4
unchanged unless explicitly versioned.

### Added

- `ErrTooManyIFDs` sentinel error (A1).
- `Formats() []Format` introspection helper (A3).
- `WithNDPISynthesizedLabel(bool)` opt-out for the Go-side NDPI label
  synthesis (N-5).
- `OpenFile` errors now include the path (A2).
- `Config.TileSize` zero-size semantics documented (A4).
- `opentile/opentiletest/` sibling package for test helpers, mirroring
  stdlib's `httptest` / `iotest` idiom (T1).
- New SVS fixtures: `scan_620_.svs` (270 MB Grundium full-walk) and
  `svs_40x_bigtiff.svs` (4.8 GB Grundium sampled).
- `Makefile` with `test`, `cover`, `parity`, `vet`, `bench` targets.
- `make cover` gate enforcing ≥80% coverage per package.

### Changed

- **Batched parity oracle runner** — one Python subprocess per slide
  rather than per request. Default sample raised from ~10 to ~100
  positions per level; full sweep on all 7 oracle slides is now
  under 10 seconds (~10× faster than v0.2).
- SVS classifier now ports tifffile's `_series_svs` algorithm
  (replaces v0.2's positional one).
- `internal/tiff/walkIFDs` bulk-reads each IFD body in one ReadAt,
  ~2-4× faster on multi-page slides (O1).

### Fixed

- **L1** — SVS `SoftwareLine` had a trailing `\r` (CRLF parsing
  fix in `formats/svs/metadata.go`).
- **L7 + L11** — derive MCU size from SOF instead of hardcoding
  16×16 across NDPI overview crop and SVS associated-image DRI.
- **L10** — SVS LZW label was returning only strip 0 of multi-strip
  labels; now decodes all strips, raster-concatenates, and
  re-encodes as a single LZW stream.
- **L18** — `ConcatenateScans` rejected `ColorspaceFix=true` when
  `JPEGTables` was empty; matches Python's gate now (skip splice +
  APP14 when tables absent — required for Grundium SVS).
- BigTIFF tile offsets widened to uint64 (was rejecting
  `unsupported type 16`).
- `ConcatenateScans` dropped EOI assertions to match upstream's
  unconditional `frame[-2:] = end_of_image()` overwrite.

### Documented (no behavior change)

- D1 — `decodeASCII` NUL-terminator tolerance.
- D2 — `decodeInline` `*byteReader` rationale.
- D3 — `Metadata.AcquisitionDateTime` `IsZero()` sentinel.
- I2 — `walkIFDs` overlapping-IFD detection limit.
- I7 — `ReplaceSOFDimensions` byte-scan invariant.
- N-6 — `CropWithBackground` chroma-DC=0 visual behavior.
- N-9 — NDPI sniff cross-cutting peek rationale.
- O2 — `int(e.Count)` 32-bit truncation note.

## [0.2.0] — 2026-04-21

Second functional milestone. Adds NDPI support (the second WSI
format), BigTIFF, associated images on both formats, and the Python
parity oracle infrastructure that has guided every release since.

### Added

- **Hamamatsu NDPI format** — striped + one-frame pyramid levels,
  including the 64-bit offset extension for slides > 4 GB.
  Associated images (overview + synthesized label).
  `ndpi.MetadataOf` for source-lens / focal-offset / scanner serial.
- **BigTIFF** support across `internal/tiff`, transparent to format
  packages.
- **SVS associated images** — label, overview, thumbnail surfaced
  via `Tiler.Associated()`.
- **`internal/jpeg`** — pure-Go marker library with `ConcatenateScans`
  byte-identical to Python opentile's `jpeg.concatenate_scans`,
  plus `InsertTablesAndAPP14`, `NDPIStripeJPEGHeader`, `LumaDCQuant`
  / `LuminanceToDCCoefficient`.
- **`internal/jpegturbo`** — cgo wrapper over libjpeg-turbo for
  lossless MCU-aligned crop with CUSTOMFILTER-driven white-fill OOB
  for edge tiles. Builds without cgo via `-tags nocgo` (returns
  `ErrCGORequired`).
- **Python parity oracle** under `//go:build parity`
  (`tests/oracle/`), byte-comparing every `Level.Tile` and
  `Associated.Bytes` against Python opentile 0.20.0 across all 5
  sample slides.

### Architecture invariants

- Format-specific quirks live in format packages, not `internal/tiff`.
- cgo narrowly scoped to `internal/jpegturbo/`.
- Lock-free hot path for metadata; `Tile()` is concurrent-safe.
- Parity with upstream is the correctness bar.

## [0.1.0] — 2026-04-19

Initial functional milestone. Aperio SVS tiled-level passthrough.

### Added

- SVS pyramid levels (JPEG and JPEG 2000 compressions).
- TIFF parser in `internal/tiff` (classic TIFF only at this point).
- Public `Tiler` / `Level` / `AssociatedImage` interfaces.
- Three real-slide fixtures: CMU-1-Small-Region.svs, CMU-1.svs (JPEG),
  JP2K-33003-1.svs (JP2K passthrough).

