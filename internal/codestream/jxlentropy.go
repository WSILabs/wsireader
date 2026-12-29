package codestream

import (
	"errors"
	mathbits "math/bits"
	"slices"
)

// This file is JPEG XL's entropy decoder, ported from libjxl 0.12
// (lib/jxl/dec_ans.h, dec_ans.cc, ans_common.h, ans_common.cc,
// ans_params.h, dec_huffman.h, dec_huffman.cc, huffman_table.cc,
// dec_context_map.cc, inverse_mtf-inl.h; BSD 3-Clause,
// third_party/libjxl/LICENSE). ReadJXLHeader needs it for the two parts of
// the headers that are entropy-coded without a byte length: an embedded ICC
// profile and a permuted table of contents. It reads symbols only: it keeps
// what a later symbol depends on (the LZ77 window) and refuses what libjxl
// refuses, in the same places.
//
// A stream starts with its histograms (readHistograms): LZ77 parameters, a
// context map grouping the stream's contexts into clusters, then for each
// cluster either an ANS histogram or a prefix (Huffman) code, and a hybrid
// uint configuration splitting each token into high bits and raw low bits.
//
// A prefix code over 2^15 symbols takes a table of 132 KB and as little as
// 11 bytes of input (#161), and a walk can read an entropy code for every
// frame. So the codes don't allocate their own buffers: one entropyScratch
// per walk holds them, and each code reuses them in turn, growing them
// when it needs more.

// entropyScratch is the memory one walk's entropy codes share. One code is
// in use at a time: a context map's own code is done with before the code
// it maps reads its histograms, the ICC stream's before the first frame's,
// each frame's before the next frame's. So a walk allocates what its
// costliest code needs, whatever its number of frames.
type entropyScratch struct {
	codeLengths []uint8       // one prefix code's lengths
	sorted      []uint16      // its symbols, by code length
	tables      []huffmanCode // the prefix code tables of a code's clusters
	alias       []aliasEntry  // the ANS alias tables of a code's clusters
	counts      [maxHistogram]int32
	// A stream's code, its context map's, and that one's: a context map of
	// two contexts can't use LZ77, so has no context map of its own.
	codes  [3]ansCode
	window lz77Window
}

// scratch is the walk's entropyScratch, allocated by its first entropy
// code.
func (r *jxlFields) scratch() *entropyScratch {
	if r.es == nil {
		r.es = new(entropyScratch)
	}
	return r.es
}

// grow returns s resized to n, reallocated only when its capacity is
// short: to at least twice it, so a walk allocates at most twice the
// largest size it needs. The contents are left as they were.
func grow[T any](s []T, n int) []T {
	if cap(s) < n {
		return make([]T, n, max(n, 2*cap(s)))
	}
	return s[:n]
}

// Entropy coder parameters (ans_params.h).
const (
	ansLogTabSize      = 12
	ansTabSize         = 1 << ansLogTabSize
	ansMaxAlphabetSize = 256
	prefixMaxBits      = 15
	ansSignature       = 0x13    // the initial and final ANS state, over 16 bits
	maxHistogram       = 255 + 3 // the most counts ReadHistogram reads
)

// hybridUint is HybridUintConfig (dec_ans.h): a token below splitToken is
// its value; a larger one carries the value's bit count and its
// msbInToken bits below the leading one and lsbInToken lowest bits, and the
// bits between are read raw.
type hybridUint struct {
	splitExponent, splitToken, msbInToken, lsbInToken uint32
}

func newHybridUint(splitExponent, msbInToken, lsbInToken uint32) hybridUint {
	return hybridUint{splitExponent, 1 << splitExponent, msbInToken, lsbInToken}
}

// value reads the raw bits a token leaves out and returns the value
// (ANSSymbolReader::ReadHybridUintConfig).
func (c hybridUint) value(r *bitReader, token uint32) uint32 {
	if token < c.splitToken {
		return token
	}
	inToken := c.msbInToken + c.lsbInToken
	nbits := c.splitExponent - inToken + (token-c.splitToken)>>inToken
	// libjxl keeps the low 5 bits of a longer count, without an error.
	nbits &= 31
	low := uint64(token & (1<<c.lsbInToken - 1))
	t := uint64(token >> c.lsbInToken)
	raw := r.peek(int(nbits))
	r.consume(int(nbits))
	v := ((uint64(1)<<c.msbInToken|t&(1<<c.msbInToken-1))<<nbits|raw)<<c.lsbInToken | low
	return uint32(v)
}

// readUintConfig reads a hybridUint for an alphabet of 2^logAlphaSize
// (DecodeUintConfig in dec_ans.cc).
func readUintConfig(r *jxlFields, logAlphaSize uint32) hybridUint {
	split := uint32(r.read(ceilLog2(logAlphaSize + 1)))
	var msb, lsb uint32
	if split != logAlphaSize { // otherwise msb and lsb don't matter
		msb = uint32(r.read(ceilLog2(split + 1)))
		if msb > split {
			r.fail("hybrid uint with %d of %d bits in the token", msb, split)
			return hybridUint{}
		}
		lsb = uint32(r.read(ceilLog2(split - msb + 1)))
	}
	if msb+lsb > split {
		r.fail("hybrid uint with %d+%d of %d bits in the token", msb, lsb, split)
		return hybridUint{}
	}
	return newHybridUint(split, msb, lsb)
}

// ceilLog2 is CeilLog2Nonzero (base/bits.h): 0 for 1.
func ceilLog2(x uint32) int { return mathbits.Len32(x - 1) }

