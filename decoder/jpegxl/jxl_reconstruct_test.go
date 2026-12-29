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

var jbrdCases = []string{"aperio", "philips", "own-dqt", "nonsquare"}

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

// sizeOf is the size a JPEG XL header declares.
func sizeOf(t *testing.T, jxl []byte) (int, int) {
	t.Helper()
	w, h, _, err := codestream.Size(codestream.JXL, jxl)
	if err != nil {
		t.Fatal(err)
	}
	return w, h
}

// needReconstruction skips a test that rebuilds a JPEG when the linked
// libjxl is older than 0.13, where ReconstructJPEG refuses to (#166);
// TestReconstructJPEGOldLibjxl checks the refusal.
func needReconstruction(t *testing.T) {
	t.Helper()
	if linkedVersion() < minReconstructVersion {
		t.Skipf("libjxl %s: ReconstructJPEG needs 0.13", libjxlVersion())
	}
}

// withLinkedVersion makes ReconstructJPEG and Decode see libjxl version v (in
// JxlDecoderVersion's encoding) until the test ends.
func withLinkedVersion(t *testing.T, v uint32) {
	saved := linkedVersion
	linkedVersion = func() uint32 { return v }
	t.Cleanup(func() { linkedVersion = saved })
}

func TestReconstructJPEG(t *testing.T) {
	needReconstruction(t)
	for _, name := range jbrdCases {
		jxl := readVector(t, jbrdFile(name, ".jxl"))
		want := readVector(t, jbrdFile(name, ".jpg"))
		w, h := sizeOf(t, jxl)
		got, err := ReconstructJPEG(jxl, w, h)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: reconstructed %d bytes, not the %d-byte JPEG", name, len(got), len(want))
		}
		info, err := (&factory{}).Inspect(jxl)
		if err != nil || !info.JPEGReconstruction || !HasJPEGReconstruction(jxl) {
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
		w, h := sizeOf(t, b)
		// Refused from the boxes, before libjxl runs.
		if _, err := ReconstructJPEG(b, w, h); !errors.Is(err, ErrNoJPEGReconstruction) || !strings.Contains(err.Error(), "no jbrd box") {
			t.Errorf("%s: err = %v, want ErrNoJPEGReconstruction for no jbrd box", filepath.Base(p), err)
		}
		if info, err := (&factory{}).Inspect(b); err != nil || info.JPEGReconstruction || HasJPEGReconstruction(b) {
			t.Errorf("%s: Inspect %+v, %v; want no JPEGReconstruction", filepath.Base(p), info, err)
		}
		// And by libjxl, which would want to decode pixels instead.
		_, st, err := reconstruct(b, w, h, 0, 1<<30, 0)
		if !errors.Is(err, ErrNoJPEGReconstruction) || !strings.Contains(err.Error(), "libjxl found no JPEG") {
			t.Errorf("%s: libjxl alone: err = %v, want ErrNoJPEGReconstruction", filepath.Base(p), err)
		}
		if st.left != 0 {
			t.Errorf("%s: libjxl left %d bytes allocated", filepath.Base(p), st.left)
		}
	}
}

