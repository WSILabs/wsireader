# Plan — continue opentile-go as wsireader

**Date:** 2026-12-10 · **Status:** draft for review

## Decisions (made 2026-12-10)

| Topic | Decision |
|---|---|
| Name | `wsireader` everywhere — repo `WSILabs/wsireader`, module `github.com/wsilabs/wsireader`, package `wsireader` |
| Rename scope | Everything: Go, C (`wr_` / `WR_`), Python, env vars |
| First version | **v0.68.0** (continues the opentile-go numbering) |
| History | Fresh snapshot — one initial commit; no Apache-era commits in the new repo |
| CHANGELOG | Keep every entry's text; drop links to opentile-go tags; add a note that versions ≤ v0.67.0 were released as opentile-go |
| Go consumers | Move wsitools, openscope (sidecar), wsi-label-tools as part of this |
| opentile-go afterwards | v0.67.1 deprecation release → archive → **private** |
| Execution | This plan first; stop before each step that can't be undone (marked ⛔) |

## Facts that shape the plan

- Sole contributor (1,134 commits, all yours); 0 forks; nothing on PyPI; 90 tags, all `v*`.
- About 10,900 mentions of "opentile" across 668 files. **Not all of them are ours.** About 120 files refer to
  *upstream* Python opentile (imi-bigpicture, Sectra) — the parity oracle, NOTICE,
  `third_party/`, porting notes. Those must keep the name `opentile`.
- openscope-qt downloads libopentile from **opentile-go's GitHub releases**
  (`cmake/libopentile.cmake:21`). Making opentile-go private breaks that download,
  so openscope-qt must move first.
- Code comments and the CHANGELOG cite opentile-go issue numbers (291 + 129
  `#NNN` references). A new repo restarts at #1, so these would collide.
- Consumers: wsitools `v0.60.2` (87 Go files; `cmd/wsitools/region.go:112` passes
  caller options to `ReadRegion`; since v0.67.0 a scale > 1 there is an
  error, so check it), openscope sidecar `v0.61.0` (private repo),
  wsi-label-tools `v0.63.0` (`test/oracle` only). openscope-native is archived,
  so it's skipped.
- The Go proxy has cached every opentile-go version and keeps serving them after
  the repo goes private. The old pins keep building until each consumer moves.

## The rename

### Name map

| Old | New |
|---|---|
| repo `WSILabs/opentile-go` | `WSILabs/wsireader` |
| module `github.com/wsilabs/opentile-go` | `github.com/wsilabs/wsireader` |
| module `…/opentile-go/capi` | `github.com/wsilabs/wsireader/capi` |
| package `opentile` (root) | `wsireader` |
| `opentile/opentiletest` | `wsireadertest` (root; avoids `wsireader/wsireader/…`) |
| `libopentile` (.so/.dylib/.dll/.a, zip names, workflow `libopentile.yml`) | `libwsireader` |
| `capi/opentile.h`, guard `OPENTILE_H` | `capi/wsireader.h`, `WSIREADER_H` |
| C `ot_*` / `OT_*` / internal `ot__*` | `wr_*` / `WR_*` / `wr__*` |
| `libopentile.def` | `libwsireader.def` |
| Python dist `opentile-go`, import `opentile_go`, `_opentilego`, `OpenTileError` | `wsireader`, `wsireader`, `_wsireader`, `WSIReaderError` |
| env `OPENTILE_*` (e.g. `OPENTILE_TESTDIR`, `OPENTILE_READ_MEMORY_BUDGET`, `OPENTILE_TILE_SIZE`) | `WSIREADER_*` |
| internal identifiers (`tiffCompressionToOpentile`, `openTileIdx`, …) | `…ToWSIReader`, etc. |
| `vcpkg.json` name | `wsireader` |

### Must NOT be renamed

- Mentions of **upstream** opentile: `imi-bigpicture/opentile`, "Python opentile",
  "upstream opentile", `import opentile` in the oracle harness, `opentile==0.20.0`
  pins, NOTICE, `third_party/`.
- **Historical records**: the old CHANGELOG entries and `docs/superpowers/{plans,specs}`
  (kept verbatim, like the `striped` convention). Their file names stay too.
- The "Began as a Go port of opentile" lineage text in README and CLAUDE.md. It's reworded to the
  new name, but the attribution stays.

