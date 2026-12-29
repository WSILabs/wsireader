//go:build cgo && !nocgo && !nojxl

package jpegxl_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/decoder/jpegxl"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// The ICC profile oracle (#161). The walk in internal/codestream reads an
// embedded ICC profile's entropy-coded stream to find where the frames
// start. libjxl's encoder writes that stream with prefix codes
// (enc_icc_codec.cc sets force_huffman), which have no final state to
// check, so a decoder that read the wrong symbols could still end at the
// right bit. Here the walk's decoded stream is turned into the profile
// with a port of libjxl's UnpredictICC and compared, byte for byte, with
// the profile libjxl's decoder reads from the same file.

// The ICC prediction's constants (icc_codec_common.h).
const (
	iccHeaderSize            = 128
	iccCommandTagUnknown     = 1
	iccCommandTagTRC         = 2
	iccCommandTagXYZ         = 3
	iccCommandTagStringFirst = 4
	iccCommandInsert         = 1
	iccCommandShuffle2       = 2
	iccCommandShuffle4       = 3
	iccCommandPredict        = 4
	iccCommandXYZ            = 10
	iccCommandTypeStartFirst = 16
	iccFlagBitOffset         = 64
	iccFlagBitSize           = 128
)

type iccTag [4]byte

func tag(s string) iccTag { return iccTag([]byte(s)) }

// kTagStrings and kTypeStrings (icc_codec_common.h).
var (
	iccTagStrings = []iccTag{
		tag("cprt"), tag("wtpt"), tag("bkpt"), tag("rXYZ"), tag("gXYZ"), tag("bXYZ"),
		tag("kXYZ"), tag("rTRC"), tag("gTRC"), tag("bTRC"), tag("kTRC"), tag("chad"),
		tag("desc"), tag("chrm"), tag("dmnd"), tag("dmdd"), tag("lumi"),
	}
	iccTypeStrings = []iccTag{
		tag("XYZ "), tag("desc"), tag("text"), tag("mluc"),
		tag("para"), tag("curv"), tag("sf32"), tag("gbd "),
	}
)

// iccInitialHeaderPrediction is kIccInitialHeaderPrediction
// (icc_codec_common.cc).
var iccInitialHeaderPrediction = [iccHeaderSize]byte{
	0, 0, 0, 0, 0, 0, 0, 0, 4, 0, 0, 0, 'm', 'n', 't', 'r',
	'R', 'G', 'B', ' ', 'X', 'Y', 'Z', ' ', 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 'a', 'c', 's', 'p', 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 246, 214, 0, 1, 0, 0, 0, 0, 211, 45,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
}

var errICCOutOfBounds = errors.New("out of bounds")

