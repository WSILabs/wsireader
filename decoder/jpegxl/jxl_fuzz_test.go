//go:build cgo && !nocgo && !nojxl

package jpegxl

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// commitUse is what the process committed while a call ran (Windows; see
// measureCommit).
type commitUse struct {
	// rise is the most the process's commit rose above its level when the
	// call began.
	rise uint64
	// exact reports that rise is the process's peak commit
	// (PeakPagefileUsage), which rose during the call, so the call reached
	// it. Otherwise the peak stayed where an earlier call left it, and rise
	// is the most of samples taken every millisecond: a lower bound.
	exact bool
	// goGrowth is how much the Go runtime's own commit (MemStats Sys less
	// HeapReleased) grew over the call: Go's copy of libjxl's output, say,
	// which isn't libjxl's.
	goGrowth uint64
}

// cSide is what rise says the C side committed: rise less the Go
// runtime's growth.
func (u commitUse) cSide() uint64 {
	if u.rise < u.goGrowth {
		return 0
	}
	return u.rise - u.goGrowth
}

// measureCommit runs op once and measures what the process committed
// meanwhile; the error says why it couldn't, as where
// testutil.CommittedMemoryPeak is unsupported (outside Windows). A sound
// bound: rise is at most what the process committed at once while op ran,
// so a rise past a limit means the process did commit that much.
func measureCommit(op func()) (commitUse, error) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	goBefore := ms.Sys - ms.HeapReleased
	start, peakBefore, err := testutil.CommittedMemoryPeak()
	if err != nil {
		op()
		return commitUse{}, err
	}
	var sampled atomic.Uint64
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if now, _, err := testutil.CommittedMemoryPeak(); err == nil && now > sampled.Load() {
					sampled.Store(now)
				}
			}
		}
	}()
	op()
	close(done)
	wg.Wait()
	end, peakAfter, err := testutil.CommittedMemoryPeak()
	if err != nil {
		return commitUse{}, err
	}
	runtime.ReadMemStats(&ms)
	goAfter := ms.Sys - ms.HeapReleased

	var u commitUse
	top := max(sampled.Load(), end)
	if peakAfter > peakBefore {
		top, u.exact = peakAfter, true
	}
	if top > start {
		u.rise = top - start
	}
	if goAfter > goBefore {
		u.goGrowth = goAfter - goBefore
	}
	return u, nil
}

// libjxlRun is one run of libjxl without the walk: a decode to RGB8 pixels
// (decode), or a JPEG reconstruction (reconstruct), under the decode
// budget.
type libjxlRun struct {
	err error
	st  decodeStats
	// out is what the C side allocates for the output outside the
	// budget: the decoded pixels; for a reconstruction, the most the JPEG
	// buffer may take while it grows, 1.5 times maxOut (realloc may hold
	// the old buffer, at most half the new one, while it copies).
	out uint64
	// outLen is the output's length: the pixels' bytes, or the JPEG's.
	outLen uint64
	// use is what the process committed during the run, when measured.
	use      commitUse
	measured bool
	// measureErr is why the run wasn't measured.
	measureErr error
}

// reconstructMaxOut is the most bytes ReconstructJPEG lets a w×h JPEG from
// srcLen bytes take.
func reconstructMaxOut(srcLen, w, h int) uint64 {
	return 16*uint64(w)*uint64(h) + 16*uint64(srcLen) + 1<<20
}

// runLibjxl decodes src with libjxl alone (decode), or rebuilds its JPEG
// (reconstruct), for an image whose header declares w×h, measuring what
// the process commits when measure is set.
func runLibjxl(src []byte, w, h int, jpeg, measure bool) libjxlRun {
	var r libjxlRun
	op := func() {
		if jpeg {
			var out []byte
			out, r.st, r.err = reconstruct(src, w, h, 0, reconstructMaxOut(len(src), w, h), 0)
			r.outLen = uint64(len(out))
		} else {
			var img *decoder.Image
			img, r.st, r.err = decode(src, decoder.RGB8, nil, w, h, 0)
			if img != nil {
				r.outLen = uint64(len(img.Pix))
			}
		}
	}
	if jpeg {
		r.out = reconstructMaxOut(len(src), w, h) * 3 / 2
	} else {
		r.out = 3 * uint64(w) * uint64(h)
	}
	if !measure {
		op()
		return r
	}
	r.use, r.measureErr = measureCommit(op)
	r.measured = r.measureErr == nil
	return r
}

