package dicom

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// Item tags of encapsulated Pixel Data (PS3.5 §A.4), as little-endian bytes.
const (
	itemTag     = 0xE000FFFE // (FFFE,E000) Item
	seqDelimTag = 0xE0DDFFFE // (FFFE,E0DD) Sequence Delimitation Item
)

// frameIndex locates the frames of one instance's encapsulated Pixel Data
// and reads them from the file on demand. Each frame is one fragment item
// (true of every WSM writer observed); a frame's bytes are that item's value.
//
// Frame positions come from, in order: the Extended Offset Table (offsets
// and lengths), the Basic Offset Table (offsets), or, when neither is
// present, a walk of the item headers. The walk reads one 8-byte header per
// frame and is done once, lazily, on the first read that needs it, unless
// the frame-index cache holds it from an earlier open of the file (#220).
// The fields set by newFrameIndex are immutable; the walk's results are
// written once, under walkMu, before walked is set, so reads are safe from
// many goroutines. A walk can be stopped partway (walkContext), which
// records nothing: the next walk starts over.
type frameIndex struct {
	src   io.ReaderAt
	size  int64
	first int64 // offset of the first item tag after the Basic Offset Table item

	offsets []int64 // item-tag offsets from an offset table; nil → walk
	lengths []int64 // item value lengths from the Extended Offset Table; nil → unknown
	table   string  // which table offsets came from: "Extended Offset Table", "Basic Offset Table" or ""

	// rejected says why the instance's offset table was ignored ("" when it
	// was used, or there was none). malformed reports whether that breaks
	// PS3.5 §A.4, or only stops the reader from verifying the table.
	// Validate reports both.
	rejected  string
	malformed bool

	// Native (uncompressed) Pixel Data: frame i is the nativeSize bytes at
	// first + i·nativeSize, nativeCount frames. nativeSize is 0 for
	// encapsulated Pixel Data.
	nativeSize  int64
	nativeCount int

	// source indexes Tiler.sources: the file this index reads (#24).
	source int

	walkMu      sync.Mutex  // held by the walk; readers wait on it
	walked      atomic.Bool // the walk has run to the end, or failed (knownMaxLength)
	walkOffsets []int64
	walkLengths []int64
	walkErr     error

	// The frame-index cache (#220, indexcache.go): storeAs is the entry a
	// successful walk is stored under (nil: not cached), and cached reports
	// that the walk's results came from the cache.
	storeAs *indexEntry
	cached  bool
}

const (
	extendedTable = "Extended Offset Table"
	basicTable    = "Basic Offset Table"
)

// newNativeFrameIndex indexes native (uncompressed) Pixel Data of frames
// frames of frameSize bytes each. Native frames are contiguous with no item
// headers (PS3.5 §8.1.1), so positions are computed, not read; the value
// must hold them all.
func newNativeFrameIndex(size int64, src io.ReaderAt, pd idicom.PixelData, frameSize int64, frames int) (*frameIndex, error) {
	if !pd.Located() {
		return nil, errors.New("dicom: Pixel Data not located")
	}
	if pd.Encapsulated {
		return nil, errors.New("dicom: Pixel Data is encapsulated")
	}
	if frameSize <= 0 || frames <= 0 {
		return nil, fmt.Errorf("dicom: native Pixel Data: bad frame size %d × %d frames", frameSize, frames)
	}
	need := frameSize * int64(frames)
	if int64(pd.Length) < need {
		return nil, fmt.Errorf("dicom: native Pixel Data is %d bytes; %d frames of %d bytes need %d", pd.Length, frames, frameSize, need)
	}
	if pd.ValueOffset+need > size {
		return nil, fmt.Errorf("dicom: native Pixel Data (%d bytes at %d) overruns the file", need, pd.ValueOffset)
	}
	return &frameIndex{src: src, size: size, first: pd.ValueOffset, nativeSize: frameSize, nativeCount: frames}, nil
}

