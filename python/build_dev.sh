#!/usr/bin/env bash
# Development build of libwsireader (../capi, the wsireader C API) into the
# Python package, linked dynamically against the codecs and lcms2 that
# pkg-config finds (brew/apt). Wheels instead bundle the static release build
# from capi/scripts/build-release.sh (see setup.py, WSIREADER_STAGE).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
case "$(uname -s)" in
    Darwin) lib=libwsireader.dylib ;;
    MINGW* | MSYS* | CYGWIN*) lib=libwsireader.dll ;;
    *) lib=libwsireader.so ;;
esac
rm -f "$here"/wsireader/libwsireader.* "$here"/wsireader/_wsireader.*
(cd "$here/../capi" && CGO_ENABLED=1 go build -buildmode=c-shared -buildvcs=false \
    -o "$here/wsireader/$lib" .)
rm -f "$here/wsireader/libwsireader.h" # Go's generated header; capi/wsireader.h is the public one
echo "built: $here/wsireader/$lib"