// sizeOrZero is src's declared image size, or 0×0 when the SizeHeader
// can't be read.
func sizeOrZero(src []byte) (int, int) {
	w, h, _, err := codestream.Size(codestream.JXL, src)
	if err != nil {
		return 0, 0
	}
	return w, h
}

// The differential fuzz target (#161): the walk that Decode and
// ReconstructJPEG run first (checkHeaders), against libjxl alone.
const (
	// fuzzMaxInput is the largest input FuzzJXLWalk reads, which keeps an
	// embedded ICC profile's stream short: the walk takes at most 256
	// symbols a byte, so 32 KiB holds at most 8.4 M symbols, about 0.2 s
	// at the ~26 ns a symbol measured for #161. The largest committed
	// JPEG XL file is 18,686 bytes (testdata/jbrd/aperio.jxl).
	fuzzMaxInput = 32 << 10
	// fuzzMaxPixels is the largest image FuzzJXLWalk has libjxl decode,
	// 2^21 pixels, which takes in the 1920×1080 test files: a budget of at
	// most 32 MiB + 16 B × 2^21 × 7 samples + 16 B × 32 KiB = 257 MiB,
	// and with the output buffer and the margin below, less than 1 GiB
	// allowed, under a worker's 2 GiB. A larger image is walked only.
	fuzzMaxPixels = 1 << 21
	// fuzzMaxFramePixels caps the frames times the largest frame's area,
	// in image pixels, of an input libjxl decodes, so that many large
	// frames don't take seconds: libjxl decodes and blends every frame up
	// to the first it shows.
	fuzzMaxFramePixels = 1 << 24

	// The memory property's margin, beyond the budget and the output
	// buffer. TestJXLCommitOutsideBudget measured what the C side commits
	// beyond what libjxl's memory manager holds and the output buffer
	// (Windows, libjxl 0.13.0), decoding and, with reconstruction data,
	// rebuilding every committed JPEG XL file and DICOM frame, crafted ones
	// aside, and local tiles (WSIREADER_JXL_LOCAL_MAX=8): 401 runs.
	//
	// commitBase: at most 0.86 to 0.90 MiB from run to run, rebuilding
	// testdata/jbrd/philips.jxl (512×512); a decode, at most 0.58 MiB.
	// 16 MiB is about 18 times that.
	commitBase = 16 << 20
	// commitPerSample, bytes per pixel and channel (3 color channels and
	// the extra ones): an MA tree at libjxl's limit on a frame of 4 times
	// the image's area, which the walk accepts (decision 2), took 21.1 to
	// 22.8 B outside the budget: libjxl's 40-byte nodes in a std::vector
	// that may have doubled (crafted 512×512, 1024×512 and 1024×1024
	// images, measured with mkcrafted.go's tree section). 48 leaves room
	// for the flat copy of the tree libjxl filters for each channel it
	// decodes (FilterTree), which those files, failing after the tree,
	// never reached.
	commitPerSample = 48
)

