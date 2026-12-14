# libwsireader: the wsireader C API

`capi/` builds **libwsireader**, a C library over wsireader for every non-Go
consumer: the Python binding (`python/`) and native desktop apps. The public
header is [`wsireader.h`](wsireader.h). The design and its conventions are in
[`docs/superpowers/specs/2026-11-23-capi-design.md`](../docs/superpowers/specs/2026-11-23-capi-design.md).

This is a separate Go module, so its cgo dependency never reaches users of
the Go library. It always builds against the working tree (`replace ../`).
ICC → sRGB (`WR_DECODE_SRGB`) is the Go library's own color management
(`wsireader.Slide.ToSRGB`, lcms2 via `decoder/all`); `-tags nolcms2` leaves it out.
A slide whose profile can't be applied fails `WR_DECODE_SRGB` calls with
`WR_ERR_UNSUPPORTED`; `wr_srgb_check` reports that once per slide.
The slide's profile describes the pyramid (tiles, regions, `wr_thumbnail`, the
tissue of `wr_macro`). Since API 1.2 associated images follow their own profile
instead: `wr_associated_info.color_source` says whether an image has one
(`WR_COLOR_SOURCE_OWN`, e.g. a DICOM label), was built from the pyramid and so
takes the slide's (`WR_COLOR_SOURCE_SLIDE`, an Aperio SVS thumbnail, since
wsireader v0.76.0), or has none (`WR_COLOR_SOURCE_NONE`, returned unconverted
under `WR_DECODE_SRGB`); `wr_associated_icc_profile` and
`wr_associated_srgb_check` mirror `wr_icc_profile` and `wr_srgb_check` per image.

## Layout

| File | Role |
|---|---|
| `wsireader.h` | public header, hand-written (Go's generated one isn't MSVC-compatible) |
| `libwsireader.def` | Windows export list for an MSVC import library, generated from the header |
| `capi.go` | `//export` functions, handle table, buffer conventions |
| `json.go`, `enums.go`, `errmap.go`, `version.go` | metadata/TIFF-tag/DICOM-series JSON, frozen enum codes, Go error → status code mapping, version and codec probes |
| `internal.h` | frozen API 1.0 struct layouts and the struct-growth rules |
| `errors.c` | per-thread last error |
| `header_test.go`, `json_test.go` | header ↔ `//export` sync, frozen constant values, `.def` freshness; JSON schemas |
| `test/smoke.c`, `test/threads.c`, `test/dlopen.c` | C tests against a built library and a real slide (`smoke <slide> [dicom-folder]`); run-time loading (`dlopen`) |

## DICOM series (API 1.2)

