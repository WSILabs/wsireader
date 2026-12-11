# Migrating from opentile-go to wsireader (v0.68.0)

wsireader v0.68.0 is opentile-go v0.67.0 under a new name. Behavior and pixel
output are unchanged, so moving over is a rename only.
`github.com/wsilabs/opentile-go` is deprecated and archived.

## Go

```sh
go get github.com/wsilabs/wsireader@v0.68.0
```

| opentile-go | wsireader |
|---|---|
| `import opentile "github.com/wsilabs/opentile-go"` | `import "github.com/wsilabs/wsireader"` |
| `opentile.OpenFile(…)`, `opentile.WithSRGB()`, … | `wsireader.OpenFile(…)`, `wsireader.WithSRGB()`, … |
| `github.com/wsilabs/opentile-go/<subpackage>` (`decoder`, `formats/all`, …) | `github.com/wsilabs/wsireader/<subpackage>` |
| `github.com/wsilabs/opentile-go/opentile/opentiletest` | `github.com/wsilabs/wsireader/wsireadertest` |
| `github.com/wsilabs/opentile-go/capi` | `github.com/wsilabs/wsireader/capi` |
| error text `opentile: …` | `wsireader: …` |

Errors still match with `errors.Is` against the same sentinels, now under the new
package name (`wsireader.ErrTileOutOfBounds`, …). Only code that compares error
*strings* needs the new `wsireader:` prefix.

A mechanical rewrite covers most code:

```sh
# Rewrite import paths, then the package qualifier.
grep -rl 'wsilabs/opentile-go' --include='*.go' . | xargs sed -i \
  -e 's#github.com/wsilabs/opentile-go/opentile/opentiletest#github.com/wsilabs/wsireader/wsireadertest#g' \
  -e 's#opentile "github.com/wsilabs/opentile-go"#"github.com/wsilabs/wsireader"#' \
  -e 's#github.com/wsilabs/opentile-go#github.com/wsilabs/wsireader#g' \
  -e 's#\bopentiletest\.#wsireadertest.#g' \
  -e 's#\bopentile\.\([A-Z]\)#wsireader.\1#g'
go mod tidy && gofmt -l .
```

## C

| opentile-go | wsireader |
|---|---|
| `libopentile` (`.so` / `.dylib` / `.dll` / `.lib` / `.a`) | `libwsireader` |
| `#include "opentile.h"` | `#include "wsireader.h"` |
| `ot_open`, `ot_tile`, … (functions and types) | `wr_open`, `wr_tile`, … |
| `OT_OK`, `OT_ERR_RANGE`, `OT_DECODE_SRGB`, … | `WR_OK`, `WR_ERR_RANGE`, `WR_DECODE_SRGB`, … |
| release asset `libopentile-<v>-<platform>.{zip,tar.gz}` from WSILabs/opentile-go | `libwsireader-<v>-<platform>.{zip,tar.gz}` from WSILabs/wsireader |

The C API version stays **1.2**. Every struct layout, value and status code is
unchanged, so `s/\bot_/wr_/g; s/\bOT_/WR_/g` plus the header and library
names is the whole change.

## Python

| opentile-go | wsireader |
|---|---|
| `pip install opentile-go` / `import opentile_go` | `pip install wsireader` / `import wsireader` |
| `opentile_go.OpenTileError` | `wsireader.WSIReaderError` |

## Environment variables

Every `OPENTILE_*` variable is now `WSIREADER_*`. The old names are no longer
read.

| opentile-go | wsireader |
|---|---|
| `OPENTILE_READ_MEMORY_BUDGET` | `WSIREADER_READ_MEMORY_BUDGET` |
| `OPENTILE_TILE_SIZE` | `WSIREADER_TILE_SIZE` |
| `OPENTILE_TESTDIR` (tests) | `WSIREADER_TESTDIR` |

## History and issues

- **Changelog:** entries before v0.68.0 in `CHANGELOG.md` were released as opentile-go.
- **Issue references:** they're written `opentile-go#N` and point to the archived tracker.
- **Open issues:** these were moved to WSILabs/wsireader.
- **License:** versions up to v0.65.0 were released under the Apache License 2.0 and
  keep that license. Later versions are PolyForm Noncommercial 1.0.0.