// FuzzJXLWalk runs the walk (checkHeaders) and libjxl without the walk
// (decode, and reconstruct for a container with reconstruction data) on
// any bytes, under the decode budget. The properties:
//
//   - When Decode would refuse an input as corrupt (codestream.Size or
//     the walk fails) and libjxl reads every header and table of contents
//     (libjxlFrames reaches the end) and decodes the image, or rebuilds its
//     JPEG, that is a false positive. Where libjxl can't read the headers
//     either, libjxl isn't run: its decode stops at the first image it
//     shows, so later frames that libjxl too refuses don't count. One case
//     is noted, not failed: an animation whose later frames are cut short,
//     which libjxl lists and decodes (see checkRefused). The walk may
//     refuse a file libjxl reads for splines, a frame's area, an ICC
//     profile's size or extra channels (ErrMemoryLimit,
//     ErrUnsupportedPixelFormat); libjxl isn't run on those.
//   - When the walk accepts an input, codestream.Size reads the same
//     size, and libjxl reads the same size and at most 4 extra channels.
//   - When the walk accepts an input, what the C side commits while
//     libjxl runs stays within the budget, plus the output buffer, plus
//     commitBase and commitPerSample bytes per pixel and channel
//     (Windows; see measureCommit).
//
// An input longer than fuzzMaxInput is skipped, and libjxl decodes no
// image larger than fuzzMaxPixels, or with more than fuzzMaxFramePixels of
// frames. With WSIREADER_JXL_FUZZ_LOG naming a folder, the inputs noted
// are saved there (noteDisagreement): the cut animations, and walk errors
// other than a cut where libjxl lists the frames but fails the decode.
//
// Seeds: every committed JPEG XL file, the crafted ones included
// (testdata/oom), which the walk must refuse before libjxl runs, and a
// cut animation. Run it
// with two workers; each is capped at 2 GiB (WSIREADER_FUZZ_MEMLIMIT_MB),
// under which libjxl's std::bad_alloc is ErrMemoryLimit:
//
//	go test ./decoder/jpegxl -run '^$' -fuzz '^FuzzJXLWalk$' -fuzztime 10m -parallel 2
func FuzzJXLWalk(f *testing.F) {
	n := 0
	for _, pattern := range []string{
		filepath.Join("testdata", "*.jxl"),
		filepath.Join("testdata", "*", "*.jxl"),
		filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl", "*.jxl"),
	} {
		paths, err := filepath.Glob(pattern)
		if err != nil {
			f.Fatal(err)
		}
		for _, p := range paths {
			f.Add(readVector(f, p))
			n++
		}
	}
	if n < 100 {
		f.Fatalf("found %d JPEG XL seeds", n)
	}
	f.Add(jbrdAppMarkers(f, 8000))
	// An animation cut 1 byte short: libjxl decodes its first frame, which
	// Decode refuses (see checkRefused).
	anim := readVector(f, filepath.Join("testdata", "color", "animation.jxl"))
	f.Add(anim[:len(anim)-1])
	capFuzzWorker(f)
	_, _, err := testutil.CommittedMemoryPeak()
	measure := err == nil && !testutil.Sanitized
	if !measure {
		f.Logf("the memory property isn't checked here (%v, sanitized %v)", err, testutil.Sanitized)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		checkWalk(t, data, measure)
	})
}

// checkWalk checks FuzzJXLWalk's properties on one input.
func checkWalk(t *testing.T, data []byte, measure bool) {
	if len(data) == 0 || len(data) > fuzzMaxInput {
		return
	}
	walkErr := checkHeaders(data)
	w, h, _, sizeErr := codestream.Size(codestream.JXL, data)
	switch {
	case walkErr == nil && sizeErr != nil:
		t.Fatalf("the walk reads the headers, codestream.Size doesn't: %v", sizeErr)
	case walkErr == nil:
		checkAccepted(t, data, w, h, measure)
	case sizeErr != nil || errors.Is(walkErr, decoder.ErrCorruptInput):
		checkRefused(t, data, w, h, sizeErr, walkErr)
	case errors.Is(walkErr, decoder.ErrMemoryLimit), errors.Is(walkErr, decoder.ErrUnsupportedPixelFormat):
		// Refused for what libjxl would allocate, or for extra channels:
		// libjxl may decode it.
		if fuzzTrace {
			t.Logf("refused before libjxl: %v", walkErr)
		}
	case errors.Is(walkErr, decoder.ErrCodecUnavailable):
		// jxlp boxes out of file order, which a libjxl older than 0.12
		// reads in file order.
		if linkedVersion() >= minReorderVersion || !codestream.JXLOutOfOrder(data) {
			t.Fatalf("refused as beyond libjxl %s, boxes out of order %v: %v", libjxlVersion(), codestream.JXLOutOfOrder(data), walkErr)
		}
	default:
		t.Fatalf("the walk fails with an error of no known kind: %v", walkErr)
	}
}

