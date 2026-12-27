.PHONY: test cover parity vet fuzz fuzz-seeds bench bench-ndpi bench-ndpi-mt bench-svs bench-svs-mt bench-ndpi-mem capi capi-smoke

test:
	go test ./... -race -count=1

cover:
	WSIREADER_TESTDIR=$(PWD)/sample_files scripts/cover.sh

parity:
	WSIREADER_ORACLE_PYTHON=$${WSIREADER_ORACLE_PYTHON:-/private/tmp/opentile-py/bin/python} \
	WSIREADER_TESTDIR=$(PWD)/sample_files \
	  go test ./tests/oracle/... -tags parity -v -timeout 30m

vet:
	go vet ./...

FUZZTIME ?= 10m
FUZZPARALLEL ?= 2
FUZZTARGET ?= FuzzOpen

fuzz: ## Fuzz FUZZTARGET (FuzzOpen, FuzzOpenDICOM, FuzzOpenMRXS, FuzzOpenDZI, FuzzJPEGXLArchive or FuzzJPEGSplice in tests/fuzz) for FUZZTIME with FUZZPARALLEL workers
	go test ./tests/fuzz -run '^$$' -fuzz '^$(FUZZTARGET)$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 5s -parallel $(FUZZPARALLEL)

fuzz-seeds: ## Rewrite tests/fuzz/testdata/seeds from the format packages' TestFuzzSeeds
	WSIREADER_FUZZ_SEEDS=$(PWD)/tests/fuzz/testdata/seeds go test ./formats/... ./internal/dicom -run TestFuzzSeeds -count=1

bench:
	NDPI_BENCH_SLIDE=$(PWD)/sample_files/ndpi/CMU-1.ndpi \
	  go test ./formats/ndpi -bench=Tile -benchtime=3x -run=^$$ -v

# NDPI single-thread tile-decode benchmark. Built atop the test subject
# at cmd/bench/ndpi/. Fails if throughput drops below MIN_NDPI_MPIXS
# Mpix/s on CMU-1.ndpi — the v0.27 hard performance gate.
#
# Requires WSIREADER_TESTDIR pointing at sample_files/ (with the NDPI
# fixture present). Defaults to $PWD/sample_files.
WSIREADER_TESTDIR ?= $(PWD)/sample_files
MIN_NDPI_MPIXS ?= 270

bench-ndpi:
	@if [ ! -f "$(WSIREADER_TESTDIR)/ndpi/CMU-1.ndpi" ]; then \
		echo "fixture missing: $(WSIREADER_TESTDIR)/ndpi/CMU-1.ndpi"; \
		exit 1; \
	fi
	@go build -o /tmp/bench-wsireader-ndpi ./cmd/bench/ndpi/
	@result=$$(/tmp/bench-wsireader-ndpi -in "$(WSIREADER_TESTDIR)/ndpi/CMU-1.ndpi"); \
	echo "$$result"; \
	mpps=$$(echo "$$result" | tail -1 | sed -E 's/.* \(([0-9.]+) Mpix\/s.*/\1/'); \
	awk -v got="$$mpps" -v min="$(MIN_NDPI_MPIXS)" 'BEGIN { \
		if (got+0 < min+0) { \
			printf "FAIL: %.1f Mpix/s < %.1f Mpix/s threshold\n", got, min; \
			exit 1; \
		} else { \
			printf "PASS: %.1f Mpix/s >= %.1f Mpix/s threshold\n", got, min; \
		} \
	}'

# Multi-thread NDPI bench. Measurement only — no gate. Pre-v0.28
# capped at ~single-thread (mutex bottleneck); post-v0.28 scales via
# the decoder-handle pool. NDPI's specific number is muted because
# ReadRegion's per-call allocations dominate; SVS shows the cleaner
# pool win on the slow path.
bench-ndpi-mt:
	@if [ ! -f "$(WSIREADER_TESTDIR)/ndpi/CMU-1.ndpi" ]; then \
		echo "fixture missing: $(WSIREADER_TESTDIR)/ndpi/CMU-1.ndpi"; \
		exit 1; \
	fi
	@go build -o /tmp/bench-wsireader-ndpi ./cmd/bench/ndpi/
	@/tmp/bench-wsireader-ndpi -in "$(WSIREADER_TESTDIR)/ndpi/CMU-1.ndpi" -goroutines $$(sysctl -n hw.ncpu 2>/dev/null || nproc)