// TestReconstructionDataPlacement: only one jbrd box, before the
// codestream, is reconstruction data libjxl uses. libjxl decodes pixels
// for a jbrd after the codestream, fails on two, and doesn't look inside
// a brob box.
func TestReconstructionDataPlacement(t *testing.T) {
	// libjxl's encoder writes jxlp (the headers), jbrd, jxlp (the rest).
	jxl := readVector(t, jbrdFile("philips", ".jxl"))
	var jbrd, cs []byte
	boxes, _ := codestream.JXLBoxes(jxl)
	for _, b := range boxes {
		switch b.Type {
		case "jbrd":
			jbrd = b.Payload
		case "jxlp":
			cs = append(cs, b.Payload[4:]...)
		}
	}
	if jbrd == nil || cs == nil {
		t.Fatal("philips.jxl has no jbrd or jxlp boxes")
	}
	w, h := sizeOf(t, jxl)
	after := append(container(cs), jxlBox("jbrd", jbrd)...)
	// The encoder's own layout with jbrd moved past its last jxlp box.
	var afterParts []byte
	for _, b := range boxes {
		if b.Type != "jbrd" {
			afterParts = append(afterParts, jxl[b.Start:b.Start+8+len(b.Payload)]...)
		}
	}
	afterParts = append(afterParts, jxlBox("jbrd", jbrd)...)
	two := container(cs, jxlBox("jbrd", jbrd), jxlBox("jbrd", jbrd))
	for name, tc := range map[string]struct {
		src  []byte
		want error
	}{
		"after the codestream": {after, ErrNoJPEGReconstruction},
		"after the last jxlp":  {afterParts, ErrNoJPEGReconstruction},
		"inside brob":          {container(cs, jxlBox("brob", append([]byte("jbrd"), jbrd...))), ErrNoJPEGReconstruction},
		"two jbrd boxes":       {two, decoder.ErrCorruptInput},
	} {
		if HasJPEGReconstruction(tc.src) {
			t.Errorf("%s: HasJPEGReconstruction", name)
		}
		if _, err := ReconstructJPEG(tc.src, w, h); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
	// libjxl itself, past the box check: pixels for one after, and an
	// error for two before.
	if _, _, err := reconstruct(after, w, h, 0, 1<<30, 0); !errors.Is(err, ErrNoJPEGReconstruction) {
		t.Errorf("after the codestream, libjxl alone: err = %v, want ErrNoJPEGReconstruction", err)
	}
	if out, _, err := reconstruct(two, w, h, 0, 1<<30, 0); err == nil {
		t.Errorf("two jbrd boxes, libjxl alone: %d bytes, no error", len(out))
	}
	// Before the codestream again, it reconstructs, with or without a
	// second one after it, which libjxl doesn't read.
	needReconstruction(t)
	want := readVector(t, jbrdFile("philips", ".jpg"))
	for name, src := range map[string][]byte{
		"before the codestream":     container(cs, jxlBox("jbrd", jbrd)),
		"and another after the end": append(container(cs, jxlBox("jbrd", jbrd)), jxlBox("jbrd", jbrd)...),
	} {
		if got, err := ReconstructJPEG(src, w, h); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %d bytes, %v", name, len(got), err)
		}
	}
}

func TestReconstructJPEGRefusals(t *testing.T) {
	cs := readVector(t, codestreamFile("64x40.jxl"))
	aperio := readVector(t, jbrdFile("aperio", ".jxl"))
	w, h := sizeOf(t, aperio)
	for name, tc := range map[string]struct {
		src  []byte
		w, h int
		want error
		msg  string
	}{
		"empty":                    {nil, 64, 40, decoder.ErrCorruptInput, "empty"},
		"another size":             {aperio, w, h + 1, decoder.ErrDestinationSize, "not the expected"},
		"width and height swapped": {readVector(t, jbrdFile("nonsquare", ".jxl")), 160, 288, decoder.ErrDestinationSize, "not the expected"},
		"no size":                  {aperio, 0, 0, decoder.ErrDestinationSize, "isn't a JPEG's"},
		"wider than a JPEG":        {aperio, 65536, 1, decoder.ErrDestinationSize, "isn't a JPEG's"},
		"bogus jbrd":               {container(cs, jxlBox("jbrd", bytes.Repeat([]byte{0xA5}, 64))), 64, 40, decoder.ErrCorruptInput, ""},
		"jbrd of 2000 markers":     {container(cs, jxlBox("jbrd", markerBomb(2000))), 64, 40, decoder.ErrMemoryLimit, "declares"},
	} {
		_, err := ReconstructJPEG(tc.src, tc.w, tc.h)
		if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: err = %v, want %v mentioning %q", name, err, tc.want, tc.msg)
		}
	}
}

// bitWriter writes JPEG XL bits: each value from its least significant
// bit, into bytes from their least significant bit.
type bitWriter struct {
	b []byte
	n int
}

func (w *bitWriter) put(v uint64, bits int) {
	for i := 0; i < bits; i++ {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[len(w.b)-1] |= byte(v>>i&1) << (w.n % 8)
		w.n++
	}
}

// markerBomb is the start of JPEG reconstruction data declaring n APP0
// markers of 65536 bytes each, a scan and EOI, and nothing more: libjxl
// allocated every declared marker before reading further (the review's
// 24 KB file of 8,000 took 500 MB).
func markerBomb(n int) []byte {
	var w bitWriter
	w.put(0, 1) // not gray
	for i := 0; i < n; i++ {
		w.put(0xE0-0xC0, 6)
	}
	w.put(0xDA-0xC0, 6)
	w.put(0xD9-0xC0, 6)
	for i := 0; i < n; i++ {
		w.put(0, 2)       // type: unknown
		w.put(0xFFFF, 16) // length - 1
	}
	return w.b
}

