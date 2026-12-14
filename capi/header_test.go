package main

import (
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

var update = flag.Bool("update", false, "rewrite libwsireader.def from wsireader.h")

var (
	protoRe  = regexp.MustCompile(`(?s)WR_API\s+int\s+(wr_\w+)\s*\(([^)]*)\)\s*;`)
	defineRe = regexp.MustCompile(`(?m)^#define\s+(WR_\w+)\s+\(?(-?\d+)(?:u\s*<<\s*(\d+))?\)?`)
)

// headerPrototypes returns name -> parameter count for every WR_API function.
func headerPrototypes(t *testing.T) map[string]int {
	t.Helper()
	src, err := os.ReadFile("wsireader.h")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, m := range protoRe.FindAllStringSubmatch(string(src), -1) {
		params := strings.TrimSpace(m[2])
		n := 0
		if params != "" && params != "void" {
			n = strings.Count(params, ",") + 1
		}
		out[m[1]] = n
	}
	return out
}

// headerDefines returns every integer #define WR_* in the header.
func headerDefines(t *testing.T) map[string]int64 {
	t.Helper()
	src, err := os.ReadFile("wsireader.h")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, m := range defineRe.FindAllStringSubmatch(string(src), -1) {
		v, _ := strconv.ParseInt(m[2], 10, 64)
		if m[3] != "" {
			sh, _ := strconv.Atoi(m[3])
			v <<= sh
		}
		out[m[1]] = v
	}
	return out
}

// goExports returns name -> parameter count for every //export function.
func goExports(t *testing.T) map[string]int {
	t.Helper()
	fset := token.NewFileSet()
	files, _ := filepath.Glob("*.go")
	out := map[string]int{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Doc == nil {
				continue
			}
			for _, c := range fd.Doc.List {
				if strings.HasPrefix(c.Text, "//export ") {
					n := 0
					for _, p := range fd.Type.Params.List {
						n += max(len(p.Names), 1)
					}
					out[strings.TrimPrefix(c.Text, "//export ")] = n
				}
			}
		}
	}
	return out
}

func TestHeaderMatchesExports(t *testing.T) {
	h, g := headerPrototypes(t), goExports(t)
	if len(h) == 0 {
		t.Fatal("no prototypes parsed from wsireader.h")
	}
	for name, n := range h {
		gn, ok := g[name]
		switch {
		case !ok:
			t.Errorf("%s declared in wsireader.h but not //export'ed", name)
		case gn != n:
			t.Errorf("%s: header has %d params, Go export has %d", name, n, gn)
		}
	}
	for name := range g {
		if _, ok := h[name]; !ok {
			t.Errorf("%s is //export'ed but missing from wsireader.h", name)
		}
	}
}

func wantDefine(t *testing.T, defs map[string]int64, name string, want int64) {
	t.Helper()
	got, ok := defs[name]
	if !ok {
		t.Errorf("%s missing from wsireader.h", name)
	} else if got != want {
		t.Errorf("%s = %d in wsireader.h, Go uses %d", name, got, want)
	}
}