// newFrameIndex reads the Basic Offset Table of the encapsulated Pixel Data
// that pd locates in src (size bytes) and picks the frame-position source.
func newFrameIndex(src io.ReaderAt, size int64, pd idicom.PixelData) (*frameIndex, error) {
	if !pd.Located() {
		return nil, errors.New("dicom: Pixel Data not located")
	}
	if !pd.Encapsulated {
		return nil, errors.New("dicom: Pixel Data is not encapsulated")
	}
	botLen, err := readItemHeader(src, size, pd.ValueOffset)
	if err != nil {
		return nil, fmt.Errorf("dicom: Basic Offset Table: %w", err)
	}
	fi := &frameIndex{src: src, size: size, first: pd.ValueOffset + 8 + botLen}
	if fi.first > size {
		return nil, fmt.Errorf("dicom: Basic Offset Table length %d overruns file", botLen)
	}
	switch {
	case len(pd.ExtendedOffsets) != len(pd.ExtendedLengths):
		fi.rejected = fmt.Sprintf("%s has %d entries but its Lengths table has %d", extendedTable, len(pd.ExtendedOffsets), len(pd.ExtendedLengths))
		fi.malformed = true
	case len(pd.ExtendedOffsets) > 0:
		fi.table = extendedTable
		fi.offsets = make([]int64, len(pd.ExtendedOffsets))
		fi.lengths = make([]int64, len(pd.ExtendedOffsets))
		for i, o := range pd.ExtendedOffsets {
			l := pd.ExtendedLengths[i]
			if o > uint64(size) || l > uint64(size) {
				fi.rejected = fmt.Sprintf("%s entry %d is past the end of the file", extendedTable, i)
				fi.malformed = true
				break
			}
			fi.offsets[i] = fi.first + int64(o)
			fi.lengths[i] = int64(l)
		}
	case botLen%4 != 0:
		fi.rejected = fmt.Sprintf("%s length %d is not a multiple of 4", basicTable, botLen)
		fi.malformed = true
	case botLen > 0:
		fi.table = basicTable
		b := make([]byte, botLen)
		if _, err := src.ReadAt(b, pd.ValueOffset+8); err != nil {
			return nil, fmt.Errorf("dicom: Basic Offset Table: %w", err)
		}
		fi.offsets = make([]int64, botLen/4)
		for i := range fi.offsets {
			fi.offsets[i] = fi.first + int64(binary.LittleEndian.Uint32(b[i*4:]))
		}
	}
	if fi.rejected == "" && fi.offsets != nil {
		if p, malformed := fi.tableProblem(); p != "" {
			fi.rejected, fi.malformed = fi.table+" "+p, malformed
		}
	}
	if fi.rejected != "" {
		// Writers exist that leave the table zero-filled or otherwise wrong
		// (it was never read before wsireader#21); walk the items instead.
		fi.offsets, fi.lengths, fi.table = nil, nil, ""
	}
	return fi, nil
}

// tableProblem sanity-checks the offset table and returns what is wrong with
// it, or "". PS3.5 §A.4 makes each entry the offset of a frame's first
// fragment item, measured from the first item after the table, so a table
// that doesn't start at 0, doesn't strictly increase, or whose last entry
// isn't at an item is malformed. The reader also needs the last frame's item
// to end at the Sequence Delimitation Item (or the end of the file), since it
// reads one fragment per frame; a table that fails only that check is not
// malformed (the last frame may span several fragments), so malformed is
// false for it. The last checks cost two small reads. A table that passes and
// is still wrong fails the frame reads it misdirects (each read checks its
// item tag) in most cases; Validate compares it with the items in full.
func (fi *frameIndex) tableProblem() (problem string, malformed bool) {
	offs := fi.offsets
	if offs[0] != fi.first {
		return fmt.Sprintf("does not start at 0 (first entry %d)", offs[0]-fi.first), true
	}
	for i := 1; i < len(offs); i++ {
		if offs[i] <= offs[i-1] {
			return fmt.Sprintf("is not increasing (entry %d is %d, entry %d is %d)", i-1, offs[i-1]-fi.first, i, offs[i]-fi.first), true
		}
	}
	last := offs[len(offs)-1]
	l, err := readItemHeader(fi.src, fi.size, last)
	if err != nil {
		return fmt.Sprintf("last entry doesn't point at an item: %v", err), true
	}
	end := last + 8 + l
	if end == fi.size {
		return "", false
	}
	var t [4]byte
	if end+4 <= fi.size {
		if _, err := fi.src.ReadAt(t[:], end); err == nil && binary.LittleEndian.Uint32(t[:]) == seqDelimTag {
			return "", false
		}
	}
	return "leaves fragments after the last frame's first fragment (one frame per fragment can't be assumed)", false
}

