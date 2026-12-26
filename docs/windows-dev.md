# Building wsireader on Windows

wsireader builds on Windows (x86-64) with **cgo + all six codec decoders**
(jpeg, jpeg2000, htj2k, jpegxl, avif, webp) plus lcms2. cgo needs a
MinGW-w64/gcc toolchain (not MSVC), and the codec C libraries come from
**vcpkg** with the `x64-mingw-static` triplet (openjph, for HTJ2K, isn't an
MSYS2 package, so vcpkg is the only MinGW route for it).

The recipe below is the `integration-windows` job in
`.github/workflows/ci.yml`, made local. Pure-Go work needs none of it:
`CGO_ENABLED=0 go test ./...` runs with a plain Go install, and every
codec-dependent test skips.

## Toolchain: match CI exactly

Use **winlibs GCC 15.3 (MSVCRT build)**, the same zip CI uses (the URL is in
the "Install MinGW GCC 15.3" step of `ci.yml`). Don't use MSYS2: it now ships
GCC 16, which released CMake can't ABI-probe for the vcpkg codec build, and its
runtime DLLs crash winlibs-built C++ codecs when both are on PATH.

Keep the toolchain **off the global PATH**, so MSVC-based builds on the same
machine (e.g. openscope-qt) are unaffected. `scripts/devenv.sh` expects this
layout (override the root with `WR_TOOLS`):

```
%USERPROFILE%\tools\mingw-go\
  winlibs\mingw64\bin\   winlibs GCC 15.3 msvcrt (unzipped as-is)
  vcpkg\                 vcpkg at vcpkg.json's "builtin-baseline"
```

## One-time setup

1. **Go** from https://go.dev/dl/. The `go 1.25.0` directive in `go.mod`
   fetches a matching toolchain if yours is older.
2. **pkg-config**, as CI does (admin PowerShell, needs
   [Chocolatey](https://chocolatey.org/install)):
   ```powershell
   choco install pkgconfiglite -y
   ```
   `devenv.sh` points `PKG_CONFIG` at `C:\ProgramData\chocolatey\bin\pkg-config.exe`
   by absolute path, so another `pkg-config` earlier on PATH can't win.
3. **winlibs** (Git Bash):
   ```sh
   mkdir -p ~/tools/mingw-go && cd ~/tools/mingw-go
   curl -fsSLO "<winlibs URL from ci.yml>"
   unzip -q winlibs-*.zip -d winlibs && rm winlibs-*.zip
   ```
4. **vcpkg**, pinned to the repo's baseline:
   ```sh
   git clone https://github.com/microsoft/vcpkg ~/tools/mingw-go/vcpkg
   git -C ~/tools/mingw-go/vcpkg checkout "$(python -c "import json;print(json.load(open('vcpkg.json'))['builtin-baseline'])")"   # run from the repo root
   ~/tools/mingw-go/vcpkg/bootstrap-vcpkg.sh -disableMetrics
   ```
5. **Codec libraries**, from the repo root:
   ```sh
   source scripts/devenv.sh
   wr_vcpkg_install
   ```
   This installs into `./vcpkg_installed/` (gitignored) using the
   `.github/vcpkg-triplets` overlay. The first run compiles everything from
   source (about 20 minutes); later runs reuse vcpkg's binary cache.

   When `vcpkg.json`'s `builtin-baseline` changes (it moved to libjxl
   0.13.0's commit in v0.96.0), run `git -C ~/tools/mingw-go/vcpkg fetch`,
   check out the new baseline, and run `bootstrap-vcpkg.sh` and
   `wr_vcpkg_install` again. Expect every library to be rebuilt: a newer
   vcpkg brings a newer CMake, which changes every port's build hash.

The overlay triplet is vcpkg's stock `x64-mingw-static` plus
`-Wa,-muse-unaligned-vector-move`, a guard against GCC bug 54412: MinGW GCC
emits aligned AVX stores to the Win64 stack, which is only 16-byte aligned, and
libjxl's decoder and openjph's encoder then crash intermittently with an access
violation at `0xffffffffffffffff`. `devenv.sh` passes the same flag to cgo.

## Daily use

In each Git Bash shell:

```sh
source scripts/devenv.sh
make test     # go test ./... -race -count=1 (about 4 min with sample_files)
make vet
```

`make` is winlibs' `mingw32-make`, wrapped by `devenv.sh` because Git Bash has
none. `devenv.sh` puts winlibs `bin` first on PATH (for this shell only), sets `CC`,
`CXX`, `CGO_ENABLED=1`, `CGO_CFLAGS`/`CGO_CXXFLAGS`, `PKG_CONFIG`,
`PKG_CONFIG_PATH` and `VCPKG_ROOT`, and sets `WSIREADER_TESTDIR` when
`sample_files/` exists. It warns if pkg-config or the codec build is missing.

## Test slides

Fixture-backed tests read `WSIREADER_TESTDIR/<format>/<file>` and skip when a
slide is missing. To match CI, unpack the newest `v*` release of
`WSILabs/wsi-fixtures` into `sample_files/`:

```sh
gh release download v17 --repo WSILabs/wsi-fixtures --pattern '*.tar' --dir /tmp/wsi-tars
for t in /tmp/wsi-tars/*.tar; do /c/Windows/System32/tar.exe -xf "$(cygpath -w "$t")" -C sample_files; done
```

Use Windows' own `tar.exe`: Git Bash's GNU tar reads the drive-letter colon as
a remote host. Local-only slides (e.g. legacy BIF) go in the same format
folders; a hard link (`New-Item -ItemType HardLink`) avoids a second copy when
the tests only read the file. Copy `ife/cervix_2x_jpeg.iris` instead, because
it needs the `cmd/ifefixheader` patch described in `CLAUDE.md`.

## Notes

- **`-race` works.** With this setup the full suite, all six codecs included,
  passes under the race detector (verified 2026-11-28, Go 1.26.1). CI's Windows
  job doesn't use `-race`; Linux and macOS CI do.
- **Parity oracle.** `make parity` needs Python 3.12 or older (see
  `tests/oracle/requirements.txt`); run it in WSL if Windows has a newer Python.
- **Line endings.** `.gitattributes` keeps `*.go` LF in the working tree, since
  gofmt rejects CRLF and `core.autocrlf=true` would otherwise convert them.
- **Static libs.** `x64-mingw-static` links the codecs statically into the
  test binaries. The binaries still load winlibs' `libstdc++-6.dll`.
- **Runtime shadowing (`0xc0000139`).** If a test binary exits with
  `0xc0000139` (entry point not found) before running, it loaded a different
  MinGW `libstdc++-6.dll` than the one it was built against. Check with
  `where.exe libstdc++-6.dll`: winlibs' `bin` must be first. Git Bash puts Git
  for Windows' own `/mingw64/bin` first in every shell, and Strawberry Perl
  ships another copy; `devenv.sh` prepends winlibs for you.
