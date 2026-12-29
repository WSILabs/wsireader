# Aperio SVS

Aperio's scanned-slide format, produced by Leica Aperio scanners (most common digital pathology format in the United States as of 2026). File extension `.svs`.

## Format basics

- **TIFF dialect**: classic TIFF or BigTIFF; either is detected automatically.
- **Detection**: page 0 `ImageDescription` (tag 270) starts with `Aperio`.
- **Pyramid layout**: top-level IFDs. Page 0 is the base level; subsequent tiled pages are reduced levels until a non-tiled or `NewSubfileType`-flagged page begins the associated-image trailer.
- **Compression**: tiles can be JPEG (`Compression=7`) or JPEG 2000 (`Compression=33003` / `33005`, Aperio-specific values).
  wsitools' archives written with `--allow-nonconformant` store levels in
  codecs SVS doesn't define: WebP (50001), JPEG XL (50002), AVIF (60001),
  HTJ2K (60003), or Deflate (8). The reader reads them as generic TIFF
  does (since #195): `Level.Compression` names the codec and the tiles
  decode where the codec is built.
  `Validate` warns (`nonstandard-compression`) on each level in WebP,
  JPEG XL, AVIF or HTJ2K, which OpenSlide and Bio-Formats refuse; Deflate,
  which both read, isn't flagged (#198).
- **Metadata**: `ImageDescription` carries an Aperio software banner on line 1 followed by `|`-separated `key = value` pairs (`MPP`, `AppMag`, `Filename`, etc.).

## What's supported

| Capability | Status | Notes |
|---|---|---|
| Tiled levels (JPEG) | ✅ | JPEGTables spliced, plus the Adobe APP14 RGB marker for Aperio's RGB-not-YCbCr colorspace unless the page is tagged YCbCr (#164); Aperio's files match Python opentile byte-for-byte |
| Tiled levels (JPEG 2000) | ✅ passthrough | We emit raw JP2K codestream bytes; downstream caller decodes. Decode/encode is parked at [#1](https://github.com/WSILabs/wsireader/issues/1) |
| Associated label | ✅ | LZW-compressed strip page (often Predictor=2). `Bytes()` restitches multi-strip → single re-encoded LZW stream (L10, v0.3); `Decode()` returns faithful RGB(A) pixels with the predictor reversed (opentile-go#20) — prefer it for pixels |
| Associated overview | ✅ | JPEG strip page; assembled via `internal/jpeg.ConcatenateScans` with restart-interval byte-equality vs Python |
| Associated thumbnail | ✅ | Same shape as overview. Written by Aperio software, it is built from the pyramid (measured, #53), so the slide's ICC profile describes it (`ColorSourceSlide`); so is a wsitools crop's (first line `Aperio Image, wsitools/<v>` with a crop chain, measured, #177). Grundium's is recolored, and a wsitools conversion (`Aperio Image, wsitools/<v>`, usually followed by `(from <source>)`, with no crop chain) may carry its source's: both stay `ColorSourceNone` |
| BigTIFF | ✅ since v0.2 (`scan_620_.svs`, `svs_40x_bigtiff.svs` exercise this) |
| Format-specific metadata | ✅ via `svs.MetadataOf(t)` — exposes MPP, SoftwareLine, Filename |

## Edge tile semantics

Tiles are stored at full `TileSize` regardless of position; right-edge and bottom-edge tiles include padding bytes in the unused region (the TIFF tile format stores them this way — wsireader does not add the padding). The padding region's pixel content is encoder-specific (typically replicated edge pixels). wsireader returns the bytes verbatim per the byte-passthrough invariant. Consumers should clip rendered output to the meaningful sub-rect:

```go
contentW := min(ts.W, sz.W - x*ts.W)
contentH := min(ts.H, sz.H - y*ts.H)
```

Matches upstream Python opentile (`get_tile()` is also byte-passthrough). SZI/DZI is the exception — its readers return border-sized tiles per spec; see `docs/formats/szi.md`.

## Recognized SVS writers

SVS is the WSI ad-hoc standard — the format originated with Aperio but is
now written by multiple vendors. wsireader detects the writer from the
ImageDescription tag's first line and adjusts `ScannerManufacturer`,
`ScannerModel`, and Properties namespacing accordingly.

| Writer first-line marker | Detected `ScannerManufacturer` | Detected `ScannerModel` | Properties namespace | Status |
|---|---|---|---|---|
| `Aperio Image Library v...` | `Aperio` | empty | `aperio.<key>` | ✅ canonical; verified on `CMU-1-Small-Region.svs`, `CMU-1.svs`, `JP2K-33003-1.svs` |
| `Aperio Leica Biosystems <model> v<version>` (an Aperio GT450 scanner's own banner, #182) | `Leica Biosystems` | `<model>` (`GT450 DX`, `GT450`) | `aperio.<key>` | ✅ verified on three GT450 DX v1.2.4 scans (local, not shareable); the maker is named as Leica's GT450 DICOM export names it (openslide-testdata Leica-4). The keys are Aperio's, so the namespace is `aperio`, not the maker's |
| `Aperio Image, Grundium Ocus` | `Grundium` | `Ocus` | `grundium.<key>` | ✅ verified on `scan_620_.svs`, `svs_40x_bigtiff.svs` |
| `Aperio Image, wsitools/<v> (from <maker> <model>)` (a wsitools conversion, #177) | `<maker>` (first word of the source wsitools names, or `Leica Biosystems`) | `<model>` (the rest) | `<maker>.<key>` (lowercased; `aperio` for Leica Biosystems) | ✅ `Writer` is `wsitools/<v>`; matches what wsireader reports for the source (Ventana-1.bif: `Roche`, `VENTANA DP 200`); without `(from`, the next row |
| `Aperio Image, <vendor> [<model>]` | `<vendor>` (first whitespace-separated word) | `<model>` (remainder) | `<vendor>.<key>` (lowercased, any `/<version>` dropped: wsitools writes `wsitools/0.48.0`) | best-effort; pattern extension when fixtures surface |
| Any other first-line pattern | empty | empty | `svs.<key>` (format-default fallback) | best-effort; standardized SVS keys (MPP, AppMag) still populate cross-format Metadata |

**Exports report the scanner, not the exporter** (#177). In an ImageScope
or wsitools export (below), the first line names the software that made the
export, and the oldest banner in the chain is normally the scanner's own
line. There, `ScannerManufacturer`, `ScannerModel` and the Properties
namespace come from that oldest banner, while `Writer` and
`ScannerSoftware` still come from the first line. So an ImageScope export
of a Grundium scan reports `Grundium`/`Ocus` and `grundium.<key>`, with
`Writer` "Aperio Image Library v12.4.7", and a wsitools crop of CMU-1
reports `Aperio` and `aperio.<key>`, with `Writer` "wsitools/0.48.0".

Two more cases:
- **No recognized maker:** when the oldest banner names no maker the table
  above recognizes, the first line's writer is kept, as before #177. An
  example is a source with no description.
- **A wsitools conversion:** a wsitools conversion to SVS, which has no
  chain, names its source in `(from <maker> <model>)` (table above). That
  source is the scanner, whether the conversion is the file itself or the
  oldest banner of an export of it.

**Standardized vs. vendor-specific keys.** SVS-format-defined keys
(`MPP`, `AppMag`, `ScanScope ID`, `Filename`, `User`, `Date`, `Time`)
populate cross-format `Metadata` (MPP.X/MPP.Y, Magnification,
ScannerSerial, etc.) regardless of writer. Vendor-specific extensions
land under the writer-namespaced Properties bucket.

**Why this matters:** pre-v0.18, every SVS got `ScannerManufacturer = "Aperio"`
even when the actual writer was Grundium. v0.18's per-writer detection
fixes this attribution bug. Future writers (3DHistech via SVS export;
others) follow the same pattern automatically — the fallback
namespace ensures parsing doesn't break for unrecognized writers.

## What's not supported

| Capability | Status | Why |
|---|---|---|
| Corrupt-edge tile reconstruct | ❌ deferred → [#1](https://github.com/WSILabs/wsireader/issues/1) | None of our local SVS fixtures exhibits the bug. Upstream's reconstruct chain is ~12 tasks of new cgo + a Pillow BILINEAR port; speculation without a real triggering slide. A zero-length tile reads as described under [Empty tiles](#empty-tiles): empty at offset 0, otherwise `ErrCorruptTile`. |
| JPEG 2000 decode | ✅ supported | OpenJPEG via `decoder/jpeg2000`; `JP2K-33003-1.svs` reads in CI (RGB/YCbCr codestream fix v0.45.1, [opentile-go#53](https://github.com/WSILabs/opentile-go/issues/53)). Native JP2K tile passthrough (the v0.1+ behavior) is also unaffected. JP2K *encode* is out of scope — wsireader is a reader; tile encoding is writer-side (wsitools). |

## Parity

**Byte-identical to Python opentile 0.20.0** on every sampled tile and every associated image, across our 5 fixtures (`CMU-1-Small-Region.svs`, `CMU-1.svs`, `JP2K-33003-1.svs`, `scan_620_.svs`, `svs_40x_bigtiff.svs`). Verified by `tests/oracle/parity_test.go`.

## Empty tiles

A tile whose offset and byte count are both 0 is empty (#138): the raw reads and the location return `ErrSparseTile`, and region reads fill the tile with white. A byte count of 0 at another offset is `ErrCorruptTile`. The details are in [generictiff.md](generictiff.md#empty-tiles).

Upstream opentile treats a zero-length tile on the right or bottom edge of a reduced level as Aperio's corrupt-edge bug, and rebuilds the whole edge from the level above ([#1](https://github.com/WSILabs/wsireader/issues/1)). wsireader doesn't. Such a tile at offset 0 reads as empty, as it does in tifffile and OpenSlide. No local SVS has one (decided 2026-12-23).

## Deviations from upstream

None on any local sample: every sampled tile and associated image matches Python opentile 0.20.0. Empty tiles and the corrupt-edge case above differ ([deferred.md §1a](../deferred.md#1a-deviations-from-upstream-python-opentile)), but no local SVS has either.

## Cross-format Metadata mapping (v0.17)

Aperio's `ImageDescription` carries `key = value` pairs (`MPP`, `AppMag`, `User`, etc.). v0.17 surfaces them on the cross-format `wsireader.Metadata`:

| Aperio source | cross-format Metadata position |
|---|---|
| `MPP` | `MPP.X`/`MPP.Y` (set both; `MPP.Symmetric()` returns the value since X == Y by construction) |
| `AppMag` | `Magnification` |
| `Date` + `Time`, and `Time Zone` when present | `AcquisitionDateTime`: the scanner's wall clock, with the recorded offset (`GMT-05:00`, `GMT+0200`; #186), else labeled UTC |
| ImageDescription verbatim | `ImageDescription` |
| `User` | `Properties[PropertyUserName]` (canonical) AND `Properties["aperio.User"]` (vendor passthrough) |
| every other Aperio kv | `Properties["<namespace>.<key>"]`: `aperio`, `grundium`, ... after the scanner's maker, except `aperio` for Leica Biosystems' GT450 (see "Recognized SVS writers"), `svs` when unrecognized (vendor passthrough — all keys passing the SVS reader's `isAperioKey` filter) |
| SoftwareLine (canonical Aperio) / comma-suffix writer (Grundium et al., from v0.18 detection) | `Metadata.Writer` (v0.20) |
| the newest ImageScope export's Description text, when it has one | `Properties[PropertyComments]` (#172) |

`svs.MetadataOf(t)` continues to expose the format-specific `MPP`, `SoftwareLine`, and `Filename` fields; the cross-format additions are duplicates surfaced through the embedded `wsireader.Metadata`. It also has `Exports`, below.

## ImageScope exports and their descriptions

Aperio ImageScope's Extract Image Region writes a new SVS file. Its Description box goes into level 0's ImageDescription, and the export keeps the source's own description after it (#172). `svs.Metadata.Exports` lists the exports, newest first, each with its `Software` line, `Geometry` and `Description`. It is empty for a file as the scanner wrote it.

Descriptions were measured on ImageScope 12.4.7 exports of Aperio and Grundium scans (2026-12-27). The chain without descriptions has the same form in exports by ImageScope 9.1.5, 10.2.41, 11.2.1, 12.0.14 and 12.2.2. An export writes:

```
software \r\n geometry ;description ;source |properties
```

- **Geometry** is the source's level-0 size, the region in brackets (left out for the whole image), the tile size, the output size after ` -> ` when the region was scaled, and the compression: `46000x32914 [42673,5576 2000x2000] (256x256) JPEG/RGB Q=70`.
- **The description** is left out when the box is empty.
- **The source part** is the source file's ImageDescription up to its first `|`. For a crop of a crop it holds the earlier exports in the same form, so a chain reads newest first:

  ```
  Aperio Image Library v12.4.7 \r\n1610x1490 [100,100 1270x1142] (256x256) JPEG/RGB Q=70;third export;
  Aperio Image Library v12.4.7 \r\n2000x2000 [300,300 1610x1490] (256x256) JPEG/RGB Q=70;second export; with a semicolon;
  Aperio Image Library v12.4.7 \r\n46000x32914 [42673,5576 2000x2000] (256x256) JPEG/RGB Q=70;first export;
  Aperio Image Library v10.0.51\r\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20|...
  ```

  (broken into lines at each export here; the file has line breaks only where `\r\n` is shown).

How the reader splits it:

- **A description ends at the first `;` segment that starts the source's description.** That segment holds the source's software line, which ends in `\r\n`, or a bare `\n` in older Aperio libraries and in wsitools' copies. ImageScope's Description box can't take a line break, since Enter presses Export. One file shows a third form: ImageScope 9.1.5's copy of an Aperio FS90 scan's description has two spaces where the line break was (`Aperio Image Library vFS90 01  34680x32044 [...`). So a segment that starts with `Aperio Image` and has a geometry after it also starts the source. A description typed to look like that would be cut there.
- **A `;` typed in the box is written as is**, so the segments before that point are joined back with `;`.
- **A `|` typed in the box ends the description there.** ImageScope treats the box as `description|properties`: `before the pipe|Injected = yes` gives the description `before the pipe`, and `Injected = yes` joins the property list, so it reads as `Properties["aperio.Injected"]`.
- **Characters outside ASCII** are written in the Windows code page. On an English-language Windows that is Windows-1252, and characters it lacks were already `?` in the dialog. The reader takes the text as UTF-8 when its bytes are valid UTF-8, else as Windows-1252, as QPTIFF's descriptions are read. An export from Windows set to another code page would be decoded wrongly; no sample has one.
- **A level-0 line without `;` after its geometry** is the scanner's own, and ends the chain. So does an export of a source with an empty description whose box was left empty, which records nothing to report. No file shows a source with an empty description.
- **At most 64 exports are read** from one description. Real files have up to four; the limit stops a crafted tag from listing millions.

wsitools' crops write the same form and are read the same way. Through wsitools 0.48 their first line is `Aperio Image Library v<wsitools version>`; WSILabs/wsitools#220 changes it to `Aperio Image, wsitools/<version>`. Either way the scanner comes from the oldest banner (above), and the thumbnail, which wsitools rebuilds from the cropped pyramid, keeps the slide's color. wsitools#220 also chains a downsample of an SVS this way, with the whole source as its region (`2000x2000 [0,0 2000x2000] (256x256) -> 1000x1000 JPEG/RGB Q=85`); it keeps the source's thumbnail, rebuilt from the same pixels, so that thumbnail keeps the slide's color too.

`Properties[PropertyComments]` is the newest export's description, set only when that description isn't empty. The earlier ones are in `Exports`. `ImageDescription` keeps the tag's bytes unchanged.

## Tile order in the file

Measured 2026-12-14 by sorting each level's stored tiles (`TileLocations`) by offset (#66).

- **Aperio scanners: level 0 is column-major**, column by column from the left, each top to bottom: CMU-1, CMU-2, JP2K-33003-1, 239551. Their other levels are row-major. So the order differs between levels of one file.
- **Grundium** (scan_620_, svs_40x_bigtiff) and **ImageScope exports** (590_crop_*) are row-major on every level.

`Level.TileOrder` reports the order per level; `Level.TilesInFileOrder` lists the stored tiles by offset, for reading a file front to back whatever its order (#66).

## Implementation references

- Our package: `formats/svs/`
- Our metadata accessor: `svs.MetadataOf(wsireader.Tiler) (*Metadata, bool)` exposing the embedded `wsireader.Metadata` plus `MPP`, `SoftwareLine`, `Filename`.
- Upstream Python: [`opentile/formats/svs/`](https://github.com/imi-bigpicture/opentile/tree/main/opentile/formats/svs).
- Upstream tifffile detection: `tifffile.TiffPage.is_svs` (the `Aperio` prefix check).
- Aperio APP14 byte sequence ported verbatim from `opentile/jpeg/jpeg.py` (preserved as `internal/jpeg.adobeAPP14`).

## Known issues + history

- **L10** (closed v0.3): SVS LZW labels in multi-strip layout previously returned strip 0 only. Now decoded/restitched/re-encoded as a single LZW stream. (opentile-go#20: the re-encoder's large-stream LZW corruption was fixed in `internal/tifflzw`, and `AssociatedImage.Decode()` now returns faithful pixels with Predictor=2 reversed — the recommended path for label pixels.)
- **L18** (closed v0.3): `ConcatenateScans` rejected `ColorspaceFix=true` without JPEGTables; matches Python's gate now (skip splice + APP14 when tables absent — required for Grundium SVS).
- **L7 + L11** (closed v0.3): MCU size derived from SOF rather than hard-coded 16×16. Affected NDPI overview crop and SVS associated-image DRI; CMU-1-Small-Region.svs uses 4:4:4 (MCU 8×8) and tripped the hardcode.
- **L1** (closed v0.3): `SoftwareLine` had a trailing `\r` (CRLF parsing fix in `formats/svs/metadata.go`).

See [`docs/deferred.md`](../deferred.md) for the full reasoning + commit references.
