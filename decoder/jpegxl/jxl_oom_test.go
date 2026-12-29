//go:build cgo && !nocgo && !nojxl

package jpegxl

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// libjxl allocates some structures with std::vector, outside its memory
// manager (#161). testdata/oom/README.md describes the files. Decode
// refuses most of them before libjxl runs (walk.go); the child decodes
// them with libjxl alone (decode, reconstruct), so the catch in guard.cpp
// stays tested.

// oomChildEnv names the oomCase a child process of TestOutOfMemory
// decodes under the cap.
const oomChildEnv = "WSIREADER_JXL_OOM_CHILD"

// oomCap is the child's memory cap: room for the test binary and a small
// decode, far less than any of the files makes libjxl ask for.
const oomCap = 256 << 20

// oomRuns is how many times the child decodes its file, to see memory that
// a failed decode leaves behind.
const oomRuns = 3

type oomCase struct {
	name        string
	src         []byte
	w, h        int
	reconstruct bool
	// refusal is a part of Decode's error when it refuses the file before
	// libjxl runs; checkHeaders lets the others through.
	refusal string
}

func oomFile(name string) string { return filepath.Join("testdata", "oom", name) }

func oomCases(t *testing.T) []oomCase {
	var cases []oomCase
	for _, f := range []struct{ name, refusal string }{
		{"splines-1024.jxl", "draws splines"},
		{"splines-8x8-f2048x1024.jxl", "draws splines"},
		{"longspline-8x8.jxl", "draws splines"},
		{"tree-8x8-f8192x4096.jxl", "more than 4 times the area of the 8×8 image"},
	} {
		b := readVector(t, oomFile(f.name))
		w, h, _, err := codestream.Size(codestream.JXL, b)
		if err != nil {
			t.Fatalf("%s: %v", f.name, err)
		}
		cases = append(cases, oomCase{name: f.name, src: b, w: w, h: h, refusal: f.refusal})
	}
	return append(cases,
		oomCase{name: "jpeg8192.jxl", src: readVector(t, oomFile("jpeg8192.jxl")), w: 8192, h: 8192, reconstruct: true},
		oomCase{name: "jbrd-app-markers", src: jbrdAppMarkers(t, 8000), w: 64, h: 40, reconstruct: true})
}

// jbrdAppMarkers is a 64×40 codestream after a jbrd box declaring n APP
// markers of 64 KiB, which ends there. libjxl sizes each marker's buffer
// as it reads the box, before any of the marker's data. ReconstructJPEG
// refuses it before libjxl (#156); the child calls libjxl directly.
func jbrdAppMarkers(t testing.TB, n int) []byte {
	var bits []byte
	nbits := 0
	put := func(v uint64, n int) {
		for i := 0; i < n; i++ {
			if nbits%8 == 0 {
				bits = append(bits, 0)
			}
			if v>>i&1 == 1 {
				bits[nbits/8] |= 1 << (nbits % 8)
			}
			nbits++
		}
	}
	put(0, 1) // is_gray
	for i := 0; i < n; i++ {
		put(0xE0-0xC0, 6) // marker order: APP0
	}
	put(0xDA-0xC0, 6) // SOS
	put(0xD9-0xC0, 6) // EOI
	for i := 0; i < n; i++ {
		put(0, 2)       // an unknown APP marker
		put(0xFFFF, 16) // of 65,535 bytes
	}
	box := func(typ string, payload []byte) []byte {
		b := binary.BigEndian.AppendUint32(nil, uint32(8+len(payload)))
		return append(append(b, typ...), payload...)
	}
	cs := readVector(t, filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", "64x40.jxl"))
	b := box("JXL ", []byte{0x0D, 0x0A, 0x87, 0x0A})
	b = append(b, box("ftyp", []byte("jxl \x00\x00\x00\x00jxl "))...)
	b = append(b, box("jbrd", bits)...)
	return append(b, box("jxlc", cs)...)
}

// TestOutOfMemory: under a memory cap, a file that makes libjxl allocate
// past it outside its memory manager fails with ErrMemoryLimit, and the
// process goes on. Without the catch in guard.cpp, std::bad_alloc escaped
// libjxl and ended the process. Each file is decoded in a child process
// with the cap, oomRuns times by libjxl alone, then a real tile and JPEG.
// The child first decodes the files Decode refuses before libjxl through
// Decode, which must fail for the refusal's reason, not the catch's.
//
// On Windows, where libjxl is built with C++ exceptions, a failed decode
// must also leave no memory behind. Elsewhere libjxl's destructors don't
// run on the way out (see jxl_cgo.go), and Linux's VmData also counts what
// glibc keeps for reuse, so the memory is only logged. There the failed
// decodes can leave the cap almost reached (CI, libjxl 0.11.1, spline
// files: 170, 218, then 254 of 256 MiB), so on Linux the cap is raised
// to oomCap above what is committed before the real tile and JPEG; the
// leak they would trip over is libjxl's, already known.
func TestOutOfMemory(t *testing.T) {
	if name := os.Getenv(oomChildEnv); name != "" {
		oomChild(t, name)
		return
	}
	if testutil.Sanitized {
		t.Skip("the race detector and sanitizers reserve memory the cap would refuse")
	}
	t.Logf("libjxl %s, cap %d MiB", libjxlVersion(), oomCap>>20)
	for _, c := range oomCases(t) {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestOutOfMemory$", "-test.count=1")
			cmd.Env = append(os.Environ(), oomChildEnv+"="+c.name)
			out, err := cmd.CombinedOutput()
			if bytes.Contains(out, []byte("OOM-UNSUPPORTED")) {
				t.Skipf("no memory cap here: %s", bytes.TrimSpace(out))
			}
			if err != nil {
				t.Fatalf("child: %v\n%s", err, out)
			}
			var first uint64
			results, after, walked := 0, false, false
			s := bufio.NewScanner(bytes.NewReader(out))
			for s.Scan() {
				f := strings.SplitN(s.Text(), "\t", 7)
				switch f[0] {
				case "OOM":
					// run, ErrMemoryLimit, threw, left, committed, err
					results++
					run, limit, threw := f[1], f[2] == "true", f[3]
					left, _ := strconv.ParseUint(f[4], 10, 64)
					mem, _ := strconv.ParseUint(f[5], 10, 64)
					t.Logf("#%s: threw %s, committed %d MiB: %s", run, threw, mem>>20, f[6])
					if !limit {
						t.Errorf("#%s: want ErrMemoryLimit, got %s", run, f[6])
					}
					if left != 0 {
						t.Errorf("#%s: libjxl left %d bytes of its memory manager's allocated", run, left)
					}
					if run == "0" {
						first = mem
					} else if runtime.GOOS == "windows" && mem > first+16<<20 {
						t.Errorf("#%s: committed %d MiB, %d MiB after the first run", run, mem>>20, first>>20)
					}
				case "OOM-WALK":
					// ErrMemoryLimit, err
					walked = true
					t.Logf("Decode: %s", f[2])
					if f[1] != "true" || !strings.Contains(f[2], c.refusal) {
						t.Errorf("Decode: %s; want ErrMemoryLimit for %q, before libjxl runs", f[2], c.refusal)
					}
				case "OOM-AFTER":
					after = true
					if f[1] != "ok" {
						t.Errorf("after the failures: %s", f[1])
					}
				}
			}
			if results != oomRuns || !after || walked != (c.refusal != "") {
				t.Fatalf("child reported %d results (want %d), after = %v, Decode = %v:\n%s", results, oomRuns, after, walked, out)
			}
		})
	}
}

