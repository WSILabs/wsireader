# Channels and focal planes: design (#42)

Status: **draft for review** (2026-12-14). Nothing here is implemented. It
builds on the discovery record,
`docs/superpowers/plans/2026-12-11-fluorescence-zstack-plan.md` (samples,
measurements, ground rules), and keeps its rules: no examples, no
implementation; no time axis; bit depth measured, never assumed.

The goal is fluorescence (multichannel) support now, in a shape that takes
Z-stacks later without a second API.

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
**RGB**, fluorescence channels are **grayscale**.

So the unit is a **plane**: one (channel, focal plane) pair of a pyramid,
itself a full pyramid with the same levels.

## The model

```go
// On Pyramid (new fields; zero values = today's single plane).
Channels    []Channel    // len 1 for brightfield
FocalPlanes []FocalPlane // len 1 without Z
NominalFocalPlane int     // index into FocalPlanes (BIF: the middle one)

// A view of one plane, at the same levels.
func (p *Pyramid) Plane(c, z int) (*Pyramid, error)

type Channel struct {
    Name        string       // "DAPI", "CD45"; "" when the file has none
    Color       *RGB         // display color from the file; nil when absent
    Samples     int          // 1 for fluorescence, 3 for brightfield RGB
    BitsStored  int          // significant bits (OME SignificantBits, DICOM BitsStored)
    Component   int          // -1, or which component of a shared stored image holds it (MIRAX)
    Properties  map[string]string // excitation/emission, exposure, filter: vendor passthrough
}

type FocalPlane struct {
    OffsetMicrons float64 // from the nominal plane; per plane, not a uniform step
}
```

`Plane(c, z)` returns an ordinary `*Pyramid`. Every read we have works on it
unchanged: `Level.Tile`, `TileLocation`, `DecodedTile`, `ReadRegion`,
`ReadRegionScaled`, `ScaledStrips`, `RenderThumbnail`, `Validate`. Its
levels carry that plane's own `Compression`, `Predictor` and `FocalPlane`.

Internally a plane view gets its own image index, so the caches, which are
already keyed by image (`frameCacheKey`, per-pyramid strip caches), keep
planes apart with no new key. Readers implement one optional interface,
`planeReader.Plane(image, c, z) (image int, err error)`, mapping a plane to
an internal image id; formats without planes don't implement it.

### Why a plane view, not the alternatives

- **A selector option on reads** (`WithChannel(c)`, the v0.7 draft): raw
  tile reads, `TileLocation` and the `Tiles` iterator take no options, so
  the selector would have to be added to ~20 entry points, and to every
  cache key, one by one. A missed one serves the wrong plane silently.
