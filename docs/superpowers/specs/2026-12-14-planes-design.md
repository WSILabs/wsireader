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
    Min, Max  float64 // window in stored units
    Visible   bool
}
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
