package codestream

import (
	mathbits "math/bits"
	"slices"
	"strings"
	"testing"
)

// The entropy decoder's tests build streams bit by bit, as libjxl's
// encoder lays them out (enc_ans.cc, enc_huffman.cc, enc_context_map.cc).

func fieldsOf(w *jxlBits) *jxlFields { return &jxlFields{bitReader: bitReader{data: w.b}} }

// flat is the flat histogram of n symbols.
func flat(n int) []int32 { return flatHistogram(make([]int32, n), ansTabSize) }

// readCode reads a prefix code over alphabetSize symbols into a table of
// its own.
func readCode(r *jxlFields, alphabetSize int) ([]huffmanCode, error) {
	table := make([]huffmanCode, alphabetSize+376)
	n, err := readHuffmanCode(r, alphabetSize, table)
	return table[:n], err
}

// putVarLen16 writes what decodeVarLenUint16 reads.
func putVarLen16(w *jxlBits, n int) {
	switch {
	case n == 0:
		w.put(0, 1)
	case n == 1:
		w.put(1, 1)
		w.put(0, 4)
	default:
		nbits := mathbits.Len(uint(n)) - 1
		w.put(1, 1)
		w.put(uint64(nbits), 4)
		w.put(uint64(n-1<<nbits), nbits)
	}
}

// putVarLen8 writes what decodeVarLenUint8 reads.
func putVarLen8(w *jxlBits, n int) {
	switch {
	case n == 0:
		w.put(0, 1)
	case n == 1:
		w.put(1, 1)
		w.put(0, 3)
	default:
		nbits := mathbits.Len(uint(n)) - 1
		w.put(1, 1)
		w.put(uint64(nbits), 3)
		w.put(uint64(n-1<<nbits), nbits)
	}
}

// putU64 writes what jxlFields.u64 reads.
func putU64(w *jxlBits, v uint64) {
	switch {
	case v == 0:
		w.put(0, 2)
	case v <= 16:
		w.put(1, 2)
		w.put(v-1, 4)
	case v <= 272:
		w.put(2, 2)
		w.put(v-17, 8)
	default:
		w.put(3, 2)
		w.put(v&0xFFF, 12)
		v >>= 12
		for shift := 12; v != 0; shift += 8 {
			w.put(1, 1)
			if shift == 60 {
				w.put(v, 4)
				return
			}
			w.put(v&0xFF, 8)
			v >>= 8
		}
		w.put(0, 1)
	}
}

// prefixCode is how a prefix code writes each symbol: its bits, read from
// the least significant, and their count.
type prefixCode map[int][2]int

func (c prefixCode) put(w *jxlBits, sym int) {
	b, ok := c[sym]
	if !ok {
		panic("symbol not in the code")
	}
	w.put(uint64(b[0]), b[1])
}

// putSimpleCode writes a simple prefix code over alphabetSize symbols
// (ReadSimpleCode): one to three symbols, or four of 2 bits each.
func putSimpleCode(w *jxlBits, alphabetSize int, symbols ...int) prefixCode {
	w.put(1, 2) // simple
	w.put(uint64(len(symbols)-1), 2)
	for _, s := range symbols {
		w.put(uint64(s), mathbits.Len(uint(alphabetSize-1)))
	}
	c := prefixCode{}
	switch len(symbols) {
	case 1:
		c[symbols[0]] = [2]int{0, 0}
	case 2:
		lo, hi := min(symbols[0], symbols[1]), max(symbols[0], symbols[1])
		c[lo], c[hi] = [2]int{0, 1}, [2]int{1, 1}
	case 3:
		lo, hi := min(symbols[1], symbols[2]), max(symbols[1], symbols[2])
		c[symbols[0]], c[lo], c[hi] = [2]int{0, 1}, [2]int{1, 2}, [2]int{3, 2}
	case 4:
		w.put(0, 1) // tree select: 2 bits each
		s := slices.Clone(symbols)
		slices.Sort(s)
		c[s[0]], c[s[1]], c[s[2]], c[s[3]] = [2]int{0, 2}, [2]int{2, 2}, [2]int{1, 2}, [2]int{3, 2}
	}
	return c
}

// readSymbols reads n symbols of a prefix code table.
func readSymbols(r *jxlFields, table []huffmanCode, n int) []int {
	var got []int
	for range n {
		got = append(got, int(readHuffmanSymbol(&r.bitReader, table)))
	}
	return got
}

// hybridEncode is HybridUintConfig::Encode (dec_ans.h): the token of v and
// the raw bits it leaves out.
func hybridEncode(c hybridUint, v uint32) (token uint32, nbits int, raw uint32) {
	if v < c.splitToken {
		return v, 0, 0
	}
	n := uint32(mathbits.Len32(v)) - 1
	m := v - 1<<n
	token = c.splitToken + (n-c.splitExponent)<<(c.msbInToken+c.lsbInToken) +
		(m>>(n-c.msbInToken))<<c.lsbInToken + m&(1<<c.lsbInToken-1)
	nb := n - c.msbInToken - c.lsbInToken
	return token, int(nb), v >> c.lsbInToken & (1<<nb - 1)
}

