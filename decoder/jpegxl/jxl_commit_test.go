//go:build cgo && !nocgo && !nojxl

package jpegxl_test

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/decoder/jpegxl"
	"github.com/wsilabs/wsireader/internal/codestream"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// commitChildEnv names what a child process of TestJXLCommitOutsideBudget
// does with the codestream on its standard input: "decode" or
// "reconstruct".
const commitChildEnv = "WSIREADER_JXL_COMMIT_CHILD"

// TestJXLCommitOutsideBudget measures what libjxl commits beyond what its
// memory manager holds (#161), which FuzzJXLWalk's memory property allows
// for: with WSIREADER_JXL_COMMIT=1, on Windows. Each codestream the walk
// accepts is decoded, and its JPEG rebuilt when it has reconstruction
// data, in a child process of its own, so that the process's peak commit
// is the run's: the committed files, crafted ones aside (testdata/oom);
// the .jxl files in the folders WSIREADER_JXL_COMMIT_EXTRA lists; and
// local files as TestJXLFrameGateLocal finds them (WSIREADER_JXL_LOCAL),
// WSIREADER_JXL_LOCAL_MAX tiles a level (default 8). A child reads its
// codestream from standard input, so nothing local is copied. The log
// lists, per source, the most a run committed outside the budget: the C
// side's peak commit, less the most the memory manager held and the
// output buffer.
func TestJXLCommitOutsideBudget(t *testing.T) {
	if mode := os.Getenv(commitChildEnv); mode != "" {
		commitChild(mode)
		return
	}
	if os.Getenv("WSIREADER_JXL_COMMIT") == "" {
		t.Skip("WSIREADER_JXL_COMMIT not set")
	}
	if testutil.Sanitized {
		t.Skip("the race detector and sanitizers commit memory of their own")
	}
	if _, _, err := testutil.CommittedMemoryPeak(); err != nil {
		t.Skipf("no peak commit here: %v", err)
	}
	var files []jxlFile
	repoFiles(t, func(f jxlFile) {
		if !f.oom {
			files = append(files, f)
		}
	})
	for _, dir := range filepath.SplitList(os.Getenv("WSIREADER_JXL_COMMIT_EXTRA")) {
		paths, err := filepath.Glob(filepath.Join(dir, "*.jxl"))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range paths {
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, jxlFile{source: "extra", name: filepath.ToSlash(p), data: data})
		}
	}
	perLevel := 8
	if v := os.Getenv("WSIREADER_JXL_LOCAL_MAX"); v != "" {
		if _, err := fmt.Sscan(v, &perLevel); err != nil {
			t.Fatalf("WSIREADER_JXL_LOCAL_MAX: %v", err)
		}
	}
	for _, root := range filepath.SplitList(os.Getenv("WSIREADER_JXL_LOCAL")) {
		if _, err := os.Stat(root); err != nil {
			continue
		}
		walkLocal(t, root, perLevel, func(name string, data []byte) {
			files = append(files, jxlFile{source: "local", name: name, data: data})
		})
	}

	type result struct {
		file        jxlFile
		mode        string
		w, h        int
		cside       uint64
		exact       bool
		limit, peak uint64
		outLen      uint64
		outside     int64 // cside - peak - the output buffer
		err         string
		perSample   float64 // outside per pixel and channel (3 color, and the extra ones)
	}
	var results []result
	for _, f := range files {
		if err := jpegxl.CheckHeaders(f.data); err != nil {
			continue // refused before libjxl
		}
		w, h, _, _ := codestream.Size(codestream.JXL, f.data)
		hdr, _ := codestream.ReadJXLHeader(f.data)
		modes := []string{"decode"}
		if jpegxl.HasJPEGReconstruction(f.data) {
			modes = append(modes, "reconstruct")
		}
		for _, mode := range modes {
			cmd := exec.Command(os.Args[0], "-test.run=^TestJXLCommitOutsideBudget$", "-test.count=1")
			cmd.Env = append(os.Environ(), commitChildEnv+"="+mode)
			cmd.Stdin = bytes.NewReader(f.data)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Errorf("%s: %s: child: %v\n%s", f.name, mode, err, out)
				continue
			}
			var r result
			found := false
			s := bufio.NewScanner(bytes.NewReader(out))
			for s.Scan() {
				fs := strings.SplitN(s.Text(), "\t", 8)
				if fs[0] != "COMMIT" || len(fs) != 8 {
					continue
				}
				found = true
				r = result{file: f, mode: mode, w: w, h: h}
				r.cside, _ = strconv.ParseUint(fs[1], 10, 64)
				r.exact = fs[2] == "true"
				r.limit, _ = strconv.ParseUint(fs[3], 10, 64)
				r.peak, _ = strconv.ParseUint(fs[4], 10, 64)
				r.outLen, _ = strconv.ParseUint(fs[5], 10, 64)
				r.err = fs[7]
				if fs[6] != "" {
					t.Errorf("%s: %s: not measured: %s", f.name, mode, fs[6])
				}
			}
			if !found {
				t.Errorf("%s: %s: no result:\n%s", f.name, mode, out)
				continue
			}
			buf := r.outLen
			if mode == "reconstruct" {
				// The JPEG buffer starts at twice the input plus 64 KiB and
				// doubles; realloc may hold the old one while it copies.
				c := max(uint64(2*len(f.data)+65536), 2*r.outLen)
				buf = c * 3 / 2
			}
			r.outside = int64(r.cside) - int64(r.peak) - int64(buf)
			if px := uint64(w) * uint64(h); px > 0 {
				r.perSample = float64(r.outside) / float64(px*uint64(3+hdr.ExtraChannels))
			}
			results = append(results, r)
		}
	}
	if len(results) == 0 {
		t.Fatal("nothing measured")
	}
	sort.Slice(results, func(i, j int) bool { return results[i].outside > results[j].outside })
	var b strings.Builder
	fmt.Fprintf(&b, "%d runs; outside = the C side's peak commit less the manager's peak and the output buffer (MiB):\n", len(results))
	bySource := map[string]result{}
	inexact := 0
	for _, r := range results {
		key := r.file.source + " " + r.mode
		if _, ok := bySource[key]; !ok {
			bySource[key] = r
		}
		if !r.exact {
			inexact++
		}
	}
	keys := make([]string, 0, len(bySource))
	for k := range bySource {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		r := bySource[k]
		fmt.Fprintf(&b, "  %-20s most outside %8.2f (%s, %d×%d: committed %.2f, manager %.2f of %.2f, output %.2f, exact %v, %s)\n",
			k, mib(r.outside), r.file.name, r.w, r.h, mib(int64(r.cside)), mib(int64(r.peak)), mib(int64(r.limit)), mib(int64(r.outLen)), r.exact, r.err)
	}
	fmt.Fprintf(&b, "%d runs didn't raise the peak (outside is then a lower bound); the 12 largest:\n", inexact)
	for _, r := range results[:min(12, len(results))] {
		fmt.Fprintf(&b, "  %8.2f  %.1f B/sample  %s %s %d×%d (committed %.2f, manager %.2f, exact %v, %s)\n",
			mib(r.outside), r.perSample, r.mode, r.file.name, r.w, r.h, mib(int64(r.cside)), mib(int64(r.peak)), r.exact, r.err)
	}
	t.Log(b.String())
}

func mib(n int64) float64 { return float64(n) / (1 << 20) }

// commitChild runs libjxl on its standard input and prints what it
// committed, tab-separated: COMMIT, the C side's commit, exact, the
// budget, the manager's peak, the output's bytes, why it wasn't
// measured, and libjxl's error.
func commitChild(mode string) {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Printf("COMMIT-ERR\t%v\n", err)
		return
	}
	u := jpegxl.MeasureUnwalked(data, mode == "reconstruct")
	measureErr := ""
	if u.MeasureErr != nil {
		measureErr = u.MeasureErr.Error()
	}
	fmt.Printf("COMMIT\t%d\t%t\t%d\t%d\t%d\t%s\t%v\n", u.CSide, u.Exact, u.Limit, u.Peak, u.OutLen, measureErr, u.Err)
}