// oomChild caps the process's memory, decodes the named oomCase oomRuns
// times, and prints a tab-separated line for each, then one for a real
// tile and JPEG.
func oomChild(t *testing.T, name string) {
	if err := testutil.LimitMemory(oomCap); err != nil {
		fmt.Printf("OOM-UNSUPPORTED\t%v\n", err)
		return
	}
	for _, c := range oomCases(t) {
		if c.name != name {
			continue
		}
		if c.refusal != "" {
			_, err := (&cgoDecoder{}).Decode(c.src, decoder.DecodeOptions{})
			fmt.Printf("OOM-WALK\t%t\t%v\n", errors.Is(err, decoder.ErrMemoryLimit), err)
		}
		for run := 0; run < oomRuns; run++ {
			var st decodeStats
			var err error
			if c.reconstruct {
				maxOut := 16*uint64(c.w)*uint64(c.h) + 16*uint64(len(c.src)) + 1<<20
				_, st, err = reconstruct(c.src, c.w, c.h, 0, maxOut, 0)
			} else {
				_, st, err = decode(c.src, decoder.RGB8, nil, c.w, c.h, 0)
			}
			mem, _ := testutil.CommittedMemory()
			fmt.Printf("OOM\t%d\t%t\t%d\t%d\t%d\t%v\n", run, errors.Is(err, decoder.ErrMemoryLimit), st.threw, st.left, mem, err)
		}
	}
	// Where the cap can go up (Linux, whose libjxl leaks on a failed
	// decode), the real tile and JPEG get oomCap above what is committed.
	// Windows frees what a failed decode held (checked by the parent), so
	// its cap stays.
	if mem, err := testutil.CommittedMemory(); err == nil {
		switch err := testutil.RaiseMemoryLimit(mem + oomCap); {
		case errors.Is(err, errors.ErrUnsupported):
		case err != nil:
			fmt.Printf("OOM-AFTER\tcan't raise the cap to %d MiB: %v\n", (mem+oomCap)>>20, err)
			return
		}
	}
	fmt.Printf("OOM-AFTER\t%s\n", oomAfter(t))
}

// oomAfter decodes a real tile and rebuilds a real JPEG: "ok", or what
// went wrong.
func oomAfter(t *testing.T) string {
	if _, err := (&cgoDecoder{}).Decode(readVector(t, filepath.Join("testdata", "sample_tile.jxl")), decoder.DecodeOptions{}); err != nil {
		return fmt.Sprintf("sample_tile.jxl: %v", err)
	}
	jxl, want := readVector(t, jbrdFile("aperio", ".jxl")), readVector(t, jbrdFile("aperio", ".jpg"))
	w, h := sizeOf(t, jxl)
	got, _, err := reconstruct(jxl, w, h, 0, 16*uint64(w)*uint64(h)+16*uint64(len(jxl))+1<<20, 0)
	if err != nil {
		return fmt.Sprintf("aperio.jxl: %v", err)
	}
	if !bytes.Equal(got, want) {
		return fmt.Sprintf("aperio.jxl: rebuilt %d bytes, not aperio.jpg's %d", len(got), len(want))
	}
	return "ok"
}
