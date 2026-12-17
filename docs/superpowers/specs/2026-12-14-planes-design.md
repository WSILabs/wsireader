# Channels and focal planes: design (#42)

Status: **decided** (2026-12-14). Step 0 shipped in v0.81.0, steps 1 and 2
in v0.82.0, steps 3 and 4 in v0.83.0, step 5 in v0.84.0 (see the step
decisions under "Order of work"); step 6 (DICOM Z) is implemented on
`feat/42-step6`. Steps 1–2 settle the plane API. The sketches below
predate the code; where they differ, the code and the step notes are
final. It builds on the discovery record,
`docs/superpowers/plans/2026-12-11-fluorescence-zstack-plan.md` (samples,
measurements, ground rules), and keeps its rules: no examples, no
implementation; no time axis; bit depth measured, never assumed.

The goal is fluorescence (multichannel) support now, in a shape that takes
Z-stacks later without a second API. **This version breaks the public API
on purpose**, once, while wsireader has no external adopters: the only
consumers are our own (wsitools in Go, openscope-qt through the C API, the
Python binding). The earlier additive draft is kept as Appendix A for
comparison.

## What the samples say

Every multichannel sample we hold, except MIRAX, stores **each channel as
its own grayscale image with its own pyramid**, all with the same level
geometry:

| Format | Sample | Channels | Bits | One channel is |
|---|---|---|---|---|
| OME-TIFF | LuCa-7color | 5 | 8 | an IFD + SubIFD pyramid (LZW tiles) |
| OME-TIFF | XT375 | 22 | 16, all used | an IFD + SubIFD pyramid (Deflate tiles) |
| OME-TIFF | retina_large | 2 × 64 Z | 8 | an IFD per (C, Z), strips, palette |
| Leica SCN | Leica-Fluorescence-1 | 3 | 8 | a directory per (level, channel) |
| DICOM | IDC HTAN | 12–40 | 8, 15/16, 16 | an instance per (level, optical path); uncompressed or lossless JPEG 2000 |
| MIRAX | Mirax2-Fluorescence-1/-2 | 3 | 8 | **one component** of an RGB JPEG; mapping unresolved |

Focal planes are the same shape one axis over: retina_large stores an image
per (C, Z), BIF interleaves Z in its tile table (synthetic fixture only),
NDPI tags each page with a Z offset (65424). Brightfield Z planes are
**RGB**, fluorescence channels are **grayscale**. We also hold a
16-bit-per-sample **brightfield** RGB sample (Zeiss-5 CZI, 48 bpp).

So **the stored unit is a plane**: one (channel, focal plane) pair, itself a
full pyramid with the same levels. Raw tiles, tile locations and caches can
only be per plane. Any API can choose how planes are named and grouped, not
what is stored.

## The model: Slide → Pyramid → Plane → Level

```go
s.Pyramids() []*Pyramid          // DICOM Pyramid UIDs, OME Images, SCN regions; usually 1
s.Pyramid(i) (*Pyramid, error)
s.Default() *Plane               // pyramid 0, channel 0, nominal Z: the brightfield shortcut

pyr.Channels    []Channel         // len 1 for brightfield
pyr.FocalPlanes []FocalPlane      // len 1 without Z
pyr.NominalFocalPlane int          // BIF: the middle plane; NDPI: offset 0
pyr.Plane(c, z int) (*Plane, error)
pyr.LevelCount() int; pyr.Size() Size // geometry shared by every plane

p.Levels []Level; p.Level(i) (*Level, error)
p.Channel Channel; p.FocalPlane FocalPlane; p.C, p.Z int
p.Format() decoder.PixelFormat    // the plane's native pixels
p.ReadRegionScaled / ScaledStrips / BestLevelForDownsample / RenderThumbnail / ThumbnailSize

lvl.Tile / TileLocation / DecodedTile / ReadRegion / Tiles / StitchedTile / TIFFTags  // as today
```

```go
type Channel struct {
    Name       string            // "DAPI", "CD45"; "" when the file has none
    Color      *RGB              // display color from the file; nil when absent
    Samples    int               // 1 for fluorescence, 3 for brightfield RGB
    BitsStored int               // significant bits (OME SignificantBits, DICOM BitsStored)
    Component  int               // -1, or the component of a shared stored image holding it (MIRAX)
    Properties map[string]string // excitation/emission, exposure, filter: vendor passthrough
}

type FocalPlane struct {
    OffsetMicrons float64 // from the nominal plane; per plane, not a uniform step
}
```

- **Only planes read pixels.** A Pyramid is metadata plus display (composite,
  thumbnail); there is no half-usable container whose reads fail.
- **`Pyramid` keeps its navigation role and gives its reads to `Plane`.**
  `s.Pyramid(i)` still returns the i-th imaged area; today's cross-level
  reads (`ReadRegionScaled`, `ScaledStrips`, `RenderThumbnail`…) move down
  to `Plane`, which is given its (C, Z). Old read calls on a `*Pyramid`
  fail to compile instead of silently changing meaning.
- **`Pyramid` in DICOM's sense** (see "Why Pyramid: DICOM's meaning"
  below): one multi-resolution representation of an imaged area, holding
  every channel (optical path) and focal plane.
- **Internally** each plane gets its own image id. Readers keep their
  `(image, level)` signatures, with `image` now a plane id; a reader with
  planes implements `planeReader.Plane(pyramid, c, z) (id int, err error)`.
  The caches, already keyed by image (`frameCacheKey`, per-pyramid strip
  caches), keep planes apart with no new key.