// TestJPEGDigest: a container with a digest of its JPEG reconstructs as
// before; a digest that doesn't match, of an unknown version, or doubled
// returns no JPEG.
func TestJPEGDigest(t *testing.T) {
	needReconstruction(t)
	jxl := readVector(t, jbrdFile("aperio", ".jxl"))
	jpg := readVector(t, jbrdFile("aperio", ".jpg"))
	w, h := sizeOf(t, jxl)
	withDigest, err := AddJPEGDigest(jxl, jpg)
	if err != nil {
		t.Fatal(err)
	}
	if len(withDigest) != len(jxl)+65 {
		t.Errorf("digest box of %d bytes, want 65", len(withDigest)-len(jxl))
	}
	if got, err := ReconstructJPEG(withDigest, w, h); err != nil || !bytes.Equal(got, jpg) {
		t.Errorf("with the digest: %d bytes, %v", len(got), err)
	}
	if !HasJPEGReconstruction(withDigest) {
		t.Error("the digest box hid the reconstruction data")
	}
	if again, err := AddJPEGDigest(withDigest, jpg); err != nil || !bytes.Equal(again, withDigest) {
		t.Errorf("adding the same digest again: %d bytes, %v; want the container unchanged", len(again), err)
	}
	if _, err := AddJPEGDigest(withDigest, readVector(t, jbrdFile("philips", ".jpg"))); !errors.Is(err, ErrJPEGDigestMismatch) {
		t.Errorf("adding another JPEG's digest: err = %v, want ErrJPEGDigestMismatch", err)
	}
	if _, err := AddJPEGDigest(readVector(t, codestreamFile("64x40.jxl")), jpg); !errors.Is(err, ErrNoJPEGReconstruction) {
		t.Errorf("digest of a bare codestream: err = %v, want ErrNoJPEGReconstruction", err)
	}
	// The digest box sits before the codestream, where libjxl reads.
	var box codestream.JXLBox
	boxes, _ := codestream.JXLBoxes(withDigest)
	for _, b := range boxes {
		if isDigestBox(b) {
			box = b
			break
		}
		if b.Type == "jxlc" || b.Type == "jxlp" {
			t.Fatalf("the digest box follows the %s box at %d", b.Type, b.Start)
		}
	}
	if box.Payload == nil {
		t.Fatal("no digest box")
	}
	// After the last box, a malformed one (size 3) and room for a digest:
	// without a digest seen before it, one might be hidden there, so no
	// JPEG; with one, the JPEG it checks. Fewer bytes can't hold a digest
	// (DICOM pads an odd-length frame with one).
	junk := append([]byte{0, 0, 0, 3}, make([]byte, 61)...)
	for name, tc := range map[string]struct {
		src  []byte
		want error
	}{
		"no digest, then a damaged box":  {append(append([]byte(nil), jxl...), junk...), decoder.ErrCorruptInput},
		"a digest, then a damaged box":   {append(append([]byte(nil), withDigest...), junk...), nil},
		"no digest, then 64 bytes":       {append(append([]byte(nil), jxl...), junk[:64]...), nil},
		"no digest, then a padding byte": {append(append([]byte(nil), jxl...), 0), nil},
	} {
		got, err := ReconstructJPEG(tc.src, w, h)
		if !errors.Is(err, tc.want) || (tc.want == nil && !bytes.Equal(got, jpg)) {
			t.Errorf("%s: %d bytes, err = %v; want %v", name, len(got), err, tc.want)
		}
	}
	at := box.Start + 8 + 16 // the version byte
	for name, tc := range map[string]struct {
		edit func([]byte) []byte
		want error
	}{
		"another JPEG":    {func(b []byte) []byte { b[at+20] ^= 1; return b }, ErrJPEGDigestMismatch},
		"another length":  {func(b []byte) []byte { b[at+8] ^= 1; return b }, ErrJPEGDigestMismatch},
		"unknown version": {func(b []byte) []byte { b[at] = 2; return b }, decoder.ErrCorruptInput},
		"two digests": {func(b []byte) []byte {
			d := b[box.Start : box.Start+65]
			return append(append(append([]byte(nil), b[:box.Start]...), d...), b[box.Start:]...)
		}, decoder.ErrCorruptInput},
	} {
		src := tc.edit(append([]byte(nil), withDigest...))
		got, err := ReconstructJPEG(src, w, h)
		if !errors.Is(err, tc.want) || got != nil {
			t.Errorf("%s: %d bytes, err = %v; want none and %v", name, len(got), err, tc.want)
		}
	}
}