// lz77Params is LZ77Params (dec_ans.h): a token at or above minSymbol
// copies minLength or more earlier values, at a distance read from the
// distance context's cluster.
type lz77Params struct {
	enabled              bool
	minSymbol, minLength uint32
	length               hybridUint
	distanceCluster      uint32 // nonserialized_distance_context
}

// The LZ77 window (dec_ans.h): a copy reaches at most 2^20 values back.
//
// libjxl also maps distance codes below 120 to special distances
// (kSpecialDistances) when its reader is given a distance multiplier, an
// image width, which only Modular image data passes. Every stream the walk
// reads has none, so a distance code d is d + 1.
const (
	lz77WindowSize = 1 << 20
	lz77WindowMask = lz77WindowSize - 1
	lz77Chunk      = 1 << 12 // values per chunk of the window
)

// lz77Window holds the last 2^20 values of a stream, in chunks allocated
// as the stream reaches them: a small stream never takes the 4 MiB libjxl
// allocates up front, and a walk takes each chunk once.
type lz77Window [lz77WindowSize / lz77Chunk]*[lz77Chunk]uint32

// aliasEntry is AliasTable::Entry (ans_common.h). Each entry covers
// entrySize consecutive ANS slots: the first cutoff belong to the entry's
// own symbol, the rest to rightValue, whose slots before this entry number
// offsets1 + cutoff.
type aliasEntry struct {
	cutoff, rightValue             uint8
	freq0, offsets1, freq1XorFreq0 uint16
}

// aliasLookup maps an ANS slot to its symbol, the slot's rank among the
// symbol's slots, and the symbol's frequency (AliasTable::Lookup).
func aliasLookup(table []aliasEntry, slot, logEntrySize, entrySizeMinus1 uint32) (symbol, offset, freq uint32) {
	i := slot >> logEntrySize
	pos := slot & entrySizeMinus1
	e := table[i]
	if pos >= uint32(e.cutoff) {
		return uint32(e.rightValue), uint32(e.offsets1) + pos, uint32(e.freq0 ^ e.freq1XorFreq0)
	}
	return i, pos, uint32(e.freq0)
}

// initAliasTable fills a, 2^logAlphaSize entries, for a distribution
// summing to 2^12 (InitAliasTable in ans_common.cc). Overfull entries give
// their excess slots to underfull ones, both taken from the top of a stack.
func initAliasTable(r *jxlFields, dist []int32, logAlphaSize uint32, a []aliasEntry) {
	const rng = ansTabSize
	tableSize := 1 << logAlphaSize
	clear(a[:tableSize]) // a is reused from an earlier code
	for len(dist) > 0 && dist[len(dist)-1] == 0 {
		dist = dist[:len(dist)-1]
	}
	placeholder := [1]int32{rng}
	if len(dist) == 0 { // an empty alphabet: one placeholder symbol
		dist = placeholder[:]
	}
	if len(dist) > tableSize {
		r.fail("ANS histogram of %d symbols for %d", len(dist), tableSize)
		return
	}
	entrySize := uint32(rng >> logAlphaSize)
	single, sum := -1, 0
	for sym, v := range dist {
		sum += int(v)
		if v == ansTabSize {
			if single != -1 {
				r.fail("ANS histogram with two symbols of every slot")
				return
			}
			single = sym
		}
	}
	if sum != rng {
		r.fail("ANS histogram summing to %d", sum)
		return
	}
	// One symbol: every slot is its own, so decoding it leaves the state as
	// it was.
	if single != -1 {
		for i := range tableSize {
			a[i] = aliasEntry{rightValue: uint8(single), offsets1: uint16(entrySize * uint32(i)), freq1XorFreq0: ansTabSize}
		}
		return
	}
	// The stacks, in arrays: an entry is on at most one at a time.
	var underfullAt, overfullAt [ansMaxAlphabetSize]uint32
	underfull, overfull := underfullAt[:0], overfullAt[:0]
	var cutoffsAt [ansMaxAlphabetSize]uint32
	cutoffs := cutoffsAt[:tableSize]
	for i, v := range dist {
		cutoffs[i] = uint32(v)
		if cutoffs[i] > entrySize {
			overfull = append(overfull, uint32(i))
		} else if cutoffs[i] < entrySize {
			underfull = append(underfull, uint32(i))
		}
	}
	for i := len(dist); i < tableSize; i++ {
		underfull = append(underfull, uint32(i))
	}
	for len(overfull) > 0 {
		o := overfull[len(overfull)-1]
		overfull = overfull[:len(overfull)-1]
		if len(underfull) == 0 {
			r.fail("ANS alias table overfull")
			return
		}
		u := underfull[len(underfull)-1]
		underfull = underfull[:len(underfull)-1]
		cutoffs[o] -= entrySize - cutoffs[u]
		// The slots after u's cutoff are the last of o's.
		a[u].rightValue = uint8(o)
		a[u].offsets1 = uint16(cutoffs[o])
		if cutoffs[o] < entrySize {
			underfull = append(underfull, o)
		} else if cutoffs[o] > entrySize {
			overfull = append(overfull, o)
		}
	}
	for i := range tableSize {
		if cutoffs[i] == entrySize {
			a[i].rightValue, a[i].offsets1, a[i].cutoff = uint8(i), 0, 0
		} else {
			a[i].offsets1 -= uint16(cutoffs[i])
			a[i].cutoff = uint8(cutoffs[i])
		}
		var freq0, freq1 int32
		if i < len(dist) {
			freq0 = dist[i]
		}
		if i1 := int(a[i].rightValue); i1 < len(dist) {
			freq1 = dist[i1]
		}
		a[i].freq0 = uint16(freq0)
		a[i].freq1XorFreq0 = uint16(freq1 ^ freq0)
	}
}