# SVS single-thread tile-decode bench. v0.28 hard gate for the
# cross-format pool's measured deliverable. MIN_SVS_MPIXS gate value
# is set after baseline measurement (Task 4.4).
MIN_SVS_MPIXS ?= 475

bench-svs:
	@if [ ! -f "$(WSIREADER_TESTDIR)/svs/CMU-1.svs" ]; then \
		echo "fixture missing: $(WSIREADER_TESTDIR)/svs/CMU-1.svs"; \
		exit 1; \
	fi
	@go build -o /tmp/bench-wsireader-svs ./cmd/bench/svs/
	@result=$$(/tmp/bench-wsireader-svs -in "$(WSIREADER_TESTDIR)/svs/CMU-1.svs"); \
	echo "$$result"; \
	if [ "$(MIN_SVS_MPIXS)" = "0" ]; then \
		echo "(no gate yet — set MIN_SVS_MPIXS once baseline is measured)"; \
		exit 0; \
	fi; \
	mpps=$$(echo "$$result" | tail -1 | sed -E 's/.* \(([0-9.]+) Mpix\/s.*/\1/'); \
	awk -v got="$$mpps" -v min="$(MIN_SVS_MPIXS)" 'BEGIN { \
		if (got+0 < min+0) { \
			printf "FAIL: %.1f Mpix/s < %.1f Mpix/s threshold\n", got, min; \
			exit 1; \
		} else { \
			printf "PASS: %.1f Mpix/s >= %.1f Mpix/s threshold\n", got, min; \
		} \
	}'

# Multi-thread SVS bench. Measurement only — no gate.
bench-svs-mt:
	@if [ ! -f "$(WSIREADER_TESTDIR)/svs/CMU-1.svs" ]; then \
		echo "fixture missing: $(WSIREADER_TESTDIR)/svs/CMU-1.svs"; \
		exit 1; \
	fi
	@go build -o /tmp/bench-wsireader-svs ./cmd/bench/svs/
	@/tmp/bench-wsireader-svs -in "$(WSIREADER_TESTDIR)/svs/CMU-1.svs" -goroutines $$(sysctl -n hw.ncpu 2>/dev/null || nproc)

# Peak-RSS gate for the NDPI ScaledStrips (DZI) path. Runs the
# no-backpressure worst case under GOMEMLIMIT=2GiB (the recommended
# deployment config). Thresholds are intentionally HIGHER than real
# wsitools RSS because this harness drops strips (no consumer
# backpressure) — it bounds the library's worst case, not the app's.
# Thresholds set from post-fix measurement (v0.30) with ~15-20% headroom.
# Measured peaks under GOMEMLIMIT=2GiB: CMU-1@256 ~1948 MiB; OS-2@256
# ~2037 MiB; OS-2@1024 ~2751 MiB (the @1024 case is higher due to the
# irreducible full-width output strip buffer, not the tile cache).
# MAXPEAK_OS2 covers both OS-2 runs, so it tracks the @1024 peak.
MAXPEAK_CMU ?= 2300
MAXPEAK_OS2 ?= 3300

bench-ndpi-mem: ## NDPI ScaledStrips peak-RSS gate (DZI path)
	@go build -o /tmp/ndpi-strips ./cmd/bench/ndpi-strips/
	GOMEMLIMIT=2GiB /tmp/ndpi-strips -in "$(WSIREADER_TESTDIR)/ndpi/CMU-1.ndpi" -dzitile 256  -maxpeak $(MAXPEAK_CMU)
	GOMEMLIMIT=2GiB /tmp/ndpi-strips -in "$(WSIREADER_TESTDIR)/ndpi/OS-2.ndpi"  -dzitile 256  -maxpeak $(MAXPEAK_OS2)
	GOMEMLIMIT=2GiB /tmp/ndpi-strips -in "$(WSIREADER_TESTDIR)/ndpi/OS-2.ndpi"  -dzitile 1024 -maxpeak $(MAXPEAK_OS2)