// TestHybridUint: tokens and raw bits give the values libjxl's comment in
// dec_ans.h lists, and every value its encoder writes reads back.
func TestHybridUint(t *testing.T) {
	c := newHybridUint(4, 2, 0)
	for _, x := range []struct {
		token, raw uint32
		nbits      int
		want       uint32
	}{
		{15, 0, 0, 15},
		{16, 0, 2, 16},
		{16, 1, 2, 17},
		{17, 0, 2, 20},
		{18, 0, 2, 24},
		{19, 0, 2, 28},
		{20, 0, 3, 32},
		{63, 1<<13 - 1, 13, 65535},
	} {
		var w jxlBits
		w.put(uint64(x.raw), x.nbits)
		w.put(0x5, 3) // what follows isn't read
		r := fieldsOf(&w)
		if got := c.value(&r.bitReader, x.token); got != x.want || r.pos != x.nbits {
			t.Errorf("token %d, raw %b: %d after %d bits, want %d after %d", x.token, x.raw, got, r.pos, x.want, x.nbits)
		}
	}
	values := []uint32{1<<31 - 1, 1 << 31, 1<<32 - 1, 123456789}
	for v := uint32(0); v < 5000; v++ {
		values = append(values, v)
	}
	for _, c := range []hybridUint{newHybridUint(4, 2, 0), newHybridUint(4, 1, 1), newHybridUint(0, 0, 0),
		newHybridUint(8, 0, 0), newHybridUint(5, 2, 2), newHybridUint(15, 0, 0), newHybridUint(6, 0, 6)} {
		for _, v := range values {
			token, nbits, raw := hybridEncode(c, v)
			var w jxlBits
			w.put(uint64(raw), nbits)
			r := fieldsOf(&w)
			if got := c.value(&r.bitReader, token); got != v || r.pos != nbits {
				t.Errorf("%+v: %d reads as %d after %d bits (token %d, %d bits)", c, v, got, r.pos, token, nbits)
				break
			}
		}
	}
}

// TestReadUintConfig: a configuration is read with as many bits as its
// alphabet needs, and refused where libjxl refuses it.
func TestReadUintConfig(t *testing.T) {
	for _, x := range []struct {
		name               string
		split, msb, lsb    int
		splitBits, msbBits int
		lsbBits            int
		want               hybridUint
		refused            bool
	}{
		{"split at the alphabet", 8, 0, 0, 4, 0, 0, newHybridUint(8, 0, 0), false},
		{"4, 2, 0", 4, 2, 0, 4, 3, 2, newHybridUint(4, 2, 0), false},
		{"4, 1, 3", 4, 1, 3, 4, 3, 2, newHybridUint(4, 1, 3), false},
		{"msb over split", 4, 5, 0, 4, 3, 0, hybridUint{}, true},
		{"msb + lsb over split", 4, 2, 3, 4, 3, 2, hybridUint{}, true},
	} {
		var w jxlBits
		w.put(uint64(x.split), x.splitBits)
		w.put(uint64(x.msb), x.msbBits)
		w.put(uint64(x.lsb), x.lsbBits)
		r := fieldsOf(&w)
		got := readUintConfig(r, 8)
		if x.refused {
			if r.err == nil {
				t.Errorf("%s: read %+v", x.name, got)
			}
			continue
		}
		if r.err != nil || got != x.want || r.pos != x.splitBits+x.msbBits+x.lsbBits {
			t.Errorf("%s: %+v after %d bits, %v", x.name, got, r.pos, r.err)
		}
	}
}

// aliasTable builds the alias table of counts, failing the test where it is
// refused.
func aliasTable(t *testing.T, counts []int32, logAlphaSize uint32) []aliasEntry {
	t.Helper()
	a := make([]aliasEntry, 1<<logAlphaSize)
	r := &jxlFields{}
	initAliasTable(r, counts, logAlphaSize, a)
	if r.err != nil {
		t.Fatalf("%v: %v", counts, r.err)
	}
	return a
}

// TestAliasTableLookup: slots of a 2048, 1024, 1024 distribution map where
// libjxl's InitAliasTable puts them, traced by hand: symbol 2 fills entry 2
// and the right of entries 31 down to 25, symbol 1 entries 1 and 24 to 18,
// symbol 0 entries 0 and 17 to 3, each taken from the top of a stack.
func TestAliasTableLookup(t *testing.T) {
	a := aliasTable(t, []int32{2048, 1024, 1024}, 5) // 32 entries of 128 slots
	for _, x := range []struct{ slot, symbol, offset, freq uint32 }{
		{5, 0, 5, 2048},
		{128, 1, 0, 1024},
		{256 + 7, 2, 7, 1024},
		{3*128 + 5, 0, 128 + 5, 2048},
		{17*128 + 127, 0, 1920 + 127, 2048},
		{18 * 128, 1, 128, 1024},
		{24 * 128, 1, 896, 1024},
		{25*128 + 1, 2, 129, 1024},
		{4095, 2, 896 + 127, 1024},
	} {
		s, o, f := aliasLookup(a, x.slot, ansLogTabSize-5, 127)
		if s != x.symbol || o != x.offset || f != x.freq {
			t.Errorf("slot %d: symbol %d offset %d freq %d, want %d %d %d", x.slot, s, o, f, x.symbol, x.offset, x.freq)
		}
	}
}

// TestAliasTableCovers: for each distribution and table size, a symbol of
// count c owns exactly c slots, ranked 0 to c-1, each reporting c.
func TestAliasTableCovers(t *testing.T) {
	odd := make([]int32, 200)
	sum := int32(0)
	for i := range odd {
		odd[i] = int32(i*37%23 + 1)
		sum += odd[i]
	}
	odd[17] += ansTabSize - sum
	for _, counts := range [][]int32{
		{ansTabSize},
		{0, 0, ansTabSize, 0},
		{1, ansTabSize - 1},
		{1000, 3096},
		flat(3),
		flat(31),
		{3901, 0, 39, 39, 39, 39, 39},
		odd,
	} {
		for logAlpha := uint32(5); logAlpha <= 8; logAlpha++ {
			if len(counts) > 1<<logAlpha {
				continue
			}
			a := aliasTable(t, counts, logAlpha)
			logEntry := ansLogTabSize - logAlpha
			seen := map[uint32][]bool{}
			for slot := uint32(0); slot < ansTabSize; slot++ {
				s, o, f := aliasLookup(a, slot, logEntry, 1<<logEntry-1)
				if int(s) >= len(counts) || f != uint32(counts[s]) || o >= f {
					t.Fatalf("%d symbols, log alpha %d: slot %d gives symbol %d offset %d freq %d", len(counts), logAlpha, slot, s, o, f)
				}
				if seen[s] == nil {
					seen[s] = make([]bool, f)
				}
				if seen[s][o] {
					t.Fatalf("%d symbols, log alpha %d: symbol %d offset %d twice", len(counts), logAlpha, s, o)
				}
				seen[s][o] = true
			}
		}
	}
	// One symbol leaves the state as it is.
	a := aliasTable(t, []int32{0, ansTabSize}, 6)
	for slot := uint32(0); slot < ansTabSize; slot += 97 {
		if s, o, f := aliasLookup(a, slot, ansLogTabSize-6, 63); s != 1 || o != slot || f != ansTabSize {
			t.Errorf("one symbol: slot %d gives %d %d %d", slot, s, o, f)
		}
	}
	// A distribution that doesn't sum to 2^12 is refused.
	r := &jxlFields{}
	initAliasTable(r, []int32{1000, 1000}, 5, make([]aliasEntry, 32))
	if r.err == nil {
		t.Error("a distribution of 2000 accepted")
	}
}

