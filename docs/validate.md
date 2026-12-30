# Validate — structural WSI validation

`wsireader.ValidateFile` / `wsireader.Validate` / `(*Slide).Validate` report the
*general nature* of structural problems in a WSI file without decoding pixels.
The result is enough to decide *re-scan / re-convert / reject / file a bug against
the writer*.

## Entry points

```go
// ValidateFile opens path (single file or DICOM series directory) and validates.
func ValidateFile(path string, opts ...ValidateOption) (*Report, error)

// Validate validates an in-memory or streamed source.
func Validate(r io.ReaderAt, size int64, opts ...ValidateOption) (*Report, error)

// Validate runs Tier-1 checks on an already-open slide (no Tier 0, no error
// return — the slide is already open, so nothing can fail operationally).
func (s *Slide) Validate(opts ...ValidateOption) *Report
```

**Operational error vs. finding.** The Go `error` return is *operational only*:
it is returned only when the bytes are genuinely unusable — path missing or
unreadable, `size <= 0`, I/O fault. A file that **fails to open** or is
structurally broken returns a `*Report` (never a Go error), so callers can
uniformly check `report.OK()`. A file that did not open carries exactly one
`CheckUnopenable` Error finding and `Report.Format == FormatUnknown`.

## Report and Finding model

```go
type Report struct {
    Format   Format    // detected format; FormatUnknown when unopenable
    Findings []Finding
}

type Finding struct {
    Severity Severity  // Info, Warning, or Error
    Code     CheckCode // stable problem category (see catalog below)
    Message  string    // human context, e.g. "200 tiles reference offsets past EOF"
    Pyramid  int       // coarse locus; -1 when whole-file or not applicable
    Level    int       // coarse locus; -1 when not applicable
    Count    int       // occurrences rolled up under this (Code, locus); >= 1
}
```

`report.OK()` returns `true` iff there are no `Error`-severity findings.
Warning and Info findings do not affect `OK()`.

`report.Worst()` returns the highest severity present (useful for exit codes);
returns `Info` for an empty report.

**Rollup.** Many occurrences of the same problem at the same locus collapse
to a single `Finding` with `Count == N` and a summary `Message`. The report
conveys the general nature and scale, not a per-occurrence repair list.

## Check catalog