// unpredictICC is libjxl 0.12's UnpredictICC (icc_codec.cc, with the
// helpers of icc_codec_common.cc; BSD 3-Clause, third_party/libjxl): it
// turns a decoded ICC stream into the profile, and refuses where libjxl
// refuses. The stream starts with the profile's size and the commands'
// size, then the commands, then the data they consume: the predicted
// header, the tag list, then the tags' contents.
func unpredictICC(enc []byte) ([]byte, error) {
	size := uint64(len(enc))
	var pos uint64
	osize, err := iccDecodeVarInt(enc, size, &pos) // the output's size
	if err != nil {
		return nil, err
	}
	if err := iccCheckIs32Bit(osize); err != nil {
		return nil, err
	}
	csize, err := iccDecodeVarInt(enc, size, &pos) // the commands' size
	if err != nil {
		return nil, err
	}
	if err := iccCheckIs32Bit(csize); err != nil {
		return nil, err
	}
	cpos := pos // in the commands
	if err := iccCheckOutOfBounds(pos, csize, size); err != nil {
		return nil, err
	}
	commandsEnd := cpos + csize
	pos = commandsEnd // in the data

	var result []byte
	// The header.
	header := iccInitialHeaderPrediction
	binary.BigEndian.PutUint32(header[:], uint32(osize))
	for i := 0; i <= iccHeaderSize; i++ {
		if uint64(len(result)) == osize {
			if cpos != commandsEnd {
				return nil, errors.New("not all commands used")
			}
			if pos != size {
				return nil, errors.New("not all data used")
			}
			return result, nil // a valid end
		}
		if i == iccHeaderSize {
			break
		}
		iccPredictHeader(result, &header, i)
		if pos >= size {
			return nil, errICCOutOfBounds
		}
		result = append(result, enc[pos]+header[i])
		pos++
	}
	if cpos >= commandsEnd {
		return nil, errICCOutOfBounds
	}

	// The tag list.
	numTags, err := iccDecodeVarInt(enc, commandsEnd, &cpos)
	if err != nil {
		return nil, err
	}
	if numTags != 0 {
		numTags--
		if err := iccCheckIs32Bit(numTags); err != nil {
			return nil, err
		}
		result = binary.BigEndian.AppendUint32(result, uint32(numTags))
		prevTagStart := iccHeaderSize + numTags*12
		var prevTagSize uint64
	tags:
		for {
			if uint64(len(result)) > osize {
				return nil, errors.New("invalid result size")
			}
			if cpos > commandsEnd {
				return nil, errICCOutOfBounds
			}
			if cpos == commandsEnd {
				break // a valid end
			}
			command := enc[cpos]
			cpos++
			tagCode := command & 63
			var t iccTag
			switch {
			case tagCode == 0:
				break tags
			case tagCode == iccCommandTagUnknown:
				if err := iccCheckOutOfBounds(pos, 4, size); err != nil {
					return nil, err
				}
				t = iccDecodeKeyword(enc, size, pos)
				pos += 4
			case tagCode == iccCommandTagTRC:
				t = tag("rTRC")
			case tagCode == iccCommandTagXYZ:
				t = tag("rXYZ")
			default:
				if int(tagCode)-iccCommandTagStringFirst >= len(iccTagStrings) {
					return nil, errors.New("unknown tagcode")
				}
				t = iccTagStrings[tagCode-iccCommandTagStringFirst]
			}
			result = append(result, t[:]...)

			var tagStart uint64
			tagSize := prevTagSize
			switch t {
			case tag("rXYZ"), tag("gXYZ"), tag("bXYZ"), tag("kXYZ"), tag("wtpt"), tag("bkpt"), tag("lumi"):
				tagSize = 20
			}
			if command&iccFlagBitOffset != 0 {
				if tagStart, err = iccDecodeVarInt(enc, commandsEnd, &cpos); err != nil {
					return nil, err
				}
			} else {
				if err := iccCheckIs32Bit(prevTagStart); err != nil {
					return nil, err
				}
				tagStart = prevTagStart + prevTagSize
			}
			if err := iccCheckIs32Bit(tagStart); err != nil {
				return nil, err
			}
			result = binary.BigEndian.AppendUint32(result, uint32(tagStart))
			if command&iccFlagBitSize != 0 {
				if tagSize, err = iccDecodeVarInt(enc, commandsEnd, &cpos); err != nil {
					return nil, err
				}
			}
			if err := iccCheckIs32Bit(tagSize); err != nil {
				return nil, err
			}
			result = binary.BigEndian.AppendUint32(result, uint32(tagSize))
			prevTagStart, prevTagSize = tagStart, tagSize

			if tagCode == iccCommandTagTRC {
				result = append(result, "gTRC"...)
				result = binary.BigEndian.AppendUint32(result, uint32(tagStart))
				result = binary.BigEndian.AppendUint32(result, uint32(tagSize))
				result = append(result, "bTRC"...)
				result = binary.BigEndian.AppendUint32(result, uint32(tagStart))
				result = binary.BigEndian.AppendUint32(result, uint32(tagSize))
			}
			if tagCode == iccCommandTagXYZ {
				if err := iccCheckIs32Bit(tagStart + tagSize*2); err != nil {
					return nil, err
				}
				result = append(result, "gXYZ"...)
				result = binary.BigEndian.AppendUint32(result, uint32(tagStart+tagSize))
				result = binary.BigEndian.AppendUint32(result, uint32(tagSize))
				result = append(result, "bXYZ"...)
				result = binary.BigEndian.AppendUint32(result, uint32(tagStart+tagSize*2))
				result = binary.BigEndian.AppendUint32(result, uint32(tagSize))
			}
		}
	}

	// The main content.
	for {
		if uint64(len(result)) > osize {
			return nil, errors.New("invalid result size")
		}
		if cpos > commandsEnd {
			return nil, errICCOutOfBounds
		}
		if cpos == commandsEnd {
			break // a valid end
		}
		command := enc[cpos]
		cpos++
		switch {
		case command == iccCommandInsert:
			num, err := iccDecodeVarInt(enc, commandsEnd, &cpos)
			if err != nil {
				return nil, err
			}
			if err := iccCheckOutOfBounds(pos, num, size); err != nil {
				return nil, err
			}
			result = append(result, enc[pos:pos+num]...)
			pos += num
		case command == iccCommandShuffle2 || command == iccCommandShuffle4:
			num, err := iccDecodeVarInt(enc, commandsEnd, &cpos)
			if err != nil {
				return nil, err
			}
			if err := iccCheckOutOfBounds(pos, num, size); err != nil {
				return nil, err
			}
			shuffled := bytes.Clone(enc[pos : pos+num])
			if command == iccCommandShuffle2 {
				iccShuffle(shuffled, 2)
			} else {
				iccShuffle(shuffled, 4)
			}
			result = append(result, shuffled...)
			pos += num
		case command == iccCommandPredict:
			if err := iccCheckOutOfBounds(cpos, 2, commandsEnd); err != nil {
				return nil, err
			}
			flags := enc[cpos]
			cpos++
			width := uint64(flags&3) + 1
			if width == 3 {
				return nil, errors.New("invalid width")
			}
			order := int(flags&12) >> 2
			if order == 3 {
				return nil, errors.New("invalid order")
			}
			stride := width
			if flags&16 != 0 {
				if stride, err = iccDecodeVarInt(enc, commandsEnd, &cpos); err != nil {
					return nil, err
				}
				if stride < width {
					return nil, errors.New("invalid stride")
				}
			}
			// Each predicted value needs 4 earlier strides: stride * 4 <
			// the size, checked without overflow.
			if len(result) == 0 || (uint64(len(result))-1)>>2 < stride {
				return nil, errors.New("invalid stride")
			}
			num, err := iccDecodeVarInt(enc, commandsEnd, &cpos) // in bytes
			if err != nil {
				return nil, err
			}
			if err := iccCheckOutOfBounds(pos, num, size); err != nil {
				return nil, err
			}
			shuffled := bytes.Clone(enc[pos : pos+num])
			if width > 1 {
				iccShuffle(shuffled, int(width))
			}
			start := uint64(len(result))
			for i := range num {
				predicted := iccLinearPredict(result, start, i, stride, width, order)
				result = append(result, predicted+shuffled[i])
			}
			pos += num
		case command == iccCommandXYZ:
			result = append(result, "XYZ \x00\x00\x00\x00"...)
			if err := iccCheckOutOfBounds(pos, 12, size); err != nil {
				return nil, err
			}
			result = append(result, enc[pos:pos+12]...)
			pos += 12
		case command >= iccCommandTypeStartFirst && int(command) < iccCommandTypeStartFirst+len(iccTypeStrings):
			result = append(result, iccTypeStrings[command-iccCommandTypeStartFirst][:]...)
			result = append(result, 0, 0, 0, 0)
		default:
			return nil, errors.New("unknown command")
		}
	}
	if pos != size {
		return nil, errors.New("not all data used")
	}
	if uint64(len(result)) != osize {
		return nil, errors.New("invalid result size")
	}
	return result, nil
}

