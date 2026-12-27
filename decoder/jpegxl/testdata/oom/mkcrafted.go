//go:build ignore

// mkcrafted writes the hand-made JPEG XL codestreams in this directory
// (see README.md). Each makes libjxl allocate, with std::vector rather than
// its memory manager, far more than the file's size (#161). From the
// repository root:
//
//	go run ./decoder/jpegxl/testdata/oom/mkcrafted.go decoder/jpegxl/testdata/oom
//
// Written from the JPEG XL specification (ISO/IEC 18181-1) and libjxl's
// decoder source (BSD), which sets the limits named below.
package main

import (
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	dir := os.Args[1]
	mk := func(iw, ih, fw, fh int, flags uint64, gshift int, sec []byte) []byte {
		var w bw
		header(&w, iw, ih)
		frame(&w, iw, ih, fw, fh, flags, gshift, sec)
		return w.buf
	}
	const kSplines = 16
	// A 1024×1024 image with 2^19 − 2 splines: libjxl reserves room for
	// every declared spline, up to min(2^20, pixels / 2).
	write(dir, "splines-1024.jxl", mk(1024, 1024, 1024, 1024, kSplines, 3, splineSection(1<<19-2)))
	// An 8×8 header whose frame is 2048×1024, with 2^20 − 2 splines:
	// libjxl's cap, counted from the frame's size.
	write(dir, "splines-8x8-f2048x1024.jxl", mk(8, 8, 2048, 1024, kSplines, 3, splineSection(1<<20-2)))
	// An 8×8 image with one spline 8,000,000 pixels long along row 0:
	// libjxl draws one segment per pixel of arc length.
	write(dir, "longspline-8x8.jxl", mk(8, 8, 8, 8, kSplines, 1, longSplineSection(1, 8000000)))
	// An 8×8 header whose frame is 8192×4096, with an MA tree that keeps
	// splitting: 2^22 nodes, libjxl's cap.
	write(dir, "tree-8x8-f8192x4096.jxl", mk(8, 8, 8192, 4096, 0, 3, treeSection()))
}

func write(dir, name string, b []byte) {
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
		panic(err)
	}
	fmt.Printf("%s: %d bytes\n", name, len(b))
}

// bw writes bits least significant first, as JPEG XL reads them.
type bw struct {
	buf []byte
	n   int
}

func (w *bw) bits(v uint64, n int) {
	for i := 0; i < n; i++ {
		if w.n%8 == 0 {
			w.buf = append(w.buf, 0)
		}
		if v>>i&1 == 1 {
			w.buf[w.n/8] |= 1 << (w.n % 8)
		}
		w.n++
	}
}

func (w *bw) pad() {
	for w.n%8 != 0 {
		w.bits(0, 1)
	}
}

// u32 writes a U32 with distributions d (each {offset, nbits}, nbits 0 = Val).
func (w *bw) u32(v uint64, d [4][2]uint64) {
	for sel, e := range d {
		off, nb := e[0], e[1]
		if nb == 0 {
			if v == off {
				w.bits(uint64(sel), 2)
				return
			}
			continue
		}
		if v >= off && v-off < 1<<nb {
			w.bits(uint64(sel), 2)
			w.bits(v-off, int(nb))
			return
		}
	}
	panic(fmt.Sprintf("u32: %d not encodable", v))
}

var (
	sizeDist  = [4][2]uint64{{1, 9}, {1, 13}, {1, 18}, {1, 30}}
	frameDist = [4][2]uint64{{0, 8}, {256, 11}, {2304, 14}, {18688, 30}}
	tocDist   = [4][2]uint64{{0, 10}, {1024, 14}, {17408, 22}, {4211712, 30}}
	val0123   = [4][2]uint64{{0, 0}, {1, 0}, {2, 0}, {3, 0}}
	val1248   = [4][2]uint64{{1, 0}, {2, 0}, {4, 0}, {8, 0}}
	passDist  = [4][2]uint64{{1, 0}, {2, 0}, {3, 0}, {4, 3}}
	nameDist  = [4][2]uint64{{0, 0}, {0, 4}, {16, 5}, {48, 10}}
	blendDist = [4][2]uint64{{0, 0}, {1, 0}, {2, 0}, {3, 2}}
)

func (w *bw) u64(v uint64) {
	switch {
	case v == 0:
		w.bits(0, 2)
	case v <= 16:
		w.bits(1, 2)
		w.bits(v-1, 4)
	case v <= 272:
		w.bits(2, 2)
		w.bits(v-17, 8)
	default:
		panic("u64")
	}
}