func TestHeaderConstants(t *testing.T) {
	d := headerDefines(t)
	for name, v := range map[string]int64{
		"WR_API_VERSION_MAJOR": apiVersionMajor, "WR_API_VERSION_MINOR": apiVersionMinor,
		"WR_OK": statusOK, "WR_ERR": errGeneric, "WR_ERR_HANDLE": errHandle, "WR_ERR_ARG": errArg,
		"WR_ERR_BUFFER": errBuffer, "WR_ERR_RANGE": errRange, "WR_ERR_FORMAT": errFormat,
		"WR_ERR_IO": errIO, "WR_ERR_CODEC": errCodec, "WR_ERR_CORRUPT": errCorrupt,
		"WR_ERR_UNSUPPORTED": errUnsupported, "WR_ERR_SPARSE": errSparse, "WR_ERR_NOT_STORED": errNotStored,
		"WR_PIXEL_RGB8": pixelRGB8, "WR_PIXEL_RGBA8": pixelRGBA8,
		"WR_BACKING_DEFAULT": backingDefault, "WR_BACKING_MMAP": backingMmap, "WR_BACKING_PREAD": backingPread,
		"WR_CORRUPT_TILE_ERROR": corruptTileError, "WR_CORRUPT_TILE_BLANK": corruptTileBlank,
		"WR_DECODE_SRGB":    decodeSRGB,
		"WR_KERNEL_DEFAULT": 0,
	} {
		wantDefine(t, d, name, v)
	}
	for f, v := range formatCodes {
		name := "WR_FORMAT_UNKNOWN"
		if f != wsireader.FormatUnknown {
			name = "WR_FORMAT_" + strings.ToUpper(strings.ReplaceAll(string(f), "-", "_"))
		}
		wantDefine(t, d, name, int64(v))
	}
	for c, v := range compressionCodes {
		wantDefine(t, d, "WR_COMPRESSION_"+strings.ToUpper(strings.ReplaceAll(c.String(), "-", "")), int64(v))
	}
	for m, v := range overlapCodes {
		wantDefine(t, d, "WR_OVERLAP_"+strings.ToUpper(m.String()), int64(v))
	}
	for c, v := range colorSourceCodes {
		wantDefine(t, d, "WR_COLOR_SOURCE_"+strings.ToUpper(c.String()), int64(v))
	}
	kernelNames := map[int32]string{1: "NEAREST", 2: "BILINEAR", 3: "LANCZOS", 4: "BOX"}
	for v := range kernelCodes {
		wantDefine(t, d, "WR_KERNEL_"+kernelNames[v], int64(v))
	}
	// Every format the Go library defines must have a code.
	for _, f := range []wsireader.Format{
		wsireader.FormatSVS, wsireader.FormatNDPI, wsireader.FormatPhilipsTIFF, wsireader.FormatOMETIFF,
		wsireader.FormatBIF, wsireader.FormatIFE, wsireader.FormatGenericTIFF, wsireader.FormatLeicaSCN,
		wsireader.FormatSZI, wsireader.FormatCOGWSI, wsireader.FormatDICOM, wsireader.FormatDZI,
	} {
		if _, ok := formatCodes[f]; !ok {
			t.Errorf("format %q has no WR_FORMAT_ code", f)
		}
	}
	// Every compression up to the last known one must have a code.
	for c := wsireader.CompressionUnknown; c <= wsireader.CompressionBMP; c++ {
		if _, ok := compressionCodes[c]; !ok {
			t.Errorf("compression %v has no WR_COMPRESSION_ code", c)
		}
	}
}

func defFile(t *testing.T) string {
	names := make([]string, 0)
	for n := range headerPrototypes(t) {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("; Generated from wsireader.h by `go test -run TestDefFile -update`. Do not edit.\n")
	b.WriteString("LIBRARY libwsireader.dll\nEXPORTS\n")
	for _, n := range names {
		b.WriteString("    " + n + "\n")
	}
	return b.String()
}

func TestDefFile(t *testing.T) {
	want := defFile(t)
	if *update {
		if err := os.WriteFile("libwsireader.def", []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile("libwsireader.def")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ReplaceAll(string(got), "\r\n", "\n") != want {
		t.Error("libwsireader.def is stale; run `go test -run TestDefFile -update` in capi/")
	}
}

func TestCodeOf(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{wsireader.ErrLevelOutOfRange, errRange},
		{wsireader.ErrSparseTile, errSparse},
		{fmt.Errorf("x: %w", wsireader.ErrTileNotStored), errNotStored},
		{fmt.Errorf("x: %w", wsireader.ErrDICOMSeriesNotFound), errRange},
		{wsireader.ErrUnsupportedFormat, errFormat},
		{&os.PathError{Op: "open", Path: "x", Err: os.ErrNotExist}, errIO},
		{os.ErrClosed, errGeneric},
	}
	for _, c := range cases {
		if got := codeOf(c.err); got != c.want {
			t.Errorf("codeOf(%v) = %d, want %d", c.err, got, c.want)
		}
	}
}