- **Planes must share level geometry** (sizes, tile sizes, downsamples):
  true of every sample; a pyramid where they differ refuses to open.
- **Every consumer ports**, so the additive draft's safeguards go: no
  `WithPlanes` opt-in, no `ErrPlaneRequired`. An RGB-only consumer is
  protected by pixel formats instead: asking for RGB from a Gray16 plane
  fails.

### Why Pyramid: DICOM's meaning (checked 2026-12-14)

The name follows DICOM, the standard our users meet most.

- **The standard:** PS3.3 C.7.11.1 (Multi-Resolution Pyramid Module)
  defines Pyramid UID (0008,0019) as the "unique identifier of a
  multi-resolution representation of an image". A.32.8.1 says a VL Whole
  Slide Microscopy image "may be one layer of a Multi-Resolution Pyramid",
  and its note says one instance may hold "an entire high resolution,
  multi-focal depth, multi-spectral Acquisition". So **one layer of a
  DICOM pyramid can carry every focal plane and optical path**: the
  pyramid is the container of planes, not a plane.
- **The files agree:** all 60 instances of IDC-HTAN-OHSU (12 optical paths
  × 5 levels, one channel per instance) carry **one** Pyramid UID. In
  IDC-TCGA-LUAD the THUMBNAIL instance shares its pyramid's UID too (the
  standard calls a thumbnail a possible apex layer; we keep surfacing it
  as an associated image). The native-scanner DICOM we hold (Leica-4,
  3DHISTECH-2, Grundium) carry no Pyramid UID; for them a series is one
  pyramid, as now.
- **No DICOM Z sample** shares a pyramid with other planes yet; the
  standard's note is the evidence for Z until one turns up.
- **The other names:** "Image" (OME, QuPath) clashes with `decoder.Image`
  and was renamed away in v0.41; "Series" (Bio-Formats, tifffile) clashes
  with DICOM Series, which we expose; "Region" (Leica SCN) clashes with
  `wsireader.Region`; "Scene" (Zeiss CZI, BioIO) is microscopy vocabulary
  with no DICOM match.

The DICOM reader groups instances by Pyramid UID when present: several
pyramids in one series become several `Pyramid`s.

### Keeping Z in mind: what not to bake in

- **Plane, not channel.** `Plane(c, z)` takes both from the first release,
  even while Z stays 1 for most formats.
- **A plane isn't always grayscale.** BIF and NDPI Z planes are RGB, so the
  pixel format belongs to the plane, not the pyramid.
- **Z spacing isn't uniform and Z 0 isn't nominal.** Each `FocalPlane`
  carries its own offset; the nominal plane is an index.
- **Channels compose, focal planes don't.** The composite combines channels
  at one Z. Extended depth of field (a Z projection) is out of scope.
- **Z can be per channel** (retina: C × Z). The plane is the pair, not two
  separate selectors.