// putComplexHistogram writes a histogram of 7 counts in libjxl's general
// form: a shift of 13, log counts 10, none, 5 and a run of four, and 7 for
// the low bits of the count of log 5. It reads as 3901, 0, 39, 39, 39, 39,
// 39: the first count is left out and makes the sum.
func putComplexHistogram(w *jxlBits) {
	w.put(0, 1) // not simple
	w.put(0, 1) // not flat
	w.put(7, 3) // shift: a unary length of 3
	w.put(6, 3) //   (6 | 8) - 1 = 13
	putVarLen8(w, 4)
	// Log counts through histogramLogCodes: the low bits of an index whose
	// entry holds the log count plus 1.
	w.put(33, 6) // 11: log 10
	w.put(17, 5) // 0: no count
	w.put(4, 3)  // 6: log 5
	w.put(65, 7) // 13: a run
	putVarLen8(w, 0)
	w.put(7, 5) // log 5's low bits: 32 + 7
}

// TestReadHistogram: each form of ANS histogram reads as libjxl reads it,
// and the invalid ones are refused.
func TestReadHistogram(t *testing.T) {
	for _, x := range []struct {
		name  string
		write func(w *jxlBits)
		want  []int32
	}{
		{"one symbol", func(w *jxlBits) {
			w.put(1, 1) // simple
			w.put(0, 1) // one symbol
			putVarLen8(w, 3)
		}, []int32{0, 0, 0, ansTabSize}},
		{"two symbols", func(w *jxlBits) {
			w.put(1, 1)
			w.put(1, 1) // two symbols
			putVarLen8(w, 4)
			putVarLen8(w, 0)
			w.put(1000, 12) // symbol 4's count
		}, []int32{ansTabSize - 1000, 0, 0, 0, 1000}},
		{"flat", func(w *jxlBits) {
			w.put(0, 1)
			w.put(1, 1) // flat
			putVarLen8(w, 2)
		}, []int32{1366, 1365, 1365}},
		{"counts, a run and one left out", putComplexHistogram, []int32{3901, 0, 39, 39, 39, 39, 39}},
		{"shift 0", func(w *jxlBits) {
			w.put(0, 2)
			w.put(0, 1) // shift: (0 | 1) - 1
			putVarLen8(w, 0)
			w.put(1, 7)  // 12: log 11
			w.put(15, 4) // 2: log 1
			w.put(0, 3)  // 10: log 9
		}, []int32{ansTabSize - 2 - 512, 2, 512}},
	} {
		var w jxlBits
		x.write(&w)
		r := fieldsOf(&w)
		got := readHistogram(r)
		if r.err != nil || !slices.Equal(got, x.want) || r.pos != w.n {
			t.Errorf("%s: %v after %d of %d bits, %v; want %v", x.name, got, r.pos, w.n, r.err, x.want)
		}
	}
	for _, x := range []struct {
		name  string
		write func(w *jxlBits)
	}{
		{"a symbol twice", func(w *jxlBits) {
			w.put(1, 1)
			w.put(1, 1)
			putVarLen8(w, 4)
			putVarLen8(w, 4)
			w.put(1000, 12)
		}},
		{"shift 14", func(w *jxlBits) {
			w.put(0, 2)
			w.put(7, 3)
			w.put(7, 3) // (7 | 8) - 1
		}},
		{"counts over 2^12", func(w *jxlBits) {
			w.put(0, 2)
			w.put(0, 1) // shift 0
			putVarLen8(w, 0)
			for range 3 {
				w.put(1, 7) // log 11: 2048 each
			}
		}},
		{"no count", func(w *jxlBits) {
			w.put(0, 2)
			w.put(0, 1)
			putVarLen8(w, 0)
			for range 3 {
				w.put(17, 5) // none
			}
		}},
		{"a run after the count left out", func(w *jxlBits) {
			w.put(0, 2)
			w.put(0, 1)
			putVarLen8(w, 1)
			w.put(1, 7)  // log 11, the largest
			w.put(65, 7) // a run of its count
			putVarLen8(w, 0)
		}},
	} {
		var w jxlBits
		x.write(&w)
		r := fieldsOf(&w)
		if got := readHistogram(r); r.err == nil {
			t.Errorf("%s: read %v", x.name, got)
		}
	}
}

