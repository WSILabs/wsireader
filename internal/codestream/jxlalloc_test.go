package codestream

import (
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// canonicalCode is the canonical prefix code of a list of code lengths, as
// libjxl's decoder assigns it (BuildHuffmanTable): codes in order of
// length, then of symbol. Per symbol: its code and length.
type canonicalCode [][2]int

func canonical(lengths []int) canonicalCode {
	c := make(canonicalCode, len(lengths))
	code := 0
	for l := 1; l <= prefixMaxBits; l++ {
		for s, sl := range lengths {
			if sl == l {
				c[s] = [2]int{code, l}
				code++
			}
		}
		code <<= 1
	}
	return c
}

// put writes symbol s, its code's most significant bit first.
func (c canonicalCode) put(w *jxlBits, s int) {
	code, l := c[s][0], c[s][1]
	for b := l - 1; b >= 0; b-- {
		w.put(uint64(code>>b&1), 1)
	}
}

// putFullCode writes the largest prefix code, 32768 symbols of 15 bits,
// in libjxl's format at its least cost: a code length code of one
// symbol, 15, which then takes no bits for each of the 32768 lengths.
func putFullCode(w *jxlBits) {
	w.put(0, 2) // no code length code lengths skipped
	for range 17 {
		w.put(0, 2) // none for 1 to 14, 0, 5, 17, 16
	}
	w.put(7, 4) // 1 bit for 15
}

// putFull15 writes symbol s of a full code: its 15 bits.
func putFull15(w *jxlBits, s int) {
	for b := 14; b >= 0; b-- {
		w.put(uint64(s>>b&1), 1)
	}
}

// putWorstICCHistograms writes the costliest histograms an ICC stream can
// have: LZ77 (minimum symbol 224, minimum length 3, lengths of split
// exponent 0), so 42 contexts, each with a cluster of its own (an
// entropy-coded context map), and each cluster a full code with literal
// tokens.
func putWorstICCHistograms(w *jxlBits) {
	w.put(1, 1) // LZ77
	w.put(0, 4) // minimum symbol 224, minimum length 3
	w.put(0, 4) // lengths: split exponent 0
	w.put(0, 1) // the context map is entropy-coded
	w.put(0, 1) // no move-to-front
	w.put(0, 1) // its code: no LZ77, a prefix code, literal tokens
	w.put(1, 1)
	w.put(15, 4)
	putVarLen16(w, 41) // over 42 symbols: 22 of 5 bits, 20 of 6
	w.put(0, 2)
	// Code length code lengths in kCodeLengthCodeOrder (1, 2, 3, 4, 0, 5,
	// 17, 6): 1 bit for 5 and for 6.
	for _, v := range []int{0, 0, 0, 0, 0, 1, 0, 1} {
		if v == 1 {
			w.put(7, 4)
		} else {
			w.put(0, 2)
		}
	}
	lengths := make([]int, 42)
	for i := range lengths {
		lengths[i] = 5
		if i >= 22 {
			lengths[i] = 6
		}
		w.put(uint64(lengths[i]-5), 1) // the code length code: 5 is 0, 6 is 1
	}
	code := canonical(lengths)
	for c := range 42 {
		code.put(w, c) // context c: cluster c
	}
	w.put(1, 1) // prefix codes
	for range 42 {
		w.put(15, 4) // tokens are values
	}
	for range 42 {
		putVarLen16(w, 32767)
	}
	for range 42 {
		putFullCode(w)
	}
}

// worstCodestream is a 300×264 XYB image with an embedded ICC profile
// coded with putWorstICCHistograms, and frames, each with a permuted
// table of contents whose 8 contexts each have a cluster of their own, a
// full code. With window, the ICC stream fills the LZ77 window: 2^20 +
// 2^16 bytes, mostly copies, with enough literals between them to pass
// libjxl's rule of at most 256 symbols a byte.
func worstCodestream(frames int, window bool) []byte {
	var w jxlBits
	w.put(0, 1) // SizeHeader not small: 300×264
	w.put(0, 2)
	w.put(263, 9)
	w.put(0, 3)
	w.put(0, 2)
	w.put(299, 9)
	w.put(0, 1) // ImageMetadata not all_default
	w.put(0, 1) // no extra_fields
	w.put(0, 1) // integer samples
	w.put(0, 2) // 8 bits
	w.put(1, 1) // modular_16_bit_buffer_sufficient
	w.put(0, 2) // no extra channels
	w.put(1, 1) // xyb_encoded
	w.put(0, 1) // ColorEncoding not all_default
	w.put(1, 1) // want_icc
	w.put(0, 2) // color space RGB
	w.put(0, 2) // no extensions
	w.put(1, 1) // CustomTransformData all_default
	if !window {
		putU64(&w, 1)
		putWorstICCHistograms(&w)
		putFull15(&w, 0)
	} else {
		const encSize = 1<<20 + 1<<16
		putU64(&w, encSize)
		putWorstICCHistograms(&w)
		// The preamble: a profile of 2^20 bytes, no commands.
		for _, b := range []int{0x80, 0x80, 0x40, 0} {
			putFull15(&w, b)
		}
		for n := 4; n < encSize; n += 150 + 1<<16 {
			for range 150 {
				putFull15(&w, 0)
			}
			putFull15(&w, 224+16) // length token 16: 2^15 + 15 raw bits, plus 3
			w.put(1<<15-3, 15)    //   = 2^16
			putFull15(&w, 0)      // distance 0 + 1
		}
	}
	w.align()
	for f := range frames {
		last := f == frames-1
		w.put(0, 1) // FrameHeader not all_default: regular, VarDCT
		w.put(0, 2)
		w.put(0, 1)
		w.put(0, 2) // no flags
		w.put(0, 2) // upsampling 1
		w.put(0, 6) // x_qm_scale, b_qm_scale
		w.put(0, 2) // 1 pass
		w.put(0, 1) // no custom size
		w.put(0, 2) // replace
		if last {
			w.put(1, 1)
		} else {
			w.put(0, 1)
			w.put(0, 2) // save_as_reference 0
			w.put(0, 1) // save_before_color_transform
		}
		w.put(0, 2) // no name
		w.put(1, 1) // LoopFilter all_default
		w.put(0, 2) // no extensions
		w.put(1, 1) // TOC permuted
		w.put(0, 1) // no LZ77
		w.put(1, 1) // a simple context map, 3 bits per context: cluster i
		w.put(3, 2)
		for i := range 8 {
			w.put(uint64(i), 3)
		}
		w.put(1, 1) // prefix codes
		for range 8 {
			w.put(15, 4)
		}
		for range 8 {
			putVarLen16(&w, 32767)
		}
		for range 8 {
			putFullCode(&w)
		}
		putFull15(&w, 0) // no entry moved
		w.align()
		for n := 1; n <= 7; n++ {
			w.put(0, 2)
			w.put(uint64(n), 10)
		}
		w.align()
		for n := 1; n <= 7; n++ {
			for range n {
				w.put(0xA5, 8)
			}
		}
	}
	return append([]byte{0xFF, 0x0A}, w.b...)
}

// TestReadJXLHeaderAllocation: the costliest entropy codes the walk reads
// (#161 review) allocate within the fuzz harness's limit of 8 MiB + 1,100
// bytes per input byte (tests/fuzz), and what they allocate doesn't grow
// with the number of frames: every entropy code reuses the walk's
// buffers.
func TestReadJXLHeaderAllocation(t *testing.T) {
	alloc := map[[2]int]uint64{}
	for _, x := range []struct {
		frames int
		window bool
	}{{1, false}, {10, false}, {1, true}, {10, true}} {
		data := worstCodestream(x.frames, x.window)
		var h JXLHeader
		var err error
		n := testutil.AllocatedBytes(func() { h, err = ReadJXLHeader(data) })
		if err != nil || h.End != len(data) || h.Frames != x.frames {
			t.Fatalf("%d frames, window %v: %+v, %v", x.frames, x.window, h, err)
		}
		limit := uint64(8<<20 + 1100*len(data))
		t.Logf("%d frames, window %v: %d bytes in, %d allocated (limit %d)", x.frames, x.window, len(data), n, limit)
		if n > limit {
			t.Errorf("%d frames, window %v: %d bytes allocated, over %d", x.frames, x.window, n, limit)
		}
		w := 0
		if x.window {
			w = 1
		}
		alloc[[2]int{x.frames, w}] = n
	}
	for w := range 2 {
		if one, many := alloc[[2]int{1, w}], alloc[[2]int{10, w}]; many > one+16<<10 {
			t.Errorf("window %d: %d bytes allocated for 1 frame, %d for 10", w, one, many)
		}
	}
}
