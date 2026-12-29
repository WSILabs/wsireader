//go:build cgo && !nocgo && !nojxl

package jpegxl

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// The refusals before libjxl runs (#161), walk.go.

// TestCheckHeadersCrafted: each crafted file of testdata/oom and
// testdata/budget is refused before libjxl, for its reason, or let through
// when what libjxl allocates for it follows the image size.
func TestCheckHeadersCrafted(t *testing.T) {
	for _, tc := range []struct {
		path string
		want error
		// a part of the error; "" with want nil
		reason string
	}{
		{oomFile("splines-1024.jxl"), decoder.ErrMemoryLimit, "frame 0, a regular frame, draws splines"},
		// Its frame is also 2048×1024 on an 8×8 image: splines come first.
		{oomFile("splines-8x8-f2048x1024.jxl"), decoder.ErrMemoryLimit, "frame 0, a regular frame, draws splines"},
		{oomFile("longspline-8x8.jxl"), decoder.ErrMemoryLimit, "frame 0, a regular frame, draws splines"},
		{oomFile("tree-8x8-f8192x4096.jxl"), decoder.ErrMemoryLimit, "frame 0, a regular frame, is 8192×4096, more than 4 times the area of the 8×8 image"},
		// A real 8192×8192 JPEG: one frame, the image's size. Its DCT
		// coefficients, outside the budget, follow the image size the
		// caller accepts (ReconstructJPEG's doc).
		{oomFile("jpeg8192.jxl"), nil, ""},
		{budgetFile("layer4096.jxl"), decoder.ErrMemoryLimit, "frame 0, a regular frame, is 4096×4096, more than 4 times the area of the 8×8 image"},
		{budgetFile("layer2048-ec4.jxl"), decoder.ErrMemoryLimit, "frame 0, a regular frame, is 2048×2048"},
		{budgetFile("ec5.jxl"), decoder.ErrUnsupportedPixelFormat, "declares 5 extra channels"},
		{budgetFile("ec4.jxl"), nil, ""},
	} {
		err := checkHeaders(readVector(t, tc.path))
		if !errors.Is(err, tc.want) || (tc.want == nil) != (err == nil) || (tc.reason != "" && !strings.Contains(err.Error(), tc.reason)) {
			t.Errorf("%s: %v; want %v with %q", filepath.Base(tc.path), err, tc.want, tc.reason)
		}
	}
	// The jbrd box declaring 8,000 APP markers is ReconstructJPEG's to
	// refuse: its codestream is a plain 64×40 image.
	if err := checkHeaders(jbrdAppMarkers(t, 8000)); err != nil {
		t.Errorf("jbrd-app-markers: %v", err)
	}
}

// TestCheckHeadersFrames: the frame rules apply to every frame type, at 4
// times the image's area, past the frames JXLHeader.FrameInfo lists.
func TestCheckHeadersFrames(t *testing.T) {
	past := make([]walkFrame, codestream.MaxJXLFrameInfo+50)
	past[codestream.MaxJXLFrameInfo+20].flags = codestream.JXLFlagSplines
	pastLarge := make([]walkFrame, codestream.MaxJXLFrameInfo+50)
	pastLarge[codestream.MaxJXLFrameInfo+30] = walkFrame{x: 16, y: 17}
	for _, tc := range []struct {
		name   string
		frames []walkFrame
		reason string // a part of the ErrMemoryLimit error, or "" to accept
	}{
		{"one frame", []walkFrame{{}}, ""},
		{"4 times the image", []walkFrame{{x: 16, y: 16}}, ""},
		{"wider, not larger", []walkFrame{{x: 32, y: 8}}, ""},
		{"past 4 times", []walkFrame{{x: 16, y: 17}}, "frame 0, a regular frame, is 16×17, more than 4 times the area of the 8×8 image"},
		{"a reference-only frame", []walkFrame{{refOnly: true, x: 17, y: 16}, {}}, "frame 0, a reference-only frame, is 17×16"},
		{"the largest frame named", []walkFrame{{x: 16, y: 17}, {x: 32, y: 32}, {x: 32, y: 32}}, "frame 1, a regular frame, is 32×32"},
		{"splines", []walkFrame{{}, {flags: codestream.JXLFlagSplines}}, "frame 1, a regular frame, draws splines"},
		{"splines past FrameInfo", past, "frame 276, a regular frame, draws splines"},
		{"a large frame past FrameInfo", pastLarge, "frame 286, a regular frame, is 16×17"},
	} {
		err := checkHeaders(walkFrames(tc.frames))
		if tc.reason == "" {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if !errors.Is(err, decoder.ErrMemoryLimit) || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s: %v; want ErrMemoryLimit with %q", tc.name, err, tc.reason)
		}
	}
	// Headers the walk can't read: libjxl would refuse them too.
	data := walkFrames([]walkFrame{{}})
	if err := checkHeaders(data[:len(data)-1]); !errors.Is(err, decoder.ErrCorruptInput) || !strings.Contains(err.Error(), "headers:") {
		t.Errorf("truncated: %v, want ErrCorruptInput", err)
	}
}