// TestReadSimpleCode: simple prefix codes of one to four symbols read the
// symbols back, whatever order they are listed in.
func TestReadSimpleCode(t *testing.T) {
	for _, symbols := range [][]int{{6}, {9, 2}, {2, 9}, {7, 9, 3}, {11, 0, 5, 3}} {
		var w jxlBits
		code := putSimpleCode(&w, 12, symbols...)
		seq := append(slices.Clone(symbols), symbols[0], symbols[len(symbols)-1])
		for _, s := range seq {
			code.put(&w, s)
		}
		r := fieldsOf(&w)
		table, err := readCode(r, 12)
		if err != nil {
			t.Errorf("%v: %v", symbols, err)
			continue
		}
		if got := readSymbols(r, table, len(seq)); !slices.Equal(got, seq) || r.pos != w.n {
			t.Errorf("%v: read %v after %d of %d bits", symbols, got, r.pos, w.n)
		}
	}
	// Four symbols of 1, 2, 3 and 3 bits: the last two sorted.
	var w jxlBits
	w.put(1, 2)
	w.put(3, 2)
	for _, s := range []int{9, 4, 7, 2} {
		w.put(uint64(s), 4)
	}
	w.put(1, 1) // tree select
	w.put(0, 1) // 9
	w.put(1, 2) // 4
	w.put(3, 3) // 2
	w.put(7, 3) // 7
	r := fieldsOf(&w)
	table, err := readCode(r, 10)
	if got := readSymbols(r, table, 4); err != nil || !slices.Equal(got, []int{9, 4, 2, 7}) || r.pos != w.n {
		t.Errorf("1, 2, 3, 3 bits: %v, %v", got, err)
	}
	for _, x := range []struct {
		name    string
		symbols []uint64
		want    error
	}{
		{"a symbol twice", []uint64{3, 5, 3}, errPrefixSymbolTwice},
		{"a symbol outside the alphabet", []uint64{3, 12}, errPrefixSymbolOutside},
	} {
		var w jxlBits
		w.put(1, 2)
		w.put(uint64(len(x.symbols)-1), 2)
		for _, s := range x.symbols {
			w.put(s, 4)
		}
		if _, err := readCode(fieldsOf(&w), 12); err != x.want {
			t.Errorf("%s: %v", x.name, err)
		}
	}
}

// TestReadHuffmanCodeLengths: codes given by their lengths, coded with a
// code length code, including repeats of a length (16) and of zeros (17),
// read their symbols back.
func TestReadHuffmanCodeLengths(t *testing.T) {
	rev3 := func(k int) uint64 { return uint64(mathbits.Reverse8(uint8(k)) >> 5) }
	for _, x := range []struct {
		name         string
		alphabetSize int
		write        func(w *jxlBits)
		symbols      []int
		writeSymbol  func(w *jxlBits, s int)
	}{
		{"lengths 1, 2, 3, 3", 4, func(w *jxlBits) {
			w.put(0, 2) // no skip
			// Code length code lengths, in kCodeLengthCodeOrder (1, 2, 3):
			// 1 bit for length 1, 2 for lengths 2 and 3.
			w.put(7, 4) // 1
			w.put(3, 3) // 2
			w.put(3, 3) // 2
			w.put(0, 1) // symbol 0: length 1
			w.put(1, 2) // symbol 1: length 2
			w.put(3, 2) // symbol 2: length 3
			w.put(3, 2) // symbol 3: length 3
		}, []int{0, 1, 2, 3, 3, 0}, func(w *jxlBits, s int) {
			b := [4][2]int{{0, 1}, {1, 2}, {3, 3}, {7, 3}}[s]
			w.put(uint64(b[0]), b[1])
		}},
		{"a repeat of the previous length", 8, func(w *jxlBits) {
			w.put(0, 2)
			// Lengths 3 and 16 of 1 bit each: 1, 2 none, 3, 4, 0, 5, 17, 6
			// none, 16.
			for _, v := range []int{0, 0, 1, 0, 0, 0, 0, 0, 1} {
				if v == 1 {
					w.put(7, 4)
				} else {
					w.put(0, 2)
				}
			}
			w.put(0, 1) // 3
			w.put(0, 1) // 3
			w.put(1, 1) // 16: repeat 3 + 3
			w.put(3, 2)
		}, []int{0, 7, 3, 4, 5, 1, 6, 2}, func(w *jxlBits, s int) { w.put(rev3(s), 3) }},
		{"repeats of the previous length, the second extending the first", 8, func(w *jxlBits) {
			w.put(0, 2)
			for _, v := range []int{0, 0, 1, 0, 0, 0, 0, 0, 1} { // 3 and 16, 1 bit each
				if v == 1 {
					w.put(7, 4)
				} else {
					w.put(0, 2)
				}
			}
			w.put(0, 1) // 3
			w.put(1, 1) // 16: 3 more
			w.put(0, 2)
			w.put(1, 1) // 16 again: (3 - 2) << 2 + 3 = 7 in all
			w.put(0, 2)
		}, []int{0, 7, 3, 4, 5, 1, 6, 2}, func(w *jxlBits, s int) { w.put(rev3(s), 3) }},
		{"repeats of zeros, the second extending the first", 13, func(w *jxlBits) {
			w.put(0, 2)
			// Lengths 1 and 17 of 1 bit each: 1, then 2, 3, 4, 0, 5 none,
			// 17.
			for _, v := range []int{1, 0, 0, 0, 0, 0, 1} {
				if v == 1 {
					w.put(7, 4)
				} else {
					w.put(0, 2)
				}
			}
			w.put(0, 1) // symbol 0: 1
			w.put(1, 1) // 17: 3 zeros
			w.put(0, 3)
			w.put(1, 1) // 17 again: (3 - 2) << 3 + 3 = 11 zeros in all
			w.put(0, 3)
			w.put(0, 1) // symbol 12: 1
		}, []int{0, 12, 12, 0}, func(w *jxlBits, s int) { w.put(uint64(s/12), 1) }},
	} {
		var w jxlBits
		x.write(&w)
		for _, s := range x.symbols {
			x.writeSymbol(&w, s)
		}
		r := fieldsOf(&w)
		table, err := readCode(r, x.alphabetSize)
		if err != nil {
			t.Errorf("%s: %v", x.name, err)
			continue
		}
		if got := readSymbols(r, table, len(x.symbols)); !slices.Equal(got, x.symbols) || r.pos != w.n {
			t.Errorf("%s: read %v after %d of %d bits", x.name, got, r.pos, w.n)
		}
	}
	// Lengths 1 and 2 leave the code incomplete.
	var w jxlBits
	w.put(0, 2)
	w.put(7, 4)
	w.put(3, 3)
	w.put(3, 3)
	w.put(0, 1)
	w.put(1, 2)
	if _, err := readCode(fieldsOf(&w), 2); err != errPrefixIncomplete {
		t.Errorf("an incomplete code: %v", err)
	}
}