// flatHistogram is CreateFlatHistogram (ans_common.h): it fills counts
// with counts summing to total, the larger ones first, and returns it.
func flatHistogram(counts []int32, total int32) []int32 {
	n := int32(len(counts))
	for i := range counts {
		counts[i] = total / n
		if int32(i) < total%n {
			counts[i]++
		}
	}
	return counts
}

// decodeVarLenUint8 reads a number up to 255 (DecodeVarLenUint8 in
// dec_ans.cc).
func decodeVarLenUint8(r *jxlFields) int {
	if r.read(1) == 0 {
		return 0
	}
	n := int(r.read(3))
	if n == 0 {
		return 1
	}
	return int(r.read(n)) + 1<<n
}

// decodeVarLenUint16 reads a number up to 65535 (DecodeVarLenUint16).
func decodeVarLenUint16(r *jxlFields) int {
	if r.read(1) == 0 {
		return 0
	}
	n := int(r.read(4))
	if n == 0 {
		return 1
	}
	return int(r.read(n)) + 1<<n
}

// histogramLogCodes is the prefix code of a histogram's log counts
// (ReadHistogram in dec_ans.cc), indexed by the next 7 bits: the bits it
// uses and the log count plus 1. Log count 12 is a run of the previous
// count.
var histogramLogCodes = [128][2]uint8{
	{3, 10}, {7, 12}, {3, 7}, {4, 3}, {3, 6}, {3, 8}, {3, 9}, {4, 5},
	{3, 10}, {4, 4}, {3, 7}, {4, 1}, {3, 6}, {3, 8}, {3, 9}, {4, 2},
	{3, 10}, {5, 0}, {3, 7}, {4, 3}, {3, 6}, {3, 8}, {3, 9}, {4, 5},
	{3, 10}, {4, 4}, {3, 7}, {4, 1}, {3, 6}, {3, 8}, {3, 9}, {4, 2},
	{3, 10}, {6, 11}, {3, 7}, {4, 3}, {3, 6}, {3, 8}, {3, 9}, {4, 5},
	{3, 10}, {4, 4}, {3, 7}, {4, 1}, {3, 6}, {3, 8}, {3, 9}, {4, 2},
	{3, 10}, {5, 0}, {3, 7}, {4, 3}, {3, 6}, {3, 8}, {3, 9}, {4, 5},
	{3, 10}, {4, 4}, {3, 7}, {4, 1}, {3, 6}, {3, 8}, {3, 9}, {4, 2},
	{3, 10}, {7, 13}, {3, 7}, {4, 3}, {3, 6}, {3, 8}, {3, 9}, {4, 5},
	{3, 10}, {4, 4}, {3, 7}, {4, 1}, {3, 6}, {3, 8}, {3, 9}, {4, 2},
	{3, 10}, {5, 0}, {3, 7}, {4, 3}, {3, 6}, {3, 8}, {3, 9}, {4, 5},
	{3, 10}, {4, 4}, {3, 7}, {4, 1}, {3, 6}, {3, 8}, {3, 9}, {4, 2},
	{3, 10}, {6, 11}, {3, 7}, {4, 3}, {3, 6}, {3, 8}, {3, 9}, {4, 5},
	{3, 10}, {4, 4}, {3, 7}, {4, 1}, {3, 6}, {3, 8}, {3, 9}, {4, 2},
	{3, 10}, {5, 0}, {3, 7}, {4, 3}, {3, 6}, {3, 8}, {3, 9}, {4, 5},
	{3, 10}, {4, 4}, {3, 7}, {4, 1}, {3, 6}, {3, 8}, {3, 9}, {4, 2},
}