// header writes the signature, SizeHeader, default ImageMetadata and
// default CustomTransformData, byte-aligned.
func header(w *bw, iw, ih int) {
	w.bits(0xFF, 8)
	w.bits(0x0A, 8)
	if iw == ih && iw%8 == 0 && iw <= 256 {
		w.bits(1, 1)              // small
		w.bits(uint64(ih/8-1), 5) // ysize_div8_minus_1
		w.bits(1, 3)              // ratio 1:1
	} else {
		w.bits(0, 1)
		w.u32(uint64(ih), sizeDist)
		if iw == ih {
			w.bits(1, 3)
		} else {
			w.bits(0, 3)
			w.u32(uint64(iw), sizeDist)
		}
	}
	w.bits(1, 1) // ImageMetadata all_default
	w.bits(1, 1) // CustomTransformData all_default
	w.pad()
}

// frame writes a modular, regular, last frame header of fw × fh at (0, 0)
// with the given flags and group_size_shift, then a TOC whose first
// section holds sec0 and the rest are empty, then sec0.
func frame(w *bw, iw, ih, fw, fh int, flags uint64, gshift int, sec0 []byte) {
	w.bits(0, 1)      // all_default
	w.u32(0, val0123) // frame_type regular
	w.bits(1, 1)      // modular
	w.u64(flags)      // flags
	w.u32(1, val1248) // upsampling 1
	w.bits(uint64(gshift), 2)
	w.u32(1, passDist) // num_passes 1
	custom := fw != iw || fh != ih
	if custom {
		w.bits(1, 1)
		w.u32(0, frameDist) // x0
		w.u32(0, frameDist) // y0
		w.u32(uint64(fw), frameDist)
		w.u32(uint64(fh), frameDist)
	} else {
		w.bits(0, 1)
	}
	w.u32(0, blendDist) // kReplace; not partial, so no source
	w.bits(1, 1)        // is_last
	w.u32(0, nameDist)  // empty name
	w.bits(1, 1)        // loop filter all_default
	w.u64(0)            // extensions

	gdim := 128 << gshift
	ngroups := ((fw + gdim - 1) / gdim) * ((fh + gdim - 1) / gdim)
	xb, yb := (fw+7)/8, (fh+7)/8
	ndc := ((xb + gdim - 1) / gdim) * ((yb + gdim - 1) / gdim)
	entries := 1
	if ngroups != 1 {
		entries = 2 + ndc + ngroups
	}
	w.bits(0, 1) // not permuted
	w.pad()
	for i := 0; i < entries; i++ {
		if i == 0 {
			w.u32(uint64(len(sec0)), tocDist)
		} else {
			w.u32(0, tocDist)
		}
	}
	w.pad()
	w.buf = append(w.buf, sec0...)
	w.n = len(w.buf) * 8
}

// splineSection: LfGlobal with nsplines splines (each 0 control points
// beyond its start, all DCT 0), DC quant default, then has_tree = 0.
func splineSection(nsplines uint64) []byte {
	var s bw
	// DecodeHistograms(6 contexts)
	s.bits(0, 1) // lz77 disabled
	s.bits(1, 1) // simple context map
	s.bits(1, 2) // 1 bit per entry
	for ctx := 0; ctx < 6; ctx++ {
		if ctx == 2 { // kNumSplinesContext
			s.bits(1, 1)
		} else {
			s.bits(0, 1)
		}
	}
	s.bits(1, 1) // prefix codes, log_alpha_size 15
	// uint configs: hist0 split_exponent 15; hist1 split_exponent 4, msb 0, lsb 0
	s.bits(15, 4)
	s.bits(4, 4)
	s.bits(0, 3)
	s.bits(0, 3)
	// token for nsplines: below 16 a literal; else value in [2^k, 2^(k+1))
	// with nbits = k = 4 + (T - 16)
	k := 0
	for (uint64(1) << (k + 1)) <= nsplines {
		k++
	}
	T := uint64(16 + k - 4)
	if nsplines < 16 {
		T = nsplines
	}
	// alphabet sizes: hist0 1 (VarLenUint16 0), hist1 T+1
	s.bits(0, 1)
	a := T // alphabet_size - 1
	nb := 0
	for (uint64(1) << (nb + 1)) <= a {
		nb++
	}
	s.bits(1, 1)
	s.bits(uint64(nb), 4)
	s.bits(a-(1<<nb), nb)
	// hist1: simple code, 1 symbol T, max_bits = floor(log2(T)) + 1
	s.bits(1, 2)
	s.bits(0, 2)
	mb := 0
	for (uint64(1) << (mb + 1)) <= T {
		mb++
	}
	s.bits(T, mb+1)
	// num_splines: k raw bits
	if nsplines >= 16 {
		s.bits(nsplines-(1<<k), k)
	}
	// everything else reads 0 at 0 bits
	s.bits(1, 1) // DequantMatrices DC all_default
	s.bits(0, 1) // has_tree = 0
	s.pad()
	s.buf = append(s.buf, make([]byte, 64)...)
	return s.buf
}