// TestReadHuffmanSecondLevel: a code of 292 of 300 symbols with lengths
// from 2 to 15 bits, so second-level tables under the 8-bit root, reads
// every symbol back.
func TestReadHuffmanSecondLevel(t *testing.T) {
	var multiset []int
	for range 100 {
		multiset = append(multiset, 8)
	}
	for range 100 {
		multiset = append(multiset, 9)
	}
	for range 80 {
		multiset = append(multiset, 10)
	}
	multiset = append(multiset, 2, 4, 6, 8, 9, 10, 11, 12, 13, 14, 15, 15, 0, 0, 0, 0, 0, 0, 0, 0)
	const alphabet = 300
	lengths := make([]int, alphabet) // spread over the alphabet: 7 is prime to 300
	kraft := 0
	for k, l := range multiset {
		lengths[k*7%alphabet] = l
		if l > 0 {
			kraft += 1 << (15 - l)
		}
	}
	if kraft != 1<<15 {
		t.Fatalf("Kraft sum %d", kraft)
	}
	last := 0
	for s, l := range lengths {
		if l > 0 {
			last = s
		}
	}
	// The code length code: 3 bits for 0, 8, 9, 10; 4 for the rest.
	clLengths := make([]int, codeLengthCodes)
	for _, l := range []int{0, 8, 9, 10} {
		clLengths[l] = 3
	}
	for _, l := range []int{2, 4, 6, 11, 12, 13, 14, 15} {
		clLengths[l] = 4
	}
	var w jxlBits
	w.put(0, 2) // no skip
	for _, sym := range codeLengthCodeOrder {
		// The static code of each code length code length.
		b := map[int][2]int{0: {0, 2}, 3: {2, 2}, 4: {1, 2}}[clLengths[sym]]
		w.put(uint64(b[0]), b[1])
	}
	cl := canonical(clLengths)
	for s := range last + 1 { // the lengths after the last nonzero one aren't read
		cl.put(&w, lengths[s])
	}
	code := canonical(lengths)
	var seq []int
	for k := range alphabet {
		if s := k * 113 % alphabet; lengths[s] > 0 {
			seq = append(seq, s)
		}
	}
	seq = append(seq, seq[:40]...)
	for _, s := range seq {
		code.put(&w, s)
	}
	r := fieldsOf(&w)
	table, err := readCode(r, alphabet)
	if err != nil {
		t.Fatal(err)
	}
	if len(table) <= 1<<huffmanTableBits {
		t.Fatalf("table of %d entries: no second level", len(table))
	}
	if got := readSymbols(r, table, len(seq)); !slices.Equal(got, seq) || r.pos != w.n {
		for i := range got {
			if got[i] != seq[i] {
				t.Fatalf("symbol %d: %d, want %d (%d bits)", i, got[i], seq[i], lengths[seq[i]])
			}
		}
		t.Errorf("read to bit %d of %d", r.pos, w.n)
	}
}

// TestReadANSCodesReused: a cluster's code or histogram doesn't see what
// an earlier one left in the scratch it reuses.
func TestReadANSCodesReused(t *testing.T) {
	// Prefix codes over 13 symbols. The first gives symbol 12 3 bits; the
	// second's lengths, 1, 2 and 2 for symbols 0 to 2, end at symbol 3, so
	// 12 must be 0 again, or its entry takes symbol 2's.
	var w jxlBits
	putVarLen16(&w, 12)
	putVarLen16(&w, 12)
	w.put(0, 2)                                    // 1 bit for 0, 2 for 10, 3 for 11 and 12
	for _, v := range []int{2, 2, 2, 0, 0, 0, 2} { // 1, 2, 3, 4, 0, 5, 17
		if v == 2 {
			w.put(3, 3)
		} else {
			w.put(0, 2)
		}
	}
	cl := canonical([]int{0, 2, 2, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2})
	cl.put(&w, 1)
	cl.put(&w, 17) // 3 + 6 zeros
	w.put(6, 3)
	cl.put(&w, 2)
	cl.put(&w, 3)
	cl.put(&w, 3)
	w.put(0, 2) // 1 bit for 0, 2 for 1 and 2
	w.put(7, 4)
	w.put(7, 4)
	w.put(0, 1)
	w.put(1, 1)
	w.put(1, 1)
	second := canonical([]int{1, 2, 2})
	seq := []int{2, 0, 2, 1, 0, 2, 0}
	for _, s := range seq {
		second.put(&w, s)
	}
	r := fieldsOf(&w)
	code := &ansCode{usePrefix: true, logAlphaSize: prefixMaxBits}
	readANSCodes(r, code, 2)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if got := readSymbols(r, code.huffman[1], len(seq)); !slices.Equal(got, seq) || r.pos != w.n {
		t.Errorf("the second code: %v after %d of %d bits", got, r.pos, w.n)
	}

	// ANS histograms: the first has a count at symbol 1 and the second
	// none; the third has one symbol, 3.
	w = jxlBits{}
	w.put(0, 2)
	w.put(0, 1) // shift 0
	putVarLen8(&w, 0)
	w.put(1, 7)  // log 11
	w.put(15, 4) // log 1: symbol 1
	w.put(0, 3)  // log 9
	putComplexHistogram(&w)
	w.put(1, 1) // simple
	w.put(0, 1) // one symbol
	putVarLen8(&w, 3)
	r = fieldsOf(&w)
	code = &ansCode{logAlphaSize: 5}
	readANSCodes(r, code, 3)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if want := aliasTable(t, []int32{3901, 0, 39, 39, 39, 39, 39}, 5); !slices.Equal(code.aliasTables[32:64], want) {
		t.Errorf("the second histogram's alias table differs")
	}
	if want := aliasTable(t, []int32{0, 0, 0, ansTabSize}, 5); !slices.Equal(code.aliasTables[64:], want) {
		t.Errorf("the third histogram's alias table differs")
	}
}

