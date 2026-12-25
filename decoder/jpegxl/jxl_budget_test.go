//go:build cgo && !nocgo && !nojxl

package jpegxl

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// The memory budget (#158). testdata/budget/README.md describes the files.

func readVector(t *testing.T, path string) []byte {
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

// TestBudgetRefusesLargeLayer: an 8×8 image whose frame is a far larger
// layer. libjxl 0.12 took 199 MiB and 115 MiB for these; the budget for an
// 8×8 image is 32 MiB and a bit.
func TestBudgetRefusesLargeLayer(t *testing.T) {
	for _, tc := range []struct {
		name     string
		channels uint64
	}{
		{"layer4096.jxl", 3},
		{"layer2048-ec4.jxl", 7},
	} {
		b := readVector(t, budgetFile(tc.name))
		if _, err := (&cgoDecoder{}).Decode(b, decoder.DecodeOptions{}); !errors.Is(err, decoder.ErrCorruptInput) || !strings.Contains(err.Error(), "MiB") {
			t.Errorf("%s: Decode err = %v, want the budget's ErrCorruptInput", tc.name, err)
		}
		_, st, err := decodeChecked(t, b, nil, 0)
		if err == nil || !st.refused {
			t.Errorf("%s: err = %v, refused = %v; want a refused allocation", tc.name, err, st.refused)
		}
		if want := uint64(32<<20) + 16*8*8*tc.channels; st.limit != want {
			t.Errorf("%s: budget %d, want %d", tc.name, st.limit, want)
		}
		if st.peak > st.limit {
			t.Errorf("%s: peak %d past the budget %d", tc.name, st.peak, st.limit)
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
// container's jxlp boxes are out of order; libjxl 0.12 joins them by index
// (ftyp minor version 1) and decodes it.
func TestHeaderRefused(t *testing.T) {
	cs := readVector(t, filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", "64x40.jxl"))
	box := func(typ string, payload []byte) []byte {
		b := binary.BigEndian.AppendUint32(nil, uint32(8+len(payload)))
		return append(append(b, typ...), payload...)
	}
	jxlp := func(index uint32, part []byte) []byte {
		return box("jxlp", append(binary.BigEndian.AppendUint32(nil, index), part...))
	}
	half := len(cs) / 2
	b := box("JXL ", []byte{0x0D, 0x0A, 0x87, 0x0A})
	b = append(b, box("ftyp", []byte("jxl \x00\x00\x00\x01jxl "))...)
	b = append(b, jxlp(1|1<<31, cs[half:])...)
	b = append(b, jxlp(0, cs[:half])...)
	_, err := (&cgoDecoder{}).Decode(b, decoder.DecodeOptions{})
	if !errors.Is(err, decoder.ErrCorruptInput) || !strings.Contains(err.Error(), "header:") {
		t.Errorf("err = %v, want ErrCorruptInput from the header", err)
	}
	_, _, err = decode(b, decoder.RGB8, nil, 64, 40, 0)
	t.Logf("libjxl alone: %v", err)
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
		budgetFile("rotate90-64x40.jxl"))
}

// TestBudgetHeadroom: every test file decodes within half its budget, on
// whichever libjxl this build links. The budget was set at 4× libjxl
// 0.12's peaks; a libjxl that needs more fails here before it fails users.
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
// libjxl must fail cleanly, as ErrCorruptInput, and free what it holds. A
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
			if !errors.Is(err, decoder.ErrCorruptInput) || !fst.refused {
				t.Errorf("%s: allocation %d refused: err = %v, refused = %v", filepath.Base(p), i, err, fst.refused)
			}
		}
		if failed == 0 {
			t.Errorf("%s: no refused allocation failed the decode", filepath.Base(p))
		}
		t.Logf("%s: %d allocations, %d refusals failed the decode", filepath.Base(p), st.allocs, failed)
	}
}
