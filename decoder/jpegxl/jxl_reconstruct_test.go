//go:build cgo && !nocgo && !nojxl

package jpegxl

import (
	"bytes"
	"encoding/binary"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// JPEG reconstruction (#156). testdata/jbrd/README.md describes the files.

var jbrdCases = []string{"aperio", "philips", "own-dqt"}

func jbrdFile(name, ext string) string { return filepath.Join("testdata", "jbrd", name+ext) }

func codestreamFile(name string) string {
	return filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", name)
}

// jxlBox is a JPEG XL container box.
func jxlBox(typ string, payload []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(8+len(payload)))
	return append(append(b, typ...), payload...)
}

// container wraps a bare codestream in a container, with the given boxes
// before its jxlc box.
func container(cs []byte, boxes ...[]byte) []byte {
	b := jxlBox("JXL ", []byte{0x0D, 0x0A, 0x87, 0x0A})
	b = append(b, jxlBox("ftyp", []byte("jxl \x00\x00\x00\x00jxl "))...)
	for _, x := range boxes {
		b = append(b, x...)
	}
	return append(b, jxlBox("jxlc", cs)...)
}

func TestReconstructJPEG(t *testing.T) {
	for _, name := range jbrdCases {
		jxl := readVector(t, jbrdFile(name, ".jxl"))
		want := readVector(t, jbrdFile(name, ".jpg"))
		got, err := ReconstructJPEG(jxl)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: reconstructed %d bytes, not the %d-byte JPEG", name, len(got), len(want))
		}
		info, err := (&factory{}).Inspect(jxl)
		if err != nil || !info.JPEGReconstruction {
			t.Errorf("%s: Inspect %+v, %v; want JPEGReconstruction", name, info, err)
		}
	}
}

// TestReconstructJPEGNone: codestreams encoded from pixels have no JPEG to
// rebuild, and nothing is decoded and re-encoded instead.
func TestReconstructJPEGNone(t *testing.T) {
	for _, p := range []string{
		codestreamFile("64x40.jxl"),               // bare
		codestreamFile("1920x1080-container.jxl"), // a container without jbrd
		filepath.Join("testdata", "sample_tile.jxl"),
	} {
		b := readVector(t, p)
		// Refused from the boxes, before libjxl runs.
		if _, err := ReconstructJPEG(b); !errors.Is(err, ErrNoJPEGReconstruction) || !strings.Contains(err.Error(), "no jbrd box") {
			t.Errorf("%s: err = %v, want ErrNoJPEGReconstruction for no jbrd box", filepath.Base(p), err)
		}
		if info, err := (&factory{}).Inspect(b); err != nil || info.JPEGReconstruction {
			t.Errorf("%s: Inspect %+v, %v; want no JPEGReconstruction", filepath.Base(p), info, err)
		}
		// And by libjxl, which would want to decode pixels instead.
		w, h, _, err := codestream.Size(codestream.JXL, b)
		if err != nil {
			t.Fatal(err)
		}
		_, st, err := reconstruct(b, w, h, 0, 1<<30, 0)
		if !errors.Is(err, ErrNoJPEGReconstruction) || !strings.Contains(err.Error(), "libjxl found no JPEG") {
			t.Errorf("%s: libjxl alone: err = %v, want ErrNoJPEGReconstruction", filepath.Base(p), err)
		}
		if st.left != 0 {
			t.Errorf("%s: libjxl left %d bytes allocated", filepath.Base(p), st.left)
		}
	}
}

func TestReconstructJPEGRefusals(t *testing.T) {
	cs := readVector(t, codestreamFile("64x40.jxl"))
	for name, tc := range map[string]struct {
		src  []byte
		want error
		msg  string
	}{
		"empty": {nil, decoder.ErrCorruptInput, "empty"},
		// Reconstruction data libjxl can't read, beside a pixel codestream.
		"bogus jbrd": {container(cs, jxlBox("jbrd", bytes.Repeat([]byte{0xA5}, 64))), decoder.ErrCorruptInput, "failed"},
	} {
		_, err := ReconstructJPEG(tc.src)
		if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: err = %v, want %v mentioning %q", name, err, tc.want, tc.msg)
		}
	}
}