// checkAccepted runs libjxl on an input the walk accepts, declaring a w×h
// image.
func checkAccepted(t *testing.T, data []byte, w, h int, measure bool) {
	hdr, err := codestream.ReadJXLHeader(data)
	if err != nil {
		t.Fatalf("checkHeaders accepts it, ReadJXLHeader fails: %v", err)
	}
	if uint64(w) != hdr.XSize || uint64(h) != hdr.YSize {
		t.Fatalf("codestream.Size reads %d×%d, the walk %d×%d", w, h, hdr.XSize, hdr.YSize)
	}
	px := uint64(w) * uint64(h)
	if px > fuzzMaxPixels || uint64(hdr.Frames)*hdr.LargestFrameArea > fuzzMaxFramePixels {
		return
	}
	samples := px * uint64(3+hdr.ExtraChannels)
	r := runLibjxl(data, w, h, false, measure)
	checkRun(t, "decode", r, samples)
	if w > maxJPEGSide || h > maxJPEGSide {
		return
	}
	jbrd, err := codestream.JXLReconstructionData(data)
	if err != nil {
		return
	}
	// ReconstructJPEG refuses markers past its output's limit before
	// libjxl, which allocates them outside its budget.
	if m, err := codestream.JBRDMarkerBytes(jbrd); err != nil || m > reconstructMaxOut(len(data), w, h) {
		return
	}
	r = runLibjxl(data, w, h, true, measure)
	checkRun(t, "JPEG reconstruction", r, samples)
}

// checkRun checks one libjxl run on an input the walk accepts, of samples
// pixels times channels.
func checkRun(t *testing.T, what string, r libjxlRun, samples uint64) {
	if r.err != nil {
		msg := r.err.Error()
		if strings.Contains(msg, "libjxl reads a ") {
			t.Fatalf("%s: the walk and libjxl read different image sizes: %v", what, r.err)
		}
		if strings.Contains(msg, "extra channels, more than") {
			t.Fatalf("%s: the walk reads at most %d extra channels, libjxl more: %v", what, maxExtraChannels, r.err)
		}
	}
	if r.st.left != 0 && !r.st.nomem && r.st.threw == 0 {
		t.Fatalf("%s: libjxl left %d bytes of its memory manager's allocated", what, r.st.left)
	}
	allowed := r.st.limit + r.out + commitBase + commitPerSample*samples
	if fuzzTrace {
		t.Logf("%s: C side %.2f MiB (exact %v, measured %v), manager %.2f of %.2f MiB, allowed %.2f MiB: %v",
			what, mib(r.use.cSide()), r.use.exact, r.measured, mib(r.st.peak), mib(r.st.limit), mib(allowed), r.err)
	}
	if !r.measured {
		return
	}
	if c := r.use.cSide(); c > allowed {
		t.Fatalf("%s: the C side committed %.1f MiB (exact %v), more than the %.1f MiB allowed: budget %.1f MiB (its manager held at most %.1f), output %.1f MiB, margin %.1f MiB; libjxl: %v",
			what, mib(c), r.use.exact, mib(allowed), mib(r.st.limit), mib(r.st.peak), mib(r.out),
			mib(commitBase+commitPerSample*samples), r.err)
	}
}

func mib(n uint64) float64 { return float64(n) / (1 << 20) }

