package fuzz

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/decoder/jpegxl"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// jxlTestdata holds the JPEG XL test files the archive targets start from.
const jxlTestdata = "../../decoder/jpegxl/testdata"

// FuzzJPEGXLArchive fuzzes the calls that get a JPEG back from JPEG XL
// (#156): HasJPEGReconstruction, AddJPEGDigest and ReconstructJPEG, on a
// fuzzed container, a fuzzed JPEG for the digest and a fuzzed expected
// size. An input fails on a panic, on allocating more than run.do allows,
// on an error none of the calls documents, or when the calls disagree:
//
//   - AddJPEGDigest and ReconstructJPEG succeed only where
//     HasJPEGReconstruction is true;
//   - AddJPEGDigest adds one 65-byte box or none, and adding the same
//     digest again changes nothing, while a digest of another JPEG is
//     refused;
//   - a reconstructed JPEG starts with SOI, a container given a digest of
//     it reconstructs it again, and one given a digest of another JPEG is
//     refused.
//
// Seeds: every .jxl file under decoder/jpegxl/testdata, at the size its
// header declares, with the JPEG it was made from where there is one.
// libjxl runs in the worker: its own crashes end the worker (see
// saveCrashes), and what it allocates outside its memory manager (#161)
// isn't counted here.
//
//	go test ./tests/fuzz -run '^$' -fuzz '^FuzzJPEGXLArchive$' -fuzztime 10m -fuzzminimizetime 5s -parallel 2
func FuzzJPEGXLArchive(f *testing.F) {
	paths, err := filepath.Glob(filepath.Join(jxlTestdata, "*", "*.jxl"))
	if err != nil {
		f.Fatal(err)
	}
	top, _ := filepath.Glob(filepath.Join(jxlTestdata, "*.jxl"))
	paths = append(paths, top...)
	for _, p := range paths {
		src := readFile(f, p)
		w, h, _, err := codestream.Size(codestream.JXL, src)
		if err != nil {
			f.Fatalf("%s: %v", p, err)
		}
		// aperio-cjxl013.jxl was made from aperio.jpg.
		name := strings.TrimSuffix(filepath.Base(p), ".jxl")
		name, _, _ = strings.Cut(name, "-cjxl")
		var jpg []byte
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(p), name+".jpg")); err == nil {
			jpg = b
		}
		f.Add(src, jpg, uint16(w), uint16(h))
	}
	capWorker(f)
	saveCrashes(f)
	f.Fuzz(func(t *testing.T, src, jpg []byte, w, h uint16) {
		r := &run{t: t, size: len(src) + len(jpg)}
		var has bool
		r.do("HasJPEGReconstruction", 0, func() { has = jpegxl.HasJPEGReconstruction(src) })

		var withDigest []byte
		var err error
		r.do("AddJPEGDigest", 0, func() { withDigest, err = jpegxl.AddJPEGDigest(src, jpg) })
		switch {
		case err == nil:
			r.checkDigest(src, jpg, withDigest, has)
		case !isAny(err, jpegxl.ErrNoJPEGReconstruction, decoder.ErrCorruptInput, jpegxl.ErrJPEGDigestMismatch):
			t.Fatalf("AddJPEGDigest: an undocumented error: %v", err)
		case has && errors.Is(err, jpegxl.ErrNoJPEGReconstruction):
			t.Fatalf("AddJPEGDigest finds no reconstruction data where HasJPEGReconstruction does: %v", err)
		}

		pixels := mul(int(w), int(h))
		if !decodable(pixels) {
			return
		}
		var out []byte
		r.do("ReconstructJPEG", pixels, func() { out, err = jpegxl.ReconstructJPEG(src, int(w), int(h)) })
		if errors.Is(err, decoder.ErrCodecUnavailable) {
			t.Skip("no JPEG XL codec in this build")
		}
		if err != nil {
			if !isAny(err, jpegxl.ErrNoJPEGReconstruction, decoder.ErrCorruptInput, decoder.ErrDestinationSize,
				decoder.ErrMemoryLimit, decoder.ErrUnsupportedPixelFormat, jpegxl.ErrJPEGDigestMismatch) {
				t.Fatalf("ReconstructJPEG: an undocumented error: %v", err)
			}
			return
		}
		if !has {
			t.Fatal("ReconstructJPEG rebuilt a JPEG where HasJPEGReconstruction finds no reconstruction data")
		}
		if len(out) < 2 || out[0] != 0xFF || out[1] != 0xD8 {
			t.Fatalf("ReconstructJPEG returned %d bytes without SOI", len(out))
		}
		r.checkReconstructedDigest(src, out, int(w), int(h), pixels)
	})
}