// readHistogram reads an ANS histogram's counts, summing to 2^12
// (ReadHistogram in dec_ans.cc): one or two symbols, a flat histogram, or
// each count's log and its top bits, one count left out to make the sum.
// The counts are in the walk's scratch, until the next histogram.
func readHistogram(r *jxlFields) []int32 {
	const rng = ansTabSize
	buf := r.scratch().counts[:]
	if r.bool() { // simple: one or two symbols
		var symbols [2]int
		maxSymbol := 0
		n := int(r.read(1)) + 1
		for i := range n {
			symbols[i] = decodeVarLenUint8(r)
			maxSymbol = max(maxSymbol, symbols[i])
		}
		counts := buf[:maxSymbol+1]
		clear(counts)
		if n == 1 {
			counts[symbols[0]] = rng
			return counts
		}
		if symbols[0] == symbols[1] {
			r.fail("ANS histogram naming symbol %d twice", symbols[0])
			return nil
		}
		counts[symbols[0]] = int32(r.read(ansLogTabSize))
		counts[symbols[1]] = rng - counts[symbols[0]]
		return counts
	}
	if r.bool() { // flat
		return flatHistogram(buf[:decodeVarLenUint8(r)+1], rng)
	}
	// The precision of the counts: a unary length of at most 3, then that
	// many bits.
	const upperBoundLog = 3 // FloorLog2Nonzero(ANS_LOG_TAB_SIZE + 1)
	log := 0
	for ; log < upperBoundLog && r.read(1) == 1; log++ {
	}
	shift := int(r.read(log)|1<<log) - 1
	if shift > ansLogTabSize+1 {
		r.fail("ANS histogram shift %d", shift)
		return nil
	}
	length := decodeVarLenUint8(r) + 3
	counts := buf[:length]
	clear(counts)
	var logCounts [maxHistogram]int
	var same [maxHistogram]int // the length of a run starting here
	omitLog, omitPos := -1, -1
	for i := 0; i < length; i++ {
		c := histogramLogCodes[r.peek(7)]
		r.consume(int(c[0]))
		logCounts[i] = int(c[1]) - 1
		if logCounts[i] == ansLogTabSize {
			run := decodeVarLenUint8(r)
			same[i] = run + 5
			i += run + 3
			continue
		}
		if logCounts[i] > omitLog {
			omitLog, omitPos = logCounts[i], i
		}
	}
	// The left-out count is the first of the largest log, which a run can't
	// copy.
	if omitPos < 0 || omitPos+1 < length && logCounts[omitPos+1] == ansLogTabSize {
		r.fail("ANS histogram without a count to leave out")
		return nil
	}
	var prev, total int32
	numSame := 0
	for i := range length {
		if same[i] != 0 {
			numSame = same[i] - 1
			prev = 0
			if i > 0 {
				prev = counts[i-1]
			}
		}
		if numSame > 0 {
			counts[i] = prev
			numSame--
		} else {
			code := logCounts[i]
			if i == omitPos || code < 0 {
				continue
			}
			if shift == 0 || code == 0 {
				counts[i] = 1 << code
			} else {
				n := populationCountPrecision(code, shift)
				counts[i] = 1<<code + int32(r.read(n))<<(code-n)
			}
		}
		total += counts[i]
	}
	counts[omitPos] = rng - total
	if counts[omitPos] <= 0 {
		r.fail("ANS histogram counts summing to %d", total)
		return nil
	}
	return counts
}

// populationCountPrecision is how many top bits of a count whose log is
// logCount are stored (GetPopulationCountPrecision in ans_common.h).
func populationCountPrecision(logCount, shift int) int {
	return max(min(logCount, shift-(ansLogTabSize-logCount)>>1), 0)
}

// huffmanCode is a prefix code table entry (HuffmanCode in
// huffman_table.h): a symbol and the bits its code uses, or in the root
// table, for a code longer than its 8 bits, the second-level table's bits
// (plus 8) and its distance from the entry.
type huffmanCode struct {
	bits  uint8
	value uint16
}

// huffmanTableBits is kHuffmanTableBits (dec_huffman.h): the root table
// takes 8 bits.
const huffmanTableBits = 8

// zeroBitCode is the table of a prefix code over one symbol, 0, which takes
// no bits.
var zeroBitCode [1 << huffmanTableBits]huffmanCode

// readHuffmanSymbol reads a symbol (HuffmanDecodingData::ReadSymbol).
func readHuffmanSymbol(r *bitReader, table []huffmanCode) uint32 {
	i := int(r.peek(huffmanTableBits))
	if n := int(table[i].bits); n > huffmanTableBits {
		r.consume(huffmanTableBits)
		i += int(table[i].value)
		i += int(r.peek(n - huffmanTableBits))
	}
	r.consume(int(table[i].bits))
	return uint32(table[i].value)
}

// Code length codes (dec_huffman.cc).
const (
	codeLengthCodes      = 18
	defaultCodeLength    = 8
	codeLengthRepeatCode = 16
)

var codeLengthCodeOrder = [codeLengthCodes]uint8{1, 2, 3, 4, 0, 5, 17, 6, 16, 7, 8, 9, 10, 11, 12, 13, 14, 15}

// codeLengthCodeLengths is the static prefix code of the code length
// code's lengths, indexed by the next 4 bits.
var codeLengthCodeLengths = [16]huffmanCode{
	{2, 0}, {2, 4}, {2, 3}, {3, 2}, {2, 0}, {2, 4}, {2, 3}, {4, 1},
	{2, 0}, {2, 4}, {2, 3}, {3, 2}, {2, 0}, {2, 4}, {2, 3}, {4, 5},
}

// Why libjxl refuses a prefix code (dec_huffman.cc).
var (
	errPrefixAlphabet       = errors.New("an alphabet over 2^15 symbols")
	errPrefixSymbolOutside  = errors.New("a symbol outside the alphabet")
	errPrefixSymbolTwice    = errors.New("a symbol listed twice")
	errPrefixCodeLengthCode = errors.New("an incomplete code length code")
	errPrefixRepeat         = errors.New("a repeat past the alphabet")
	errPrefixIncomplete     = errors.New("code lengths that don't make a complete code")
	errPrefixTable          = errors.New("a table larger than libjxl's buffer")
)