// readItemHeader reads the item header at off and returns its value length.
func readItemHeader(src io.ReaderAt, size, off int64) (int64, error) {
	if off < 0 || off+8 > size {
		return 0, fmt.Errorf("item header at %d overruns file", off)
	}
	var h [8]byte
	if _, err := src.ReadAt(h[:], off); err != nil {
		return 0, err
	}
	if t := binary.LittleEndian.Uint32(h[:]); t != itemTag {
		return 0, fmt.Errorf("expected an item tag at %d, got % x", off, h[:4])
	}
	l := int64(binary.LittleEndian.Uint32(h[4:]))
	if l == idicom.UndefinedLength || off+8+l > size {
		return 0, fmt.Errorf("item at %d: length %d overruns file", off, l)
	}
	return l, nil
}

// walkWindow is the read size of the item-header walk.
const walkWindow = 64 << 10

// walk reads the item headers from the first frame to the Sequence
// Delimitation Item (or end of file), once, and stores a successful walk in
// the frame-index cache.
func (fi *frameIndex) walk() ([]int64, []int64, error) {
	return fi.walkContext(context.Background())
}

// walkContext is walk, stopped when ctx is done (#220). A stopped walk
// returns ctx's error and records nothing: the level still needs a walk,
// and the next one starts over (decided). A reader waiting for it walks
// then itself.
func (fi *frameIndex) walkContext(ctx context.Context) ([]int64, []int64, error) {
	if !fi.walked.Load() {
		fi.walkMu.Lock()
		defer fi.walkMu.Unlock()
		if !fi.walked.Load() {
			offs, lens, err := walkItems(ctx, fi.src, fi.size, fi.first)
			if cerr := ctx.Err(); cerr != nil && errors.Is(err, cerr) {
				return nil, nil, err
			}
			fi.walkOffsets, fi.walkLengths, fi.walkErr = offs, lens, err
			if err == nil {
				fi.store()
			}
			fi.walked.Store(true)
		}
	}
	return fi.walkOffsets, fi.walkLengths, fi.walkErr
}

// walkItems reads the item headers of src (size bytes) from first to the
// Sequence Delimitation Item (or end of file) and returns each item's
// offset and value length. The items are contiguous: each starts where the
// one before it ends. It stops with ctx's error when ctx is done, checked
// before each read.
func walkItems(ctx context.Context, src io.ReaderAt, size, first int64) (offs, lens []int64, err error) {
	// Headers are read through a window, so frames smaller than the window
	// cost one read per several headers.
	var win []byte
	var winOff int64
	for p := first; p+8 <= size; {
		if p < winOff || p+8 > winOff+int64(len(win)) {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			n := min(int64(walkWindow), size-p)
			if win == nil {
				win = make([]byte, walkWindow)
			}
			if got, err := src.ReadAt(win[:n], p); int64(got) < n {
				return nil, nil, fmt.Errorf("dicom: read item header at %d: %w", p, err)
			}
			win, winOff = win[:n], p
		}
		h := win[p-winOff : p-winOff+8]
		t := binary.LittleEndian.Uint32(h[:])
		if t == seqDelimTag {
			break
		}
		if t != itemTag {
			return nil, nil, fmt.Errorf("dicom: unexpected item tag at %d: % x", p, h[:4])
		}
		l := int64(binary.LittleEndian.Uint32(h[4:]))
		if p+8+l > size {
			return nil, nil, fmt.Errorf("dicom: fragment at %d overruns file", p+8)
		}
		offs = append(offs, p)
		lens = append(lens, l)
		p += 8 + l
		if p < size && p+8 > size {
			return nil, nil, fmt.Errorf("dicom: truncated item header at %d", p)
		}
	}
	return offs, lens, nil
}

