# shellcheck shell=bash
# Per-shell native-Windows cgo environment for wsireader, matching the
# integration-windows CI job (.github/workflows/ci.yml). Source it from Git Bash:
#
#   source scripts/devenv.sh
#
# Nothing here touches the global PATH, so MSVC/Qt builds elsewhere are
# unaffected. Tool locations (override with WR_TOOLS):
#   $WR_TOOLS/winlibs/mingw64/bin   winlibs GCC 15.3 (msvcrt), same zip as CI
#   $WR_TOOLS/vcpkg                 vcpkg at vcpkg.json's builtin-baseline
#   pkg-config                      choco install pkgconfiglite (as CI)
# One-time codec build (20-40 min): wr_vcpkg_install

WR_TOOLS="${WR_TOOLS:-$HOME/tools/mingw-go}"
WR_REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# winlibs bin must come before Git Bash's /mingw64/bin, whose libstdc++-6 /
# libgcc_s would otherwise be loaded at test runtime (0xc0000139).
export PATH="$WR_TOOLS/winlibs/mingw64/bin:$PATH"
export CC=gcc CXX=g++ CGO_ENABLED=1
# GCC bug 54412 guard, same as CI and the vcpkg overlay triplet.
export CGO_CFLAGS="-O2 -g -Wa,-muse-unaligned-vector-move"
export CGO_CXXFLAGS="-O2 -g -Wa,-muse-unaligned-vector-move"
export VCPKG_ROOT="$WR_TOOLS/vcpkg"
export PKG_CONFIG='C:\ProgramData\chocolatey\bin\pkg-config.exe'
export PKG_CONFIG_PATH="$(cygpath -w "$WR_REPO/vcpkg_installed/x64-mingw-static/lib/pkgconfig")"
[ -d "$WR_REPO/sample_files" ] && export WSIREADER_TESTDIR="$WR_REPO/sample_files"

# Git Bash has no make; winlibs ships GNU make as mingw32-make.
command -v make >/dev/null 2>&1 || make() { mingw32-make "$@"; }

wr_vcpkg_install() {
  (cd "$WR_REPO" && "$VCPKG_ROOT/vcpkg" install \
    --triplet x64-mingw-static \
    --overlay-triplets="$WR_REPO/.github/vcpkg-triplets" \
    --x-install-root="$WR_REPO/vcpkg_installed")
}

gcc --version | head -1
[ -x "$(cygpath -u "$PKG_CONFIG")" ] || echo "devenv: pkg-config missing - run 'choco install pkgconfiglite -y' (admin)" >&2
[ -d "$WR_REPO/vcpkg_installed/x64-mingw-static" ] || echo "devenv: codecs not built yet - run wr_vcpkg_install" >&2