// TestFrameName: each kind of frame is named in the refusals.
func TestFrameName(t *testing.T) {
	for _, tc := range []struct {
		f    codestream.JXLFrame
		want string
	}{
		{codestream.JXLFrame{}, "a regular frame"},
		{codestream.JXLFrame{Preview: true}, "the preview"},
		{codestream.JXLFrame{Type: codestream.JXLFrameLF, LFLevel: 2}, "an LF frame of level 2"},
		{codestream.JXLFrame{Type: codestream.JXLFrameReferenceOnly}, "a reference-only frame"},
		{codestream.JXLFrame{Type: codestream.JXLFrameSkipProgressive}, "a skip-progressive frame"},
	} {
		if got := frameName(tc.f); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.f, got, tc.want)
		}
	}
}

// TestCheckHeadersICC: an embedded ICC profile whose encoded size is more
// than the decode budget is refused before the walk reads its stream. The
// stream here declares 2^28 bytes, libjxl's limit, coded as LZ77 copies of
// 16 zeros at 1 bit each: 2 MiB, half the fewest bits libjxl's limit of 256
// symbols a byte allows. On an 8×8 image the budget is 64 MiB, so it is
// refused; libjxl alone stops at the budget. On a 4096×4096 image the
// budget is 832 MiB, and the walk reads the stream: cut short here, so it
// fails at once. BenchmarkCheckHeadersICC reads all of it.
func TestCheckHeadersICC(t *testing.T) {
	small := iccZeroCopies(8, 1<<28)
	err := checkHeaders(small)
	if !errors.Is(err, decoder.ErrMemoryLimit) || !strings.Contains(err.Error(), "the embedded ICC profile is 268435456 bytes encoded, more than the 64 MiB libjxl may use for this 8×8 image") {
		t.Fatalf("8×8: %v, want the ICC profile refused", err)
	}
	// libjxl reads the same stream, and stores it through its memory
	// manager: the budget stops it.
	_, st, err := decode(small, decoder.RGB8, nil, 8, 8, 0)
	if !errors.Is(err, decoder.ErrMemoryLimit) || !st.refused || st.peak > st.limit {
		t.Errorf("8×8, libjxl alone: %v, refused %v, peak %d of %d", err, st.refused, st.peak, st.limit)
	}
	large := iccZeroCopies(4096, 1<<28)
	if err := checkHeaders(large[:64]); !errors.Is(err, decoder.ErrCorruptInput) || !strings.Contains(err.Error(), "ICC profile truncated") {
		t.Errorf("4096×4096, cut short: %v, want the ICC stream read and found truncated", err)
	}
	// A stream of 272 symbols is read whole on any image.
	if err := checkHeaders(iccZeroCopies(8, 272)); err != nil {
		t.Errorf("8×8, 272 bytes: %v", err)
	}
}