- **No time axis.** C and Z are separate arguments, never a flat plane
  number (which is how Bio-Formats' `getIndex(z, c, t)` let T in). The
  unused v0.7 `TileCoord` and `ErrDimensionUnavailable` are removed in
  this break.

### How other readers do it (2026-12-14)

| Library | Channels | Z | Pixels | Display |
|---|---|---|---|---|
| OpenSlide | none; fluorescence MIRAX comes back as plain RGB (measured) | none: issue #31 ("Add API to get alternate focal planes") still open; a 2012 design thread stalled | 8-bit RGBA | — |
| Bio-Formats | `setSeries`/`setResolution`, then `openBytes(no, …)` with a flat plane number from `getIndex(z, c, t)` | same flat index | native type; `isRGB`/`getRGBChannelCount` for channels packed in samples; `isIndexed` + lookup table for palette images | outside the reader (OMERO rendering settings) |
| QuPath | every read returns **all channels**; `ImageChannel` has a name and color | `RegionRequest` carries `z`, `t`; one uniform z spacing | per channel | color + min/max in the viewer |
| dicomslide | `get_image_region(…, channel_index, focal_plane_index)` | same call; µm offset → index helper | native | — |
| wsidicom | `metadata.optical_paths` | `read_region(…, z, path)` recalled, not confirmed | — | — |
| large_image | one flat `frame` per request | same | native | `style.bands`: `frame`, `palette`, `min`/`max` (`auto`, `min:<threshold>`, `full`); `composite`: `lighten` (max, default) or `multiply` |
| OME-Zarr | `c` axis | `z` axis | native | `omero` per channel: `label`, `color`, `window {start, end, min, max}`, `active` (from memory) |

What follows for this design:

- **Choosing a plane per read is the norm**; a Plane object is the same
  model, bound once.
- **No library scales 16-bit to 8-bit in its read path**: open question 3's
  recommendation matches.
- **QuPath's all-channels read** is a real need for analysis, but with
  channels stored apart it costs one read per channel: a helper over plane
  reads (`Pyramid.ReadPlanes`), not the core.
- **The display model is the same everywhere** (color, window, on/off).
  From it: `ChannelDisplay` keeps the **data range** next to the window
  (OME-Zarr's `min`/`max` vs `start`/`end`), and the composite takes a
  **combine mode**, since OMERO adds and large_image takes the maximum.
- **Automatic windows from the data** have precedent (large_image's
  `auto:<threshold>`).
- **Per-plane Z offsets** (dicomslide, NDPI's per-page tag) are more
  general than QuPath's uniform spacing.
- **Palette planes:** Bio-Formats exposes indices plus a lookup table, a
  likely model for retina_large once measured.
- **Channels packed in one image:** Bio-Formats' `getRGBChannelCount` is
  the MIRAX case (`Channel.Component`).

Sources: OpenSlide issue #31 and the openslide-users list (2012, 2014);
the Bio-Formats reader guide; the QuPath javadoc (`RegionRequest`,
`ImageServer`, `ImageServerMetadata`); the dicomslide API docs; the
wsidicom README; large_image's tile source options. The OME-Zarr spec page
fetched empty, so that row is from memory.

## Pixel formats: samples × bits

`decoder.PixelFormat` becomes a value instead of an enum:

```go
type PixelFormat struct {
    Samples uint8 // 1 gray, 3 RGB, 4 RGBA
    Bits    uint8 // 8 or 16; 16-bit samples are little-endian uint16
}
var (
    Gray8  = PixelFormat{1, 8};  Gray16 = PixelFormat{1, 16}
    RGB8   = PixelFormat{3, 8};  RGB16  = PixelFormat{3, 16}
    RGBA8  = PixelFormat{4, 8}
)
// The zero value means "the plane's native format".
```

Why not more enum values: Gray8, Gray16, RGB16 (the CZI sample), RGBA16…
multiply, and the resampling code has to be generalized for them anyway.
Float is left out until a sample needs it.

Rules:

- **Reads default to the plane's native format** (`Plane.Format()`):
  RGB8 for brightfield, exactly as today; Gray8/Gray16 for channels.
- **Allowed conversions** are lossless only: Gray8 → RGB8/RGBA8
  (replicate), RGB8 → RGBA8 (alpha 0xFF), and the 16-bit equivalents.
- **Refused** (`decoder.ErrUnsupportedFormat`): 16 → 8 bits (XT375 shows a
  fixed scaling blacks out most markers; the composite is the way to RGB8)
  and RGB → Gray (no luminance conversion).
- `WithSRGB` is a no-op on grayscale planes (channels aren't colors); RGB
  planes use the slide's profile. RGB16 + ICC waits for a reader that
  produces RGB16.
- **The resampling paths** (`resample`, `internal/boxhalve`) assume 3 or 4
  bytes per 8-bit pixel today; they're generalized over samples × bits
  (16-bit kernels compute wide and clamp to 65,535). Scaled reads,
  `ScaledStrips` and thumbnails depend on them.
- **Codecs:** the stored formats in our samples are LZW, Deflate,
  uncompressed, 1-component JPEG (SCN) and lossless JPEG 2000 (16-bit). The
  pure-Go TIFF decoders and libjpeg-turbo's gray output cover 8-bit;
  OpenJPEG and the uncompressed path need 16-bit output. Codecs with no
  >8-bit sample stay 8-bit.

## Composite rendering (display)

Showing fluorescence means combining channels: each through a window,
tinted by a color, combined into RGB8. Viewers (openscope-qt) will likely do
this on the GPU from Gray16 planes; galleries, thumbnails and wsitools need
it on the CPU.

```go
type ChannelDisplay struct {
    Channel    int
    Color      RGB
    Start, End float64 // display window, in stored units
    Min, Max   float64 // data range (slider bounds), from the data or the type
    Visible    bool
}
type Combine int // CombineAdd (OMERO) or CombineMax ("lighten", large_image)

func (pyr *Pyramid) DisplayDefaults(z int) ([]ChannelDisplay, error)
func (pyr *Pyramid) RenderComposite(z int, src Region, out Size, d []ChannelDisplay, mode Combine) (*decoder.Image, error)
func (pyr *Pyramid) RenderThumbnail(bounds Size) (*decoder.Image, error) // composite with defaults; a one-plane pyramid renders that plane
```

- **Colors** come from the file when present (OME `Color`, SCN, MIRAX);
  otherwise a fixed, documented palette.
- **Default windows** come from the data: percentiles (0.1–99.9) of each
  channel's coarsest level, because OME-TIFF and DICOM carry no rendering
  window. XT375 is the test case: a full-range window shows almost nothing.
- **Linear only** in the first version; no gamma.
- `Pyramid.RenderThumbnail` makes the gallery case one call for brightfield
  and fluorescence alike.

## C API 2.0: level handles

`(slide, pyramid, level)` integers give way to handles, owned by the slide
(no free; invalid after `wr_close`, which returns `WR_ERR_CLOSED` on use):

```c
wr_plane pl;  wr_plane_get(s, pyramid, c, z, &pl);
wr_level lv;  wr_level_get(pl, level, &lv);

wr_read_region(lv, x, y, w, h, &opts, &px);
wr_tile_raw(lv, tx, ty, buf, cap, &n);
wr_tile_location_get(lv, tx, ty, &loc);
wr_read_region_scaled(pl, x, y, w, h, out_w, out_h, &opts, &px);
wr_render_composite(s, pyramid, z, x, y, w, h, out_w, out_h, disp, n, mode, &px);
```

- Every read loses two arguments, and planes need no trick (the additive
  draft smuggled plane ids into the pyramid-index space).
- The pixel output struct is renamed `wr_pixels` (it was `wr_image`), and
  its and `wr_decode_opts`' `pixel_format` becomes `samples` + `bits`.
- New: `wr_pyramid_info_get` (channel/focal-plane counts, nominal plane),
  `wr_channel_info_get`, `wr_focal_plane_info_get`,
  `wr_display_defaults`, `wr_render_composite`.
- `struct_size` versioning continues; 2.0 resets the frozen minimum sizes.
- openscope-qt ports in its own session; we report what it needs.

## Python

`Slide.pyramids[i].plane(c, z).levels[n]`, `Slide.default`; numpy arrays
shaped `(H, W)` for gray and `(H, W, 3)` for RGB, dtype `uint8` or
`uint16`. The binding gains the `Pyramid` and `Plane` classes it never had
(today `Slide.levels` reaches only pyramid 0). An output size is passed
as keyword-only `out_w=`, `out_h=` (decided 2026-12-15), never a `(w, h)`
tuple, which reads backwards next to numpy's `(H, W)` shapes.

## API examples

Channels use XT375 (22 channels, 16-bit), Z uses retina_large (2 channels ×
64 planes). Sketches, not final signatures.

### Go

```go
s, err := wsireader.OpenFile("XT375.ome.tif")
if err != nil {
    return err
}
defer s.Close()

pyr, _ := s.Pyramid(0)
for c, ch := range pyr.Channels {
    fmt.Println(c, ch.Name, ch.BitsStored, ch.Color) // 0 DNA1 16 &{0 0 255} ...
}

cd45, _ := pyr.Plane(1, pyr.NominalFocalPlane)
lvl, _ := cd45.Level(0)
r := wsireader.Region{X: 2000, Y: 1500, W: 512, H: 512}
img, _ := lvl.ReadRegion(r)                      // img.Format == decoder.Gray16
_, err = lvl.ReadRegion(r, wsireader.WithFormat(decoder.RGB8)) // fails: no 16 → 8

raw, _ := lvl.Tile(3, 2)         // that channel's stored Deflate tile
loc, _ := lvl.TileLocation(3, 2) // its bytes in the file, for tile servers

d, _ := pyr.DisplayDefaults(pyr.NominalFocalPlane) // windows from percentiles, colors from the file
d[1].End = 4000
rgb, _ := pyr.RenderComposite(pyr.NominalFocalPlane,
    wsireader.Region{W: 5712, H: 4779}, wsireader.Size{W: 1024, H: 857}, d, wsireader.CombineAdd)

stack, _ := pyr.ReadPlanes(0, r, []wsireader.PlaneRef{{C: 0}, {C: 1}, {C: 5}}) // analysis helper
```

Z (retina_large):

```go
pyr, _ := s.Pyramid(0)
for z, fp := range pyr.FocalPlanes {
    fmt.Printf("z=%d offset=%+.1f µm\n", z, fp.OffsetMicrons)
}
for z := range pyr.FocalPlanes { // focus through the stack
    p, _ := pyr.Plane(1, z)
    img, _ := p.ReadRegionScaled(src, wsireader.Size{W: 512, H: 391}) // Gray8
    _ = img
}
```

Brightfield, today's code after the port:

```go
p := s.Default()                     // was s.Pyramid(0)
img, _ := p.ReadRegionScaled(src, out) // RGB8, byte-identical to today
pyr, _ := s.Pyramid(0)
above, _ := pyr.Plane(0, pyr.NominalFocalPlane+1) // a BIF/NDPI Z plane, RGB8, once we have samples
```

### C (API 2.0)

```c
wr_slide s;
if (wr_open("XT375.ome.tif", NULL, &s) != WR_OK) { /* wr_last_error */ }

wr_pyramid_info si = { .struct_size = sizeof si };
wr_pyramid_info_get(s, 0, &si);  /* channel_count, focal_plane_count, nominal_focal_plane, level_count */

for (int32_t c = 0; c < si.channel_count; c++) {
    wr_channel_info ci = { .struct_size = sizeof ci };
    wr_channel_info_get(s, 0, c, &ci); /* name[64], samples, bits_stored,
                                          has_color, color_rgb[3], component */
}

wr_plane cd45;  wr_plane_get(s, 0, 1, si.nominal_focal_plane, &cd45);
wr_level lv;    wr_level_get(cd45, 0, &lv);

wr_decode_opts d = { .struct_size = sizeof d };            /* samples/bits 0 = native */
wr_pixels px = { .struct_size = sizeof px };               /* data == NULL: size query */
wr_read_region(lv, 2000, 1500, 512, 512, &d, &px);         /* px.samples 1, px.bits 16 */
px.capacity = (size_t)px.stride * px.height;
px.data = malloc(px.capacity);
wr_read_region(lv, 2000, 1500, 512, 512, &d, &px);         /* little-endian uint16 */

wr_tile_raw(lv, 3, 2, buf, cap, &n);

/* Z */
wr_focal_plane_info fi = { .struct_size = sizeof fi };
wr_focal_plane_info_get(s, 0, 40, &fi);                    /* fi.offset_microns */
wr_plane g40;  wr_plane_get(s, 0, 1, 40, &g40);

/* Composite */
wr_channel_display cd[22];
wr_display_defaults(s, 0, z, cd, 22);
cd[1].end = 4000;
wr_render_composite(s, 0, z, x, y, w, h, out_w, out_h, cd, 22, WR_COMBINE_ADD, &px); /* RGB8 */
```

### Python

```python
import numpy as np
import wsireader

with wsireader.Slide("XT375.ome.tif") as s:
    pyr = s.pyramids[0]
    for ch in pyr.channels:
        print(ch.name, ch.bits_stored, ch.color)   # 'CD45', 16, (0, 255, 0)

    cd45 = pyr.plane(c=1, z=pyr.nominal_focal_plane)
    a = cd45.levels[0].read_region(2000, 1500, 512, 512)
    a.dtype, a.shape                               # uint16, (512, 512)

    d = pyr.display_defaults()
    d[1].end = 4000
    rgb = pyr.render_composite(out_w=1024, out_h=857, display=d)  # uint8, (857, 1024, 3)

with wsireader.Slide("retina_large.ome.tiff") as s:
    pyr = s.pyramids[0]
    offsets = [fp.offset_microns for fp in pyr.focal_planes]  # 64 values
    stack = np.stack([pyr.plane(1, z).levels[2].read_region(0, 0, 512, 391)
                      for z in range(len(pyr.focal_planes))])  # (64, 391, 512) uint8

with wsireader.Slide("CMU-1.svs") as s:
    rgb = s.default.levels[0].read_region(0, 0, 512, 512)    # uint8, (512, 512, 3), as today
```

## Order of work

| Step | What | Samples | Gate | Status |
|---|---|---|---|---|
| 0 | **The break, brightfield only:** Pyramid/Plane/Level, `PixelFormat` samples × bits, C API 2.0, Python Pyramid/Plane, migration guide; legacy `TileCoord`/`ErrDimensionUnavailable` removed | every existing fixture | **every snapshot byte-identical**; no fluorescence yet | **shipped, v0.81.0** |
| 1 | OME-TIFF channels, 8-bit; Gray8; composite | LuCa-7color | tifffile, every plane and level | **shipped, v0.82.0** |
| 2 | OME-TIFF 16-bit; Gray16; 16-bit resampling | XT375 | tifffile, bit-exact | **shipped, v0.82.0** |
| 3 | Leica SCN fluorescence | Leica-Fluorescence-1 | tifffile on the directories, bit-exact | **shipped, v0.83.0** |
| 4 | DICOM, plane per optical path (8- and 16-bit, uncompressed and lossless JPEG 2000) | IDC HTAN (OHSU in wsi-fixtures v11; WUSTL and a Sardana level in v14) | wsidicom + pydicom, bit-exact | **shipped, v0.83.0** |
| 5 | OME-TIFF Z | retina_large (crop in wsi-fixtures v15) | tifffile, bit-exact; the palette measured first (a ramp: indices are intensities) | **shipped, v0.84.0** |
| 6 | DICOM Z (TILED_FULL, every plane in one instance) and its EDF image as a second pyramid (#85) | 3DHISTECH WG-26 Connectathon Z-stack (local; crop in wsi-fixtures v16) | pydicom frames by the TILED_FULL order, bit-exact | **implemented** (`feat/42-step6`) |
| blocked | MIRAX | 2 slides | which JPEG component holds which channel is unresolved | |
| blocked | BIF, NDPI Z; DICOM TILED_SPARSE Z | none | no samples; the API takes them when they come | |

Step 0 ships as its own release so the break and the new pixels are never
debugged together. Steps 1–2 settle the plane API; it should not change
after them.

### Step 1 decisions

Plan: `docs/superpowers/plans/2026-12-15-planes-step1-plan.md`. Decided
2026-12-15, on top of open questions 1–6:

- **Native format and conversions.** A read with the zero format returns
  `Plane.Format()`: Gray8 for a channel plane. `decoder.CanConvert` is the
  one lossless rule (Gray8 → RGB8/RGBA8, RGB8 → RGBA8, Gray16 → RGB16),
  used by `decoder.ResolveFrom`, `decoder.ConvertInto` and
  `Plane.ResolveFormat`. Refusals wrap `decoder.ErrUnsupportedPixelFormat`
  (step 0's name for what this document calls `ErrUnsupportedFormat`).
- **Out-of-image fill:** 0 (no signal) on a single-sample plane, white on
  an RGB plane, widened like any read (an RGBA8 read of gray is opaque
  black).
- **Stripped OME levels** (LZW, Deflate, uncompressed) are assembled once
  and served as virtual tiles. Raw tiles are the crop re-encoded losslessly
  as LZW, so the level reports `CompressionLZW`; `TileLocation` returns
  `ErrTileNotStored`.
- **CI fixture:** a crop of LuCa-7color, every level cut from the real file
  with its structure kept, published as `ome-tiff/LuCa-7color_crop.ome.tiff`
  in wsi-fixtures v12 (CC BY 4.0, attribution in its `.LICENSE`). The
  2.09 GB original stays the local gate.
- **Composite math is final**, as `Pyramid.RenderComposite` documents it.
  Each visible entry's plane is read with `ReadRegionScaled(src, out)`;
  then per output pixel and component k, in float64:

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

  `DisplayDefaults`: the file's color, else the palette blue, green, red,
  cyan, magenta, yellow, white (cycling); `Start`/`End` the nearest-rank
  0.1st/99.9th percentiles of the coarsest level, `End = Start + 1` when
  they meet; `Min`/`Max` the type's range; `Visible` true.
  `Pyramid.RenderThumbnail(bounds, opts...)` of a multichannel pyramid is
  that composite with `CombineAdd`, RGB8. `WithSRGB` is a no-op on
  single-sample planes and composites.
- **C API 2.1**, additive: `wr_channel_display`, `WR_COMBINE_ADD` /
  `WR_COMBINE_MAX`, `wr_display_defaults(s, pyramid, z, out, cap, &count)`
  (the sketch above lacks `count`), `wr_render_composite` as sketched;
  `wr_thumbnail` of a fluorescence slide is the composite.
- **Two rules, one source.** `Pyramid.CheckComposite` (every check
  `RenderComposite` makes before reading pixels, which the C size query
  needs) and `Pyramid.RendersComposite` (which pyramids get a composite
  thumbnail) are exported, so the C API calls them instead of keeping
  copies.
- **Found, not fixed:** bilinear upscaling darkens the top and left edges
  (#77), on `main` too; its fix changes RGB output, so it goes separately.

### Step 2 decisions

Plan: `docs/superpowers/plans/2026-12-15-planes-step2-plan.md`. Decided
2026-12-15:

- **Native format and conversions.** A 16-bit channel plane reads as
  Gray16 (little-endian `uint16`) by default and widens to RGB16 (gray
  replicated). 16 → 8 bits is refused; the composite is the way to 8-bit
  display pixels.
- **Resampling** (every kernel, and the box halver) computes 16-bit samples
  wide, rounds half up and clamps to 0–65,535. 8-bit output is unchanged.
- **Composite math** is unchanged, with `x` a 16-bit value and windows in
  stored units. It runs per pixel (no 65,536-entry table per channel), with
  the same operations in the same order.
- **Display defaults for 16-bit:** `Start`/`End` as for 8-bit; `Min`/`Max`
  the coarsest level's actual minimum and maximum (8-bit keeps 0–255).
- **Composite thumbnails** combine with `Pyramid.ThumbnailCombine()`:
  `CombineAdd` for up to 7 channels, `CombineMax` for more. XT375's 22
  channels added were 98% white; their maximum is 0.7% white.
- **Refused until a sample exists,** each naming what is missing:
  16-bit in a big-endian file, Predictor 2 on 16-bit, 16-bit stripped
  levels; also mixed bit depths, and `SignificantBits` ≤ 8 in 16-bit
  channels. A missing `BitsPerSample` counts as 1 (the TIFF default) and is
  refused.
- **C API** stays 2.1: 16-bit pixels through `wr_pixels`
  (`bits` 16); `wr_macro` is RGB at the default plane's bit depth. Python
  returns `(H, W)` `<u2` arrays.
- **CI fixture:** a crop of XT375, every level cut from the real file, as
  `ome-tiff/XT375_crop.ome.tif` in wsi-fixtures v13 (CC BY 4.0).
- **Found, not fixed:** the 8-bit bilinear kernel can also wrap at the
  edges when upscaling (added to #77); Box drops the last source column or
  row at some ratios (#79). Both fixes change 8-bit output, so they go
  separately.

### Step 3 decisions

Decided 2026-12-16, with no new API:

- **Planes.** A fluorescence main scan with several channels opens as one
  pyramid with one Gray8 plane per channel, each read from its own
  directories (one per level). Colors and names come from
  `<channelSettings>`; filter settings go in `Channel.Properties`. The
  slide used to open as one RGB plane (channel 0 replicated); that changes.
- **Gray JPEG.** The JPEG codec decodes a 1-component JPEG to Gray8 (its
  component as stored) and refuses Gray8 from a color JPEG. OME JPEG
  channels stay refused: no OME sample has them.
- **Refused until a sample exists:** channels in several regions (gaps
  would need a gray fill; the alignment of channel regions is unmeasured),
  `<dimension z>` (focal planes) on any main scan, a channel directory that
  isn't one 8-bit BlackIsZero JPEG sample. A (level, channel) the XML
  doesn't list fails instead of falling back to IFD 0.
- **CI fixture:** none from the real file. Leica-Fluorescence-1's license
  is "distributable" with credit, not a public license, so it stays local
  (the tifffile gate and the pinned tests run there). CI runs tiny
  synthetic SCN files that store channels the same way.
- **Single-channel fluorescence** (SizeC 1) stays one RGB plane, as
  before: no sample has one.
- **Found and fixed:** `DecodedTileInto` into a padded destination wrote
  packed rows on every compressed codec (JPEG, JPEG 2000, …) and on NDPI's
  fast-path fallback (edge tiles, scaled reads); a padded destination is
  now never handed to a decoder. The JPEG decoder also checks a caller's
  `Dst` format and size (it used to mislabel or overrun one).

### Step 4 decisions

Plan: `docs/superpowers/plans/2026-12-16-planes-step4-plan.md` (with the
measurements). Decided 2026-12-16:

- **Channel order:** by Optical Path Identifier as numbers when every
  identifier is a non-negative integer, else as strings (wsidicom uses file
  order).
- **Fluorescence = channel planes, whatever the count:** a series whose
  every optical path is epifluorescence (DCM 111743) opens as one Gray8 or
  Gray16 plane per path, even with one path (fixes #41). Brightfield gray
  stays one RGB plane.
- **No colors in the files:** the default palette by channel index.
- **JPEG 2000 gray:** 1-component codestreams decode to Gray8/Gray16.
- **Refused until a sample exists:** several paths or focal planes in one
  instance, signed samples, fewer bits stored than allocated, mixed depths,
  HTJ2K/JPEG-LS/RLE channels, paths whose levels differ.
- **CI fixtures (wsi-fixtures v14):** IDC-HTAN-WUSTL (27 × 16-bit,
  uncompressed) and the coarsest level of an htan_tnp_sardana series (40 ×
  16-bit JPEG 2000).

### Step 5 decisions

Measured 2026-12-16 on retina_large (`P:\wsi_sample_files`, CC BY 4.0):
192 top-level directories, Image 0's 2 × 64 planes (XYZCT) with 2 SubIFD
levels each, then Image 1 (Imaris' second resolution level, 2 × 32 planes
at 1/8, PhysicalSizeZ 0.4 µm). Every directory and SubIFD is a palette
image whose ColorMap is red = index × 256 (channel 0) or green = index ×
256 (channel 1), the others 0, matching the OME colors: the indices are
intensities. No `<Plane>` elements; PhysicalSizeZ 0.2 µm; Imaris' original
metadata puts the stack at −0.1 … 12.7 µm. Channel 0 is all zero at plane 0;
both channels peak near plane 20. Decided 2026-12-16:

- **Nominal plane: the middle one**, `(Z − 1) / 2` (31 of 64), as BIF's
  convention; OME marks none. Offsets are `(z − nominal) × PhysicalSizeZ`.
- **Palette planes read as Gray8 indices** when the ColorMap is an
  intensity ramp in the components it lights (index × 256 or × 257); any
  other palette is refused.
- **Image 1 is a second pyramid**, as the file gives it (its Z sampling
  differs from Image 0's).
- **A channel or Z pyramid stored only in strips** takes `WithTileSize`,
  else 512 × 512; brightfield keeps its pinned refusal (no sample).
- **Assembled strip levels share a cache of 1/4 of the memory budget**
  (retina_large's 128 planes are 538 MB assembled).
- **Refused until a sample exists:** Z without a finite PhysicalSizeZ or in
  a unit not converted to µm, RGB focal planes, C × Z without
  DimensionOrder, `<Plane PositionZ>` (not read), 16-bit palettes. An
  Image claiming more planes than the file has directories is refused
  before allocating (found by the independent review: a panic).
- **CI fixture (wsi-fixtures v15):** a 576 × 384 crop of every plane and
  level, structure kept (13.7 MB).

### Step 6 decisions

Measured 2026-12-17 on the 3DHISTECH Z-stack from the DICOM WG-26 2025
Connectathon (`sample_files/dicom/3DHISTECH-ZSTACK`, CC BY 4.0, 6.8 GB;
#85, filed by the wsitools session): every VOLUME level stored twice in
one series, a 5-plane Z-stack (Extended Depth of Field `NO`, Total Pixel
Matrix Focal Planes 5, Spacing Between Slices 1 µm, all planes in one
TILED_FULL instance; level 0 a concatenation of two parts split inside
plane 3) and its EDF image (`YES`, one plane), at the same size. No plane
carries a Z offset. The folder holds 5 series of one scan: two complete
copies with identical frames, a partial copy (missing the first part of
level 0's Z concatenation and two Z levels) whose UID sorts first, a lone
label, and a lone EDF level 0. Sharpness (Laplacian variance over tissue
tiles, levels 1 and 2) peaks at the middle plane and falls off evenly; the
EDF image is sharper than any plane. No other local DICOM sample has an
EDF instance. Decided 2026-12-17:

- **Two pyramids, the EDF image first:** pyramid 0 (`Default()`, the
  thumbnail) is the EDF image, pyramid 1 the Z-stack. The series splits
  only where EDF and other levels share a size (found by the independent
  review: an unconditional split would have cut a mixed pyramid in two);
  otherwise it is one pyramid as before.
- **A typed marker:** `Pyramid.ExtendedDepthOfField`, C API 2.2
  `wr_pyramid_info.extended_depth_of_field` and the metadata JSON key,
  Python `Pyramid.extended_depth_of_field`.
- **Nominal plane: the middle one**, `(Z − 1) / 2`, as for OME-TIFF;
  offsets `(z − nominal) × Spacing Between Slices`, growing toward the
  coverslip (TILED_FULL's frame order, PS3.3 C.7.6.17.3).
- **Series selection** counts EDF and other levels apart and skips a
  concatenation missing a part (for TILED_FULL, its frame count: 3DHISTECH
  writes no In-concatenation Total Number, so a missing last part showed
  nowhere else; found by the review), so the folder opens a complete series
  (`LevelCount` 20) rather than the partial one (17).
- **Refused until a sample exists:** TILED_SPARSE Z (per-frame Z
  offsets), levels with different plane counts, frames that aren't planes
  × tiles, a missing or differing Spacing Between Slices, Z with channels,
  and fluorescence focal planes.
- **CI fixture (wsi-fixtures v16):** a crop of one complete series,
  8192 × 4096 px of level 0 at (0, 16384), everything else preserved.
  Levels 0–4 keep the source's frames (the crop's corner falls on a tile
  corner there), including 3DHISTECH's canned blank tile, a progressive
  JPEG under the baseline transfer syntax; levels 5–9 are re-encoded into
  1024 × 1024 frames (decided 2026-12-17, over a lossless crop into smaller
  frames). The thumbnail is kept as scanned (decided 2026-12-17): it
  pictures the whole slide, not the scanned region, so the crop doesn't
  change it, and it keeps its swapped matrix size.

## Migration (step 0)

Mechanical for brightfield consumers:

| Today | After |
|---|---|
| `s.Pyramid(0).ReadRegionScaled(…)` (any read) | `s.Default().ReadRegionScaled(…)` |
| `s.Pyramid(i).ReadRegionScaled(…)` (OME multi-image) | `pyr, _ := s.Pyramid(i); pyr.Plane(0, pyr.NominalFocalPlane)` then the read |
| `s.Pyramid(i)`, `s.Pyramids()` for navigation | unchanged (now the container of planes) |
| `s.Level(i)` / `s.Levels()` | `s.Default().Level(i)` / `.Levels` |
| `p.Levels`, `p.Level(i)` on a pyramid | on the plane: `s.Default().Levels` |
| a `*wsireader.Pyramid` passed around to read from | `*wsireader.Plane` |
| `Level.PyramidIndex` | `Level.Plane` (back-reference) |
| `decoder.PixelFormatRGB` / `RGBA` | `decoder.RGB8` / `RGBA8` |
| `wr_*(s, pyramid, level, …)` | `wr_*(lv, …)` with `wr_plane_get` + `wr_level_get` |
| `wr_image` (pixel struct), `pixel_format` | `wr_pixels`, `samples` + `bits` |
| Python `Slide.levels` | `Slide.default.levels` |

wsitools has about 200 call sites on `Pyramid`/`Level` navigation and
about 40 files using `decoder.Image`/`PixelFormat`; its session ports it.
openscope-qt ports to C API 2.0 in its session. A guide goes in
`docs/migrations/`.

## Gates

- **Step 0:** every existing snapshot and parity test byte-identical;
  C smoke test and Python suite on API 2.0.
- **Exact pixels per plane:** every plane, every level, against the oracle
  (tifffile, wsidicom); Gray16 bit-exact.
- **Plane isolation:** reading plane A then plane B through the same
  caches returns B's pixels, under `-race`.
- **Refusals stay clear:** 16 → 8 bits fails; planes with differing level
  geometry refuse to open; MIRAX fluorescence still refuses.
- **Composite:** equals a reference composite computed in Python from the
  oracle's planes with the same windows, colors and mode.
- **CI fixtures:** IDC-HTAN-OHSU (wsi-fixtures v11) runs in CI. The OME
  samples are 0.7–2.1 GB; a small CC BY derivative of XT375 (a crop, kept
  as a pyramid, with attribution) could go into wsi-fixtures, but the real
  writer's files stay the local gate.

## Open questions for review

1. ~~Name of the level above planes~~ **decided: `Pyramid`**, in DICOM's
   sense (the standard's text and the IDC files agree; see "Why Pyramid").
2. ~~`s.Default()` on a multichannel pyramid~~ **decided: channel 0** at
   the nominal Z; it's a plane like any other.
3. ~~RGB8 from Gray16~~ **decided: refuse** (`ErrUnsupportedFormat`); the
   composite is the way to 8 bits.
4. ~~Composite in wsireader~~ **decided: in wsireader** (`RenderComposite`,
   `RenderThumbnail`), for galleries, thumbnails and wsitools.
5. ~~Composite combine mode~~ **decided: both** add and max.
6. ~~Release shape~~ **decided: step 0 is its own breaking release**, with
   brightfield output byte-identical.

All decided 2026-12-14.

## Appendix A: the additive alternative

Planes on today's types, nothing broken: `Pyramid.Plane(c, z)` returns an
ordinary `*Pyramid` view; `Pyramid` gains `Channels`, `FocalPlanes`,
`NominalFocalPlane`. Its costs, both from not breaking:

- the base `Pyramid` of a multichannel image is half-usable (metadata reads,
  pixel reads fail with `ErrPlaneRequired`), and multichannel files need an
  opt-in (`WithPlanes`) so RGB consumers keep today's refusal;
- the C API passes plane ids in the pyramid-index space so existing
  functions work unchanged.

Pixel formats would grow as enum values (Gray8, Gray16). Chosen against
because every consumer has to become plane-aware anyway, and now nobody
outside our projects pays for the break.

## Appendix B: other approaches considered

- **N-dimensional reads as the core** (xarray/OME-Zarr style,
  `lvl.Read(region, Sel{C: All, Z: Range(…)})`): good for analysis, but
  storage is per plane, so raw tiles and tile locations would still need a
  per-plane API, and RGB samples vs channels gets ambiguous. Kept as the
  `Pyramid.ReadPlanes` helper.
- **A flat plane index** (Bio-Formats, large_image): simple, but hides
  which axis moves and is how T crept into those APIs. Used only as opaque
  handles in C.
- **A selector option on reads** (`WithChannel(c)`, the v0.7 draft): raw
  tile reads, tile locations and the `Tiles` iterator take no options, so
  ~20 entry points and every cache key would need it; a missed one serves
  the wrong plane silently.
- **Each plane as its own pyramid in the slide's list**: XT375 would list
  22 "images"; #36 refused that assembly in DICOM.
- **Rendering as a separate layer** (sRGB, composite, thumbnails and scaled
  reads in one render step over planes): the cleanest model, but it moves
  `WithSRGB` and the #53 fast path out of the decode path. Deferred; the
  Pyramid composite is a step toward it.
