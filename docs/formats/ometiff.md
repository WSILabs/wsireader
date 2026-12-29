# OME-TIFF

The Open Microscopy Environment's TIFF dialect, written by Bio-Formats and most QuPath / OMERO / ImageJ exports. File extension `.ome.tiff` (or `.ome.tif`). Common in research microscopy and as an interchange format from clinical scanners.

## Format basics

- **TIFF dialect**: classic TIFF or BigTIFF (the latter is dominant for WSI).
- **Detection**: page 0 `ImageDescription`'s last 10 characters, after stripping trailing whitespace, end with `OME>` (i.e., the closing tag of the `<OME>` root element). Direct port of tifffile's `is_ome` predicate (`tifffile.py:10125-10129`).
- **Pyramid layout**: TIFF SubIFDs (tag 330) of the base page rather than top-level IFDs (the SVS / NDPI / Philips pattern). For each main-pyramid Image, the top-level IFD is L0; SubIFDs are L1..LN.
- **Multi-image**: a single OME-TIFF file can carry multiple main pyramids (e.g., `Leica-2.ome.tiff` carries 4). Bio-Formats writes them all; wsireader exposes them all via `s.Pyramids()`.
- **Channels**: a fluorescence Image stores each channel as its own grayscale directory with its own SubIFD pyramid (LuCa-7color: 5 channels, 8-bit; XT375: 22 channels, 16-bit). wsireader reads 8-bit channels (#42 step 1) and 16-bit channels (#42 step 2) as one pyramid with a plane per channel; see [Channels as planes](#channels-as-planes) and [16-bit channels](#16-bit-channels).
- **Compression**: JPEG (the brightfield samples: CMU, Leica), LZW (LuCa-7color's channels, tiles and strips) and Deflate (XT375's 16-bit channel tiles). Uncompressed data is read too. wsitools' archives written with `--allow-nonconformant` store levels in WebP (50001), JPEG XL (50002), AVIF (60001) or HTJ2K (60003); they are read as generic TIFF reads them (since #195). `Validate` warns (`nonstandard-compression`) on each such level, which OpenSlide and Bio-Formats refuse (#198).
- **Metadata**: an OME-XML document in page 0's `ImageDescription`, namespace `http://www.openmicroscopy.org/Schemas/OME/2016-06`. Each `<Image Name="...">` has a `<Pixels>` child carrying `PhysicalSizeX/Y` (in `PhysicalSizeX/YUnit`, µm when absent), `SizeX/Y/C/Z/T`, `DimensionOrder`, `Type` (a channel Image must be `uint8` or `uint16`), `SignificantBits`, `<Channel>` elements (`Name`, `Color`) and `<TiffData>` elements mapping planes to directories.

## Specification grounding (normative)

Distilled from the [OME-TIFF specification](https://ome-model.readthedocs.io/en/stable/ome-tiff/specification.html) and the [OME 2016-06 XSD](https://www.openmicroscopy.org/Schemas/OME/2016-06/ome.xsd) (© the Open Microscopy Environment, CC-BY 4.0). These are the spec rules the reader relies on; the writer side (wsitools `convert --to ome-tiff`) keeps a fuller normative excerpt at `wsitools/docs/references/ome-tiff-spec-notes.md`, which cites this reader as its round-trip reference.

- **Sub-resolution (pyramid) IFDs.** Sub-resolutions are referenced from the full-resolution IFD via the **SubIFDs tag (330)**, ordered **largest → smallest**. They must appear **neither** in the primary IFD chain **nor** in any OME-XML `<TiffData>` element — so a `<TiffData IFD=…>` index always counts only top-level IFDs, never sub-resolutions (this is what makes the multi-Z IFD addressing below well-defined). Each sub-resolution **should** set **bit 0 of NewSubFileType (254)** to 1 (full-res L0 = 0); sub-resolutions may use a different compression than the full-res plane. Our traversal reaches them via `tiff.Page.SubIFDOffsets()` and keys off SubIFD *presence* and order, not the NewSubFileType bit.
- **OME-XML storage.** The XML lives in **ImageDescription (270) of the first IFD**, UTF-8 encoded, trimmed-ending in `OME>` (the `is_ome` detection above). Writers prepend a recommended warning-comment preamble; it carries no semantics for reading.
- **Associated-image classification is a reader convention, not spec.** The OME-TIFF spec does **not** define `label` / `macro` / `thumbnail`. Treating an `<Image>` whose trimmed `Name` matches one of those as an associated image, and any other Name (including empty) as a main pyramid, is the Bio-Formats convention, implemented in `series.go classifyImages`. wsireader matches case-insensitively and also takes `overview` as the overview (macro) image, since Bio-Formats names LuCa-7color's images `thumbnail`, `Overview` and `Label` (#42). Upstream opentile matches the lowercase names exactly.
- **`<TiffData>` maps planes to directories.** Its `IFD`, `FirstC` / `FirstZ` / `FirstT` and `PlaneCount` attributes bind a run of planes, numbered in `DimensionOrder`, to consecutive top-level IFDs. wsireader reads each Image from its lowest `<TiffData IFD>` (by position when none gives one) and a channel's directory from the same map, as tifffile does (see [Channels as planes](#channels-as-planes)).

## What's supported

| Capability | Status | Notes |
|---|---|---|
| Tiled pyramid levels | ✅ | Tile bytes are self-contained — OME doesn't carry shared JPEGTables on either of our fixtures, so no splice needed (verified per the v0.6 T5 audit) |
| OneFrame (non-tiled) levels | ✅ | Mixed tiled/non-tiled within a pyramid. L0/L1 typically tiled; L2+ typically OneFrame. A single-strip JPEG level goes through the shared `internal/oneframe` package (factored from NDPI in v0.6) |
| Non-tiled levels in several JPEG strips | ✅ since v0.78 (#60) | Bio-Formats' small levels in Leica-1/-2: planar, one 1-component JPEG per row per plane. Every strip is decoded and the level assembled (pixel-identical to tifffile on every such level); `Tile` re-encodes JPEG q95, `TileLocation` reports `ErrTileNotStored`. Upstream opentile reads strip 0 only — one row over gray — and so did wsireader before (deviation: `docs/deferred.md` §1a) |
| Non-tiled levels in LZW / Deflate / uncompressed strips | ✅ (#42) | LuCa-7color's levels 3–5 and every level of retina_large, one row per strip. Assembled on first use, kept in a cache within the memory budget, and served as virtual tiles; `Tile` re-encodes the crop losslessly as LZW. See [Stripped raw levels](#stripped-raw-levels) |
| Fluorescence channels, 8-bit, one directory per channel | ✅ (#42 step 1) | One pyramid, one Gray8 plane per channel, with the channel's name and color. Every plane and level of LuCa-7color equals tifffile. See [Channels as planes](#channels-as-planes) |
| Fluorescence channels, 16-bit, one directory per channel | ✅ (#42 step 2) | One pyramid, one Gray16 plane per channel (little-endian `uint16`). Tiled levels in LZW, Deflate or uncompressed, in a little-endian file, without a predictor. Every tile of every channel and level of XT375 (968) equals tifffile. See [16-bit channels](#16-bit-channels) |
| Focal planes (Z), one directory per (channel, focal plane) | ✅ (#42 step 5) | One pyramid, one plane per (channel, focal plane), offsets from `PhysicalSizeZ` (without it, spacing unknown and offsets 0, #125), the middle plane nominal. Every plane and level of retina_large (2 × 64 planes, and Imaris' 2 × 32 second Image) equals tifffile. See [Focal planes](#focal-planes) |
| RGB focal planes (brightfield Z), one 3-sample directory per focal plane | ✅ (#122) | One pyramid, one RGB plane per focal plane, offsets from `PhysicalSizeZ` (without it, spacing unknown and offsets 0, #125), the middle plane nominal. Every tile and level of Bio-Formats' OME-TIFF of the DICOM Z-stack crop equals tifffile, and DICOM where Bio-Formats copied the tiles. See [RGB focal planes](#rgb-focal-planes) |
| Palette channel directories whose ColorMap is an intensity ramp | ✅ (#42 step 5) | Read as Gray8 indices; the palette only tints the channel. See [Focal planes](#focal-planes) |
| SubIFD-based pyramid traversal | ✅ via `internal/tiff.Page.SubIFDOffsets()` + `tiff.File.PageAtOffset()` (added in v0.6) |
| Multi-image files | ✅ | All main pyramids exposed via `s.Pyramids()`. Single-image files (Leica-1) return a one-element slice; multi-image files (Leica-2) return N |
| OME Image → TIFF directory | ✅ by `<TiffData IFD>` (#42) | Each Image is read from its lowest `<TiffData IFD>`, falling back to its position when no TiffData gives one. Upstream opentile maps by position, which is the same on every brightfield file we hold (IFD = position), but wrong once an Image takes several directories: LuCa-7color's five channel planes are IFDs 0–4, so its thumbnail is IFD 5, not 1 |
| Associated macro / label / thumbnail | ✅ | Names match case-insensitively; `macro` or `overview` is the overview. `Bytes()`: single-strip raw bytes (no splice on our fixtures); multi-strip planar pages give strip 0 only, matching upstream. `Decode()`: every strip, chunky or planar, or every JPEG tile (#122). See [Planar associated images](#planar-associated-images) and [Tiled associated images](#tiled-associated-images) |
| BigTIFF | ✅ (both fixtures are BigTIFF) |
| OME-XML metadata | ✅ via `ometiff.MetadataOf(t)` — exposes PhysicalSize per Image |
| `PhysicalSizeX/Y` in units other than µm | ✅ | Converted to µm for `Metadata.MPP` and, since #122, for `Level.MPP`, which took the number as µm before: Bio-Formats writes mm for a DICOM source (1000× too small), while every earlier sample gave µm |

## Channels as planes

Since #42 step 1, an OME Image whose channels are stored as separate
1-sample 8-bit directories, with `SizeT` = 1, opens as **one pyramid with
one plane per channel**; since #42 step 2, 16-bit directories do too (see
[16-bit channels](#16-bit-channels)), and since step 5, an Image of several
focal planes opens with one plane per (channel, focal plane) (see
[Focal planes](#focal-planes)). The 8-bit sample is
LuCa-7color (2.09 GB, CC BY 4.0): five channels (DAPI, FITC, CY3, Texas
Red, CY5), each a top-level IFD of 512 × 512 LZW tiles with levels 1–5 in
its SubIFDs.

- **Counting channel planes.** Channel planes are `SizeC` over the base
  directory's samples per pixel, not the `<Channel>` count, so brightfield
  RGB stays one plane however its `<Channel>` elements describe it
  (CMU-1-Small-Region.ome.tiff lists three 1-sample Channels for one RGB
  directory).
- **Channels.** `pyr.Channels[c]` carries the `<Channel Name>` and `Color`,
  `Samples` 1, `BitsStored` (the directories' bits, 8 or 16, or
  `SignificantBits` when the OME gives one that fits) and `Component` -1.
  Without Z, `pyr.FocalPlanes` holds one plane at offset 0. `pyr.Plane(c,
  0)` is channel `c`, with that channel's IFD and SubIFDs as its levels, and
  `s.Default()` is channel 0.
- **Color.** `<Channel Color>` is a signed 32-bit RGBA integer with red in
  the top byte; the alpha byte is ignored. LuCa's 65535 is blue (0, 0,
  255), 16711935 green, −65281 yellow, −8388353 orange (255, 128, 0) and
  −16776961 red. Without `Color`, `Channel.Color` is nil and
  `DisplayDefaults` uses a fixed palette.
- **Planes to directories.** Planes are numbered in `DimensionOrder` after
  X and Y, first letter fastest. Each `<TiffData>` maps `PlaneCount` planes,
  from the one at (`FirstC`, `FirstZ`, `FirstT`), to consecutive top-level
  directories from `IFD`. Without `PlaneCount` (or the older `NumPlanes`),
  it maps one plane when it gives an `IFD`, else every plane from its
  first. A later `<TiffData>` overrides an earlier one. These are tifffile's
  rules. A plane that no `<TiffData>` maps refuses the open.
- **Every directory is checked.** Each channel's base directory and every
  SubIFD level must hold one 8- or 16-bit unsigned sample with black as
  zero (PhotometricInterpretation 1), or an 8-bit palette of intensities
  (see [Focal planes](#focal-planes)), every plane and level of an Image
  with the same bit depth. A directory without `BitsPerSample` counts as 1,
  the TIFF default, and is refused (step 1 took it as 8). Anything else, an
  indexed-color palette included, refuses the open. Every level is checked
  before any is built.
- **Pixels.** An 8-bit channel plane's native format is `decoder.Gray8`,
  and it also reads as RGB8 or RGBA8 (gray replicated). Pixels outside the
  image read 0. `WithSRGB` is a no-op on it. Raw tiles are the channel's
  stored LZW tiles, and `TileLocation` points at them, except on stripped
  levels (below).
- **Display.** `Pyramid.DisplayDefaults`, `Pyramid.RenderComposite` and
  the composite thumbnail work on any pyramid of Gray8 or Gray16 channels;
  see the README's "Fluorescence channels".
- **Still refused,** with an error wrapping `ErrUnsupportedFormat` that
  names what is missing: more than one time point ("wsireader has no time
  axis"), the focal-plane layouts listed under [Focal planes](#focal-planes),
  pixel types other than `uint8` and `uint16`, channels of more than one
  sample stored as separate planes, planes in another file (a
  `<TiffData><UUID>` naming another file), and the 16-bit layouts listed
  under [16-bit channels](#16-bit-channels).
- **Verified:** every plane and level of LuCa-7color equals tifffile
  2026.12.12 exactly: the public crop `ome-tiff/LuCa-7color_crop.ome.tiff`
  in full, the original sampled. Reading plane A then plane B through the
  same caches returns B's pixels, sequentially and concurrently.

### 16-bit channels

Since #42 step 2, channel directories may hold 16-bit unsigned samples. The
sample is XT375 (682 MB, Zenodo 19355873, CC BY 4.0, written by `palom
2025.7.1`): 22 named channels without colors, 5712 × 4779 at 0.65 µm/px.
Each channel is a top-level IFD of a little-endian BigTIFF, one sample,
BlackIsZero, Deflate, predictor 1, in 1024 × 1024 tiles, with levels 1–3
in its SubIFDs. One `<TiffData IFD="0" PlaneCount="22">` maps the channels.
Before step 2 it was refused at open.

- **What opens:** 16-bit channel directories, at every level, in LZW,
  Deflate or uncompressed **tiles**, in a **little-endian** file, without a
  predictor. The OME `Type` is `uint16`.
- **Channels.** `BitsStored` is `SignificantBits` when the OME gives one
  from 9 to 16, else 16 (XT375 gives none).
- **Pixels.** The native format is `decoder.Gray16`: one little-endian
  `uint16` per pixel, in the file's units. It also reads as RGB16 (gray
  replicated). 16 → 8 bits fails with `decoder.ErrUnsupportedPixelFormat`:
  the composite is the way to 8-bit display pixels. Scaled reads, strips
  and thumbnails resample the 16-bit samples, computed wide and clamped to
  65,535. Pixels outside the image read 0. A decoded edge tile is the full
  stored tile; XT375's writer pads it with 0. Raw tiles are the stored
  tiles, at tifffile's offsets.
- **Display.** Windows are in stored 16-bit units. `DisplayDefaults` takes
  `Start` and `End` from the 0.1st and 99.9th percentiles of the coarsest
  level, as for 8-bit, and `Min` and `Max` from that level's actual
  minimum and maximum: XT375 reaches 65,074, but its 99.9th percentiles
  run from 406 to 16,095 across channels. The composite thumbnail of 22
  channels uses `CombineMax` (`Pyramid.ThumbnailCombine`: added, they were
  98% white).
- **Refused** at open, each with an error that names what is missing, until
  a sample needs it (#42): 16-bit samples in a big-endian file, Predictor 2
  on 16-bit samples, 16-bit stripped levels, channels of different bit
  depths, and `SignificantBits` of 8 or fewer in 16-bit channels (the plane
  would read as Gray8 from 16-bit samples). Tiny synthetic files cover the
  first four (`testdata/make_16bit_refusals.py`).
- **Verified:** every tile of every channel and level of XT375 (968 tiles)
  equals tifffile 2026.12.12 bit for bit (local only). In CI, the public
  crop `ome-tiff/XT375_crop.ome.tif` (wsi-fixtures v13: 1200 × 1304, every
  level cut from the real file with its structure kept) checks composites
  and display defaults against a NumPy reference, and the C API and Python
  reads against the Go library and tifffile.

### Focal planes

Since #42 step 5, an Image of several focal planes (`SizeZ` > 1) opens as
one pyramid with a plane per (channel, focal plane): `pyr.Plane(c, z)`.
The sample is retina_large (225 MB, OME sample data, CC BY 4.0): a confocal
stack of a retina, 2 unnamed channels (OME colors red and green) × 64
planes 0.2 µm apart, 2048 × 1567 at 0.023 µm/px, converted by Bio-Formats
6.0.0-rc1 from an Imaris file. It is microscopy, not a slide scan, but the
one Z sample we hold. Before step 5 it was refused at open.

- **Layout.** A classic TIFF of 192 top-level directories: Image 0's 128
  planes in `XYZCT` order (directory = 64 × channel + z), each with 2
  SubIFD levels; then Image 1, Imaris' own second resolution level, 2 × 32
  planes at 256 × 195 (half the planes, PhysicalSizeZ 0.4 µm), no SubIFDs.
  Every directory and SubIFD is a **palette** image (below) in Deflate
  strips of one row. Image 1 is a second pyramid: the file gives it as a
  separate OME Image, and its Z sampling differs, so it can't be a level of
  Image 0.
- **Planes to directories.** As for channels: each `<TiffData>` maps planes
  in `DimensionOrder` (XYZCT and XYCZT alike), and a plane no `<TiffData>`
  maps refuses the open. `pyr.Planes` lists them channel by channel, focal
  plane by focal plane.
- **Focal planes.** `pyr.FocalPlanes[z].OffsetMicrons` is `(z − nominal) ×
  PhysicalSizeZ` (in µm, converted from `PhysicalSizeZUnit`): −6.2 … +6.4
  µm on retina_large, carrying the file's own float (0.19999999999999998).
  `<Plane PositionZ>` isn't read; no sample has `<Plane>` elements.
- **Spacing unknown (#125).** `PhysicalSizeZ` is optional in the schema, and
  Bio-Formats writes none when it converts a DICOM Z-stack. Without it the
  planes' order is known but not their spacing: the Z-stack opens with
  `pyr.FocalPlaneSpacingUnknown` set (C `focal_plane_spacing_unknown`,
  JSON `"focal_plane_spacing_unknown"`, Python
  `Pyramid.focal_plane_spacing_unknown`) and every `OffsetMicrons` 0, which
  means nothing then: tell planes apart by `Z`. A writer that needs the
  spacing, such as DICOM's Spacing Between Slices, must refuse or ask for
  it. A `PhysicalSizeZ` the file gives must still be usable (below).
- **Direction (#104): assumed, not stated.** wsireader takes a higher Z
  index as farther from the glass, so offsets grow toward the coverslip,
  the direction DICOM defines (see `FocalPlane`). OME gives Z no physical
  direction (OME schema 2016-06):
  - `TheZ` is an index, "numbered from 0".
  - `PositionZ` is "the Z position of the stage", with no origin or sign.
  - `PhysicalSizeZ` must be positive.
  - `DimensionOrder` describes storage only.

  An OME developer wrote in 2016 that "the Z origin isn't clearly defined
  in the formal specification". The assumption matches Bio-Formats
  (v9.0.0) converting between DICOM and OME:
  - Its DICOM reader makes Z 0 the first focal plane of a TILED_FULL image,
    the one nearest the glass, and sets neither `PositionZ` nor
    `PhysicalSizeZ` for whole-slide images.
  - Its DICOM writer writes Z 0 as the first focal plane.
  - Its OME-TIFF reader and writer keep Z in file order and pass
    `PositionZ` through.

  Measured since (#122): Bio-Formats 9.0.0's OME-TIFF of the DICOM Z-stack
  crop stores DICOM plane z as its Z z (every level-0 tile matches by its
  bytes, at its position) and writes no `PhysicalSizeZ`. So a DICOM
  Z-stack written to OME-TIFF in frame order keeps its plane order through
  wsireader and Bio-Formats alike; its spacing is lost, and it opens with
  the spacing unknown (#125). An OME-TIFF stack stored the
  other way, nearest the coverslip first, reads with its offsets reversed,
  and nothing in the file says so. Bio-Formats keeps other formats' Z in
  file order (NDPI, CZI, VSI, SCN; it reorders only BIF's near and far
  planes), so their conversions carry the vendor's order, whose direction
  is unknown. Which way retina_large runs is unknown.
- **The nominal plane** is the middle one, `(SizeZ − 1) / 2` (31 of 64;
  the lower middle when `SizeZ` is even). OME marks no plane in focus, so
  this is a convention, BIF's (decided 2026-12-16): `s.Default()`, the
  composite thumbnail and `DisplayDefaults(pyr.NominalFocalPlane)` start
  there. Plane 0 would have been the file's order, but retina_large's red
  channel is all zero there (its signal starts near plane 8 and peaks near
  20).
- **Palette planes.** A directory with PhotometricInterpretation 3 is read
  when its samples are intensities: 8-bit, and a ColorMap that maps every
  index to itself in each component it lights (index × 256 or index × 257,
  which is the index again in 8 bits) and leaves the other components 0 at
  every index. retina_large's channel 0 has red = index × 256, channel 1
  the same in green, on every directory and SubIFD, matching the OME
  colors. The plane reads as Gray8, the stored indices; the tint is left to
  `Channel.Color`. Any other palette is indexed color and refused, as are
  palettes of 16-bit samples. Bio-Formats likewise exposes such planes as
  indices plus a lookup table.
- **Tile size.** retina_large stores every level in strips, so it has no
  tile size of its own: a channel or Z pyramid stored only in strips gets
  virtual tiles of the caller's `WithTileSize`, else 512 × 512 (NDPI's
  default). See [Stripped raw levels](#stripped-raw-levels).
- **Display.** `DisplayDefaults(z)` computes each channel's window from the
  coarsest level of that focal plane; at a plane where a channel is all
  zero its window is 0–1. Composites combine the channels of one focal
  plane; there is no projection through Z.
- **Refused** at open, naming what is missing, until a sample needs it:
  focal planes whose `PhysicalSizeZ` is given but isn't finite and
  positive, or with a `PhysicalSizeZUnit` that isn't converted to µm
  (pixel, Å, …: X and Y take such a unit as µm, which would make Z offsets
  wrong), focal planes of other than 1 or 3 samples per directory,
  channels × focal planes without a `DimensionOrder`, and time points (no
  time axis). A Z-stack without `PhysicalSizeZ` was refused until #125
  (decided 2026-12-20 in #122, while `FocalPlane` couldn't say its offsets
  were unknown); it now opens with its spacing unknown. An Image claiming more
  planes than the file has top-level directories is refused before
  anything is allocated for them. Tiny synthetic files
  (`testdata/make_zstack.py`) cover Z with gray and palette planes, XYCZT
  mapped by one bare `<TiffData/>`, palettes in tiles, a strip-only Z
  pyramid after a tiled one, and the indexed-palette and 2^46-plane
  refusals.
- **Verified:** every tile (at 512 and 200 px) and every whole level of
  every plane of both pyramids of retina_large equals tifffile 2026.12.12
  (3,200 and 15,680 hashes); `DisplayDefaults` and level-0 composites at 4
  focal planes of each pyramid equal a NumPy reference. In CI, the public
  crop `ome-tiff/retina_large_crop.ome.tiff` (wsi-fixtures v15: 576 × 384,
  every plane and level cut from the real file with its structure kept)
  checks the same, and the C API and Python reads.

### RGB focal planes

Since #122, an RGB Image of several focal planes (`SizeZ` > 1, one 3-sample
directory per focal plane) opens as one pyramid with one RGB plane per
focal plane: `pyr.Plane(0, z)`. Each plane reads as a brightfield pyramid
does (one RGB channel, `RGB8`); offsets and the nominal plane are as for
gray focal planes above. wsitools writes this layout for a brightfield
Z-stack (`convert --to ome-tiff --z all`).

The sample is Bio-Formats 9.0.0's conversion of the DICOM Z-stack crop
(`dicom/3DHISTECH-ZSTACK-crop`: 5 planes 1 µm apart, 8192 × 4096, and its
EDF image):

    bfconvert -noflat -precompressed -compression JPEG -tilex 1024 -tiley 1024 <crop>.dcm out.ome.tiff

- **Layout.** Image 0 (`VOLUME`, `SizeC` 3, `SizeZ` 5, `XYCZT`, one
  `<Channel SamplesPerPixel="3">`) has one top-level directory per focal
  plane, each with 9 SubIFD levels, one `<TiffData FirstZ IFD>` per plane.
  Then the overview, the label, Image 3 (the EDF image, also named
  `VOLUME`, one plane) and the thumbnail. Tiles are JPEG, photometric
  YCbCr, without JPEGTables. It opens as two pyramids, the Z-stack first
  (so `s.Default()` is its middle plane), then the EDF image; OME has no
  EDF flag, so `ExtendedDepthOfField` is false on both.
- **No `PhysicalSizeZ`.** Bio-Formats writes none for a DICOM source, and
  the spacing survives only in its original-metadata annotation, where the
  two `VOLUME` images' keys overwrite each other (it says EDF YES and 1
  focal plane). So the file as written opens with its spacing unknown
  (#125); the test copy has `PhysicalSizeZ="0.001" PhysicalSizeZUnit="mm"`
  added to Image 0 with Bio-Formats' `tiffcomment`, so that its offsets
  can be checked against DICOM's.
- **Tiles.** Levels 0–2 are the DICOM frames copied verbatim, plus 8 bytes
  after each EOI: the next DICOM item's header (`FFFE,E000` and a length),
  which decoders ignore and `Tile` returns as stored. Bio-Formats decoded
  and re-encoded the smaller levels, one tile each.
- **Associated images** are in JPEG tiles too (see
  [Tiled associated images](#tiled-associated-images)). Its thumbnail is
  mostly black: Bio-Formats takes the size 3DHISTECH's Total Pixel Matrix
  claims (2024 × 896 for an 896 × 2024 frame, #87) and fills only the
  frame's top 896 × 896. wsireader reads it as stored.
- **Refused** at open, naming the plane and level: a plane directory that
  isn't 3 unsigned 8-bit samples (a gray plane among RGB ones, 16-bit or
  RGBA planes) and focal planes of 4 or more samples. RGB focal planes
  stored only in strips (no sample) follow a brightfield Image's rule, not
  the gray planes' virtual tiles: refused unless an earlier pyramid is
  tiled.
- **Verified:** every raw tile and every decoded level of every plane of
  both pyramids, and each associated image, equal tifffile 2026.12.12
  (imagecodecs, libjpeg-turbo 3.2.1); plane z decodes identically to the
  DICOM series' plane z at levels 0–2, so Bio-Formats kept DICOM's order
  from the glass. Synthetic files (`testdata/make_rgb_zstack.py`) cover the
  refusals and a tiled label cut at both edges.

## Edge tile semantics

Tiles (in tiled SubIFD pyramids) are stored at full `TileSize` regardless of position; right-edge and bottom-edge tiles include padding bytes in the unused region (the TIFF tile format stores them this way). The OneFrame fallback path operates on full-page frames, so the same padding semantics apply when synthetic tile boundaries don't align with the underlying frame. wsireader returns the bytes verbatim per the byte-passthrough invariant. Consumers should clip rendered output to the meaningful sub-rect:

```go
contentW := min(ts.W, sz.W - x*ts.W)
contentH := min(ts.H, sz.H - y*ts.H)
```

Matches upstream Python opentile. SZI/DZI is the exception — its readers return border-sized tiles per spec; see `docs/formats/szi.md`.

## Empty tiles

A tile of a tiled level whose offset and byte count are both 0 is empty (#138): the raw reads and the location return `ErrSparseTile`, and region reads fill the tile with background (white on an RGB plane, 0 on a channel). A byte count of 0 at another offset is `ErrCorruptTile`. The details are in [generictiff.md](generictiff.md#empty-tiles). Stripped and one-frame levels are unchanged.

## Strip-based (non-tiled) levels — the OneFrame boundary

The reader dispatches **per page** on `TileWidth`: a page with `TileWidth` → `tiledImage`; a page without, stored as several JPEG strips (#60) or as LZW / Deflate / uncompressed strips (#42) → `striplevel.Level` (`internal/striplevel`); any other page without → `internal/oneframe.Image`. So a pyramid may mix tiled and strip-based levels, and strip-based levels read fine — within two boundaries worth knowing:

- **`internal/oneframe` is JPEG-only**, and serves a tile by decoding the **entire level** to a padded full-frame JPEG (cached per level) and lossless-cropping the tile out of it. That is cheap for small upper levels (the usual OneFrame case) but **decodes the whole frame to serve one tile** — expensive for a large strip-based *base* level. It takes single-strip JPEG levels; multi-strip JPEG and raw strip levels go to `striplevel.Level` instead.
- **The OneFrame and strip tile size is derived from the first main pyramid's base `TileWidth`** (mirroring upstream's `defaultOneFrameTileSize`), or from the pyramid's own base when the first one's isn't tiled. Consequently a *mixed* file — **tiled base + strip-based SubIFD levels** — is readable, but a **pure strip-based brightfield pyramid (non-tiled base page, and no tiled first pyramid to take a tile size from) is rejected at `Open`** with *"base page has no TileWidth — cannot default OneFrame tile size"*. This is an intentional, pinned boundary, not a silent failure. Since #42 step 5 a **channel or Z pyramid** stored only in strips (retina_large) opens instead, wherever it sits in the file, with the caller's `WithTileSize` or 512 × 512 (`stripTileSize`): its levels are all raw strips, which `striplevel.Level` assembles, and no brightfield sample of this kind exists to say how one should open.

Both paths are covered end-to-end by a synthetic in-tree fixture in `ometiff_strip_oneframe_test.go` (`TestOMEStripBasedOneFrameLevel` for the mixed/readable case, `TestOMEStripOnlyBaseRejected` for the boundary).

**Bare (non-OME) strip-only TIFF** is a separate, deliberate non-goal: `internal/tiff.ClassifyPyramid` routes non-tiled IFDs to "Others" and requires at least one tiled level, so a plain strip-only TIFF returns `ErrUnsupportedFormat`. Strip IFDs are consumed only as *associated* images, never as pyramid levels. wsireader is a tile reader; reading strip-only TIFFs as pyramids is YAGNI.

### Stripped raw levels

LuCa-7color stores levels 3–5 of each channel as LZW strips of one row each
(level 3: 4,320 strips). Since #42 step 1, a non-tiled level stored as
uncompressed, LZW or Deflate strips goes through `striplevel.Level`, as JPEG strip
levels do (#60). It takes 8-bit unsigned samples, either one (black as
zero, or a palette of intensities as in [Focal planes](#focal-planes)) or
three interleaved RGB, with Predictor 1 or 2 and any `RowsPerStrip`. Other raw strip pages, such as planar RGB or other bit
depths, keep the one-frame path, which reads only JPEG. A 16-bit channel
level in strips is refused at open (#42 step 2; no sample has one).

- **Assembled on first use, cached.** The level is decoded and assembled
  on first use, in its stored samples (Gray8 or RGB8), and served as
  virtual tiles at the pyramid's tile size (512 × 512 on LuCa). Decoded
  reads crop the assembled pixels exactly. An assembled level is capped at
  512 MiB, so a corrupt file can't make the reader allocate without limit.
- **Within the memory budget.** A slide's assembled levels share one
  least-recently-used cache of 1/4 of `WithMemoryBudget` (256 MiB at the
  default 1 GiB); an evicted level is assembled again when next read, and a
  level larger than the cache is kept alone. Until step 5 each level kept
  its pixels while the slide was open, fine for LuCa's stripped levels (88
  MB over 5 channels) and Leica-2's (48.5 MB), which still fit whole, but
  538 MB for retina_large's 128 planes. A composite reads every channel's
  level at once, so a budget too small for them all makes each read
  assemble them again (LuCa's 5 level-3 channels, 67.5 MB, need a budget of
  about 260 MiB).
- **Raw tiles are re-encoded losslessly.** The stored strips can't be cut
  into tiles as they are, so `Level.Tile` returns the tile as TIFF LZW: the
  crop, padded to the full tile with 0 on a gray level and white on an RGB
  one. The level reports `CompressionLZW`, and a tile decodes to exactly
  the padded crop.
- **No tile locations.** `TileLocation` returns `ErrTileNotStored`, since no
  stored bytes are the tile.

## Planar associated images

Associated images can be stored with PlanarConfiguration 2: every strip of
sample plane 0, then plane 1, and so on. LuCa-7color's thumbnail (195 ×
270), Overview (2090 × 4036) and Label (522 × 450) are RGB, planar, LZW, one
row per strip.

- **`Decode`** reads every strip: each plane's strips in turn, the
  predictor reversed within the plane, then the planes interleaved
  (`internal/tiffstrip`). LuCa's three images equal tifffile's. Leica's
  planar JPEG macro, one 1-component JPEG per plane and row, is reassembled
  per channel as before.
- **`Bytes()`** on a multi-strip planar page returns strip 0 only, as
  upstream opentile does (deviation table below).
- **`Encoding`** reports `ok=false`: `AssociatedEncoding` has no
  PlanarConfiguration, so the strips would be re-emitted as interleaved.
- The generic-TIFF reader and DICOM native associated images (Planar
  Configuration 1) decode planar images the same way.

## Tiled associated images

Bio-Formats stores the label, overview and thumbnail in tiles when it
writes a tiled OME-TIFF (`bfconvert -tilex`; the sample is its conversion
of the DICOM Z-stack crop, #122: 1024 × 1024 JPEG tiles, the thumbnail
1024 × 896). Before #122 the reader read associated images from strips
only, and the whole file failed to open.

- **`Decode`** reads every JPEG tile (splicing JPEGTables when the page has
  them), places it row by row and cuts the right and bottom tiles at the
  image's size. All three of the sample's images equal tifffile's. Tiles in
  other codecs fail `Decode` until a sample has them.
- **`Bytes()`** returns an error: the image is several JPEGs, not one
  stream. `Validate` skips its marker walk, as for other images without one.
- **`Encoding`** reports `ok=false` (no strips to re-emit).

## What's not supported

| Capability | Status | Why |
|---|---|---|
| 16-bit channels in a big-endian file, with Predictor 2, or in stripped levels | ❌ refused | No sample has them (XT375 is little-endian, predictor 1, tiled). Each fails at open with an error wrapping `ErrUnsupportedFormat` that names it ("16-bit samples in a big-endian file", "Predictor 2 on 16-bit samples", "16-bit stripped level": "not supported until a sample needs it (#42)") |
| Channels of different bit depths | ❌ refused | Every plane and level of an Image must have the same bit depth ("16 bits per sample where the first plane has 8") |
| `SignificantBits` ≤ 8 in 16-bit channels | ❌ refused | The plane would read as Gray8 from 16-bit samples; no sample needs it |
| Pixel types other than uint8 and uint16 | ❌ refused for channel Images | Float and signed types are valid OME-XML; no sample needs them. Our brightfield fixtures are all uint8 |
| Focal planes whose given `PhysicalSizeZ` isn't finite and positive or is in an unconverted unit, of other than 1 or 3 samples, or across channels without a `DimensionOrder` | ❌ refused | Each fails at open naming it (#42). Without `PhysicalSizeZ` (Bio-Formats' DICOM conversions) a Z-stack opens with its spacing unknown (#125). See [Focal planes](#focal-planes) |
| RGB focal planes stored only in strips | ❌ as brightfield | No sample. They follow a brightfield Image's rule (refused unless an earlier pyramid is tiled), not the gray planes' virtual tiles (#122) |
| `<Plane PositionZ>` | ❌ not read | Offsets come from `PhysicalSizeZ`; no sample has `<Plane>` elements |
| Time points (T) | ❌ refused | "wsireader has no time axis" (#42) |
| Indexed-color palettes; palettes of 16-bit samples | ❌ refused | A palette is read only when its ColorMap is an 8-bit intensity ramp (retina_large's). Other palettes' indices aren't intensities |
| JPEG or JPEG 2000 channels | ❌ refused | A 1-component JPEG decodes to Gray8 since #42 step 3 (Leica SCN stores its channels so), but no OME sample has JPEG channels, so they stay refused until one does. JPEG 2000 channels come with DICOM (step 4) |
| One gray sample per pixel in a single-directory Image (LZW, Deflate or uncompressed) | ❌ refused | Without channel information it would be read as RGB: tiled levels failed every read before step 1. No sample says whether it is gray brightfield or one fluorescence channel, so it is refused until one does. A single 1-sample JPEG image still opens, as RGB |
| Per-image pyramid for macro/label | ❌ ignored | Macro pages have their own SubIFDs (the macro pyramid). We expose only macro L0 as the AssociatedImage, matching upstream |
| Multi-file OME sets (companion `.ome.tif` + UUID) | ❌ single-file only | OME allows a logical image split across files via the OME-XML root `UUID` plus `<TiffData><UUID FileName="…">` children and `BinaryOnly` / `MetadataFile` companions. wsireader reads a single self-contained `.ome.tiff`; it does not resolve cross-file `UUID FileName` references. (wsitools likewise emits single-file output only.) BigTIFF OME "should" use `.ome.tf2` / `.ome.tf8` / `.ome.btf` extensions but `.ome.tif(f)` is used regardless — we detect by content, not extension |

## Multi-dimensional reading (since v0.7)

> **Historical.** The v0.7 multi-dimensional API below (`Level.TileAt`,
> `Image.SizeZ/SizeC/…`) was removed from the public surface in v0.41.
> Since v0.81.0 channels and focal planes are planes (`Pyramid.Plane(c, z)`),
> and since #42 steps 1, 2 and 5, 8- and 16-bit channel Images and Z-stacks
> read that way (see [Channels as planes](#channels-as-planes) and
> [Focal planes](#focal-planes)). Kept as a record of the OME
> plane-addressing notes, which still apply.

wsireader's v0.7 multi-dim closeout introduced cross-format
`Level.TileAt(TileCoord)` + `Image.SizeZ/SizeC/SizeT/ChannelName/
ZPlaneFocus`. OME's read-path implementation is partial:

- **`Image.SizeZ()`** reads `<Pixels SizeZ>` from the OME-XML — every Leica
  fixture reports `SizeZ() == 1` (no Z-stacks). A multi-Z OME slide
  would honestly surface `SizeZ() > 1` here.
- **`Image.SizeC()`** uses **`<Channel>` element count** as the
  discriminator (NOT `<Pixels SizeC>`). The latter describes
  per-pixel sample count (3 on RGB brightfield) — the wrong axis.
  Both Leica fixtures have `<Pixels SizeC=3>` but exactly one
  `<Channel>` element per `<Image>` → `SizeC() == 1` (single
  composite RGB channel per tile, the brightfield convention).
- **`Image.SizeT()`** reads `<Pixels SizeT>`; every Leica fixture is 1.
- **`Image.ChannelName(c)`** reads each `<Channel Name>` attribute.
  Every Leica fixture has empty channel names → `ChannelName(0) == ""`.
- **`Image.ZPlaneFocus(z)`** returns 0 for now (no `<Plane PositionZ>`
  parsing). When OME multi-Z reading lands, this hooks into the
  `<Plane>` element's PositionZ attribute.
- **`Level.TileAt(coord{Z, C, or T != 0})`** returns
  `ErrDimensionUnavailable` until the per-IFD reader is implemented.

### Future implementation strategy for multi-Z OME `TileAt`

A future format-package milestone implements the actual multi-Z
`TileAt` read path. The plan, sketched here so the future implementer
has a reference:

1. **Per-Image IFD ordering.** OME stores each (Z, C, T) plane as
   its own top-level IFD (or, for SubIFD-pyramid OMEs, as its own
   SubIFD). The **authoritative** plane→IFD map is the OME-XML
   `<TiffData>` element, whose `IFD` / `FirstZ` / `FirstC` / `FirstT`
   / `PlaneCount` attributes (all 0-indexed; `IFD` counts only the
   primary top-level chain — sub-resolutions are excluded per
   "Specification grounding" above) explicitly bind a plane range to
   an IFD range. When `<TiffData>` is absent or coarse (a single
   element covering all planes), fall back to computing the index
   from the `<Pixels DimensionOrder>` attribute. The standard
   orderings are XYZCT / XYZTC / XYCZT / XYCTZ / XYTZC / XYTCZ; for
   the most common (XYZCT):

   ```
   ifdIndex = T * (SizeC * SizeZ) + C * SizeZ + Z
   ```

2. **Resolve via SubIFD chain.** For SubIFD-pyramid OMEs (the
   common case), the multi-Z planes live as SubIFDs of each
   pyramid IFD, indexed identically. For top-level-IFD OMEs, walk
   `tf.Pages()` directly.

3. **`Level.TileAt(coord)`** drops the current
   `ErrDimensionUnavailable` branch; instead computes the IFD index,
   resolves the page (existing `tiff.Page.SubIFDOffsets` plumbing
   from v0.6 makes this cheap), and reads the tile.

4. **`Image.ZPlaneFocus(z)`** parses each `<Plane PositionZ>` from
   the OME-XML and returns the relative offset from `Plane[0]`
   (or, with metadata work, from the in-focus plane).

Coverage: real multi-Z OME fixtures from Leica / Hamamatsu / 3DHistech
research scanners. None in our local set; gated on a real fixture
surfacing.

## Parity

**Two parity references**, since opentile-py's last-wins loop drops 3 of 4 main pyramids in `Leica-2.ome.tiff`:

1. **Python opentile 0.20.0** (post-splice) covers Leica-1 and Leica-2's last main pyramid + macro. Verified byte-identical via `tests/oracle/parity_test.go` (compares against `s.Pyramids()[len-1]` to match Python's exposure).
2. **tifffile** (raw tile bytes) covers every Image's tiled levels — including the 3 Leica-2 pyramids opentile-py drops. Verified byte-identical via `tests/oracle/tifffile_test.go`.

OneFrame levels of the dropped Leica-2 pyramids have no straight-byte Python reference (would require PyTurboJPEG pad-extend-crop replication). Coverage there is via integration-fixture SHA snapshots in `TestSlideParity` plus transitive correctness from the shared `internal/oneframe` package validated against NDPI.

## Deviations from upstream Python opentile

| Deviation | Since | Opt-out | Reason |
|---|---|---|---|
| Multi-image pyramid exposure | v0.6 | Use `s.Default()` instead of `s.Pyramids()` to see only the first | Upstream's base `Tiler.__init__` loop assumes one main pyramid per file and silently overwrites `_level_series_index` on each match. For Leica-2 (4 main pyramids), only the last is exposed — an upstream oversight, not intent. We expose all of them via `s.Pyramids()`; `s.Default()` is pyramid 0's plane |
| Plane-0-only indexing on `PlanarConfiguration=2` | v0.6 | not opt-out-able | When OME pages use separate-plane storage (3 channels × grid entries in TileOffsets), Python opentile silently uses plane 0 only via flat `y*W + x` indexing. We mirror that for byte parity. The other planes are inaccessible through our public API |
| First-strip-only on multi-strip OneFrame | v0.6 | not opt-out-able | OME planar OneFrame pages can carry `rowsperstrip × samplesperpixel` strips (Leica-1 L2 has 7206). Python opentile's `_read_frame(0)` consumes only strip 0 (plane 0 row 0) and lets libjpeg-turbo's `TJERR_WARNING` recover from the truncated scan data. Our cgo wrapper distinguishes warning from fatal via `tjGetErrorCode` and matches Python's behavior |
| Multichannel Images as one pyramid of channel planes | #42 step 1 (8-bit), step 2 (16-bit) | not opt-out-able | Upstream has no channel model: a level is one directory. An Image whose 8- or 16-bit channels are separate directories is one pyramid with a plane per channel, mapped by `<TiffData>` as tifffile does |
| Associated-image names case-insensitive; `overview` is the overview | #42 step 1 | not opt-out-able | Upstream matches "label" / "macro" / "thumbnail" exactly, which reads Bio-Formats' "Overview" and "Label" (LuCa-7color) as main pyramids |
| Raw strip levels assembled; raw tiles re-encoded as LZW | #42 step 1 | not opt-out-able | Upstream reads a non-tiled level from its first strip only. LZW / Deflate / uncompressed strip levels are assembled whole, like the JPEG strip levels (v0.78); see [Stripped raw levels](#stripped-raw-levels) |

## Cross-format Metadata mapping (v0.17)

OME-TIFF carries metadata in OME-XML inside the page-0 `ImageDescription`. Pre-v0.17 the cross-format `Metadata()` returned an empty struct; v0.17 wires it from the parsed OME-XML:

| OME-XML element | cross-format Metadata position |
|---|---|
| `<Pixels PhysicalSizeX>` / `<Pixels PhysicalSizeY>` | `MPP.X`/`MPP.Y`; `MPP.Symmetric()` non-zero when X == Y |
| `<Image Description>` element text | `ImageDescription` |
| `<AcquisitionDate>` element text | `AcquisitionDateTime` |
| `<Objective NominalMagnification>` | `Magnification` |
| `<Experimenter UserName>` (when present) | `Properties[PropertyUserName]` (Bio-Formats fixtures lack `<Experimenter>`, so absent today) |
| OME root `Creator` attribute | `Properties["ome.creator"]` AND `Metadata.Writer` (v0.20; promoted to typed) |
| OME root `UUID` attribute | `Properties["ome.uuid"]` |

Fixture-JSON note: T4 added populated values to `Leica-1` / `Leica-2` fixture metadata snapshots (Magnification 0 → 20/40).

`ometiff.MetadataOf(t)` continues to expose the typed `OMEMetadata` accessor.

## OME-XML writer attribution

OME-TIFF files are written by many sources (Bio-Formats conversions
from vendor formats, QuPath exports, OMERO pipelines, custom code).
wsireader captures the OME-XML root `Creator` attribute as
`Properties["ome.creator"]` (e.g., `"OME Bio-Formats 6.0.0-rc1"`)
to identify the WRITER. The cross-format `ScannerManufacturer`
field is populated separately from `<Microscope>` elements when
present and reflects the SCANNER OEM (which is distinct from the
writer software).

Consumers needing writer-vendor info should read `ome.creator`;
consumers needing scanner identity should read `ScannerManufacturer`.

This distinction (writer vs. scanner OEM) is intentional per the
v0.18 spec — see `docs/superpowers/specs/2026-05-09-wsireader-v18-svs-writer-detection-design.md`.

## Tile order in the file

Measured 2026-12-14 by sorting each level's stored tiles (`TileLocations`) by offset (#66).

- **Tiled levels** are row-major (CMU-1-Small-Region, Leica-1/-2 levels 0 and 1).
- **Built levels:** one-frame and strip levels store no tiles wsireader can point at (`ErrTileNotStored`), so they have no order.

`Level.TileOrder` reports the order per level; `Level.TilesInFileOrder` lists the stored tiles by offset, for reading a file front to back whatever its order (#66).

## Implementation references

- Our package: `formats/ometiff/`
- Public API: `s.Pyramids() []*Pyramid` + `s.Pyramid(i) (*Pyramid, error)` (the `Pyramid` type, added in v0.6; since v0.81.0 a container of planes); `s.Default()` is pyramid 0's plane (channel 0, nominal focal plane).
- Our metadata accessor: `ometiff.MetadataOf(wsireader.Tiler) (*OMEMetadata, bool)`.
- Channel planes: `formats/ometiff/series.go` (`planeCounts`, `channelDirs`, `planeDirs`, `checkChannelPage`); strip levels: `internal/striplevel/` (moved from `formats/ometiff/stripimage.go` in #13); planar strip decoding: `internal/tiffstrip/`.
- Shared OneFrame machinery: `internal/oneframe/`.
- Upstream Python: [`opentile/formats/ometiff/`](https://github.com/imi-bigpicture/opentile/tree/main/opentile/formats/ome).
- OME-XML schema reference: [openmicroscopy.org/Schemas/OME/2016-06](https://www.openmicroscopy.org/Schemas/OME/2016-06/).
- Bio-Formats (Java reference reader): [glencoesoftware/bioformats](https://github.com/ome/bioformats) — out of scope for direct comparison since it operates at decoded-pixel level.

## Known issues + history

- **PlanarConfiguration=2 indexing** (v0.6): tile-offset arrays carry plane_count × grid entries; relaxed our strict `len(offsets) == gx*gy` check to `>= gx*gy`.
- **Multi-strip OneFrame** (v0.6): added `oneframe.Options.FirstStripOnly` so OME can pass it without changing NDPI behavior (NDPI still errors on multi-strip).
- **`tjTransform` warning vs fatal** (v0.6): cgo wrapper now treats `TJERR_WARNING` as success when `*dst` is populated. NDPI parity preserved.
- **Tile size for OneFrame**: hard-coded to base page's TileWidth/TileLength, ignoring `cfg.TileSize`. Mirrors upstream's `Size(self._base_page.tilewidth, self._base_page.tilelength)` in `OmeTiffTiler.get_level`. Exception (#42 step 5): a channel or Z pyramid stored only in strips takes `cfg.TileSize`, else 512 × 512.

See [`docs/deferred.md`](../deferred.md) for the full reasoning + commit references.