// TestReadANSCodesSizeWraps: libjxl keeps a prefix code's alphabet size in
// 16 bits, so 65536 symbols is a code over one, which takes no bits.
func TestReadANSCodesSizeWraps(t *testing.T) {
	var w jxlBits
	putVarLen16(&w, 65535)
	r := fieldsOf(&w)
	code := &ansCode{usePrefix: true, logAlphaSize: prefixMaxBits}
	readANSCodes(r, code, 1)
	if r.err != nil || &code.huffman[0][0] != &zeroBitCode[0] {
		t.Errorf("%v", r.err)
	}
}

// putPrefixHistograms writes the start of a stream's histograms for one
// context without LZ77: a prefix code, a literal hybrid uint.
func putPrefixHistograms(w *jxlBits) {
	w.put(0, 1)  // no LZ77
	w.put(1, 1)  // prefix codes
	w.put(15, 4) // hybrid uint split at the alphabet: tokens are values
}

// TestReadContextMap: a context map read with a fixed number of bits, or
// entropy-coded with or without move-to-front, and the maps libjxl
// refuses.
func TestReadContextMap(t *testing.T) {
	// The map 1, 1, 0, 2, 2, 0, coded with move-to-front: 1, 0, 1, 2, 0, 1.
	want := []uint8{1, 1, 0, 2, 2, 0}
	mtf := []int{1, 0, 1, 2, 0, 1}
	entropyCoded := func(useMTF bool, values []int) *jxlBits {
		var w jxlBits
		w.put(0, 1) // not simple
		w.put(map[bool]uint64{true: 1}[useMTF], 1)
		putPrefixHistograms(&w)
		putVarLen16(&w, 3) // alphabet of 4
		code := putSimpleCode(&w, 4, 0, 1, 2, 3)
		for _, v := range values {
			code.put(&w, v)
		}
		return &w
	}
	var simple jxlBits
	simple.put(1, 1) // simple
	simple.put(2, 2) // 2 bits per context
	for _, v := range want {
		simple.put(uint64(v), 2)
	}
	for _, x := range []struct {
		name string
		w    *jxlBits
		want []uint8
	}{
		{"simple", &simple, want},
		{"move-to-front", entropyCoded(true, mtf), want},
		{"entropy-coded", entropyCoded(false, mtf), []uint8{1, 0, 1, 2, 0, 1}},
	} {
		got := make([]uint8, len(x.want))
		r := fieldsOf(x.w)
		if n := readContextMap(r, got, 0); r.err != nil || !slices.Equal(got, x.want) || n != 3 || r.pos != x.w.n {
			t.Errorf("%s: %v, %d clusters, after %d of %d bits, %v", x.name, got, n, r.pos, x.w.n, r.err)
		}
	}

	// Cluster 1 unused.
	var unused jxlBits
	unused.put(1, 1)
	unused.put(2, 2)
	unused.put(0, 2)
	unused.put(2, 2)
	r := fieldsOf(&unused)
	if readContextMap(r, make([]uint8, 2), 0); r.err == nil {
		t.Error("a map leaving cluster 1 unused accepted")
	}
	// LZ77 in a map of two contexts.
	var lz jxlBits
	lz.put(0, 2) // not simple, no MTF
	lz.put(1, 1) // LZ77
	lz.put(0, 4)
	lz.put(8, 4)
	r = fieldsOf(&lz)
	if readContextMap(r, make([]uint8, 2), 0); r.err == nil || !strings.Contains(r.err.Error(), "LZ77") {
		t.Errorf("LZ77 in a map of two: %v", r.err)
	}
}

// ansEncode encodes symbols with rANS for an alias table, as libjxl's
// encoder does (enc_ans.cc), from the last symbol to the first, starting
// from the final state. It returns the initial state and, for each symbol,
// the 16 bits the decoder reads after it, or -1.
func ansEncode(table []aliasEntry, logAlphaSize uint32, symbols []uint32) (uint32, []int) {
	logEntry := ansLogTabSize - logAlphaSize
	slot := map[[2]uint32]uint32{} // (symbol, offset) → slot
	freq := map[uint32]uint32{}
	for i := uint32(0); i < ansTabSize; i++ {
		s, o, f := aliasLookup(table, i, logEntry, 1<<logEntry-1)
		slot[[2]uint32{s, o}], freq[s] = i, f
	}
	y := uint32(ansSignature << 16)
	chunks := make([]int, len(symbols))
	for i := len(symbols) - 1; i >= 0; i-- {
		s := symbols[i]
		f := freq[s]
		chunks[i] = -1
		if uint64(y) >= uint64(f)<<20 {
			chunks[i] = int(y & 0xFFFF)
			y >>= 16
		}
		y = (y/f)<<ansLogTabSize + slot[[2]uint32{s, y % f}]
	}
	return y, chunks
}

// putANSHistograms writes a stream's histograms for one context without
// LZ77, as ANS of 32 slots with literal tokens, and returns the alias
// table the histogram makes.
func putANSHistograms(t *testing.T, w *jxlBits, histogram func(*jxlBits), counts []int32) []aliasEntry {
	w.put(0, 1) // no LZ77
	w.put(0, 1) // ANS
	w.put(0, 2) // log alpha size 5
	w.put(5, 3) // hybrid uint split at the alphabet
	histogram(w)
	return aliasTable(t, counts, 5)
}

// putANSStream writes an ANS stream of symbols with literal tokens.
func putANSStream(w *jxlBits, state uint32, chunks []int) {
	w.put(uint64(state), 32)
	for _, c := range chunks {
		if c >= 0 {
			w.put(uint64(c), 16)
		}
	}
}