// checkRefused runs libjxl on an input Decode refuses as corrupt: the walk
// failed (walkErr), or codestream.Size did (sizeErr).
func checkRefused(t *testing.T, data []byte, w, h int, sizeErr, walkErr error) {
	why := walkErr
	if sizeErr != nil {
		why = fmt.Errorf("codestream.Size: %v", sizeErr)
	}
	lib, err := libjxlFrames(data)
	if fuzzTrace {
		t.Logf("Decode refuses it (%v); libjxl lists it: %v", why, err)
	}
	if err != nil {
		return // libjxl can't read the headers either
	}
	if sizeErr != nil {
		w, h = int(lib.XSize), int(lib.YSize)
	}
	if uint64(w)*uint64(h) > fuzzMaxPixels {
		return
	}
	r := runLibjxl(data, w, h, false, false)
	// The walk reads every frame; libjxl's decode stops at the first image
	// it shows, and its listing doesn't read the last frame's sections. So
	// an animation whose later frames are cut short decodes without the
	// walk, and lists, which a cut in any frame libjxl decodes doesn't
	// (it fails the decode). Measured on the committed animations and
	// single images cut by 1 to 100 bytes. Reported (#161 T9), and noted
	// here rather than failed so that a campaign goes on past it.
	truncated := sizeErr == nil && strings.Contains(walkErr.Error(), "truncated")
	switch {
	case r.err == nil && truncated && lib.Events > 1:
		noteDisagreement("later-frame-cut", data, fmt.Sprintf("%v; libjxl decodes the first of %d frames", why, lib.Events))
		return
	case r.err == nil:
		t.Fatalf("FALSE POSITIVE: Decode refuses it (%v); libjxl reads every header and decodes the %d×%d image", why, w, h)
	case !truncated:
		// libjxl's listing reads what the walk refuses; its decode fails.
		noteDisagreement("walk-refuses-libjxl-lists", data, fmt.Sprintf("%v; libjxl decode: %v", why, r.err))
	}
	if w > maxJPEGSide || h > maxJPEGSide || !HasJPEGReconstruction(data) {
		return
	}
	jbrd, _ := codestream.JXLReconstructionData(data)
	if m, err := codestream.JBRDMarkerBytes(jbrd); err != nil || m > reconstructMaxOut(len(data), w, h) {
		return
	}
	if r := runLibjxl(data, w, h, true, false); r.err == nil {
		t.Fatalf("FALSE POSITIVE: ReconstructJPEG refuses it (%v); libjxl reads every header and rebuilds the %d×%d JPEG", why, w, h)
	}
}

// noteDisagreement records an input where the walk and libjxl disagree
// without a property failing, when WSIREADER_JXL_FUZZ_LOG names a folder.
// Inputs are grouped by kind: the category and the detail with its numbers
// left out. The first 8 of each kind are saved as
// <category>-<kind hash>-<SHA-256 prefix>.jxl, each with a line in log.txt
// (the kind, the input's length and SHA-256, the detail); fuzz workers are
// restarted, so the count is of the files there. The inputs are what the
// fuzzer made, not local files.
func noteDisagreement(category string, data []byte, detail string) {
	dir := os.Getenv("WSIREADER_JXL_FUZZ_LOG")
	if dir == "" {
		return
	}
	kindSum := sha256.Sum256([]byte(category + "\x00" + digits.ReplaceAllString(detail, "N")))
	kind := category + "-" + hex.EncodeToString(kindSum[:4])
	disagreements.Lock()
	defer disagreements.Unlock()
	if have, _ := filepath.Glob(filepath.Join(dir, kind+"-*.jxl")); len(have) >= 8 {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	sum := sha256.Sum256(data)
	id := hex.EncodeToString(sum[:])
	name := filepath.Join(dir, kind+"-"+id[:12]+".jxl")
	if _, err := os.Stat(name); err == nil {
		return
	}
	if err := os.WriteFile(name, data, 0o644); err != nil {
		return
	}
	if f, err := os.OpenFile(filepath.Join(dir, "log.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintf(f, "%s\t%d\t%s\t%s\n", kind, len(data), id, detail)
		f.Close()
	}
}

// fuzzTrace logs each input's outcome (WSIREADER_FUZZ_TRACE=1 go test -v),
// as tests/fuzz does.
var fuzzTrace = os.Getenv("WSIREADER_FUZZ_TRACE") != ""

// disagreements serializes noteDisagreement; digits are what a kind leaves
// out of a detail.
var (
	disagreements sync.Mutex
	digits        = regexp.MustCompile(`[0-9]+`)
)

// capFuzzWorker caps a fuzz worker's memory at 2 GiB, or
// WSIREADER_FUZZ_MEMLIMIT_MB, as tests/fuzz does (Windows and Linux).
func capFuzzWorker(f *testing.F) {
	if fl := flag.Lookup("test.fuzzworker"); fl == nil || fl.Value.String() != "true" {
		return
	}
	mb := uint64(2048)
	if s := os.Getenv("WSIREADER_FUZZ_MEMLIMIT_MB"); s != "" {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			f.Fatalf("WSIREADER_FUZZ_MEMLIMIT_MB: %v", err)
		}
		mb = v
	}
	if err := testutil.LimitMemory(mb << 20); err != nil {
		f.Logf("memory not capped: %v", err)
	}
}