// frame returns a copy of frame i's bytes (its item's value).
func (fi *frameIndex) frame(i int) ([]byte, error) {
	if fi.nativeSize > 0 {
		if i < 0 || i >= fi.nativeCount {
			return nil, fmt.Errorf("dicom: frame %d out of range (%d frames)", i, fi.nativeCount)
		}
		out := make([]byte, fi.nativeSize)
		if _, err := fi.src.ReadAt(out, fi.first+int64(i)*fi.nativeSize); err != nil {
			return nil, fmt.Errorf("dicom: read frame %d: %w", i, err)
		}
		return out, nil
	}
	offs, lens := fi.offsets, fi.lengths
	if offs == nil {
		var err error
		if offs, lens, err = fi.walk(); err != nil {
			return nil, err
		}
	}
	if i < 0 || i >= len(offs) {
		return nil, fmt.Errorf("dicom: frame %d out of range (%d frames)", i, len(offs))
	}
	off := offs[i]
	// guess is the expected item value length, so one read usually fetches
	// header and value together: the table length rounded up to even (items
	// are even-length, PS3.5 §A.4), else the gap to the next offset.
	var guess int64
	switch {
	case lens != nil:
		guess = lens[i] + lens[i]&1
	case i+1 < len(offs):
		guess = offs[i+1] - off - 8
	}
	if guess < 0 || off+8+guess > fi.size {
		guess = 0
	}
	if off < 0 || off+8 > fi.size {
		return nil, fmt.Errorf("dicom: frame %d at %d overruns file", i, off)
	}
	buf := make([]byte, 8+guess)
	if _, err := fi.src.ReadAt(buf, off); err != nil {
		return nil, fmt.Errorf("dicom: read frame %d: %w", i, err)
	}
	if t := binary.LittleEndian.Uint32(buf); t != itemTag {
		return nil, fmt.Errorf("dicom: frame %d: expected an item tag at %d, got % x", i, off, buf[:4])
	}
	l := int64(binary.LittleEndian.Uint32(buf[4:]))
	if l <= guess {
		return buf[8 : 8+l : 8+l], nil
	}
	if off+8+l > fi.size {
		return nil, fmt.Errorf("dicom: frame %d: length %d overruns file", i, l)
	}
	out := make([]byte, l)
	if _, err := fi.src.ReadAt(out, off+8); err != nil {
		return nil, fmt.Errorf("dicom: read frame %d: %w", i, err)
	}
	return out, nil
}