| Code | Severity | Fires when |
|------|----------|-----------|
| `CheckUnopenable` | Error | `Open` dispatch fails (no format matches, or the matched reader errors). Wrapped reason in `Message`; `Report.Format == FormatUnknown`. |
| `CheckOffsetsOutOfBounds` | Error | Any tile/strip/frame `offset+length` points past EOF, overflows, or is negative. The headline check — catches truncation and dangling pointers that `Open` silently passes. |
| `CheckTileGridMismatch` | Error | The tile offset-array length disagrees with `ceil(W/tw)·ceil(H/th)`, or a level reports zero dims / zero tiles. |
| `CheckNonConformantFormat` | Error | The file breaks its format's specification in a way the reader works around, but other readers may not: e.g. a DICOM offset table that doesn't match the fragments, or a DICOM thumbnail whose Total Pixel Matrix is swapped against its frame (#87). COG-WSI conformance violations stay fatal at Open (`unopenable`). |
| `CheckInconsistentPyramid` | Warning | Level dimensions not monotonically shrinking, or downsample ratios drift beyond the existing generic-TIFF tolerance. |
| `CheckMissingMetadata` | Warning | Expected-but-optional fields absent (e.g. MPP, objective power). |
| `CheckUnverifiedIndex` | Warning | A frame index in the file the reader couldn't verify and so didn't use, though the format allows it (e.g. a DICOM Basic Offset Table whose last frame spans several fragments). The slide reads correctly; locating its frames costs a scan. |
| `CheckUnverifiedVersion` | Warning | A format version the reader hasn't been checked against (e.g. an NDPI FileFormat other than 1); read as the known version. |
| `CheckCorruptData` | Error | Compressed image data whose structure is broken, so it can't be decoded whole. Today: every JPEG associated image (label, overview, thumbnail, ...) has its markers walked, without decoding; a missing SOI or EOI, a second SOI, or a segment running past the end is flagged at pyramid and level −1 (#88: a 3DHISTECH overview that starts over from its first byte after 1 MiB). An image whose bytes the reader can't produce (a missing codec, a layout it doesn't assemble) is skipped. Pyramid tiles aren't walked. |
| `CheckEmptyLevel` | Warning | A level has no stored tile: every cell is empty (`ErrSparseTile`), e.g. a TIFF level whose tile offsets and byte counts are all 0 (#148). A sparse level leaves out its background tiles, so one that leaves out every tile is more likely damage; it reads as background. Only what the file stores is walked: where the reader lists the cells holding stored tiles (DICOM, MRXS, Leica SCN), only those, so a grid the file merely declares isn't visited and the gaps between Leica SCN regions don't count; elsewhere the tile table, up to its first cell that isn't empty. A pyramid's planes share the finding; its `Count` is the number of planes empty at that level. |
| `CheckProvisionalValue` | Warning | A value the file's specification doesn't list yet, which a change to the specification in progress would add. Today: a DICOM Whole Slide Microscopy instance whose Photometric Interpretation is `XYB` (#189). PS3.3 C.8.12.4.1.5 lists MONOCHROME2, RGB, YBR_FULL_422, YBR_ICT and YBR_RCT, and CP 2693 (in Work, December 2026) would add XYB. JPEG XL decoders ignore the label (PS3.5 8.2.15), so the slide reads the same; readers that check the list may refuse it. Levels are flagged at their pyramid and level, labels, overviews and thumbnails at −1/−1. Other values outside the list aren't checked. |
| `CheckNonstandardCompression` | Warning | A level stored in a codec its format doesn't define, which other readers of the format refuse. Today: SVS and OME-TIFF levels under TIFF Compression 50001 (WebP), 50002 (JPEG XL), 60001 (AVIF) or 60003 (HTJ2K), which wsitools writes into archives only with `--allow-nonconformant` (#198). wsireader reads them as generic TIFF does, so the slide reads correctly; OpenSlide 4.0.1 and Bio-Formats 9.0.0 refuse such a file (measured on SVS for all four codes, on OME-TIFF for JPEG XL). Deflate (8, 32946), which both read (measured with 8), and JPEG 2000 under 34712 in SVS, which Bio-Formats reads and no known writer uses, aren't flagged. Generic TIFF and COG-WSI define no codec list and aren't checked, nor are associated images. Each level is flagged once at its pyramid and level; a pyramid's planes share the finding, its `Count` being the number of planes stored that way. |
| `CheckPhotometricMismatch` | Warning | A label that contradicts how the image data is coded. Today: a three-sample DICOM instance under a JPEG XL transfer syntax (`.110`, `.111`, `.112`) whose Photometric Interpretation contradicts how its first frame is coded, which the frame's headers say (read as `Inspect` reads them, without decoding), or the transfer syntax: RGB coded in XYB (whether that is valid is unsettled, so the message states the facts only), RGB coded in YCbCr (PS3.3 C.8.12.4.1.5: RGB "is not used when the compressed components are actually YBR"), XYB coded in RGB or YCbCr, YBR_FULL_422 coded in RGB or XYB, and YBR_FULL_422 under `.110` or `.112` (PS3.5 Table 8.2.15-1 allows it for three samples only under `.111`; this needs no frame). JPEG XL decoders ignore the label (PS3.5 8.2.15), so the slide reads the same; a copier or validator that trusts it is misled. Not flagged: a coding the header walk can't tell (headers it can't read, a color space only an ICC profile names, CMYK, frames coded differently), other labels (YBR_FULL, YBR_ICT, YBR_RCT, MONOCHROME2, ...), one-sample images, other transfer syntaxes, and chroma subsampling (4:2:0 under YBR_FULL_422 is common practice). One finding per instance, levels at their pyramid and level, labels, overviews and thumbnails at −1/−1. |
| `CheckOrphanIFD` | Info | Unreferenced IFDs present (generic-TIFF already flags these as `DirOther`). Legal-but-unusual. _(v1: not emitted — orphan-IFD detection is deferred until a reader reachability map is wired; the code is reserved.)_ |

The catalog is open-ended — new `CheckCode` constants are additive.

## The four fences — what "valid" does and does not mean

"Passes Validate" means the file is *well-formed per wsireader's reader*: it
opens, its declared structure is internally consistent (grid math, pyramid shape,
required metadata present), and its tile/byte pointers land in-bounds.

Four things it does **not** mean:

1. **Valid ≠ correct pixels.** Structural validation cannot catch "decodes fine
   but shows garbage" — e.g. the BIF serpentine tile-misplacement bug (opentile-go#57) or an
   LZW writer corruption that produces a structurally-perfect but visually-wrong image. Those
   files are *structurally perfect*. Catching them requires pixel comparison against
   an independent oracle (`tests/oracle` / tifffile / openslide / dciodvfy), which
   is fundamentally outside a self-contained `Validate()`. Even the reserved Tier 2
   only catches "won't decode," never "decodes wrong."

2. **Valid ≠ spec-conformant.** Validate checks against wsireader's *own model*
   of each format, not the format spec's full MUST/SHOULD list. True DICOM IOD
   conformance is `dciodvfy`; OME-XML schema conformance is `ome-types`. Validate
   does not reimplement them.

3. **As-detected, not as-intended.** A broken SVS that no longer sniffs as SVS
   and falls through to the generic-TIFF catch-all can report OK *as
   generic-TIFF*. `Report.Format` names the detected format; matching that against
   intent is the caller's job (there is deliberately no expected-format parameter).

4. **Not a repair tool.** Validate reports nature; it never mutates a file.

## Example

```go
import (
    "github.com/wsilabs/wsireader"
    _ "github.com/wsilabs/wsireader/formats/all"
)

rep, err := wsireader.ValidateFile("slide.svs")
if err != nil {
    // genuinely unreadable input (path missing, I/O fault)
    log.Fatal(err)
}
if !rep.OK() {
    for _, f := range rep.Findings {
        fmt.Printf("%s [%s] %s (x%d)\n", f.Severity, f.Code, f.Message, f.Count)
    }
}
fmt.Println("detected format:", rep.Format)
```

On an already-open slide:

```go
rep := slide.Validate()
if !rep.OK() { /* ... */ }
```

## Tier 2 (reserved, not built)

Pixel-decode checks (catching "won't decode" corrupt bitstreams) are reserved as
an additive seam via `...ValidateOption`. They are not built in v1; the option
type is defined but ships with zero concrete options. A future
`WithTileDecodeCheck(sample)` adds Tier 2 without changing any of the three entry
point signatures or the `Finding`/`Report` shapes.