// checkDigest checks what AddJPEGDigest(src, jpg) returned.
func (r *run) checkDigest(src, jpg, withDigest []byte, has bool) {
	t := r.t
	if !has {
		t.Fatal("AddJPEGDigest accepted a container HasJPEGReconstruction rejects")
	}
	if n := len(withDigest) - len(src); n != 0 && n != 65 {
		t.Fatalf("AddJPEGDigest added %d bytes, not a 65-byte box or none", n)
	}
	if !jpegxl.HasJPEGReconstruction(withDigest) {
		t.Fatal("HasJPEGReconstruction rejects the container AddJPEGDigest returned")
	}
	var again []byte
	var err error
	r.do("AddJPEGDigest again", 0, func() { again, err = jpegxl.AddJPEGDigest(withDigest, jpg) })
	if err != nil || !bytes.Equal(again, withDigest) {
		t.Fatalf("adding the same digest again: err %v, %d bytes for %d", err, len(again), len(withDigest))
	}
	other := append(bytes.Clone(jpg), 0)
	r.do("AddJPEGDigest other", 0, func() { _, err = jpegxl.AddJPEGDigest(withDigest, other) })
	if !errors.Is(err, jpegxl.ErrJPEGDigestMismatch) {
		t.Fatalf("a digest of another JPEG: err %v, want ErrJPEGDigestMismatch", err)
	}
}

// checkReconstructedDigest checks that a digest of out, the JPEG src
// reconstructs to, leaves the reconstruction unchanged, and that a digest
// of another JPEG refuses it.
func (r *run) checkReconstructedDigest(src, out []byte, w, h, pixels int) {
	t := r.t
	withDigest, err := jpegxl.AddJPEGDigest(src, out)
	if err != nil {
		t.Fatalf("AddJPEGDigest of the reconstructed JPEG: %v", err)
	}
	var again []byte
	r.do("ReconstructJPEG digest", pixels, func() { again, err = jpegxl.ReconstructJPEG(withDigest, w, h) })
	if err != nil || !bytes.Equal(again, out) {
		t.Fatalf("with a digest of its JPEG: err %v, %d bytes for %d", err, len(again), len(out))
	}
	other, err := jpegxl.AddJPEGDigest(src, append(bytes.Clone(out), 0))
	if err != nil {
		return // src records a digest of out already
	}
	r.do("ReconstructJPEG other digest", pixels, func() { _, err = jpegxl.ReconstructJPEG(other, w, h) })
	if !errors.Is(err, jpegxl.ErrJPEGDigestMismatch) {
		t.Fatalf("with a digest of another JPEG: err %v, want ErrJPEGDigestMismatch", err)
	}
}

// FuzzJPEGSplice fuzzes the JPEG calls of the same archive path (#156),
// on a fuzzed prefix and tile body: SpliceJPEGTile, UnspliceJPEGTile and
// ReferencedJPEGTables. An input fails on a panic, on allocating more than
// run.do allows, on an error other than ErrBadJPEGSplice, or when a round
// trip doesn't give its input back:
//
//   - UnspliceJPEGTile(prefix, SpliceJPEGTile(prefix, body)) is body; it
//     may refuse only where its documentation says (see ambiguousSplice);
//   - the archive round trip ReferencedJPEGTables(prefix, body) = ref,
//     splice ref in, ReferencedJPEGTables(prefix, spliced) = ref again,
//     UnspliceJPEGTile(ref, spliced) = body, wherever body's first FF DA
//     bytes are its first scan's SOS marker, after its frame header, and
//     ref holds only table, APPn and COM segments (see archivable).
//
// Seeds: the prefix and body of each JPEG under decoder/jpegxl/testdata/jbrd.
//
//	go test ./tests/fuzz -run '^$' -fuzz '^FuzzJPEGSplice$' -fuzztime 10m -fuzzminimizetime 5s -parallel 2
func FuzzJPEGSplice(f *testing.F) {
	bodies, err := filepath.Glob(filepath.Join(jxlTestdata, "jbrd", "*.body"))
	if err != nil {
		f.Fatal(err)
	}
	for _, p := range bodies {
		f.Add(readFile(f, strings.TrimSuffix(p, ".body")+".prefix"), readFile(f, p))
	}
	capWorker(f)
	saveCrashes(f)
	f.Fuzz(func(t *testing.T, prefix, body []byte) {
		r := &run{t: t, size: len(prefix) + len(body)}
		var jpg, back []byte
		var err error
		r.do("SpliceJPEGTile", 0, func() { jpg, err = wsireader.SpliceJPEGTile(prefix, body) })
		if err != nil && !errors.Is(err, wsireader.ErrBadJPEGSplice) {
			t.Fatalf("SpliceJPEGTile: an undocumented error: %v", err)
		}
		if err == nil {
			r.do("UnspliceJPEGTile", 0, func() { back, err = wsireader.UnspliceJPEGTile(prefix, jpg) })
			switch {
			case err == nil && !bytes.Equal(back, body):
				t.Fatalf("UnspliceJPEGTile gave %d bytes, not the %d-byte body spliced", len(back), len(body))
			case err != nil && !errors.Is(err, wsireader.ErrBadJPEGSplice):
				t.Fatalf("UnspliceJPEGTile: an undocumented error: %v", err)
			case err != nil && !ambiguousSplice(prefix, body, jpg):
				t.Fatalf("UnspliceJPEGTile refused an unambiguous splice: %v", err)
			}
		}

		var ref []byte
		r.do("ReferencedJPEGTables", 0, func() { ref, err = wsireader.ReferencedJPEGTables(prefix, body) })
		if err != nil {
			if !errors.Is(err, wsireader.ErrBadJPEGSplice) {
				t.Fatalf("ReferencedJPEGTables: an undocumented error: %v", err)
			}
			return
		}
		if len(ref) > len(prefix) {
			t.Fatalf("ReferencedJPEGTables made %d bytes of a %d-byte prefix", len(ref), len(prefix))
		}
		if !archivable(ref, body) {
			return
		}
		r.do("SpliceJPEGTile ref", 0, func() { jpg, err = wsireader.SpliceJPEGTile(ref, body) })
		if err != nil {
			t.Fatalf("splicing the referenced tables: %v", err)
		}
		var ref2 []byte
		r.do("ReferencedJPEGTables spliced", 0, func() { ref2, err = wsireader.ReferencedJPEGTables(prefix, jpg) })
		if err != nil || !bytes.Equal(ref2, ref) {
			t.Fatalf("ReferencedJPEGTables of the spliced JPEG: err %v, %d bytes for %d", err, len(ref2), len(ref))
		}
		r.do("UnspliceJPEGTile ref", 0, func() { back, err = wsireader.UnspliceJPEGTile(ref2, jpg) })
		if err != nil || !bytes.Equal(back, body) {
			t.Fatalf("taking the referenced tables out: err %v, %d bytes for %d", err, len(back), len(body))
		}
	})
}