// BenchmarkCheckHeadersICC: the walk of TestCheckHeadersICC's files, with
// the ICC check refusing the stream (8×8) and reading it all (4096×4096,
// and 8×8 without the check).
func BenchmarkCheckHeadersICC(b *testing.B) {
	small, large := iccZeroCopies(8, 1<<28), iccZeroCopies(4096, 1<<28)
	b.Run("refused-8x8", func(b *testing.B) {
		for range b.N {
			if err := checkHeaders(small); !errors.Is(err, decoder.ErrMemoryLimit) {
				b.Fatal(err)
			}
		}
	})
	b.Run("unchecked-8x8", func(b *testing.B) {
		for range b.N {
			if h, err := codestream.ReadJXLHeader(small); err != nil || h.End != len(small) {
				b.Fatal(h, err)
			}
		}
	})
	b.Run("read-4096x4096", func(b *testing.B) {
		for range b.N {
			if err := checkHeaders(large); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// walkBits writes bits least significant first, as JPEG XL reads them.
type walkBits struct {
	b []byte
	n int
}

func (w *walkBits) put(v uint64, bits int) {
	for i := 0; i < bits; i++ {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[len(w.b)-1] |= byte(v>>i&1) << (w.n % 8)
		w.n++
	}
}

func (w *walkBits) bit(b bool) {
	if b {
		w.put(1, 1)
	} else {
		w.put(0, 1)
	}
}

func (w *walkBits) align() {
	for w.n%8 != 0 {
		w.put(0, 1)
	}
}

// zeros writes n 0 bits.
func (w *walkBits) zeros(n int) {
	w.n += n
	w.b = append(w.b, make([]byte, (w.n+7)/8-len(w.b))...)
}

// u64 writes a U64 (U64Coder) of at most 272, or 2^28.
func (w *walkBits) u64(v uint64) {
	switch {
	case v == 0:
		w.put(0, 2)
	case v <= 16:
		w.put(1, 2)
		w.put(v-1, 4)
	case v <= 272:
		w.put(2, 2)
		w.put(v-17, 8)
	case v == 1<<28:
		w.put(3, 2)
		w.put(0, 12) // bits 0 to 11
		w.put(1, 1)
		w.put(0, 8) // 12 to 19
		w.put(1, 1)
		w.put(0, 8) // 20 to 27
		w.put(1, 1)
		w.put(1, 8) // 28 to 35
		w.put(0, 1)
	default:
		panic("u64")
	}
}

// walkFrame is a frame of walkFrames: regular unless refOnly, with its
// flags, and its own size when x is not 0, at least the image's.
type walkFrame struct {
	refOnly bool
	flags   uint64
	x, y    uint64
}

// walkFrames is an 8×8 XYB image of the frames given, each modular in
// groups of 1024, so of one TOC entry, of one byte (not decodable). The
// last must be regular; it is marked last.
func walkFrames(frames []walkFrame) []byte {
	var w walkBits
	w.put(1, 1) // SizeHeader small
	w.put(0, 5) // 8 high
	w.put(1, 3) // ratio 1
	w.put(1, 1) // ImageMetadata all_default: XYB
	w.put(1, 1) // CustomTransformData all_default
	w.align()
	dim := func(v uint64) { // U32(Bits(8), BitsOffset(11, 256), ...)
		if v < 256 {
			w.put(0, 2)
			w.put(v, 8)
		} else {
			w.put(1, 2)
			w.put(v-256, 11)
		}
	}
	for i, f := range frames {
		last := i == len(frames)-1
		w.put(0, 1) // FrameHeader not all_default
		if f.refOnly {
			w.put(2, 2) // reference-only
		} else {
			w.put(0, 2) // regular
		}
		w.put(1, 1) // modular
		w.u64(f.flags)
		w.put(0, 2) // upsampling 1
		w.put(3, 2) // group_size_shift 3: groups of 1024
		if !f.refOnly {
			w.put(0, 2) // one pass
		}
		w.bit(f.x != 0) // custom_size_or_origin
		if f.x != 0 {
			if !f.refOnly {
				dim(0) // x0
				dim(0) // y0
			}
			dim(f.x)
			dim(f.y)
		}
		if !f.refOnly {
			w.put(0, 2) // blend mode replace, the whole image: no source
			w.bit(last)
		}
		if !last {
			w.put(0, 2)      // save_as_reference 0
			w.bit(f.refOnly) // save_before_color_transform
		}
		w.put(0, 2) // no name
		w.put(1, 1) // LoopFilter all_default
		w.put(0, 2) // no extensions
		w.put(0, 1) // TOC not permuted
		w.align()
		w.put(0, 2) // one entry of 1 byte
		w.put(1, 10)
		w.align()
		w.put(0x5A, 8)
	}
	return append([]byte{0xFF, 0x0A}, w.b...)
}

// iccZeroCopies is a side × side RGB image with an embedded ICC profile of
// encSize bytes (2^28, or at least 6 and at most 272), then one frame of 3
// bytes of data (not decodable). The ICC stream (icc_codec.cc) holds the preamble of a
// 2^28-byte profile, 0x80 0x80 0x80 0x80 0x01 (its size) and 0x00 (no
// commands), then LZ77 copies of 16 values from 1 back, which repeat the
// 0. Its prefix code gives the copy's length token 1 bit and the literals
// 2 or 3, and the distance's cluster a code of one symbol, which takes no
// bits: 1 bit for 16 symbols, twice the fewest libjxl allows.
func iccZeroCopies(side int, encSize uint64) []byte {
	var w walkBits
	if side%8 == 0 && side <= 256 {
		w.put(1, 1) // SizeHeader small
		w.put(uint64(side/8-1), 5)
	} else {
		w.put(0, 1)
		w.put(1, 2) // BitsOffset(13, 1)
		w.put(uint64(side-1), 13)
	}
	w.put(1, 3) // ratio 1
	w.put(0, 1) // ImageMetadata not all_default
	w.put(0, 1) // no extra_fields
	w.put(0, 1) // integer samples
	w.put(0, 2) // 8 bits
	w.put(1, 1) // modular_16_bit_buffer_sufficient
	w.put(0, 2) // no extra channels
	w.put(0, 1) // not xyb_encoded
	w.put(0, 1) // ColorEncoding not all_default
	w.put(1, 1) // want_icc
	w.put(0, 2) // color space RGB
	w.put(0, 2) // no extensions
	w.put(1, 1) // CustomTransformData all_default

	w.u64(encSize)
	w.put(1, 1) // LZ77
	w.put(0, 2) // min_symbol 224
	w.put(3, 2) // min_length BitsOffset(8, 9)
	w.put(7, 8) //   = 16
	w.put(0, 4) // lengths: hybrid uint of split exponent 0, token 0 is 0
	// A simple context map of 1 bit per context: the 41 ICC contexts use
	// cluster 0, LZ77's distance cluster 1.
	w.put(1, 1)
	w.put(1, 2)
	for range 41 {
		w.put(0, 1)
	}
	w.put(1, 1)
	w.put(1, 1)  // prefix codes
	w.put(15, 4) // cluster 0: tokens are values
	w.put(15, 4) // cluster 1: tokens are values
	// Alphabet sizes (VarLenUint16 + 1): 225, to the length token 224; 1.
	w.put(1, 1)
	w.put(7, 4)
	w.put(224-128, 7)
	w.put(0, 1)
	// Cluster 0: a simple code of 4 symbols, lengths 1, 2, 3, 3 (tree
	// select), over 8 bits each.
	w.put(1, 2)
	w.put(3, 2)
	for _, s := range []uint64{224, 0x00, 0x01, 0x80} {
		w.put(s, 8)
	}
	w.put(1, 1)
	sym := map[int]func(){
		224:  func() { w.put(0, 1) },
		0x00: func() { w.put(1, 2) },
		0x01: func() { w.put(3, 3) },
		0x80: func() { w.put(7, 3) },
	}
	preamble := []int{0x80, 0x80, 0x80, 0x80, 0x01, 0x00}
	n := min(uint64(len(preamble)), encSize)
	for _, b := range preamble[:n] {
		sym[b]()
	}
	// The copies, of 16 symbols each, a 0 bit each: exactly as many as
	// the stream needs, since the frame header follows at the next byte.
	w.zeros(int((encSize - n + 15) / 16))
	w.align()
	w.put(1, 1) // FrameHeader all_default: VarDCT in groups of 256
	w.put(0, 1) // TOC not permuted
	w.align()
	// One section of 3 bytes for one group; past 256 a side, the LF global,
	// the LF groups, the HF global and the groups, all empty but the first.
	entries := 1
	if groups := (side + 255) / 256; groups > 1 {
		lfGroups := (side + 2047) / 2048
		entries = 2 + lfGroups*lfGroups + groups*groups
	}
	for i := range entries {
		w.put(0, 2) // Bits(10)
		w.put(map[bool]uint64{true: 3}[i == 0], 10)
	}
	w.align()
	w.put(0x5A5A5A, 24)
	return append([]byte{0xFF, 0x0A}, w.b...)
}