// TestReconstructJPEGTooWide: a header wider than 65535 (a JPEG's limit) is
// refused before libjxl, even with a jbrd box.
func TestReconstructJPEGTooWide(t *testing.T) {
	src := readVector(t, codestreamFile("262200x1.jxl")) // a container: jxll, jxlc
	src = append(src, jxlBox("jbrd", []byte{0})...)
	_, err := ReconstructJPEG(src)
	if !errors.Is(err, decoder.ErrCorruptInput) || !strings.Contains(err.Error(), "larger than a JPEG can be") {
		t.Errorf("err = %v, want the JPEG size refusal", err)
	}
}

// TestReconstructJPEGOutputGrowth: an output buffer far too small at first
// grows until the JPEG fits, within Decode's memory budget. (libjxl 0.12
// writes the JPEG whole or not at all, so a growth step starts over.)
func TestReconstructJPEGOutputGrowth(t *testing.T) {
	for _, name := range jbrdCases {
		jxl := readVector(t, jbrdFile(name, ".jxl"))
		want := readVector(t, jbrdFile(name, ".jpg"))
		w, h, _, err := codestream.Size(codestream.JXL, jxl)
		if err != nil {
			t.Fatal(err)
		}
		got, st, err := reconstruct(jxl, w, h, 16, 1<<30, 0)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %d bytes, %v; want the %d-byte JPEG", name, len(got), err, len(want))
		}
		if st.left != 0 {
			t.Errorf("%s: libjxl left %d bytes allocated", name, st.left)
		}
		if want := uint64(32<<20) + 16*uint64(len(jxl)) + 16*uint64(w)*uint64(h)*3; st.limit != want {
			t.Errorf("%s: budget %d, want Decode's %d", name, st.limit, want)
		}
		// Exactly the JPEG's size fits; a byte less doesn't.
		if got, _, err := reconstruct(jxl, w, h, uint64(len(want)), uint64(len(want)), 0); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: limit = its size: %d bytes, %v", name, len(got), err)
		}
		if _, _, err := reconstruct(jxl, w, h, 16, uint64(len(want)-1), 0); !errors.Is(err, decoder.ErrMemoryLimit) {
			t.Errorf("%s: limit a byte short: err = %v, want ErrMemoryLimit", name, err)
		}
	}
}

// TestReconstructJPEGAllocationFailures refuses each allocation of a
// reconstruction in turn: libjxl must fail cleanly and free what it holds.
func TestReconstructJPEGAllocationFailures(t *testing.T) {
	jxl := readVector(t, jbrdFile("philips", ".jxl"))
	w, h, _, err := codestream.Size(codestream.JXL, jxl)
	if err != nil {
		t.Fatal(err)
	}
	_, st, err := reconstruct(jxl, w, h, 0, 1<<30, 0)
	if err != nil {
		t.Fatal(err)
	}
	failed := 0
	for i := uint64(1); i <= st.allocs; i++ {
		_, fst, err := reconstruct(jxl, w, h, 0, 1<<30, i)
		if fst.left != 0 {
			t.Errorf("allocation %d refused: libjxl left %d bytes allocated", i, fst.left)
		}
		if err == nil {
			continue
		}
		failed++
		if !errors.Is(err, decoder.ErrMemoryLimit) || !fst.refused {
			t.Errorf("allocation %d refused: err = %v, refused = %v", i, err, fst.refused)
		}
	}
	if failed == 0 {
		t.Error("no refused allocation failed the reconstruction")
	}
	t.Logf("%d allocations, %d refusals failed the reconstruction", st.allocs, failed)
}