// iccDecodeVarInt is DecodeVarInt (icc_codec.cc): a base-128 varint of up
// to 10 bytes, read from *pos below inputSize.
func iccDecodeVarInt(input []byte, inputSize uint64, pos *uint64) (uint64, error) {
	var ret uint64
	for i := range 9 { // bits 0 to 62
		if *pos >= inputSize {
			return 0, errors.New("DecodeVarInt: truncated input")
		}
		b := input[*pos]
		*pos++
		ret |= uint64(b&0x7F) << (7 * i)
		if b&0x80 == 0 {
			return ret, nil
		}
	}
	if *pos >= inputSize {
		return 0, errors.New("DecodeVarInt: truncated input (10th byte)")
	}
	b := input[*pos]
	*pos++
	if b&0x80 != 0 {
		return 0, errors.New("DecodeVarInt: varint exceeds 10 bytes")
	}
	if b&0x7E != 0 {
		return 0, errors.New("DecodeVarInt: value exceeds 2^64 - 1")
	}
	return ret | uint64(b&1)<<63, nil
}

// iccCheckOutOfBounds is CheckOutOfBounds: a + b past size, or wrapping.
func iccCheckOutOfBounds(a, b, size uint64) error {
	if p := a + b; p > size || p < a {
		return errICCOutOfBounds
	}
	return nil
}

// iccCheckIs32Bit is CheckIs32Bit.
func iccCheckIs32Bit(v uint64) error {
	if v>>32 != 0 {
		return errors.New("32-bit value expected")
	}
	return nil
}