// readHuffmanCode reads a prefix code over alphabetSize symbols
// (HuffmanDecodingData::ReadFromBitStream) into table, which holds
// alphabetSize + 376 entries, as libjxl's buffer: a simple code of up to
// four symbols, or the code lengths, coded with a code length code. It
// returns the size of the table built, or why libjxl refuses the code.
func readHuffmanCode(r *jxlFields, alphabetSize int, table []huffmanCode) (int, error) {
	if alphabetSize > 1<<prefixMaxBits {
		return 0, errPrefixAlphabet
	}
	// libjxl builds into a new buffer, of zeros.
	clear(table)
	// 1 for a simple code; else how many code length code lengths are
	// skipped (0, 2 or 3).
	simpleOrSkip := int(r.read(2))
	if simpleOrSkip == 1 {
		return 1 << huffmanTableBits, readSimpleCode(r, alphabetSize, table[:1<<huffmanTableBits])
	}
	var clLengths [codeLengthCodes]uint8
	space, numCodes := 32, 0
	for i := simpleOrSkip; i < codeLengthCodes && space > 0; i++ {
		c := codeLengthCodeLengths[r.peek(4)]
		r.consume(int(c.bits))
		v := uint8(c.value)
		clLengths[codeLengthCodeOrder[i]] = v
		if v != 0 {
			space -= 32 >> v
			numCodes++
		}
	}
	if numCodes != 1 && space != 0 {
		return 0, errPrefixCodeLengthCode
	}
	sc := r.scratch()
	codeLengths := grow(sc.codeLengths, alphabetSize)
	sc.codeLengths = codeLengths
	clear(codeLengths)
	sc.sorted = grow(sc.sorted, max(alphabetSize, codeLengthCodes))
	if err := readCodeLengths(r, &clLengths, codeLengths, sc.sorted); err != nil {
		return 0, err
	}
	var counts [prefixMaxBits + 1]uint16
	for _, l := range codeLengths {
		counts[l]++
	}
	n := buildHuffmanTable(table, huffmanTableBits, codeLengths, &counts, sc.sorted)
	if n == 0 {
		return 0, errPrefixTable
	}
	return n, nil
}

// readCodeLengths reads each symbol's code length with the code length
// code: lengths 0 to 15, 16 to repeat the previous nonzero length and 17 to
// repeat 0, 3 or more times (ReadHuffmanCodeLengths in dec_huffman.cc). The
// lengths must make a complete code. codeLengths starts at zeros; sorted
// is buildHuffmanTable's.
func readCodeLengths(r *jxlFields, clLengths *[codeLengthCodes]uint8, codeLengths []uint8, sorted []uint16) error {
	var counts [prefixMaxBits + 1]uint16
	for _, l := range clLengths {
		counts[l]++
	}
	var table [32]huffmanCode
	if buildHuffmanTable(table[:], 5, clLengths[:], &counts, sorted) == 0 {
		return errPrefixCodeLengthCode
	}
	numSymbols := len(codeLengths)
	symbol, repeat := 0, 0
	prevLen, repeatLen := uint8(defaultCodeLength), uint8(0)
	space := 32768
	for symbol < numSymbols && space > 0 {
		c := table[r.peek(5)]
		r.consume(int(c.bits))
		codeLen := uint8(c.value)
		if codeLen < codeLengthRepeatCode {
			repeat = 0
			codeLengths[symbol] = codeLen
			symbol++
			if codeLen != 0 {
				prevLen = codeLen
				space -= 32768 >> codeLen
			}
			continue
		}
		// A repeat right after one of the same length extends it: the
		// counts are digits of a number in base 4 (16) or 8 (17).
		extraBits := int(codeLen) - 14
		newLen := uint8(0)
		if codeLen == codeLengthRepeatCode {
			newLen = prevLen
		}
		if repeatLen != newLen {
			repeat, repeatLen = 0, newLen
		}
		oldRepeat := repeat
		if repeat > 0 {
			repeat = (repeat - 2) << extraBits
		}
		repeat += int(r.read(extraBits)) + 3
		delta := repeat - oldRepeat
		if symbol+delta > numSymbols {
			return errPrefixRepeat
		}
		for k := range delta {
			codeLengths[symbol+k] = repeatLen
		}
		symbol += delta
		if repeatLen != 0 {
			space -= delta << (15 - repeatLen)
		}
	}
	// The lengths not read stay 0.
	if space != 0 {
		return errPrefixIncomplete
	}
	return nil
}

// readSimpleCode fills table, 256 entries, with a code over one to four
// symbols (ReadSimpleCode in dec_huffman.cc); four symbols take 2 bits
// each, or 1, 2, 3 and 3.
func readSimpleCode(r *jxlFields, alphabetSize int, table []huffmanCode) error {
	maxBits := 0
	if alphabetSize > 1 {
		maxBits = mathbits.Len(uint(alphabetSize - 1))
	}
	n := int(r.read(2)) + 1
	var s [4]uint16
	for i := range n {
		sym := uint16(r.read(maxBits))
		if int(sym) >= alphabetSize {
			return errPrefixSymbolOutside
		}
		s[i] = sym
	}
	for i := 0; i < n-1; i++ {
		for j := i + 1; j < n; j++ {
			if s[i] == s[j] {
				return errPrefixSymbolTwice
			}
		}
	}
	if n == 4 {
		n += int(r.read(1))
	}
	swap := func(i, j int) { s[i], s[j] = s[j], s[i] }
	size := 1
	switch n {
	case 1:
		table[0] = huffmanCode{0, s[0]}
	case 2:
		if s[0] > s[1] {
			swap(0, 1)
		}
		table[0], table[1] = huffmanCode{1, s[0]}, huffmanCode{1, s[1]}
		size = 2
	case 3:
		if s[1] > s[2] {
			swap(1, 2)
		}
		table[0], table[2] = huffmanCode{1, s[0]}, huffmanCode{1, s[0]}
		table[1], table[3] = huffmanCode{2, s[1]}, huffmanCode{2, s[2]}
		size = 4
	case 4:
		for i := range 3 {
			for j := i + 1; j < 4; j++ {
				if s[i] > s[j] {
					swap(i, j)
				}
			}
		}
		table[0], table[2] = huffmanCode{2, s[0]}, huffmanCode{2, s[1]}
		table[1], table[3] = huffmanCode{2, s[2]}, huffmanCode{2, s[3]}
		size = 4
	case 5:
		if s[2] > s[3] {
			swap(2, 3)
		}
		for i := 0; i < 8; i += 2 {
			table[i] = huffmanCode{1, s[0]}
		}
		table[1], table[5] = huffmanCode{2, s[1]}, huffmanCode{2, s[1]}
		table[3], table[7] = huffmanCode{3, s[2]}, huffmanCode{3, s[3]}
		size = 8
	}
	for ; size != 1<<huffmanTableBits; size <<= 1 {
		copy(table[size:2*size], table[:size])
	}
	return nil
}