// location returns where frame i's bytes lie in the file: the bytes frame
// returns. Native frames are computed; an encapsulated frame is its item's
// value, whose length comes from the walk or from reading the 8-byte item
// header (an offset table's lengths aren't trusted for this). A walk from
// the frame-index cache (#220) is checked like a table: its item header is
// read, as frame reads it.
func (fi *frameIndex) location(i int) (int64, int64, error) {
	if fi.nativeSize > 0 {
		if i < 0 || i >= fi.nativeCount {
			return 0, 0, fmt.Errorf("dicom: frame %d out of range (%d frames)", i, fi.nativeCount)
		}
		return fi.first + int64(i)*fi.nativeSize, fi.nativeSize, nil
	}
	offs := fi.offsets
	if offs == nil {
		walkOffs, walkLens, err := fi.walk()
		if err != nil {
			return 0, 0, err
		}
		if i < 0 || i >= len(walkOffs) {
			return 0, 0, fmt.Errorf("dicom: frame %d out of range (%d frames)", i, len(walkOffs))
		}
		if fi.cached {
			l, err := readItemHeader(fi.src, fi.size, walkOffs[i])
			if err != nil {
				return 0, 0, fmt.Errorf("dicom: frame %d: %w", i, err)
			}
			if l != walkLens[i] {
				return 0, 0, fmt.Errorf("dicom: frame %d: the item at %d holds %d bytes, not the %d indexed", i, walkOffs[i], l, walkLens[i])
			}
		}
		return walkOffs[i] + 8, walkLens[i], nil
	}
	if i < 0 || i >= len(offs) {
		return 0, 0, fmt.Errorf("dicom: frame %d out of range (%d frames)", i, len(offs))
	}
	off := offs[i]
	if off < 0 || off+8 > fi.size {
		return 0, 0, fmt.Errorf("dicom: frame %d at %d overruns file", i, off)
	}
	var h [8]byte
	if _, err := fi.src.ReadAt(h[:], off); err != nil {
		return 0, 0, fmt.Errorf("dicom: read frame %d header: %w", i, err)
	}
	if t := binary.LittleEndian.Uint32(h[:]); t != itemTag {
		return 0, 0, fmt.Errorf("dicom: frame %d: expected an item tag at %d, got % x", i, off, h[:4])
	}
	l := int64(binary.LittleEndian.Uint32(h[4:]))
	if off+8+l > fi.size {
		return 0, 0, fmt.Errorf("dicom: frame %d: length %d overruns file", i, l)
	}
	return off + 8, l, nil
}

// maxLength returns the largest frame length, or 0 if it can't be found.
// With the Extended Offset Table it needs no reads; with the Basic Offset
// Table one (the last frame's header); otherwise it walks.
func (fi *frameIndex) maxLength() int {
	if fi.nativeSize > 0 {
		return int(fi.nativeSize)
	}
	var m int64
	switch {
	case fi.lengths != nil:
		for _, l := range fi.lengths {
			m = max(m, l+l&1)
		}
	case fi.offsets != nil:
		n := len(fi.offsets)
		for i := 0; i+1 < n; i++ {
			m = max(m, fi.offsets[i+1]-fi.offsets[i]-8)
		}
		if n > 0 {
			if l, err := readItemHeader(fi.src, fi.size, fi.offsets[n-1]); err == nil {
				m = max(m, l)
			}
		}
	default:
		_, lens, err := fi.walk()
		if err != nil {
			return 0
		}
		for _, l := range lens {
			m = max(m, l)
		}
	}
	return int(m)
}

// indexState reports whether fi's frame positions are known (#220):
// IndexNotNeeded with an offset table or native Pixel Data; else
// IndexNeeded until the walk (or the frame-index cache) has run, then
// IndexBuilt, or IndexFailed if the walk failed. It reads nothing. walked
// is stored after walkErr, so a true walked orders the read of walkErr.
func (fi *frameIndex) indexState() wsireader.IndexState {
	switch {
	case fi.nativeSize > 0 || fi.offsets != nil:
		return wsireader.IndexNotNeeded
	case !fi.walked.Load():
		return wsireader.IndexNeeded
	case fi.walkErr != nil:
		return wsireader.IndexFailed
	default:
		return wsireader.IndexBuilt
	}
}

// knownMaxLength is maxLength when finding it reads no more than one item
// header: with an offset table, for native Pixel Data, or once the walk
// has run (#213). Otherwise it is 0, false: maxLength would walk every
// frame's header, 0.6 s for 116,000 frames.
func (fi *frameIndex) knownMaxLength() (int, bool) {
	if fi.nativeSize == 0 && fi.offsets == nil && !fi.walked.Load() {
		return 0, false
	}
	return fi.maxLength(), true
}