// iccDecodeKeyword is DecodeKeyword: four spaces past the end.
func iccDecodeKeyword(data []byte, size, pos uint64) iccTag {
	if pos+4 > size {
		return tag("    ")
	}
	return iccTag(data[pos : pos+4])
}

// iccDecodeUint32 is DecodeUint32: big-endian, 0 past size.
func iccDecodeUint32(data []byte, size, pos uint64) uint32 {
	if pos+4 > size {
		return 0
	}
	return binary.BigEndian.Uint32(data[pos:])
}

// iccPredictHeader is ICCPredictHeader: the prediction of header byte pos
// from the bytes decoded before it, the profile's size and class among
// them.
func iccPredictHeader(icc []byte, header *[iccHeaderSize]byte, pos int) {
	size := len(icc)
	if pos == 8 && size >= 8 {
		copy(header[80:84], icc[4:8])
	}
	if pos == 41 && size >= 41 {
		if icc[40] == 'A' {
			copy(header[41:44], "PPL")
		}
		if icc[40] == 'M' {
			copy(header[41:44], "SFT")
		}
	}
	if pos == 42 && size >= 42 {
		if icc[40] == 'S' && icc[41] == 'G' {
			copy(header[42:44], "I ")
		}
		if icc[40] == 'S' && icc[41] == 'U' {
			copy(header[42:44], "NW")
		}
	}
}

// iccShuffle is Shuffle (icc_codec.cc): it transposes a matrix of
// ceil(size / width) columns and width rows, so width 2 turns "ABCDabcd"
// into "AaBbCcDd".
func iccShuffle(data []byte, width int) {
	size := len(data)
	height := (size + width - 1) / width // rows of the output
	result := make([]byte, size)
	s, j := 0, 0
	for i := range size {
		result[i] = data[j]
		j += height
		if j >= size {
			s++
			j = s
		}
	}
	copy(data, result)
}

// iccLinearPredict is LinearPredictICCValue: byte i of a run starting at
// start, of integers width bytes wide, stride bytes apart, predicted
// linearly of the given order (0 to 2) from the three before it.
func iccLinearPredict(data []byte, start, i, stride, width uint64, order int) uint8 {
	pos := start + i
	switch width {
	case 1:
		return predictICC(data[pos-stride], data[pos-stride*2], data[pos-stride*3], order)
	case 2:
		p := start + i&^1
		be16 := func(at uint64) uint16 { return uint16(data[at])<<8 + uint16(data[at+1]) }
		pred := predictICC(be16(p-stride), be16(p-stride*2), be16(p-stride*3), order)
		if i&1 != 0 {
			return uint8(pred)
		}
		return uint8(pred >> 8)
	}
	p := start + i&^3
	pred := predictICC(iccDecodeUint32(data, pos, p-stride), iccDecodeUint32(data, pos, p-stride*2),
		iccDecodeUint32(data, pos, p-stride*3), order)
	shiftBytes := 3 - i&3
	return uint8(pred >> (shiftBytes * 8))
}

// predictICC is PredictValue: in T's arithmetic, which wraps, as libjxl's
// result is truncated to T.
func predictICC[T uint8 | uint16 | uint32](p1, p2, p3 T, order int) T {
	switch order {
	case 0:
		return p1
	case 1:
		return 2*p1 - p2
	case 2:
		return 3*p1 - 3*p2 + p3
	}
	return 0
}

// maxOracleICC is the largest encoded ICC stream the oracle has libjxl
// read: a crafted stream may declare 2^28 bytes, which libjxl's default
// allocator would hold.
const maxOracleICC = 64 << 20

var errOracleICCTooLarge = errors.New("an ICC stream too large for the oracle")

// embeddedICC is the size and SHA-256 of the ICC profile mkvectors.go
// embedded in each file of testdata/color whose color space is unknown, as
// it prints them: libjxl hands out no profile for these, so the oracle
// compares the walk's with the one the encoder was given.
var embeddedICC = map[string]struct {
	n   int
	sum string
}{
	"testdata/color/lab-lossless-icc.jxl": {428, "05c481f18082bf36ae1ba2b953752b8854f70ef6488e8730015d06f574927f24"},
	"testdata/color/lab-vardct-icc.jxl":   {428, "05c481f18082bf36ae1ba2b953752b8854f70ef6488e8730015d06f574927f24"},
	"testdata/color/xyz-lossless-icc.jxl": {484, "9897f070168fbdc3e0fca01554c78076a2b84c7e585dd1ba589e5e877b00877f"},
}