// buildHuffmanTable builds the table of a code from its lengths, in symbol
// order: a root table of rootBits, then second-level tables for longer
// codes (BuildHuffmanTable in huffman_table.cc). sorted, at least as long
// as codeLengths, takes the symbols sorted by length. It returns the
// table's size, or 0 where the table doesn't fit root.
//
// libjxl sizes root at the alphabet size plus 376, which holds any
// complete code over the alphabet; readCodeLengths only accepts complete
// codes. The bound is checked here rather than trusted: a table that
// didn't fit would overrun libjxl's buffer, and Go would panic.
func buildHuffmanTable(root []huffmanCode, rootBits int, codeLengths []uint8, count *[prefixMaxBits + 1]uint16, sorted []uint16) int {
	if len(codeLengths) > 1<<prefixMaxBits {
		return 0
	}
	// Sort the symbols by code length, then by symbol.
	var offset [prefixMaxBits + 1]uint16
	maxLength := 1
	var sum uint16
	for l := 1; l <= prefixMaxBits; l++ {
		offset[l] = sum
		if count[l] != 0 {
			sum += count[l]
			maxLength = l
		}
	}
	for s, l := range codeLengths {
		if l != 0 {
			sorted[offset[l]] = uint16(s)
			offset[l]++
		}
	}
	tableBits := rootBits
	tableSize := 1 << tableBits
	totalSize := tableSize
	if totalSize > len(root) {
		return 0
	}
	if offset[prefixMaxBits] == 1 { // one symbol: no bits
		for key := range totalSize {
			root[key] = huffmanCode{0, sorted[0]}
		}
		return totalSize
	}
	// Fill the root table, at the size of the longest code if shorter,
	// then repeat it.
	tableBits = min(tableBits, maxLength)
	tableSize = 1 << tableBits
	key, symbol, step := 0, 0, 2
	for l := 1; l <= tableBits; l, step = l+1, step<<1 {
		for ; count[l] != 0; count[l]-- {
			replicateCode(root[key:], step, tableSize, huffmanCode{uint8(l), sorted[symbol]})
			symbol++
			key = nextHuffmanKey(key, l)
		}
	}
	for ; tableSize != totalSize; tableSize <<= 1 {
		copy(root[tableSize:2*tableSize], root[:tableSize])
	}
	// Second-level tables, each linked from the root entry of its codes'
	// first rootBits bits.
	mask, low, start := totalSize-1, -1, 0
	step = 2
	for l := rootBits + 1; l <= maxLength; l, step = l+1, step<<1 {
		for ; count[l] != 0; count[l]-- {
			if key&mask != low {
				start += tableSize
				tableBits = nextTableBitSize(count, l, rootBits)
				tableSize = 1 << tableBits
				totalSize += tableSize
				if totalSize > len(root) {
					return 0
				}
				low = key & mask
				root[low] = huffmanCode{uint8(tableBits + rootBits), uint16(start - low)}
			}
			replicateCode(root[start+key>>rootBits:], step, tableSize, huffmanCode{uint8(l - rootBits), sorted[symbol]})
			symbol++
			key = nextHuffmanKey(key, l)
		}
	}
	return totalSize
}

// nextHuffmanKey is GetNextKey (huffman_table.cc): the bit-reversed key of
// the next code of len bits.
func nextHuffmanKey(key, l int) int {
	step := 1 << (l - 1)
	for key&step != 0 {
		step >>= 1
	}
	return key&(step-1) + step
}

// replicateCode stores code at table[0], table[step], ..., below end
// (ReplicateValue in huffman_table.cc).
func replicateCode(table []huffmanCode, step, end int, code huffmanCode) {
	for end > 0 {
		end -= step
		table[end] = code
	}
}

// nextTableBitSize is the width of the second-level table for the codes
// left, from one of l bits (NextTableBitSize in huffman_table.cc).
func nextTableBitSize(count *[prefixMaxBits + 1]uint16, l, rootBits int) int {
	left := 1 << (l - rootBits)
	for l < prefixMaxBits {
		if left <= int(count[l]) {
			break
		}
		left -= int(count[l])
		l++
		left <<= 1
	}
	return l - rootBits
}

// maxContexts is the most contexts a stream the walk reads has: the ICC
// stream's 41 and LZ77's distance context.
const maxContexts = iccContexts + 1

// ansCode is the entropy code of a stream (ANSCode in dec_ans.h): per
// cluster, an ANS alias table or a prefix code, and a hybrid uint
// configuration; and the context map. It lives in the walk's scratch, its
// tables in the scratch's buffers.
type ansCode struct {
	usePrefix    bool
	logAlphaSize uint32
	aliasTables  []aliasEntry               // 2^logAlphaSize per cluster
	huffman      [maxContexts][]huffmanCode // per cluster
	configs      [maxContexts]hybridUint    // per cluster
	contextMap   [maxContexts]uint8
	lz77         lz77Params
}