// TestANSStream: an ANS stream reads its symbols back and ends in its
// initial state; a stream that doesn't is refused.
func TestANSStream(t *testing.T) {
	counts := []int32{3901, 0, 39, 39, 39, 39, 39}
	symbols := []uint32{0, 2, 0, 0, 6, 3, 0, 4, 5, 0, 0, 2, 2, 6, 0, 0, 0, 0, 0, 0, 3}
	for _, corrupt := range []bool{false, true} {
		var w jxlBits
		table := putANSHistograms(t, &w, putComplexHistogram, counts)
		state, chunks := ansEncode(table, 5, symbols)
		if corrupt {
			state ^= 1 << 20
		}
		putANSStream(&w, state, chunks)
		r := fieldsOf(&w)
		code, contextMap := readHistograms(r, 1, false, 0)
		if r.err != nil {
			t.Fatal(r.err)
		}
		s := newANSReader(r, code)
		var got []uint32
		for range symbols {
			got = append(got, s.readHybridUint(r, 0, contextMap))
		}
		if corrupt {
			if s.finalState() {
				t.Errorf("a corrupt stream ends in state %#x", s.state)
			}
			continue
		}
		if !slices.Equal(got, symbols) || !s.finalState() || r.pos != w.n || r.short {
			t.Errorf("read %v ending in %#x after %d of %d bits", got, s.state, r.pos, w.n)
		}
	}

	// An ANS-coded context map whose stream doesn't end in its initial
	// state is refused.
	for _, corrupt := range []bool{false, true} {
		var w jxlBits
		w.put(0, 2) // not simple, no MTF
		flat := flat(3)
		table := putANSHistograms(t, &w, func(w *jxlBits) {
			w.put(0, 1)
			w.put(1, 1)
			putVarLen8(w, 2)
		}, flat)
		want := []uint8{0, 2, 2, 1, 0, 1}
		syms := make([]uint32, len(want))
		for i, v := range want {
			syms[i] = uint32(v)
		}
		state, chunks := ansEncode(table, 5, syms)
		if corrupt {
			state ^= 1 << 18
		}
		putANSStream(&w, state, chunks)
		r := fieldsOf(&w)
		got := make([]uint8, len(want))
		n := readContextMap(r, got, 0)
		if corrupt {
			if r.err == nil {
				t.Errorf("a context map ending in the wrong state: %v", got)
			}
		} else if r.err != nil || !slices.Equal(got, want) || n != 3 {
			t.Errorf("ANS context map: %v, %d clusters, %v", got, n, r.err)
		}
	}
}

// putLZ77Histograms writes a stream's histograms for one context with
// LZ77 (minimum symbol 224, minimum length 3, lengths in a hybrid uint of
// split exponent lengthSplit), the distance context in a cluster of its
// own whose hybrid uint has split exponent distSplit (15: literal).
func putLZ77Histograms(w *jxlBits, lengthSplit, distSplit uint64) {
	w.put(1, 1) // LZ77
	w.put(0, 2) // minimum symbol 224
	w.put(0, 2) // minimum length 3
	w.put(lengthSplit, 4)
	w.put(1, 1) // a simple context map, 1 bit per context: 0, 1
	w.put(1, 2)
	w.put(0, 1)
	w.put(1, 1)
	w.put(1, 1) // prefix codes
	w.put(15, 4)
	w.put(distSplit, 4)
}

// readValues reads n values of context 0.
func readValues(r *jxlFields, s *ansReader, contextMap []uint8, n int) []uint32 {
	var got []uint32
	for range n {
		got = append(got, s.readHybridUint(r, 0, contextMap))
		if r.err != nil {
			break
		}
	}
	return got
}

// TestLZ77: LZ77 copies repeat earlier values, at the distance coded, from
// zeros at the start, and through the window of 2^20 values.
func TestLZ77(t *testing.T) {
	// 5, 7, a copy of 5 at distance 2, 9: 5 7 5 7 5 7 5 9.
	var w jxlBits
	putLZ77Histograms(&w, 8, 15)
	putVarLen16(&w, 299) // literals and lengths: 300 symbols
	putVarLen16(&w, 1)   // distances: 2
	w.put(1, 2)          // a simple code of 1, 2, 3, 3 bits: 5, 7, 9, 226
	w.put(3, 2)
	for _, s := range []uint64{5, 7, 9, 226} {
		w.put(s, 9)
	}
	w.put(1, 1)
	putSimpleCode(&w, 2, 1) // distance code 1, no bits: distance 2
	w.put(0, 1)             // 5
	w.put(1, 2)             // 7
	w.put(7, 3)             // 226: length 226 - 224 + 3
	w.put(3, 3)             // 9
	r := fieldsOf(&w)
	code, contextMap := readHistograms(r, 1, false, 0)
	if r.err != nil {
		t.Fatal(r.err)
	}
	s := newANSReader(r, code)
	if got := readValues(r, &s, contextMap, 8); !slices.Equal(got, []uint32{5, 7, 5, 7, 5, 7, 5, 9}) || r.err != nil || r.pos != w.n {
		t.Errorf("copy at distance 2: %v after %d of %d bits, %v", got, r.pos, w.n, r.err)
	}

	// A copy before any value copies zeros, also when an earlier stream
	// of the walk wrote the window; distance code 3 is distance 4.
	zeros := func() *jxlBits {
		var w jxlBits
		putLZ77Histograms(&w, 8, 15)
		putVarLen16(&w, 299)
		putVarLen16(&w, 3)
		lit := putSimpleCode(&w, 300, 5, 7, 9, 224)
		d := putSimpleCode(&w, 4, 3)
		lit.put(&w, 224) // length 3
		d.put(&w, 3)
		for _, v := range []int{5, 7, 9, 224} {
			lit.put(&w, v)
		}
		d.put(&w, 3)
		return &w
	}
	for _, es := range []*entropyScratch{nil, r.es} { // a new window, the one 5 7 5 7 ... wrote
		w := zeros()
		r := fieldsOf(w)
		r.es = es
		code, contextMap := readHistograms(r, 1, false, 0)
		if r.err != nil {
			t.Fatal(r.err)
		}
		s := newANSReader(r, code)
		want := []uint32{0, 0, 0, 5, 7, 9, 0, 5, 7}
		if got := readValues(r, &s, contextMap, len(want)); !slices.Equal(got, want) || r.err != nil || r.pos != w.n {
			t.Errorf("window reused %v: %v after %d of %d bits, %v", es != nil, got, r.pos, w.n, r.err)
		}
	}

	// 9, 5, then 9 5 9 5 ... to 2^20 + 1 values, then a copy from farther
	// than the window: it starts 2^20 back, at value 1 (5), not at the
	// first value (9), whose slot the last value took.
	w = jxlBits{}
	putLZ77Histograms(&w, 0, 0) // hybrid uints of split exponent 0
	putVarLen16(&w, 244)
	putVarLen16(&w, 21)
	lit := putSimpleCode(&w, 245, 5, 9, 224, 244)
	d := putSimpleCode(&w, 22, 1, 21)
	lit.put(&w, 9)
	lit.put(&w, 5)
	lit.put(&w, 244)   // length 2^19 + raw + 3
	w.put(1<<19-4, 19) //   = 2^20 - 1
	d.put(&w, 1)       // distance 1 + 1
	lit.put(&w, 224)   // length 3
	d.put(&w, 21)      // distance 2^20 + 1, from 2^20 + 1 values
	w.put(0, 20)
	r = fieldsOf(&w)
	code, contextMap = readHistograms(r, 1, false, 0)
	if r.err != nil {
		t.Fatal(r.err)
	}
	s = newANSReader(r, code)
	got := readValues(r, &s, contextMap, 1<<20+4)
	for i, v := range got[:1<<20+1] {
		if want := []uint32{9, 5}[i%2]; v != want {
			t.Fatalf("value %d: %d, want %d", i, v, want)
		}
	}
	if tail := got[1<<20+1:]; !slices.Equal(tail, []uint32{5, 9, 5}) || r.err != nil || r.pos != w.n {
		t.Errorf("a copy from past the window: %v after %d of %d bits, %v", tail, r.pos, w.n, r.err)
	}
	for i, c := range s.window {
		if c == nil {
			t.Errorf("window chunk %d not taken", i)
			break
		}
	}

	// A length that wraps past 2^32 is refused.
	w = jxlBits{}
	putLZ77Histograms(&w, 0, 15)
	putVarLen16(&w, 256)
	putVarLen16(&w, 0)
	lit = putSimpleCode(&w, 257, 5, 256)
	lit.put(&w, 256)   // length token 32: 2^31 + 31 raw bits
	w.put(1<<31-1, 31) //   = 2^32 - 1, plus 3
	r = fieldsOf(&w)
	code, contextMap = readHistograms(r, 1, false, 0)
	if r.err != nil {
		t.Fatal(r.err)
	}
	s = newANSReader(r, code)
	if s.readHybridUint(r, 0, contextMap); r.err == nil {
		t.Error("a wrapped length accepted")
	}
}

