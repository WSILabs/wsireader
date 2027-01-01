package main

import (
	"context"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/decoder/jpegxl"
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
		"WR_ERR_CANCELLED":   errCancelled,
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
	for s, v := range rotationSourceCodes {
		wantDefine(t, d, "WR_ROTATION_SOURCE_"+strings.ToUpper(s.String()), int64(v))
	}
	for c, v := range combineCodes {
		wantDefine(t, d, "WR_COMBINE_"+strings.ToUpper(c.String()), int64(v))
	}
	for s, v := range indexStateCodes {
		wantDefine(t, d, "WR_INDEX_"+strings.ToUpper(strings.ReplaceAll(s.String(), "-", "_")), int64(v))
	}
	// Every index state up to the last known one must have a code.
	for s := wsireader.IndexNotNeeded; s <= wsireader.IndexFailed; s++ {
		if _, ok := indexStateCodes[s]; !ok {
			t.Errorf("index state %v has no WR_INDEX_ code", s)
		}
	}
	// Every combine mode up to the last known one must have a code.
	for c := wsireader.CombineAdd; c <= wsireader.CombineMax; c++ {
		if _, ok := combineCodes[c]; !ok {
			t.Errorf("combine mode %v has no WR_COMBINE_ code", c)
		}
	}
	kernelNames := map[int32]string{1: "NEAREST", 2: "BILINEAR", 3: "LANCZOS", 4: "BOX"}
	for v := range kernelCodes {
		wantDefine(t, d, "WR_KERNEL_"+kernelNames[v], int64(v))
	}
	// API 2.0 replaced the WR_PIXEL_* codes with samples and bits.
	for name := range d {
		if strings.HasPrefix(name, "WR_PIXEL_") {
			t.Errorf("%s is still in wsireader.h (removed in API 2.0)", name)
		}
	}
	// Every format the Go library defines must have a code.
	for _, f := range []wsireader.Format{
		wsireader.FormatSVS, wsireader.FormatNDPI, wsireader.FormatPhilipsTIFF, wsireader.FormatOMETIFF,
		wsireader.FormatBIF, wsireader.FormatIFE, wsireader.FormatGenericTIFF, wsireader.FormatLeicaSCN,
		wsireader.FormatSZI, wsireader.FormatCOGWSI, wsireader.FormatDICOM, wsireader.FormatDZI,
		wsireader.FormatMRXS, wsireader.FormatQPTIFF,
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

var (
	structRe  = regexp.MustCompile(`(?s)typedef struct \{(.*?)\}\s*(wr_\w+);`)
	frozenRe  = regexp.MustCompile(`(?s)typedef struct \{(.*?)\}\s*wr__(\w+)_v2_(\d+);`)
	commentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	handleRe  = regexp.MustCompile(`typedef uint64_t (wr_\w+);`)
)

// structFields returns a struct body's field declarations, without
// comments and with whitespace collapsed ("int32_t width, height").
func structFields(body string) []string {
	body = commentRe.ReplaceAllString(body, " ")
	var out []string
	for _, f := range strings.Split(body, ";") {
		if f = strings.Join(strings.Fields(f), " "); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// TestFrozenStructs checks the struct-growth rules of internal.h: every
// public struct has a frozen copy of its first layout (wr__<name>_v2_<minor>)
// that is a prefix of the public struct, a WR__SAME_PREFIX assertion over
// it, and a minimum struct_size in capi.go taken from that copy.
func TestFrozenStructs(t *testing.T) {
	pub := map[string][]string{}
	for _, m := range structRe.FindAllStringSubmatch(readFile(t, "wsireader.h"), -1) {
		pub[m[2]] = structFields(m[1])
	}
	if len(pub) == 0 {
		t.Fatal("no structs parsed from wsireader.h")
	}
	internal := readFile(t, "internal.h")
	frozen := map[string]string{} // public name -> frozen name
	for _, m := range frozenRe.FindAllStringSubmatch(internal, -1) {
		name, fname := "wr_"+m[2], "wr__"+m[2]+"_v2_"+m[3]
		fields, ok := pub[name]
		if !ok {
			t.Errorf("internal.h freezes %s, which isn't a struct in wsireader.h", fname)
			continue
		}
		if prev, dup := frozen[name]; dup {
			t.Errorf("%s is frozen twice (%s, %s)", name, prev, fname)
		}
		frozen[name] = fname
		ff := structFields(m[1])
		if len(ff) > len(fields) || !slices.Equal(fields[:len(ff)], ff) {
			t.Errorf("%s is not a prefix of %s:\n frozen %q\n public %q", fname, name, ff, fields)
			continue
		}
		last := ff[len(ff)-1]
		last = last[strings.LastIndexAny(last, " *")+1:]
		if i := strings.IndexByte(last, '['); i >= 0 {
			last = last[:i]
		}
		if want := fmt.Sprintf("WR__SAME_PREFIX(%s, %s, %s);", name, fname, last); !strings.Contains(internal, want) {
			t.Errorf("internal.h lacks %s", want)
		}
	}
	capi := readFile(t, "capi.go")
	for name := range pub {
		fname, ok := frozen[name]
		if !ok {
			t.Errorf("%s has no frozen layout in internal.h", name)
			continue
		}
		if !strings.Contains(capi, "C.sizeof_"+fname) {
			t.Errorf("capi.go takes no minimum struct_size from %s", fname)
		}
	}
}

// TestHandleTypes checks the handle typedefs: one per kind, all uint64_t.
func TestHandleTypes(t *testing.T) {
	var got []string
	for _, m := range handleRe.FindAllStringSubmatch(readFile(t, "wsireader.h"), -1) {
		got = append(got, m[1])
	}
	if want := []string{"wr_slide", "wr_plane", "wr_level"}; !slices.Equal(got, want) {
		t.Errorf("handle typedefs %v, want %v", got, want)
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
		{fmt.Errorf("x: %w", wsireader.ErrPyramidOutOfRange), errRange},
		{fmt.Errorf("x: %w", wsireader.ErrPlaneOutOfRange), errRange},
		{fmt.Errorf("x: %w", decoder.ErrUnsupportedPixelFormat), errUnsupported},
		{fmt.Errorf("x: %w", decoder.ErrMemoryLimit), errUnsupported}, // #158: not corrupt
		{fmt.Errorf("x: %w", wsireader.ErrBadJPEGSplice), errCorrupt},
		{fmt.Errorf("x: %w", jpegxl.ErrNoJPEGReconstruction), errUnsupported}, // #156
		{fmt.Errorf("x: %w", jpegxl.ErrJPEGDigestMismatch), errCorrupt},
		{wsireader.ErrSparseTile, errSparse},
		{fmt.Errorf("x: %w", wsireader.ErrTileNotStored), errNotStored},
		{fmt.Errorf("x: %w", wsireader.ErrDICOMSeriesNotFound), errRange},
		{wsireader.ErrUnsupportedFormat, errFormat},
		{fmt.Errorf("x: %w", wsireader.ErrUnknownFormat), errFormat}, // #109: was WR_ERR
		{&os.PathError{Op: "open", Path: "x", Err: os.ErrNotExist}, errIO},
		{context.Canceled, errCancelled},
		{fmt.Errorf("x: %w", context.DeadlineExceeded), errCancelled},
		{os.ErrClosed, errGeneric},
	}
	for _, c := range cases {
		if got := codeOf(c.err); got != c.want {
			t.Errorf("codeOf(%v) = %d, want %d", c.err, got, c.want)
		}
	}
}