// readHistograms reads the entropy code of a stream of numContexts
// contexts, and the context map naming each context's cluster
// (DecodeHistograms in dec_ans.cc). With LZ77 the distance has a context of
// its own, the last. depth is 0 for a stream, 1 for its context map's own
// code, and 2 for that one's; each depth has its ansCode in the scratch.
func readHistograms(r *jxlFields, numContexts int, disallowLZ77 bool, depth int) (*ansCode, []uint8) {
	sc := r.scratch()
	code := &sc.codes[depth]
	*code = ansCode{}
	if r.bool() {
		code.lz77.enabled = true
		code.lz77.minSymbol = uint32(r.u32(val(224), val(512), val(4096), bitsOffset(15, 8)))
		code.lz77.minLength = uint32(r.u32(val(3), val(4), bitsOffset(2, 5), bitsOffset(8, 9)))
		numContexts++
		code.lz77.length = readUintConfig(r, 8)
		if disallowLZ77 {
			// libjxl refuses it in a context map of two contexts, which
			// would otherwise each need a context map of their own.
			r.fail("LZ77 in a context map of %d contexts", numContexts-1)
		}
	}
	if r.err != nil {
		return nil, nil
	}
	if numContexts > maxContexts {
		r.fail("an entropy code of %d contexts", numContexts) // not a stream the walk reads
		return nil, nil
	}
	clusters := 1
	contextMap := code.contextMap[:numContexts]
	if numContexts > 1 {
		clusters = readContextMap(r, contextMap, depth)
		if r.err != nil {
			return nil, nil
		}
	}
	code.lz77.distanceCluster = uint32(contextMap[len(contextMap)-1])
	code.usePrefix = r.bool()
	if code.usePrefix {
		code.logAlphaSize = prefixMaxBits
	} else {
		code.logAlphaSize = uint32(r.read(2)) + 5
	}
	for i := range clusters {
		code.configs[i] = readUintConfig(r, code.logAlphaSize)
		if r.err != nil {
			return nil, nil
		}
	}
	readANSCodes(r, code, clusters)
	if r.err != nil {
		return nil, nil
	}
	return code, contextMap
}

// readANSCodes reads each cluster's prefix code or ANS histogram
// (DecodeANSCodes in dec_ans.cc), into the scratch's buffers.
func readANSCodes(r *jxlFields, code *ansCode, clusters int) {
	sc := r.scratch()
	maxAlphabetSize := 1 << code.logAlphaSize
	if code.usePrefix {
		// libjxl keeps each size in 16 bits, so a size of 65536 is 0: a
		// code over one symbol.
		var sizes [maxContexts]uint16
		room := 0 // libjxl's buffers: the alphabet size plus 376 each
		for c := range clusters {
			sizes[c] = uint16(decodeVarLenUint16(r) + 1)
			if int(sizes[c]) > maxAlphabetSize {
				r.fail("prefix code over %d symbols", sizes[c])
				return
			}
			if sizes[c] > 1 {
				room += int(sizes[c]) + 376
			}
		}
		// Each table takes the room it is built in, packed after the last.
		sc.tables = grow(sc.tables, room)
		at := 0
		for c, size := range sizes[:clusters] {
			if size <= 1 {
				code.huffman[c] = zeroBitCode[:]
				continue
			}
			n, err := readHuffmanCode(r, int(size), sc.tables[at:at+int(size)+376])
			if err != nil {
				r.fail("prefix code %d over %d symbols: %v", c, size, err)
				return
			}
			code.huffman[c] = sc.tables[at : at+n : at+n]
			at += n
		}
		return
	}
	n := clusters << code.logAlphaSize
	sc.alias = grow(sc.alias, n)
	code.aliasTables = sc.alias[:n:n]
	for c := range clusters {
		counts := readHistogram(r)
		if r.err != nil {
			return
		}
		if len(counts) > maxAlphabetSize {
			r.fail("ANS histogram of %d symbols for %d", len(counts), maxAlphabetSize)
			return
		}
		initAliasTable(r, counts, code.logAlphaSize, code.aliasTables[c<<code.logAlphaSize:(c+1)<<code.logAlphaSize])
		if r.err != nil {
			return
		}
	}
}

// maxClusters is kMaxClusters (dec_context_map.cc): clusters are bytes.
const maxClusters = 256

// readContextMap reads which cluster each context uses and returns the
// number of clusters, each of which must be used (DecodeContextMap and
// VerifyContextMap in dec_context_map.cc). depth is the depth of the code
// the map is for.
func readContextMap(r *jxlFields, contextMap []uint8, depth int) int {
	if r.bool() { // simple: a fixed number of bits per context
		n := int(r.read(2))
		for i := range contextMap {
			contextMap[i] = uint8(r.read(n))
		}
	} else {
		useMTF := r.bool()
		code, sink := readHistograms(r, 1, len(contextMap) <= 2, depth+1)
		if r.err != nil {
			return 0
		}
		s := newANSReader(r, code)
		var maxSym uint32
		for i := range contextMap {
			sym := s.readHybridUint(r, 0, sink)
			if r.err != nil {
				return 0
			}
			maxSym = max(maxSym, sym)
			contextMap[i] = uint8(sym)
		}
		if maxSym >= maxClusters {
			r.fail("context map cluster %d", maxSym)
			return 0
		}
		if !s.finalState() {
			r.fail("context map ANS stream ends in state %#x", s.state)
			return 0
		}
		if useMTF {
			inverseMoveToFront(contextMap)
		}
	}
	clusters := int(slices.Max(contextMap)) + 1
	var used [maxClusters]bool
	n := 0
	for _, c := range contextMap {
		if !used[c] {
			used[c] = true
			n++
		}
	}
	if n != clusters {
		r.fail("context map uses %d of %d clusters", n, clusters)
		return 0
	}
	return clusters
}