A folder of `.dcm` files can hold several slides, one DICOM series each.
`wr_dicom_list_series(path, dst, capacity, out_len)` lists them without
opening anything: a JSON object `{"api_version": [1, 2], "series": [...]}`
with each series' UIDs, container / specimen identifiers, accession number,
series description and number, instance and VOLUME-level counts, roles, an
`open_path` and a `dominant` flag (the series `wr_open(folder)` picks). To
open one, set `wr_open_opts.dicom_series_uid`; NULL or `""` keeps the default.
A non-DICOM path gives `WR_ERR_FORMAT`, a series that isn't there (or a `.dcm`
of another series) `WR_ERR_RANGE`. Libraries before API 1.2 ignore the field,
so check `wr_api_version` first. An opened DICOM slide's `wr_metadata_json`
`properties` include `dicom.series_count`. Schema and rules:
[`docs/formats/dicom.md`](../docs/formats/dicom.md#listing-and-choosing-a-series).

## BMP tiles (API 1.5)

`WR_COMPRESSION_BMP` (12) is a level or associated image stored as an
uncompressed Windows bitmap: MIRAX slides written with `IMAGE_FORMAT = BMP24`
(#40). `wr_tile_raw` returns the BMP file; decoded reads work in every build.
A library before API 1.5 refuses such a slide at open.

## Tile locations (API 1.4)

For serving stored tiles straight from object storage with one range read.
`wr_tile_location_get(s, pyramid, level, x, y, &loc)` fills a
`wr_tile_location` with `source`, `offset` and `length`: the tile's stored
bytes are `length` bytes at `offset` of file `wr_source_path(s, source, ...)`
(`wr_source_count` gives the number of files). Paths are relative to the path
given to `wr_open` (its folder, when that is a file), with forward slashes.

When `wr_tile_prefix` returns bytes (shared JPEG tables: SVS JPEG, generic
TIFF, legacy BIF, Philips), splice them in before the body's first SOS marker
(`FF DA`) to get exactly `wr_tile_raw`; otherwise the bytes are the tile.
Tiles wsireader builds (every NDPI level, blank fills, one-frame OME-TIFF
levels) and bare DZI give `WR_ERR_NOT_STORED` (new code, -12); empty cells
`WR_ERR_SPARSE`. Libraries before API 1.4 don't export these functions.

## Dev build

Needs cgo, the codec libraries the Go library uses, and lcms2 (`pkg-config lcms2`).

```sh
make capi                                  # sync tests + build/libwsireader.{so,dylib,dll}
make capi-smoke SLIDE=path/to/slide.svs    # + C smoke and close-race tests
```

This dev build links codecs and lcms2 dynamically.

## Release builds

Each `v*` release of wsireader has a libwsireader archive per platform
attached, plus a `SHA256SUMS` file:

| Archive | Library |
|---|---|
| `libwsireader-<v>-linux-x86_64.tar.gz`, `-linux-aarch64` | `lib/libwsireader.so` (glibc ≥ 2.28, manylinux_2_28) |
| `libwsireader-<v>-macos-arm64.tar.gz`, `-macos-x86_64` | `lib/libwsireader.dylib` (install name `@rpath/libwsireader.dylib`; macOS ≥ 11.0 arm64, ≥ 10.13 x86_64) |
| `libwsireader-<v>-windows-x86_64.zip` | `bin/libwsireader.dll`, `lib/libwsireader.lib` (MSVC import library), `lib/libwsireader.def` |

Each has `include/wsireader.h`, `LICENSE`, `NOTICE`, this README and
`licenses/` (notices for every statically linked library). The libraries are
self-contained. The six codecs and lcms2 are linked in statically, and each
library depends only on the OS. AVIF decodes through dav1d; no AV1 encoder
is linked in. Dependencies:
- Linux: libc, libm, libpthread, libdl, librt, libstdc++, libgcc_s.
- macOS: `/usr/lib` and system frameworks.
- Windows: DLLs in `System32` only, with the MinGW C/C++ runtime linked in, so
  an MSVC program links `libwsireader.lib` and ships `libwsireader.dll` beside it.

The `libwsireader` workflow (`.github/workflows/libwsireader.yml`) builds them
with `scripts/build-release.sh`. That script runs the Go tests, builds
against the vcpkg static triplets through `pkg-config --static`
(`tools/pkgconfig-static`), and fails unless every `libwsireader.def` function
is exported, only OS libraries are linked, and no AV1 encoder is linked in.
The workflow then runs `test/smoke.c` and `test/threads.c` against the
packaged library; on Windows the smoke test is compiled by MSVC and run with
nothing but the DLL and `System32` on `PATH`. The same workflow builds and
tests (without attaching anything) on pull requests that touch `capi/` or its
build inputs.

To attach archives to an existing release, run the workflow by hand with
`release_tag` set. To build locally, install the codecs with
`vcpkg install --triplet <triplet> --x-feature=capi
--overlay-triplets=.github/vcpkg-triplets` and run
`capi/scripts/build-release.sh <version> <platform> vcpkg_installed/<triplet> dist`.

## Changing the API

1. Edit `wsireader.h` and the matching `//export` function. Append to structs;
   never reorder or remove fields, and never renumber constants.
2. Bump `WR_API_VERSION_MINOR` (additive) in both `wsireader.h` and `version.go`.
3. Run `go test -run TestDefFile -update .` to regenerate `libwsireader.def`,
   then `go test .`.
