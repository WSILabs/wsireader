//go:build cgo && !nocgo && !nojxl

package jpegxl

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// The memory budget (#158). testdata/budget/README.md describes the files.

func readVector(t testing.TB, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func budgetFile(name string) string { return filepath.Join("testdata", "budget", name) }

// decodeChecked decodes b as Decode does and returns the budget's counts.
func decodeChecked(t *testing.T, b []byte, dst *decoder.Image, failAt uint64) (*decoder.Image, decodeStats, error) {
	t.Helper()
	w, h, _, err := codestream.Size(codestream.JXL, b)
	if err != nil {
		t.Fatalf("header: %v", err)
	}
	img, st, err := decode(b, decoder.RGB8, dst, w, h, failAt)
	if st.left != 0 {
		t.Errorf("libjxl left %d bytes allocated", st.left)
	}
	return img, st, err
}

// budgetFor is the budget for src declaring a w×h image with extra extra
// channels: 32 MiB, 16 bytes per input byte, and 16 bytes per pixel and
// channel, counting 3 color channels.
func budgetFor(src []byte, w, h, extra int) uint64 {
	return 32<<20 + 16*uint64(len(src)) + 16*uint64(w)*uint64(h)*uint64(3+extra)
}

// TestBudgetRefusesLargeLayer: an 8×8 image whose frame is a far larger
// layer. libjxl 0.12 took 199 MiB and 115 MiB for these; the budget for an
// 8×8 image is 32 MiB and a bit. Decode refuses the frame before libjxl
// runs (#161); libjxl alone is stopped by the budget.
func TestBudgetRefusesLargeLayer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra int
	}{
		{"layer4096.jxl", 0},
		{"layer2048-ec4.jxl", 4},
	} {
		b := readVector(t, budgetFile(tc.name))
		if _, err := (&cgoDecoder{}).Decode(b, decoder.DecodeOptions{}); !errors.Is(err, decoder.ErrMemoryLimit) || !strings.Contains(err.Error(), "times the area of the 8×8 image") {
			t.Errorf("%s: Decode err = %v, want ErrMemoryLimit for a frame larger than the 8×8 image", tc.name, err)
		}
		_, st, err := decodeChecked(t, b, nil, 0)
		if err == nil || !st.refused {
			t.Errorf("%s: err = %v, refused = %v; want a refused allocation", tc.name, err, st.refused)
		}
		if want := budgetFor(b, 8, 8, tc.extra); st.limit != want {
			t.Errorf("%s: budget %d, want %d", tc.name, st.limit, want)
		}
		if st.peak > st.limit {
			t.Errorf("%s: peak %d past the budget %d", tc.name, st.peak, st.limit)
		}
	}
}

// TestBudgetTerms: the budget counts 3 color channels for a gray image
// (libjxl decodes a lossy one as XYB, in 3 channels; a 4096×4096 lossy
// gray image needed 297 MiB, past a budget counting 1), every extra
// channel, and the input's length (a 13 MB ICC profile, 8.3 MB in the
// codestream, took 50 MiB to decode on a 256×256 image).
func TestBudgetTerms(t *testing.T) {
	for _, tc := range []struct {
		path        string
		w, h, extra int
	}{
		{budgetFile("gray-lossy-64x40.jxl"), 64, 40, 0},
		{budgetFile("ec4.jxl"), 64, 40, 4},
		{filepath.Join("testdata", "sample_tile.jxl"), 240, 240, 0},
	} {
		b := readVector(t, tc.path)
		_, st, err := decodeChecked(t, b, nil, 0)
		if err != nil {
			t.Errorf("%s: %v", filepath.Base(tc.path), err)
			continue
		}
		if want := budgetFor(b, tc.w, tc.h, tc.extra); st.limit != want {
			t.Errorf("%s: budget %d, want %d", filepath.Base(tc.path), st.limit, want)
		}
	}
}