// cjxlFiles are the files cjxl 0.13.0 recompressed, with the JPEG each was
// made from: with its defaults, which leave LF smoothing on for a 4:4:4
// JPEG; with smoothing off (--jpeg_reconstruction_lfs=0); and a 4:2:0 JPEG
// with smoothing forced on (=1). libjxl 0.11 and 0.12 rebuilt the first to
// another JPEG with no error and refused the third (#166).
var cjxlFiles = map[string]string{
	"aperio-cjxl013":       "aperio",
	"aperio-cjxl013-lfs0":  "aperio",
	"philips-cjxl013-lfs1": "philips",
}

// TestReconstructJPEGCjxl013: libjxl 0.13 rebuilds each of cjxlFiles
// exactly, with or without a digest of its JPEG.
func TestReconstructJPEGCjxl013(t *testing.T) {
	needReconstruction(t)
	for name, from := range cjxlFiles {
		jxl := readVector(t, jbrdFile(name, ".jxl"))
		jpg := readVector(t, jbrdFile(from, ".jpg"))
		w, h := sizeOf(t, jxl)
		withDigest, err := AddJPEGDigest(jxl, jpg)
		if err != nil {
			t.Fatal(err)
		}
		for what, src := range map[string][]byte{"plain": jxl, "with a digest": withDigest} {
			if got, err := ReconstructJPEG(src, w, h); err != nil || !bytes.Equal(got, jpg) {
				t.Errorf("%s, %s, libjxl %s: %d bytes, %v; want the %d-byte JPEG", name, what, libjxlVersion(), len(got), err, len(jpg))
			}
		}
	}
}

// TestReconstructJPEGOldLibjxl: linked with a libjxl older than 0.13,
// ReconstructJPEG returns no JPEG, with an error wrapping
// ErrCodecUnavailable that names the version (#166), and refuses a
// malformed input as it does on 0.13.
func TestReconstructJPEGOldLibjxl(t *testing.T) {
	files := append([]string(nil), jbrdCases...)
	for name := range cjxlFiles {
		files = append(files, name)
	}
	check := func(t *testing.T, version string) {
		for _, name := range files {
			jxl := readVector(t, jbrdFile(name, ".jxl"))
			w, h := sizeOf(t, jxl)
			got, err := ReconstructJPEG(jxl, w, h)
			if got != nil || !errors.Is(err, decoder.ErrCodecUnavailable) ||
				!strings.Contains(err.Error(), "needs libjxl 0.13") || !strings.Contains(err.Error(), version) {
				t.Errorf("%s: %d bytes, err = %v; want ErrCodecUnavailable naming libjxl %s", name, len(got), err, version)
			}
		}
		aperio := readVector(t, jbrdFile("aperio", ".jxl"))
		w, h := sizeOf(t, aperio)
		pixels := readVector(t, codestreamFile("64x40.jxl"))
		for what, tc := range map[string]struct {
			src  []byte
			w, h int
			want error
		}{
			"no reconstruction data": {pixels, 64, 40, ErrNoJPEGReconstruction},
			"another size":           {aperio, w, h + 1, decoder.ErrDestinationSize},
			"empty":                  {nil, 64, 40, decoder.ErrCorruptInput},
		} {
			if _, err := ReconstructJPEG(tc.src, tc.w, tc.h); !errors.Is(err, tc.want) {
				t.Errorf("%s: err = %v, want %v", what, err, tc.want)
			}
		}
	}
	if linkedVersion() < minReconstructVersion {
		t.Run("linked", func(t *testing.T) { check(t, libjxlVersion()) })
	}
	for _, v := range []uint32{12000, 11002} {
		t.Run(versionString(v), func(t *testing.T) {
			withLinkedVersion(t, v)
			check(t, versionString(v))
		})
	}
	// 0.13.0 itself is new enough.
	if linkedVersion() >= minReconstructVersion {
		withLinkedVersion(t, minReconstructVersion)
		jxl := readVector(t, jbrdFile("aperio", ".jxl"))
		w, h := sizeOf(t, jxl)
		if _, err := ReconstructJPEG(jxl, w, h); err != nil {
			t.Errorf("as libjxl 0.13.0: %v", err)
		}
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