var sos = []byte{0xFF, 0xDA}

// ambiguousSplice reports whether UnspliceJPEGTile documents a refusal of
// jpg, which SpliceJPEGTile(prefix, body) made: FF DA bytes come before
// the body's first, inside prefix or across the bytes where it was
// spliced in, or another body splices to jpg too. The other body is the
// one with prefix spliced in right after the FF of jpg's first FF DA,
// checked by splicing it.
func ambiguousSplice(prefix, body, jpg []byte) bool {
	s := bytes.Index(body, sos)
	if bytes.Contains(prefix, sos) || (len(prefix) > 0 && s > 0 && body[s-1] == 0xFF && prefix[0] == 0xDA) {
		return true
	}
	at := bytes.Index(jpg, sos) + 1
	if at <= 0 || at+len(prefix) > len(jpg) {
		return false
	}
	other := append(bytes.Clone(jpg[:at]), jpg[at+len(prefix):]...)
	again, err := wsireader.SpliceJPEGTile(prefix, other)
	return err == nil && bytes.Equal(again, jpg) && !bytes.Equal(other, body)
}

// archivable reports whether the archive round trip is documented to hold
// for ref spliced into body: body's first FF DA bytes start its first SOS
// segment, a frame header comes before it, and ref holds only DQT, DHT,
// APPn and COM segments, none of them with FF DA bytes.
func archivable(ref, body []byte) bool {
	if bytes.Contains(ref, sos) {
		return false
	}
	for i := 0; i < len(ref); {
		if len(ref)-i < 4 || ref[i] != 0xFF {
			return false
		}
		m := ref[i+1]
		if m != 0xDB && m != 0xC4 && m != 0xFE && (m < 0xE0 || m > 0xEF) {
			return false
		}
		i += 2 + (int(ref[i+2])<<8 | int(ref[i+3]))
	}
	at, ok := firstSOS(body)
	return ok && at == bytes.Index(body, sos)
}

// firstSOS walks body's marker segments from SOI to its first SOS and
// returns the offset of the SOS marker's FF; false if body doesn't reach
// one by a plain walk, or reaches it without a frame header first.
func firstSOS(body []byte) (int, bool) {
	if len(body) < 2 || body[0] != 0xFF || body[1] != 0xD8 {
		return 0, false
	}
	sawSOF := false
	for i := 2; i+1 < len(body); {
		if body[i] != 0xFF {
			return 0, false
		}
		if body[i+1] == 0xFF { // fill byte
			i++
			continue
		}
		m := body[i+1]
		switch {
		case m == 0xDA:
			return i, sawSOF
		case m == 0x00 || m == 0xD8 || m == 0xD9:
			return 0, false
		case m == 0x01 || (m >= 0xD0 && m <= 0xD7):
			i += 2
			continue
		}
		if len(body)-i < 4 {
			return 0, false
		}
		n := int(body[i+2])<<8 | int(body[i+3])
		if n < 2 || n > len(body)-i-2 {
			return 0, false
		}
		if m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC {
			sawSOF = true
		}
		i += 2 + n
	}
	return 0, false
}

// isAny reports whether err matches one of targets.
func isAny(err error, targets ...error) bool {
	for _, target := range targets {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

func readFile(tb testing.TB, path string) []byte {
	tb.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		tb.Fatal(err)
	}
	return b
}