- **Each plane as its own `Pyramid` in `Slide.Pyramids()`**: XT375 would
  list 22 "images", retina 128, and OME multi-image files would multiply
  again. Consumers that list pyramids as separate images (galleries,
  openscope-qt's pyramid picker) would show channels as images. #36 refused
  exactly this assembly in DICOM (60 "levels" from 12 channels).
- **Planes on `Level`**: a channel isn't a resolution; consumers walk
  levels for zoom.

### Keeping Z in mind: what not to bake in

- **Plane, not channel.** `Plane(c, z)` takes both from the first release,
  even while Z stays at 1 for most formats. Nothing is named so that Z
  would need a parallel API.
- **A plane isn't always grayscale.** BIF and NDPI Z planes are RGB, so
  the pixel format belongs to the plane (`Channel.Samples`), not the
  pyramid.
- **Z spacing isn't uniform and Z 0 isn't nominal.** Each `FocalPlane`
  carries its own offset (NDPI tags it per page); the nominal plane is an
  index (BIF's is the middle).
- **Channels compose, focal planes don't.** Composite rendering (below)
  combines channels at one Z. Extended depth of field, a Z projection, is
  out of scope.
- **Z can be per channel** (retina: C × Z). The view is the pair, not two
  separate selectors.
- **No time axis.** The exported `TileCoord` (with T) and
  `ErrDimensionUnavailable` from the v0.7 API stay unused; new code doesn't
  build on them. Deprecate them in a later breaking pass.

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

- **Choosing a plane per read is the norm**; the plane view is the same
  model, bound once. Flat plane numbers (Bio-Formats, large_image) are how
  T slips in; separate C and Z keep it out.
- **No library scales 16-bit to 8-bit in its read path**: open question 3's
  recommendation matches.
- **QuPath's all-channels read** is a real need for analysis (every channel
  at one pixel), but with channels stored apart it costs one read per
  channel. A later convenience over plane reads, not the core.
- **The display model is the same everywhere** (color, window, on/off).
  Two changes taken from it:
  - `ChannelDisplay` gets the **data range** next to the window (OME-Zarr's
    `min`/`max` vs `start`/`end`), which a viewer needs for slider bounds.
  - **How channels combine** differs: OMERO adds, large_image takes the
    maximum ("lighten"). Adding saturates where many channels overlap. The
    composite takes a mode (open question 6).
- **Automatic windows from the data** have precedent (large_image's
  `auto:<threshold>`).
- **Per-plane Z offsets** (dicomslide, NDPI's per-page tag) are more general
  than QuPath's uniform spacing; kept.
- **Palette planes:** Bio-Formats exposes them as indices plus a lookup
  table, a likely model for retina_large once measured.
- **Channels packed in one image:** Bio-Formats' `getRGBChannelCount` is
  the MIRAX case (`Channel.Component`).

Sources: OpenSlide issue #31 and the openslide-users list (2012, 2014);
the Bio-Formats reader guide; the QuPath javadoc (`RegionRequest`,
`ImageServer`, `ImageServerMetadata`); the dicomslide API docs; the
wsidicom README; large_image's tile source options. The OME-Zarr spec page
fetched empty, so that row is from memory.

## Pixel formats

New `decoder.PixelFormat` values:

- `PixelFormatGray8`: 1 byte per pixel.
- `PixelFormatGray16`: 2 bytes per pixel, little-endian `uint16`, values
  as stored (a 15-bit sample stays 0–32,767; `Channel.BitsStored` says so).

Rules:

- **A plane decodes to its own format by default**: Gray8 or Gray16 for a
  1-sample plane, RGB for an RGB plane. Asking for RGB/RGBA from a Gray8
  plane replicates the value (lossless). **Asking for RGB from a Gray16
  plane fails** (`decoder.ErrUnsupportedFormat`): XT375 shows any fixed
  16→8-bit scaling flattens most markers to black, so the library doesn't
  guess a window. The composite (below) is the way to get RGB.
- Asking for Gray from an RGB plane fails: no luminance conversion.
- `WithSRGB` is a no-op on grayscale planes (channels aren't colors; no
  ICC applies). RGB Z planes still use the slide's profile.
- **The resampling paths are 8-bit RGB today**: the public `resample`
  package and `internal/boxhalve` assume 3 or 4 bytes per 8-bit pixel. Both
  get 1-sample and 16-bit paths; scaled reads, `ScaledStrips` and
  thumbnails depend on them.
- **Codecs:** the stored formats in our samples are LZW, Deflate,
  uncompressed, JPEG (SCN, 1-component) and lossless JPEG 2000 (16-bit).
  The pure-Go TIFF strip/tile decoders and libjpeg-turbo's gray output
  cover 8-bit; OpenJPEG and the uncompressed path need 16-bit output.
  Codecs with no sample at >8 bits stay 8-bit.

## Opening and backward compatibility

Today wsireader refuses multichannel OME-TIFF, DICOM and MIRAX with a clear
error, and opens SCN fluorescence as channel 0. Consumers written for RGB
mustn't silently get a grayscale channel 0.

Proposal:

1. **Opt-in at open:** `wsireader.WithPlanes()` (C: a flag in
   `wr_open_opts`). Without it, multichannel files keep today's refusal.
   SCN fluorescence keeps opening as now (no break); its plane views exist
   with or without the option.
2. **Base reads of a multichannel pyramid** (the `Pyramid` from
   `Slide.Pyramids()`, not a view) fail with a new `ErrPlaneRequired`.
   Its metadata (levels, sizes, MPP) still reads. For SCN the base stays
   channel 0 for compatibility.
3. **Z-stacks need no opt-in:** the base pyramid reads the nominal plane,
   which is what BIF does today and what a brightfield consumer expects.

## Composite rendering (display)

Showing fluorescence means combining channels: each channel through a
window (min, max), tinted by a color, added and clamped to RGB8. Viewers
(openscope-qt) will likely do this on the GPU from Gray16 planes; galleries,
thumbnails and wsitools need it on the CPU.

```go
type ChannelDisplay struct {
    Channel   int
    Color     RGB
    Start, End float64 // display window, in stored units
    Min, Max   float64 // data range (slider bounds), from the data or the type
    Visible    bool
}
// RenderComposite takes a combine mode: additive (OMERO) or max ("lighten", large_image).
func (p *Pyramid) DisplayDefaults(z int) ([]ChannelDisplay, error)
func (p *Pyramid) RenderComposite(z int, src Region, out Size, d []ChannelDisplay) (*decoder.Image, error)
```

- **Colors** come from the file when present (OME `Color`, SCN, MIRAX);
  otherwise a fixed, documented palette.
- **Default windows** come from the data: percentiles (0.1–99.9) of each
  channel's coarsest level, because OME-TIFF and DICOM carry no rendering
  window. XT375 is the test case: a full-range window shows almost nothing.
- **Linear only** in the first version; no gamma.

## Formats, in order of the samples we hold

| Step | Format | Samples | Oracle | Notes |
|---|---|---|---|---|
| 1 | OME-TIFF channels, 8-bit | LuCa-7color | tifffile, every plane and level | Plane → IFD by `TiffData` (#58 already maps it); refuse when planes' level geometry differs |
| 2 | OME-TIFF 16-bit | XT375 | tifffile | Gray16; 16-bit resampling |
| 3 | Leica SCN | Leica-Fluorescence-1 | tifffile on the directories | internal per-channel reads exist (`tileIntoChannel`) |
| 4 | DICOM, plane per optical path | IDC HTAN (OHSU 8-bit in wsi-fixtures v11; HMS 15-bit; Sardana 16-bit JPEG 2000) | wsidicom | group instances by (level, optical path), the #15/#28 machinery with one more key |
| 5 | OME-TIFF Z | retina_large | tifffile | strips of 1 row and a **palette** photometric: measure whether the colormap is a ramp (values = intensities) before deciding how to expose it |
| blocked | MIRAX | 2 slides | — | which JPEG component holds which channel is unresolved |
| blocked | BIF, NDPI, DICOM Z | none | — | no samples; the API takes them when they come |

Each step ships on its own with its gates. Steps 1–2 decide the API; it
should not change after them.

## C API and Python

- **Plane views as pyramid ids:** `wr_plane(s, pyramid, c, z, &view)`
  returns an `int32` id accepted wherever a `pyramid` argument is taken.
  Every existing read works on planes with no new `_ex` functions, the same
  way the Go view does.
- `wr_channel_info` / `wr_focal_plane_info` (struct-size versioned, like
  `wr_associated_info`); `WR_PIXEL_GRAY8`, `WR_PIXEL_GRAY16`; a
  `WR_OPEN_PLANES` flag. C API 1.6.
- Python: `slide.pyramid(i).plane(c, z)`; Gray16 arrives as `numpy.uint16`.
- openscope-qt: report what it needs (the C calls above, a channel panel,
  GPU windowing); its session builds it.

## API examples

Sketches, not final signatures. Channels use XT375 (22 channels, 16-bit),
Z uses retina_large (2 channels × 64 planes). Existing calls are as in
`capi/wsireader.h` 1.5 and `python/wsireader/slide.py`.

### Go

Channels:

```go
s, err := wsireader.OpenFile("XT375.ome.tif", wsireader.WithPlanes()) // without it: today's #58 refusal
if err != nil {
    return err
}
defer s.Close()

p, _ := s.Pyramid(0)
for c, ch := range p.Channels {
    fmt.Println(c, ch.Name, ch.BitsStored, ch.Color) // 0 DNA1 16 &{0 0 255} ...
}

// One channel is an ordinary *Pyramid; every existing read works on it.
cd45, err := p.Plane(1, p.NominalFocalPlane)
lvl, _ := cd45.Level(0)
r := wsireader.Region{X: 2000, Y: 1500, W: 512, H: 512}
img, err := lvl.ReadRegion(r)
// img.Format == decoder.PixelFormatGray16; img.Pix holds little-endian uint16
_, err = lvl.ReadRegion(r, wsireader.WithFormat(decoder.PixelFormatRGB)) // fails: no RGB from Gray16

raw, _ := lvl.Tile(3, 2)         // that channel's stored Deflate tile
loc, _ := lvl.TileLocation(3, 2) // its bytes in the file, for tile servers

// The base pyramid: metadata reads, pixel reads fail.
base, _ := p.Level(0)
_, err = base.ReadRegion(r) // errors.Is(err, wsireader.ErrPlaneRequired)

// Display: a window and a color per channel, added into RGB8.
d, _ := p.DisplayDefaults(p.NominalFocalPlane) // windows from percentiles, colors from the file
d[1].Max = 4000
rgb, _ := p.RenderComposite(p.NominalFocalPlane,
    wsireader.Region{W: 5712, H: 4779}, wsireader.Size{W: 1024, H: 857}, d)
```

Z (retina_large):

```go
p, _ := s.Pyramid(0)
for z, fp := range p.FocalPlanes {
    fmt.Printf("z=%d offset=%+.1f µm\n", z, fp.OffsetMicrons) // per plane, not a fixed step
}
green, _ := p.Plane(1, 40) // channel 1, plane 40
img, _ := green.ReadRegionScaled(src, wsireader.Size{W: 512, H: 391}) // Gray8

// Focus through the stack: one channel, every plane.
for z := range p.FocalPlanes {
    v, _ := p.Plane(1, z)
    img, _ := v.ReadRegion(r)
    _ = img
}
```

A brightfield Z-stack (BIF, NDPI, once we have samples) needs no option:
the base pyramid reads the nominal plane as today, and the other planes
are RGB.

```go
s, _ := wsireader.OpenFile("stack.bif")
p, _ := s.Pyramid(0)
img, _ := p.ReadRegionScaled(src, out)        // nominal plane, RGB, as today
above, _ := p.Plane(0, p.NominalFocalPlane+1) // RGB; WithSRGB still applies the slide's ICC
```

### C (API 1.6)

```c
wr_open_opts oo = { .struct_size = sizeof oo, .flags = WR_OPEN_PLANES };
wr_slide s;
if (wr_open("XT375.ome.tif", &oo, &s) != WR_OK) { /* wr_last_error */ }

wr_pyramid_info pi = { .struct_size = sizeof pi };
wr_pyramid_info_get(s, 0, &pi); /* new tail fields: channel_count,
                                   focal_plane_count, nominal_focal_plane */

for (int32_t c = 0; c < pi.channel_count; c++) {
    wr_channel_info ci = { .struct_size = sizeof ci };
    wr_channel_info_get(s, 0, c, &ci); /* name[64], samples, bits_stored,
                                          has_color, color_rgb[3], component */
}

/* A plane view is a pyramid id: pass it wherever a pyramid argument goes. */
int32_t cd45;
wr_plane(s, /*pyramid*/ 0, /*c*/ 1, /*z*/ pi.nominal_focal_plane, &cd45);

wr_decode_opts d = { .struct_size = sizeof d, .pixel_format = WR_PIXEL_GRAY16 };
wr_image img = { .struct_size = sizeof img };                 /* data == NULL: size query */
wr_read_region(s, cd45, 0, 2000, 1500, 512, 512, &d, &img);
img.capacity = (size_t)img.stride * img.height;
img.data = malloc(img.capacity);
wr_read_region(s, cd45, 0, 2000, 1500, 512, 512, &d, &img); /* little-endian uint16 */

wr_tile_raw(s, cd45, 0, 3, 2, buf, cap, &n);              /* existing call, the plane's tile */
wr_read_region(s, 0, 0, 0, 0, 512, 512, &d, &img);        /* base pyramid: WR_ERR_PLANE_REQUIRED */

/* Z */
wr_focal_plane_info fi = { .struct_size = sizeof fi };
wr_focal_plane_info_get(s, 0, 40, &fi);                   /* fi.offset_microns */
int32_t g40;
wr_plane(s, 0, 1, 40, &g40);

/* Composite */
wr_channel_display cd[22];
wr_display_defaults(s, 0, z, cd, 22);
cd[1].max = 4000;
wr_render_composite(s, 0, z, x, y, w, h, out_w, out_h, cd, 22, &img); /* RGB8 */
```

### Python

```python
import numpy as np
import wsireader

with wsireader.Slide("XT375.ome.tif", planes=True) as s:
    p = s.pyramids[0]
    for ch in p.channels:
        print(ch.name, ch.bits_stored, ch.color)   # 'CD45', 16, (0, 255, 0)

    cd45 = p.plane(c=1, z=p.nominal_focal_plane)   # the same Pyramid type
    a = cd45.levels[0].read_region(2000, 1500, 512, 512)
    a.dtype, a.shape                               # uint16, (512, 512)

    d = p.display_defaults()                       # list of ChannelDisplay
    d[1].max = 4000
    rgb = p.render_composite(out=(1024, 857), display=d)  # uint8, (857, 1024, 3)

with wsireader.Slide("retina_large.ome.tiff", planes=True) as s:
    p = s.pyramids[0]
    offsets = [fp.offset_microns for fp in p.focal_planes]  # 64 values
    stack = np.stack([p.plane(1, z).levels[2].read_region(0, 0, 512, 391)
                      for z in range(len(p.focal_planes))])  # (64, 391, 512) uint8
```

### What the examples surface

- **Python needs a `Pyramid` class first.** `Slide.levels` reaches only
  pyramid 0 today, so `s.pyramids[i]` is new work. It's worth doing anyway
  for OME files that hold several images.
- **Z profiles take one `Plane()` call per plane.** A view is only an id,
  so that's cheap, but a `ReadRegionZ` that returns a whole stack could
  come later. Wait for a real Z sample to ask for it.
- **`WR_ERR_PLANE_REQUIRED` exists only if open question 2 is answered
  "choose a plane".** Channel 0 or a composite as the base wouldn't need
  it.

## Gates

- **Exact pixels per plane:** every plane, every level, compared to the
  oracle (tifffile, wsidicom); Gray16 bit-exact.
- **Plane isolation:** reading plane A then plane B through the same
  caches returns B's pixels (the image-id keying), under `-race`.
- **Refusals stay clear:** without `WithPlanes`, the #58 error is
  unchanged; RGB from Gray16 fails; planes with differing level geometry
  refuse to open.
- **Composite:** equals a reference composite computed in Python from the
  oracle's planes with the same windows and colors.
- **Brightfield unchanged:** every existing snapshot byte-identical.
- **CI fixtures:** IDC-HTAN-OHSU (wsi-fixtures v11) runs in CI. The OME
  samples are 0.7–2.1 GB; a small CC BY derivative of XT375 (a crop, kept
  as a pyramid, with attribution) could go into wsi-fixtures, but the real
  writer's files stay the local gate.

## Open questions for review

1. **Opt-in at open** (`WithPlanes`) vs. opening multichannel files for
   everyone. Recommended: opt-in.
2. **Base reads of a multichannel pyramid:** `ErrPlaneRequired`
   (recommended) vs. channel 0 vs. the default composite.
3. **RGB from Gray16:** refuse (recommended) vs. scale by the default
   window.
4. **Composite in wsireader** (recommended, for galleries, thumbnails and
   wsitools) vs. leaving it to consumers.
5. **C API plane ids** in the pyramid-argument space (recommended) vs.
   `_ex` functions with plane arguments.
6. **Composite combine mode:** additive (OMERO) vs. maximum (large_image's
   "lighten"); offering both is cheap.