// TestICCVarInt: DecodeVarInt's 10-byte rule: the 10th byte gives bit 63
// only, and ends the varint.
func TestICCVarInt(t *testing.T) {
	nines := []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	for _, x := range []struct {
		name string
		b    []byte
		want uint64
		pos  int
		ok   bool
	}{
		{"one byte", []byte{0x05, 0x80}, 5, 1, true},
		{"two bytes", []byte{0xE8, 0x07}, 1000, 2, true},
		{"nine bytes", append(slices.Clone(nines[:8]), 0x7F), 1<<63 - 1, 9, true},
		{"ten bytes", append(slices.Clone(nines), 0x01), 1<<64 - 1, 10, true},
		{"a 10th byte over bit 63", append(slices.Clone(nines), 0x02), 0, 0, false},
		{"a 10th byte that continues", append(slices.Clone(nines), 0x81), 0, 0, false},
		{"past the size", []byte{0x80, 0x80}, 0, 0, false},
	} {
		pos := 0
		v, ok := iccVarInt(x.b, len(x.b), &pos)
		if ok != x.ok || ok && (v != x.want || pos != x.pos) {
			t.Errorf("%s: %d at %d, %v", x.name, v, pos, ok)
		}
	}
	// The sizes: the profile at most 2^28, both in 32 bits, the commands
	// within the buffer. Real buffers hold at most 1024 bytes, which the
	// 32-bit check on the commands can't reach: a buffer of 2^40 here.
	for _, x := range []struct {
		name     string
		preamble []byte
		ok       bool
	}{
		{"a profile of 2^28", []byte{0x80, 0x80, 0x80, 0x80, 0x01, 0}, true},
		{"a profile of 2^28 + 1", []byte{0x81, 0x80, 0x80, 0x80, 0x01, 0}, false},
		{"a profile of 2^32", []byte{0x80, 0x80, 0x80, 0x80, 0x10, 0}, false},
		{"commands of 2^32 - 1", []byte{1, 0xFF, 0xFF, 0xFF, 0xFF, 0x0F}, true},
		{"commands of 2^32", []byte{1, 0x80, 0x80, 0x80, 0x80, 0x10}, false},
	} {
		r := &jxlFields{}
		pre := make([]byte, iccPreambleSize)
		copy(pre, x.preamble)
		checkICCPreamble(r, pre, 1<<40, 21)
		if (r.err == nil) != x.ok {
			t.Errorf("%s: %v", x.name, r.err)
		}
	}
}

// TestICCContext: ICCANSContext's kinds of bytes.
func TestICCContext(t *testing.T) {
	for _, x := range []struct {
		i      int
		b1, b2 uint8
		want   int
	}{
		{0, 'a', 'a', 0},
		{128, 'a', 'a', 0},
		{129, 'a', 'Z', 1},
		{129, '7', ',', 1 + 1 + 8},
		{129, 0, 3, 1 + 2 + 16},
		{129, 1, 250, 1 + 3 + 24},
		{129, 15, 200, 1 + 4 + 32},
		{129, 241, 'q', 1 + 5},
		{129, 255, '.', 1 + 6 + 8},
		{129, 128, 16, 1 + 7 + 32},
	} {
		if got := iccContext(x.i, x.b1, x.b2); got != x.want {
			t.Errorf("byte %d after %d, %d: context %d, want %d", x.i, x.b2, x.b1, got, x.want)
		}
	}
}