// iccStats counts what the oracle checked, by source.
type iccStats struct {
	compared   map[string]int // profiles equal to libjxl's
	embedded   map[string]int // profiles libjxl hands out none of, equal to the one embedded (embeddedICC)
	unpredict  map[string]int // embedded profiles libjxl hands out none of, unpredicted only
	refused    map[string]int // streams libjxl and the port both refuse
	skipped    map[string]int // streams over maxOracleICC
	none       map[string]int // files without an embedded profile
	bytes      int            // profile bytes compared
	largest    int
	largestSrc string
}

func newICCStats() *iccStats {
	return &iccStats{
		compared: map[string]int{}, embedded: map[string]int{}, unpredict: map[string]int{}, refused: map[string]int{},
		skipped: map[string]int{}, none: map[string]int{},
	}
}

func (s *iccStats) total(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

func (s *iccStats) log(t *testing.T, title string) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d ICC profiles equal to libjxl's (%d bytes; largest %d, %s), %d equal to the one embedded, %d unpredicted only, %d refused by both, %d skipped, %d files without one\n",
		title, s.total(s.compared), s.bytes, s.largest, s.largestSrc, s.total(s.embedded), s.total(s.unpredict), s.total(s.refused), s.total(s.skipped), s.total(s.none))
	sources := map[string]bool{}
	for _, m := range []map[string]int{s.compared, s.embedded, s.unpredict, s.refused, s.skipped, s.none} {
		for src := range m {
			sources[src] = true
		}
	}
	names := make([]string, 0, len(sources))
	for src := range sources {
		names = append(names, src)
	}
	sort.Strings(names)
	for _, src := range names {
		fmt.Fprintf(&b, "  %s: %d compared, %d equal to the one embedded, %d unpredicted only, %d refused by both, %d skipped, %d without\n",
			src, s.compared[src], s.embedded[src], s.unpredict[src], s.refused[src], s.skipped[src], s.none[src])
	}
	t.Log(b.String())
}

// checkICC compares the walk's decoded ICC stream of one file, unpredicted,
// with libjxl's profile. Where the walk refuses the file, the frame gate
// reports it; here the stream is compared whenever the walk read all of it.
func checkICC(t *testing.T, f jxlFile, s *iccStats) {
	t.Helper()
	name := f.source + ": " + f.name
	embedded := false
	var encSize uint64
	var stream []byte
	h, walkErr := codestream.ReadJXLHeaderICC(f.data, func(_ codestream.JXLHeader, n uint64) error {
		embedded, encSize = true, n
		if n > maxOracleICC {
			return errOracleICCTooLarge
		}
		return nil
	}, &stream)
	if errors.Is(walkErr, errOracleICCTooLarge) {
		s.skipped[f.source]++
		return
	}
	// The walk sets stream only once it has read the whole stream.
	whole := stream != nil
	if whole && (!embedded || uint64(len(stream)) != encSize) {
		t.Errorf("%s: the walk returns an ICC stream of %d bytes, declared %d (embedded %v)", name, len(stream), encSize, embedded)
		return
	}
	lib, libEmbedded, libErr := jpegxl.LibjxlICC(f.data)
	switch {
	case libErr != nil:
		// libjxl refuses the headers: if the walk read the stream whole, the
		// port must refuse it too, since libjxl unpredicts it as it reads.
		if !whole {
			return
		}
		if icc, err := unpredictICC(stream); err == nil {
			t.Errorf("%s: libjxl refuses the headers (%v), the walk's %d-byte ICC stream unpredicts to %d bytes", name, libErr, len(stream), len(icc))
			return
		}
		s.refused[f.source]++
	case libEmbedded != embedded:
		t.Errorf("%s: the walk finds an embedded ICC profile %v, libjxl %v", name, embedded, libEmbedded)
	case !embedded:
		s.none[f.source]++
	case !whole:
		t.Errorf("%s: libjxl reads the ICC profile, the walk doesn't read its %d-byte stream: %v", name, encSize, walkErr)
	default:
		icc, err := unpredictICC(stream)
		if err != nil {
			t.Errorf("%s: the walk's %d-byte ICC stream doesn't unpredict: %v", name, len(stream), err)
			return
		}
		if lib == nil {
			// libjxl hands out no profile for an unknown or XYB color space
			// (JxlDecoderGetICCProfileSize), so the walk must read one of
			// them; a profile mkvectors.go embedded is compared with that.
			if h.ColorSpace != codestream.JXLColorSpaceUnknown && h.ColorSpace != codestream.JXLColorSpaceXYB {
				t.Errorf("%s: libjxl hands out no ICC profile, but the walk reads a color space of %v", name, h.ColorSpace)
				return
			}
			want, ok := embeddedICC[f.name]
			if !ok {
				s.unpredict[f.source]++
				return
			}
			if sum := sha256.Sum256(icc); len(icc) != want.n || hex.EncodeToString(sum[:]) != want.sum {
				t.Errorf("%s: MISMATCH: the walk's ICC profile is %d bytes, SHA-256 %x; the one embedded %d bytes, %s", name, len(icc), sum, want.n, want.sum)
				return
			}
			s.embedded[f.source]++
			return
		}
		if !bytes.Equal(icc, lib) {
			i := 0
			for i < min(len(icc), len(lib)) && icc[i] == lib[i] {
				i++
			}
			t.Errorf("%s: MISMATCH: the walk's ICC profile is %d bytes, libjxl's %d; they differ from byte %d", name, len(icc), len(lib), i)
			return
		}
		s.compared[f.source]++
		s.bytes += len(icc)
		if len(icc) > s.largest {
			s.largest, s.largestSrc = len(icc), name
		}
		// The port's checks are live: a stream a byte short or long is
		// refused, as libjxl refuses it.
		if _, err := unpredictICC(stream[:len(stream)-1]); err == nil {
			t.Errorf("%s: the ICC stream unpredicts without its last byte", name)
		}
		if _, err := unpredictICC(append(bytes.Clone(stream), 0)); err == nil {
			t.Errorf("%s: the ICC stream unpredicts with a byte added", name)
		}
	}
}