.PHONY: bench-all bench-compare

# Cross-format throughput regression gate. Local/manual (like the other
# bench-* targets — NOT run in CI; GitHub runners are too slow/variable
# for absolute Mpix/s floors). Runs the pure-Go internal benchmarks and
# fails if a gated format/pattern drops below its floor. Floors are
# ~85% of measured single-thread baselines on the developer machine;
# only stable decode/assembly patterns are gated (svs/tile is pure
# compressed-fetch overhead and too noisy to gate). Re-baseline floors
# when a deliberate speedup raises the bar.
bench-all: ## Cross-format throughput regression gate (local)
	@WSIREADER_TESTDIR="$(WSIREADER_TESTDIR)" go test ./bench/ \
		-bench 'BenchmarkRead/(ndpi|svs)/.*/single' -run '^$$' -benchtime 100x 2>/dev/null \
		| tee /tmp/bench-all.txt
	@awk ' \
	  BEGIN { \
	    floor["ndpi/tile/single"]=290; floor["ndpi/decodedtile/single"]=520; floor["ndpi/readregion/single"]=540; \
	    floor["svs/decodedtile/single"]=380; floor["svs/readregion/single"]=440; \
	    fail=0 \
	  } \
	  /Mpix\/s/ { \
	    name=$$1; sub(/-[0-9]+$$/,"",name); sub(/^BenchmarkRead\//,"",name); \
	    for (i=1;i<=NF;i++) if ($$i=="Mpix/s") v=$$(i-1); \
	    if (name in floor) { \
	      if (v+0 < floor[name]+0) { printf "FAIL: %s = %.1f Mpix/s < floor %d\n", name, v, floor[name]; fail=1 } \
	      else { printf "ok:   %s = %.1f Mpix/s >= %d\n", name, v, floor[name] } \
	    } \
	  } \
	  END { if (fail) exit 1; else print "bench-all: all gated lines >= floor" } \
	' /tmp/bench-all.txt

# Cross-language competitive report (on-demand; needs libopenslide +
# python opentile via WSIREADER_ORACLE_PYTHON). Not run in CI.
bench-compare: ## Competitive report: wsireader vs openslide vs python opentile
	@go build -tags openslidebench -o /tmp/bench-compare ./cmd/bench/compare/
	@WSIREADER_TESTDIR="$(WSIREADER_TESTDIR)" /tmp/bench-compare

# C API (capi/, its own Go module). Dev build: links the system codecs and
# lcms2 dynamically; release builds use capi/scripts/build-release.sh (see capi/README.md).
CAPI_GOOS := $(shell go env GOOS)
CAPI_LIB := $(if $(filter windows,$(CAPI_GOOS)),libwsireader.dll,$(if $(filter darwin,$(CAPI_GOOS)),libwsireader.dylib,libwsireader.so))
CAPI_EXE := $(if $(filter windows,$(CAPI_GOOS)),.exe,)

capi: ## Header/export sync tests + build capi/build/libwsireader.*
	cd capi && go vet . && go test -count=1 . && \
	  CGO_ENABLED=1 go build -buildmode=c-shared -o build/$(CAPI_LIB) .

capi-smoke: capi ## C smoke + close-race tests against SLIDE=<path>
	@test -n "$(SLIDE)" || { echo "usage: make capi-smoke SLIDE=path/to/slide"; exit 2; }
	cd capi && cc -std=gnu99 -Wall -I. test/smoke.c -Lbuild -lwsireader -o build/smoke$(CAPI_EXE) && \
	  cc -std=gnu99 -Wall -I. test/threads.c -Lbuild -lwsireader -lpthread -o build/threads$(CAPI_EXE)
	cd capi/build && PATH="$$PWD:$$PATH" LD_LIBRARY_PATH="$$PWD" DYLD_LIBRARY_PATH="$$PWD" \
	  ./smoke$(CAPI_EXE) "$(abspath $(SLIDE))" && \
	  PATH="$$PWD:$$PATH" LD_LIBRARY_PATH="$$PWD" DYLD_LIBRARY_PATH="$$PWD" ./threads$(CAPI_EXE) "$(abspath $(SLIDE))"