// inverseMoveToFront undoes a move-to-front transform: each value is an
// index into a list of 0 to 255, whose entry then moves to the front
// (InverseMoveToFrontTransform in inverse_mtf-inl.h).
func inverseMoveToFront(v []uint8) {
	var mtf [256]uint8
	for i := range mtf {
		mtf[i] = uint8(i)
	}
	for i, index := range v {
		value := mtf[index]
		v[i] = value
		copy(mtf[1:int(index)+1], mtf[:index])
		mtf[0] = value
	}
}

// ansReader reads a stream's symbols (ANSSymbolReader in dec_ans.h).
type ansReader struct {
	code                          *ansCode
	state                         uint32
	logEntrySize, entrySizeMinus1 uint32
	// LZ77: the walk's window, which earlier streams may have written, the
	// values this stream has decoded, and a copy in progress.
	window                         *lz77Window
	numDecoded, numToCopy, copyPos uint32
}

// newANSReader starts reading symbols: an ANS stream starts with its 32-bit
// state (ANSSymbolReader::Create).
func newANSReader(r *jxlFields, code *ansCode) ansReader {
	s := ansReader{code: code, state: ansSignature << 16, window: &r.scratch().window}
	if !code.usePrefix {
		s.state = uint32(r.read(32))
		s.logEntrySize = ansLogTabSize - code.logAlphaSize
		s.entrySizeMinus1 = 1<<s.logEntrySize - 1
	}
	return s
}

// finalState reports whether an ANS stream ended where it started
// (CheckANSFinalState); a prefix-coded stream always does.
func (s *ansReader) finalState() bool { return s.state == ansSignature<<16 }

// readSymbol reads a token of a cluster (ReadSymbolWithoutRefill).
func (s *ansReader) readSymbol(r *jxlFields, cluster uint32) uint32 {
	if s.code.usePrefix {
		return readHuffmanSymbol(&r.bitReader, s.code.huffman[cluster])
	}
	slot := s.state & (ansTabSize - 1)
	table := s.code.aliasTables[cluster<<s.code.logAlphaSize:]
	symbol, offset, freq := aliasLookup(table, slot, s.logEntrySize, s.entrySizeMinus1)
	s.state = freq*(s.state>>ansLogTabSize) + offset
	if s.state < 1<<16 { // renormalize with the next 16 bits
		s.state = s.state<<16 | uint32(r.peek(16))
		r.consume(16)
	}
	return symbol
}

// readHybridUint reads the value of a context (ReadHybridUint), through
// the LZ77 window when the stream uses it.
func (s *ansReader) readHybridUint(r *jxlFields, ctx int, contextMap []uint8) uint32 {
	lz := &s.code.lz77
	if s.numToCopy > 0 {
		return s.copyOne()
	}
	cluster := uint32(contextMap[ctx])
	token := s.readSymbol(r, cluster)
	if !lz.enabled || token < lz.minSymbol {
		v := s.code.configs[cluster].value(&r.bitReader, token)
		if lz.enabled {
			s.push(v)
		}
		return v
	}
	// In uint32, as libjxl adds them: a length that wraps is refused below.
	s.numToCopy = lz.length.value(&r.bitReader, token-lz.minSymbol) + lz.minLength
	dToken := s.readSymbol(r, lz.distanceCluster)
	// No special distances (lz77Window's comment): code d is distance
	// d + 1, which reaches back at most to the first value and at most the
	// window. At the start, the copy is of zeros.
	distance := uint64(s.code.configs[lz.distanceCluster].value(&r.bitReader, dToken)) + 1
	distance = min(distance, uint64(s.numDecoded), lz77WindowSize)
	s.copyPos = s.numDecoded - uint32(distance)
	if s.numToCopy < lz.minLength {
		s.numToCopy = 0
		r.fail("LZ77 copy length overflows")
		return 0
	}
	return s.copyOne()
}

// copyOne copies the next value of an LZ77 copy.
func (s *ansReader) copyOne() uint32 {
	var v uint32
	// copyPos reaches numDecoded only in a copy from the start (distance
	// 0), of zeros, which libjxl writes into the window for it. Its slot is
	// then one this stream hasn't written, or (past 2^20 values) one the
	// copy wrote: a zero. Any other slot read is one this stream wrote.
	if s.copyPos != s.numDecoded || s.numDecoded >= lz77WindowSize {
		i := s.copyPos & lz77WindowMask
		v = s.window[i/lz77Chunk][i%lz77Chunk]
	}
	s.copyPos++
	s.numToCopy--
	s.push(v)
	return v
}

// push adds a decoded value to the window, taking its chunk when the
// stream first reaches it.
func (s *ansReader) push(v uint32) {
	i := s.numDecoded & lz77WindowMask
	c := s.window[i/lz77Chunk]
	if c == nil {
		c = new([lz77Chunk]uint32)
		s.window[i/lz77Chunk] = c
	}
	c[i%lz77Chunk] = v
	s.numDecoded++
}