// TestJXLICCOracle runs the oracle on every committed JPEG XL file
// (repoFiles: the corpora in testdata/frames and testdata/color, the other
// testdata, internal/codestream's and the DICOM samples' frames), and logs
// what it compared (go test -v).
func TestJXLICCOracle(t *testing.T) {
	s := newICCStats()
	repoFiles(t, func(f jxlFile) { checkICC(t, f, s) })
	s.log(t, "corpus and repository")
	// Every committed file with an embedded profile is compared, and the
	// oracle must not lose any of them: a check that compares nothing
	// passes unseen.
	if n := s.compared["corpus"] + s.compared["repo"]; n < minCommittedICC {
		t.Errorf("compared %d committed ICC profiles, want at least %d", n, minCommittedICC)
	}
	if n := s.embedded["repo"]; n != len(embeddedICC) {
		t.Errorf("compared %d committed ICC profiles of an unknown color space with the one embedded, want %d", n, len(embeddedICC))
	}
}

// minCommittedICC is how many committed files embed an ICC profile that
// libjxl hands out: four in testdata/frames (icc-*.jxl) and two in
// testdata/color (rgb-lossless-icc.jxl, xyb-icc.jxl). Their streams, all
// prefix-coded, take LZ77 (icc-large-vardct.jxl), a simple context map,
// and an entropy-coded one without move-to-front (icc-gray-lossless.jxl)
// and with it (icc-noisy-lossless.jxl). libjxl writes no ICC stream with
// ANS, whose final state the walk checks.
const minCommittedICC = 6

// TestJXLICCOracleLocal runs the oracle on local files too, found as
// TestJXLFrameGateLocal finds them, when WSIREADER_JXL_LOCAL lists folders
// to search (WSIREADER_JXL_LOCAL_MAX tiles per level, default 4000).
func TestJXLICCOracleLocal(t *testing.T) {
	env := os.Getenv("WSIREADER_JXL_LOCAL")
	if env == "" {
		t.Skip("WSIREADER_JXL_LOCAL not set")
	}
	perLevel := 4000
	if v := os.Getenv("WSIREADER_JXL_LOCAL_MAX"); v != "" {
		if _, err := fmt.Sscan(v, &perLevel); err != nil {
			t.Fatalf("WSIREADER_JXL_LOCAL_MAX: %v", err)
		}
	}
	s := newICCStats()
	for _, root := range filepath.SplitList(env) {
		if _, err := os.Stat(root); err != nil {
			t.Logf("%s: absent, skipped", root)
			continue
		}
		source := "local " + filepath.ToSlash(root)
		walkLocal(t, root, perLevel, func(name string, data []byte) {
			checkICC(t, jxlFile{source: source, name: name, data: data}, s)
		})
	}
	s.log(t, "local files")
}