// treeSection: LfGlobal (no features) with a global tree whose property
// histogram always says "split": the tree grows until libjxl's limit.
func treeSection() []byte {
	var s bw
	s.bits(1, 1) // DequantMatrices DC all_default
	s.bits(1, 1) // has_tree
	s.bits(0, 1) // lz77 disabled
	s.bits(1, 1) // simple context map
	s.bits(0, 2) // 0 bits per entry: all histogram 0
	s.bits(1, 1) // prefix codes
	s.bits(15, 4)
	// alphabet size 2: VarLenUint16 1 = bit 1, nbits 0
	s.bits(1, 1)
	s.bits(0, 4)
	// simple code, 1 symbol: 1
	s.bits(1, 2)
	s.bits(0, 2)
	s.bits(1, 1)
	s.pad()
	s.buf = append(s.buf, make([]byte, 64)...)
	return s.buf
}

// longSplineSection: LfGlobal with nsp splines, each from (0, 0) with one
// control point dx pixels to the right along row 0, sigma DCT[0] = 1 and
// everything else 0. libjxl draws one segment per pixel of arc length into
// std::vector<SplineSegment>.
func longSplineSection(nsp int, dx uint64) []byte {
	var s bw
	s.bits(0, 1) // lz77 disabled
	s.bits(1, 1) // simple context map
	s.bits(3, 2) // 3 bits per entry
	// ctx: 0 quant adj, 1 start pos, 2 num splines, 3 num cps, 4 cps, 5 dct
	for _, h := range []uint64{0, 0, 4, 1, 2, 3} {
		s.bits(h, 3)
	}
	s.bits(1, 1) // prefix codes
	// uint configs: H0 15, H1 15, H2 4/0/0, H3 15, H4 15
	s.bits(15, 4)
	s.bits(15, 4)
	s.bits(4, 4)
	s.bits(0, 3)
	s.bits(0, 3)
	s.bits(15, 4)
	s.bits(15, 4)
	V := 2 * dx // PackSigned(dx)
	k := 0
	for (uint64(1) << (k + 1)) <= V {
		k++
	}
	T := uint64(16 + k - 4)
	varlen := func(a uint64) { // DecodeVarLenUint16 value a
		if a == 0 {
			s.bits(0, 1)
			return
		}
		nb := 0
		for (uint64(1) << (nb + 1)) <= a {
			nb++
		}
		s.bits(1, 1)
		s.bits(uint64(nb), 4)
		s.bits(a-(1<<nb), nb)
	}
	nspm1 := uint64(nsp - 1) // num_splines value (libjxl adds 1); < 16, literal
	varlen(0)                // H0: alphabet 1
	varlen(1)                // H1: alphabet 2
	varlen(T)                // H2: alphabet T+1
	varlen(2)                // H3: alphabet 3
	varlen(nspm1)            // H4: alphabet nspm1+1
	maxbits := func(alpha uint64) int {
		m := 0
		for (uint64(1) << (m + 1)) <= alpha-1 {
			m++
		}
		return m + 1
	}
	// H1: one symbol, 1
	s.bits(1, 2)
	s.bits(0, 2)
	s.bits(1, maxbits(2))
	// H2: two symbols, 0 and T
	s.bits(1, 2)
	s.bits(1, 2)
	s.bits(0, maxbits(T+1))
	s.bits(T, maxbits(T+1))
	// H3: two symbols, 0 and 2
	s.bits(1, 2)
	s.bits(1, 2)
	s.bits(0, maxbits(3))
	s.bits(2, maxbits(3))
	// H4: one symbol nspm1 (alphabet 1 if 0: no code)
	if nspm1 > 0 {
		s.bits(1, 2)
		s.bits(0, 2)
		s.bits(nspm1, maxbits(nspm1+1))
	}
	// num_splines (H4), starting points and quant adjustment (H0): 0 bits.
	for i := 0; i < nsp; i++ {
		// num control points (H1): 1, 0 bits.
		// control point: dx = token T (bit 1) + k raw bits; dy = 0 (bit 0)
		s.bits(1, 1)
		s.bits(V-(1<<k), k)
		s.bits(0, 1)
		// DCT (H3): 96 color zeros, sigma[0] = UnpackSigned(2) = 1, 31 zeros
		for j := 0; j < 128; j++ {
			if j == 96 {
				s.bits(1, 1)
			} else {
				s.bits(0, 1)
			}
		}
	}
	s.bits(1, 1) // DequantMatrices DC all_default
	s.bits(0, 1) // has_tree = 0
	s.pad()
	s.buf = append(s.buf, make([]byte, 64)...)
	return s.buf
}