### How it's done

1. Branch `rename/wsireader` in a worktree of opentile-go. It's local only and never pushed to
   opentile-go.
2. A rename script with an **explicit, ordered substitution list**. It skips the
   protected paths and the upstream patterns above, then moves the files and directories
   (`git mv`).
3. Search for every remaining `opentile` and decide each one by hand. Each
   leftover must fit one of the "must not be renamed" categories.
4. Non-mechanical edits:
   - README: new name and lineage.
   - LICENSE `Required Notice` line (unchanged unless you want the project name in it).
   - CLAUDE.md: retitled, with a short "formerly opentile-go" note.
   - CHANGELOG: header note, links ≤ v0.67.0 dropped, new `[0.68.0]` entry.
   - Migration guide `docs/migrations/2026-12-xx-opentile-go-to-wsireader.md`
     with the name map.
   - Issue references: see question Q1 below.
5. Regenerate generated files (`go test -run TestDefFile -update` in capi), then run `gofmt`.

### Verification (before anything is published)

- `gofmt`, `go vet`, `make test` (−race), the capi tests, and the C header/def sync test.
- A Windows release DLL built with `capi/scripts/build-release.sh`, plus the C smoke test
  on the same fixtures as v0.67.0 (SVS, BIF, DICOM).
- A Python binding build and pytest.
- Pixel output byte-identical to v0.67.0: a quick tile/region hash comparison
  on CMU-1-Small-Region.svs, OS-1.bif and the Grundium DICOM.

## Steps

1. **Rename on the local branch** and run all the verification above. → Review checkpoint: I show you
   the leftover-`opentile` list and the summary of non-mechanical edits.
2. ⛔ **Create `WSILabs/wsireader`** (public, PolyForm). Push a single snapshot commit
   ("wsireader v0.68.0 baseline — continues github.com/wsilabs/opentile-go
   v0.67.0"). Set up the repo settings: Actions permissions and branch protection matching
   opentile-go.
3. **CI green on wsireader**, on a PR, then on main. The fixture download from
   wsi-fixtures releases is unchanged.
4. **Transfer the open issues** (#113–119, #143, #149, #153) to wsireader with
   `gh issue transfer`. This has to happen while opentile-go is still public.
5. ⛔ **Release wsireader v0.68.0**: the tag runs release.yml and libwsireader.yml, which build the 5 platform
   zips. Then verify the SHA256SUMS, the bundled LICENSE and the header.
6. **openscope-qt PR**: `cmake/libwsireader.cmake` pinned to v0.68.0 by SHA, all
   `ot_`→`wr_` (about 79 uses in 12 files), the header include, and the release workflow. Build locally
   and run the tests, then wait for CI green. You merge.
7. **Consumer PRs** (CI green; you merge):
   - wsitools v0.60.2 → wsireader v0.68.0. Check the `ReadRegion` scale path.
   - openscope sidecar v0.61.0 → v0.68.0.
   - wsi-label-tools `test/oracle` v0.63.0 → v0.68.0.
8. ⛔ **opentile-go v0.67.1 (deprecation)**:
   - `go.mod`: `// Deprecated: continued as github.com/wsilabs/wsireader.`
   - README banner and a CHANGELOG entry.
   - Tag it, then make the proxy fetch it (`GOPROXY=https://proxy.golang.org go list -m -u …`) and
     confirm the `Deprecated` message shows up. Request the pkg.go.dev page.
9. ⛔ **Archive opentile-go, then make it private.**
   - After this, openscope-qt commits that pin v0.66/v0.67 can no longer download
     their binaries. That's expected.
10. **Local cleanup and memory**:
   - Clone wsireader to `~/github/wsireader`.
   - Move the Claude memory notes to the new project path.
   - Retire the opentile-go checkout.

## Settled details (2026-12-10)

- **Issue references:** in code comments and the CHANGELOG, opentile-go `#NNN` becomes
  `opentile-go#NNN`. Historical plans and specs stay verbatim.
- **C API version:** stays at 1.2 (`WR_API_VERSION_*`). The frozen-1.0 struct rules are unchanged.
- **Env vars:** a clean break. Only `WSIREADER_*` is read.
- **Test helper:** `wsireadertest/` at the repo root.