// TestExtraChannels: Level 5's 4 extra channels decode, 5 don't.
func TestExtraChannels(t *testing.T) {
	d := &cgoDecoder{}
	img, err := d.Decode(readVector(t, budgetFile("ec4.jxl")), decoder.DecodeOptions{Format: decoder.RGBA8})
	if err != nil {
		t.Fatalf("ec4: %v", err)
	}
	if img.Width != 64 || img.Height != 40 {
		t.Errorf("ec4: %d×%d, want 64×40", img.Width, img.Height)
	}
	if got := img.Pix[:4]; got[0] != 100 || got[1] != 100 || got[2] != 100 || got[3] != 255 {
		t.Errorf("ec4: first pixel %v, want [100 100 100 255]", got)
	}
	_, err = d.Decode(readVector(t, budgetFile("ec5.jxl")), decoder.DecodeOptions{})
	if !errors.Is(err, decoder.ErrUnsupportedPixelFormat) || !strings.Contains(err.Error(), "5 extra channels") {
		t.Errorf("ec5: err = %v, want ErrUnsupportedPixelFormat naming 5 extra channels", err)
	}
}

// TestRotatedHeader: libjxl applies a transposing orientation and reports
// the rotated size, so the header's size is accepted either way round.
func TestRotatedHeader(t *testing.T) {
	b := readVector(t, budgetFile("rotate90-64x40.jxl"))
	if w, h, _, err := codestream.Size(codestream.JXL, b); err != nil || w != 64 || h != 40 {
		t.Fatalf("header %d×%d, %v; want 64×40", w, h, err)
	}
	img, err := (&cgoDecoder{}).Decode(b, decoder.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if img.Width != 40 || img.Height != 64 {
		t.Errorf("decoded %d×%d, want 40×64", img.Width, img.Height)
	}
}

// TestSizeCheckedAtBasicInfo: a size other than the header's, or than the
// caller's Dst, is refused before libjxl allocates the image.
func TestSizeCheckedAtBasicInfo(t *testing.T) {
	b := readVector(t, filepath.Join("testdata", "sample_tile.jxl")) // 240×240
	_, st, err := decode(b, decoder.RGB8, nil, 241, 240, 0)
	if !errors.Is(err, decoder.ErrCorruptInput) || !strings.Contains(err.Error(), "the header 241×240") {
		t.Errorf("header mismatch: err = %v", err)
	}
	if st.peak > 64<<10 {
		t.Errorf("header mismatch: libjxl held %d bytes; it shouldn't get past the basic info", st.peak)
	}
	dst := decoder.NewImageFormat(239, 240, decoder.RGB8)
	_, st, err = decodeChecked(t, b, dst, 0)
	if !errors.Is(err, decoder.ErrDestinationSize) {
		t.Errorf("Dst mismatch: err = %v, want ErrDestinationSize", err)
	}
	if st.peak > 64<<10 {
		t.Errorf("Dst mismatch: libjxl held %d bytes; it shouldn't get past the basic info", st.peak)
	}
}

// TestHeaderRefused: Decode reads the header as the readers do and refuses
// one internal/codestream won't read, before libjxl sees it. Here a
// container's jxlp boxes are joined by counter under ftyp minor version 1,
// as libjxl 0.12 and later join them, and the two boxes of the codestream
// decode in either order; but a box held past the last one is refused,
// where libjxl decodes the codestream without it (the log shows what this
// build's libjxl does on its own). Under a libjxl older than 0.12, which
// reads jxlp boxes in file order, the reordered container is refused
// before libjxl runs; it is checked on this build's libjxl and as if 0.11.2
// were linked.
func TestHeaderRefused(t *testing.T) {
	cs := readVector(t, filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", "64x40.jxl"))
	box := func(typ string, payload []byte) []byte {
		b := binary.BigEndian.AppendUint32(nil, uint32(8+len(payload)))
		return append(append(b, typ...), payload...)
	}
	jxlp := func(index uint32, part []byte) []byte {
		return box("jxlp", append(binary.BigEndian.AppendUint32(nil, index), part...))
	}
	container := func(boxes ...[]byte) []byte {
		b := box("JXL ", []byte{0x0D, 0x0A, 0x87, 0x0A})
		b = append(b, box("ftyp", []byte("jxl \x00\x00\x00\x01jxl "))...)
		for _, x := range boxes {
			b = append(b, x...)
		}
		return b
	}
	half := len(cs) / 2
	want, err := (&cgoDecoder{}).Decode(cs, decoder.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b := container(jxlp(0, cs[:half]), jxlp(2, []byte("past the end")), jxlp(1|1<<31, cs[half:]))
	check := func(t *testing.T) {
		reorders := linkedVersion() >= minReorderVersion
		for name, b := range map[string][]byte{
			"in order":  container(jxlp(0, cs[:half]), jxlp(1|1<<31, cs[half:])),
			"reordered": container(jxlp(1|1<<31, cs[half:]), jxlp(0, cs[:half])),
		} {
			img, err := (&cgoDecoder{}).Decode(b, decoder.DecodeOptions{})
			if name == "reordered" && !reorders {
				if !errors.Is(err, decoder.ErrCodecUnavailable) || !strings.Contains(err.Error(), "file order") {
					t.Errorf("%s, libjxl %s: err = %v, want ErrCodecUnavailable: it reads the boxes in file order", name, libjxlVersion(), err)
				}
				continue
			}
			if err != nil || !bytes.Equal(img.Pix, want.Pix) {
				t.Errorf("%s: %v; want the bare codestream's pixels", name, err)
			}
		}
		_, err := (&cgoDecoder{}).Decode(b, decoder.DecodeOptions{})
		if !errors.Is(err, decoder.ErrCorruptInput) || !strings.Contains(err.Error(), "after the last") {
			t.Errorf("a box held past the last: err = %v, want ErrCorruptInput from the headers", err)
		}
	}
	t.Run("linked", check)
	t.Run("as libjxl 0.11.2", func(t *testing.T) {
		withLinkedVersion(t, 11002)
		check(t)
	})
	_, _, err = decode(b, decoder.RGB8, nil, 64, 40, 0)
	t.Logf("a box held past the last, libjxl %s alone: %v", libjxlVersion(), err)
}

// TestOutOfOrderBoxes: the two files libjxl 0.13's encoder wrote with
// JXL_ENC_FRAME_SETTING_OUTPUT_MODE 2 (testdata/frames: jxlp boxes out of
// counter order, ftyp minor version 1) have their size read, are
// inspected and decode, to the lossless gradient they were made from, as
// libjxl alone decodes them. Their boxes in any order decode the same, as
// libjxl joins them by counter. The walk refuses them as libjxl alone
// does under ftyp minor version 0, with a box repeated and with one
// missing. A libjxl older than 0.12 reads the boxes in file order, so
// there, and as if 0.11.2 were linked, Decode refuses the files before
// libjxl runs, and the rest isn't checked.
func TestOutOfOrderBoxes(t *testing.T) {
	rng := rand.New(rand.NewPCG(161, 2))
	for _, c := range []struct {
		name string
		w, h int
	}{{"jxlp-out-of-order.jxl", 384, 384}, {"jxlp-out-of-order-icc.jxl", 128, 1152}} {
		src := readVector(t, filepath.Join("testdata", "frames", c.name))
		if w, h, _, err := codestream.Size(codestream.JXL, src); err != nil || w != c.w || h != c.h {
			t.Fatalf("%s: Size %d×%d, %v; want %d×%d", c.name, w, h, err, c.w, c.h)
		}
		ci, err := (&factory{}).Inspect(src)
		if err != nil || ci.ColorEncoding != decoder.ColorRGB || ci.ChromaSubsampling != decoder.Subsampling444 || !ci.Boxed {
			t.Errorf("%s: Inspect %+v, %v; want RGB 4:4:4, boxed", c.name, ci, err)
		}
		refused := func(t *testing.T) {
			_, err := (&cgoDecoder{}).Decode(src, decoder.DecodeOptions{})
			if !errors.Is(err, decoder.ErrCodecUnavailable) || !strings.Contains(err.Error(), "file order") {
				t.Errorf("%s, libjxl %s: Decode: %v; want ErrCodecUnavailable: it reads the boxes in file order", c.name, libjxlVersion(), err)
			}
		}
		t.Run(c.name+" as libjxl 0.11.2", func(t *testing.T) {
			withLinkedVersion(t, 11002)
			refused(t)
		})
		if linkedVersion() < minReorderVersion {
			refused(t)
			continue
		}
		img, err := (&cgoDecoder{}).Decode(src, decoder.DecodeOptions{})
		if err != nil {
			t.Fatalf("%s: Decode: %v", c.name, err)
		}
		// The gradient of mkvectors.go's fill, 8-bit RGB, lossless.
		bad := 0
		for y := range c.h {
			for x := range c.w {
				for ch := range 3 {
					if img.Pix[y*img.Stride+3*x+ch] != byte(x*180/c.w+y*60/c.h+ch*5) {
						bad++
					}
				}
			}
		}
		if img.Width != c.w || img.Height != c.h || bad != 0 {
			t.Errorf("%s: %d×%d, %d samples off the gradient", c.name, img.Width, img.Height, bad)
		}
		lib, _, err := decode(src, decoder.RGB8, nil, c.w, c.h, 0)
		if err != nil || !bytes.Equal(lib.Pix, img.Pix) {
			t.Errorf("%s: libjxl alone: %v; want Decode's pixels", c.name, err)
		}

		// The container's head, then its jxlp boxes as written.
		boxes, _ := codestream.JXLBoxes(src)
		var head []byte
		var jxlps [][]byte
		for _, b := range boxes {
			raw := src[b.Start : b.Start+8+len(b.Payload)]
			if binary.BigEndian.Uint32(raw) != uint32(len(raw)) {
				t.Fatalf("%s: a %s box with another header", c.name, b.Type)
			}
			if b.Type == "jxlp" {
				jxlps = append(jxlps, raw)
			} else if jxlps == nil {
				head = append(head, raw...)
			}
		}
		join := func(boxes [][]byte) []byte {
			b := bytes.Clone(head)
			for _, x := range boxes {
				b = append(b, x...)
			}
			return b
		}
		for i := range 8 {
			perm := make([][]byte, len(jxlps))
			for to, from := range rng.Perm(len(jxlps)) {
				perm[to] = jxlps[from]
			}
			b := join(perm)
			got, err := (&cgoDecoder{}).Decode(b, decoder.DecodeOptions{})
			if err != nil || !bytes.Equal(got.Pix, img.Pix) {
				t.Errorf("%s, order %d: %v; want the file's pixels", c.name, i, err)
			}
			if lib, _, err := decode(b, decoder.RGB8, nil, c.w, c.h, 0); err != nil || !bytes.Equal(lib.Pix, img.Pix) {
				t.Errorf("%s, order %d: libjxl alone: %v; want the file's pixels", c.name, i, err)
			}
		}

		v0 := bytes.Clone(src)
		v0[12+8+7] = 0 // the ftyp box's minor version
		last := len(jxlps) - 1
		for name, b := range map[string][]byte{
			"ftyp minor version 0": v0,
			"a box repeated":       join(append(slices.Clone(jxlps[:last]), jxlps[3], jxlps[last])),
			"the last box missing": join(jxlps[:last]),
			"a box missing":        join(append(slices.Clone(jxlps[:3]), jxlps[4:]...)),
		} {
			_, err := (&cgoDecoder{}).Decode(b, decoder.DecodeOptions{})
			// From Size's header (64 bytes) or the walk's headers.
			if !errors.Is(err, decoder.ErrCorruptInput) || !strings.Contains(err.Error(), "header") {
				t.Errorf("%s, %s: err = %v, want ErrCorruptInput from the headers", c.name, name, err)
			}
			if _, _, err := decode(b, decoder.RGB8, nil, c.w, c.h, 0); err == nil {
				t.Errorf("%s, %s: libjxl alone decodes it", c.name, name)
			}
		}
	}
}

// TestBudgetBeforeHeader: a container whose first jxlp box ends inside the
// header. libjxl 0.12 then copies the rest of the codestream before it
// reads the basic info, so the budget before the basic info counts the
// input's length. Here 3 bytes, then 40 MB.
func TestBudgetBeforeHeader(t *testing.T) {
	cs := readVector(t, filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", "64x40.jxl"))
	box := func(typ string, payload []byte) []byte {
		b := binary.BigEndian.AppendUint32(nil, uint32(8+len(payload)))
		return append(append(b, typ...), payload...)
	}
	jxlp := func(index uint32, part []byte) []byte {
		return box("jxlp", append(binary.BigEndian.AppendUint32(nil, index), part...))
	}
	rest := append(append([]byte(nil), cs[3:]...), make([]byte, 40<<20)...)
	b := box("JXL ", []byte{0x0D, 0x0A, 0x87, 0x0A})
	b = append(b, box("ftyp", []byte("jxl \x00\x00\x00\x00jxl "))...)
	b = append(b, jxlp(0, cs[:3])...)
	b = append(b, jxlp(1|1<<31, rest)...)
	info, err := (&factory{}).Inspect(b)
	if err != nil || info.Components != 3 {
		t.Errorf("Inspect: %+v, %v; want 3 components", info, err)
	}
	img, err := (&cgoDecoder{}).Decode(b, decoder.DecodeOptions{})
	if errors.Is(err, decoder.ErrMemoryLimit) {
		t.Errorf("Decode: %v", err)
	} else if err == nil && (img.Width != 64 || img.Height != 40) {
		t.Errorf("Decode: %d×%d, want 64×40", img.Width, img.Height)
	}
}

// legitVectors are JPEG XL files a decode must not refuse.
func legitVectors(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", "*.jxl"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no test files: %v", err)
	}
	return append(paths,
		filepath.Join("testdata", "sample_tile.jxl"),
		budgetFile("ec4.jxl"),
		budgetFile("rotate90-64x40.jxl"),
		budgetFile("gray-lossy-64x40.jxl"))
}

// TestBudgetHeadroom: every test file decodes within half its budget, on
// whichever libjxl this build links. On libjxl 0.12 no file measured
// needed more than 40%; a libjxl that needs more fails here before it
// fails users.
func TestBudgetHeadroom(t *testing.T) {
	worst := 0.0
	for _, p := range legitVectors(t) {
		_, st, err := decodeChecked(t, readVector(t, p), nil, 0)
		if err != nil {
			t.Errorf("%s: %v", filepath.Base(p), err)
			continue
		}
		if r := float64(st.peak) / float64(st.limit); r > worst {
			worst = r
		}
		if st.peak > st.limit/2 {
			t.Errorf("%s: peak %d is more than half the budget %d", filepath.Base(p), st.peak, st.limit)
		}
	}
	t.Logf("largest peak: %.0f%% of its budget", 100*worst)
}

// TestAllocationFailures refuses each allocation of a decode in turn:
// libjxl must fail cleanly, as ErrMemoryLimit, and free what it holds. A
// refused allocation is how the budget stops a decode, so this checks
// every place libjxl allocates through the manager, on whichever libjxl
// this build links (the asan job runs it too).
func TestAllocationFailures(t *testing.T) {
	for _, p := range []string{
		filepath.Join("testdata", "sample_tile.jxl"),
		filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", "64x40.jxl"),
		filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", "256x256.jxl"),
		budgetFile("ec4.jxl"),
		budgetFile("rotate90-64x40.jxl"),
	} {
		b := readVector(t, p)
		_, st, err := decodeChecked(t, b, nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", filepath.Base(p), err)
		}
		failed := 0
		for i := uint64(1); i <= st.allocs; i++ {
			_, fst, err := decodeChecked(t, b, nil, i)
			if err == nil {
				continue // libjxl managed without that allocation
			}
			failed++
			if !errors.Is(err, decoder.ErrMemoryLimit) || !fst.refused {
				t.Errorf("%s: allocation %d refused: err = %v, refused = %v", filepath.Base(p), i, err, fst.refused)
			}
			// The first allocation is the decoder itself, before the header.
			if i == 1 && (!strings.Contains(err.Error(), "before reading the image size") || fst.limit != budgetFor(b, 0, 0, 0)) {
				t.Errorf("%s: allocation 1 refused: err = %v, budget %d; want one before the image size, budget %d",
					filepath.Base(p), err, fst.limit, budgetFor(b, 0, 0, 0))
			}
		}
		if failed == 0 {
			t.Errorf("%s: no refused allocation failed the decode", filepath.Base(p))
		}
		t.Logf("%s: %d allocations, %d refusals failed the decode", filepath.Base(p), st.allocs, failed)
	}
}