// readFirstFrame returns the bytes of an instance's first (or only) frame:
// for encapsulated Pixel Data, the first fragment, or every fragment
// joined when the instance has one frame (numFrames ≤ 1: PS3.5 §A.4 lets a
// single frame span several fragments); for native Pixel Data, the whole
// value. It reads only that frame. encapsulated reports which form was
// found.
func readFirstFrame(src io.ReaderAt, size int64, pd idicom.PixelData, numFrames int) (data []byte, encapsulated bool, err error) {
	if !pd.Located() {
		return nil, false, errors.New("dicom: Pixel Data not located")
	}
	if pd.Encapsulated {
		fi, err := newFrameIndex(src, size, pd)
		if err != nil {
			return nil, false, err
		}
		if numFrames <= 1 {
			offs, lens, err := fi.walk()
			if err != nil {
				return nil, true, err
			}
			if len(offs) > 1 {
				var total int64
				for _, l := range lens {
					total += l
				}
				out := make([]byte, 0, total)
				for i, off := range offs {
					b := make([]byte, lens[i])
					if _, err := src.ReadAt(b, off+8); err != nil {
						return nil, true, fmt.Errorf("dicom: read fragment %d: %w", i, err)
					}
					out = append(out, b...)
				}
				return out, true, nil
			}
		}
		if fi.offsets == nil {
			// No offset table: the first item after the BOT is frame 0.
			fi.offsets = []int64{fi.first}
		}
		b, err := fi.frame(0)
		return b, true, err
	}
	n := int64(pd.Length)
	if pd.ValueOffset+n > size {
		return nil, false, fmt.Errorf("dicom: native Pixel Data length %d overruns file", n)
	}
	b := make([]byte, n)
	if _, err := src.ReadAt(b, pd.ValueOffset); err != nil {
		return nil, false, fmt.Errorf("dicom: read native Pixel Data: %w", err)
	}
	return b, false, nil
}

// levelFrames is a level's frames across the instances that hold them: one
// instance, or the parts of a concatenation (#28) in frame order. Frame i of
// the level is frame i-starts[p] of part p.
type levelFrames struct {
	parts  []*frameIndex
	starts []int // the level frame index of each part's first frame
}

// locate maps a level frame index to its part and the frame within it. The
// last part takes every index from its start on; its frameIndex bounds it.
func (lf *levelFrames) locate(i int) (*frameIndex, int, error) {
	if i < 0 {
		return nil, 0, fmt.Errorf("dicom: frame %d out of range", i)
	}
	p := len(lf.starts) - 1
	for p > 0 && i < lf.starts[p] {
		p--
	}
	return lf.parts[p], i - lf.starts[p], nil
}

// frame returns a copy of level frame i's bytes.
func (lf *levelFrames) frame(i int) ([]byte, error) {
	fi, j, err := lf.locate(i)
	if err != nil {
		return nil, err
	}
	return fi.frame(j)
}

// maxLength returns the largest frame length over every part.
func (lf *levelFrames) maxLength() int {
	m := 0
	for _, fi := range lf.parts {
		m = max(m, fi.maxLength())
	}
	return m
}

// warm walks every part that needs it, stopping when ctx is done.
func (lf *levelFrames) warm(ctx context.Context) error {
	for _, fi := range lf.parts {
		if fi.nativeSize == 0 && fi.offsets == nil {
			if _, _, err := fi.walkContext(ctx); err != nil { // no offset table: index the frames now
				return err
			}
		}
	}
	return nil
}

// indexState is the level's state over its parts (several for a
// concatenation): IndexFailed if any part failed, else IndexNeeded if any
// part needs a walk, else IndexBuilt if any was walked, else
// IndexNotNeeded.
func (lf *levelFrames) indexState() wsireader.IndexState {
	s := wsireader.IndexNotNeeded
	for _, fi := range lf.parts {
		switch p := fi.indexState(); {
		case p == wsireader.IndexFailed:
			return p
		case p == wsireader.IndexNeeded:
			s = p
		case p == wsireader.IndexBuilt && s == wsireader.IndexNotNeeded:
			s = p
		}
	}
	return s
}

// knownMaxLength is maxLength when every part knows its own without a walk
// (frameIndex.knownMaxLength).
func (lf *levelFrames) knownMaxLength() (int, bool) {
	m := 0
	for _, fi := range lf.parts {
		n, ok := fi.knownMaxLength()
		if !ok {
			return 0, false
		}
		m = max(m, n)
	}
	return m, true
}
