package codestream

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// jbrdOf is the JPEG reconstruction data of one of decoder/jpegxl's test
// files.
func jbrdOf(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "decoder", "jpegxl", "testdata", "jbrd", name+".jxl"))
	if err != nil {
		t.Fatal(err)
	}
	jbrd, err := JXLReconstructionData(b)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return jbrd
}

// TestJBRDMarkerBytes: the declared APP and COM marker sizes, read as
// libjxl reads them. aperio.jpg has one APP14 (Aperio's Adobe segment,
// length 14: 15 bytes with its marker byte); the Philips and CMU-1.tiff
// tiles have none.
func TestJBRDMarkerBytes(t *testing.T) {
	for name, want := range map[string]uint64{"aperio": 15, "philips": 0, "own-dqt": 0} {
		got, err := JBRDMarkerBytes(jbrdOf(t, name))
		if err != nil || got != want {
			t.Errorf("%s: %d, %v; want %d", name, got, err, want)
		}
	}
}

func TestJBRDMarkerBytesErrors(t *testing.T) {
	jbrd := jbrdOf(t, "aperio")
	// 16385 APP0 markers: 6 bits each, all 0x20.
	var w jxlBits
	w.put(0, 1)
	for i := 0; i < 16385; i++ {
		w.put(0xE0-0xC0, 6)
	}
	// libjxl's limit is 16384 markers, EOI included: SOS markers, which
	// declare no sizes, then EOI.
	for n, ok := range map[int]bool{16384: true, 16385: false} {
		var m jxlBits
		m.put(0, 1)
		for i := 0; i < n-1; i++ {
			m.put(0xDA-0xC0, 6)
		}
		m.put(0xD9-0xC0, 6)
		if _, err := JBRDMarkerBytes(m.b); (err == nil) != ok {
			t.Errorf("%d markers: err = %v, want ok %v", n, err, ok)
		}
	}
	for name, tc := range map[string]struct {
		jbrd []byte
		msg  string
	}{
		"empty":            {nil, "marker list"},
		"cut in the list":  {jbrd[:1], "marker list"},
		"too many markers": {w.b, "more than 16384"},
		"cut in the sizes": {jbrdCutInSizes(), "marker sizes"},
	} {
		if _, err := JBRDMarkerBytes(tc.jbrd); err == nil || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: err = %v, want one about the %s", name, err, tc.msg)
		}
	}
}

// jbrdCutInSizes declares an APP0 marker, a scan and EOI, then ends before
// the APP0's size.
func jbrdCutInSizes() []byte {
	var w jxlBits
	w.put(0, 1)
	w.put(0xE0-0xC0, 6)
	w.put(0xDA-0xC0, 6)
	w.put(0xD9-0xC0, 6)
	return w.b
}

// TestJXLReconstructionData: libjxl's encoder layout (jxlp, jbrd, jxlp) is
// reconstruction data; none for a bare codestream.
func TestJXLReconstructionData(t *testing.T) {
	_ = jbrdOf(t, "philips")
	b, err := os.ReadFile(filepath.Join("testdata", "jxl", "64x40.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := JXLReconstructionData(b); !errors.Is(err, ErrNoJBRD) {
		t.Errorf("a bare codestream: err = %v, want ErrNoJBRD", err)
	}
	if boxes, _ := JXLBoxes(b); boxes != nil {
		t.Errorf("a bare codestream has %d boxes", len(boxes))
	}
}

func box(typ string, payload []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(8+len(payload)))
	return append(append(b, typ...), payload...)
}

func jxlpBox(index uint32, last bool, data string) []byte {
	return box("jxlp", jxlp(index, last, []byte(data)))
}

func boxesOf(boxes ...[]byte) []byte {
	b := box("JXL ", []byte{0x0D, 0x0A, 0x87, 0x0A})
	for _, x := range boxes {
		b = append(b, x...)
	}
	return b
}

// TestJXLReconstructionDataRules: libjxl's rules (decode.cc, measured on
// 0.11 and 0.12 by the #156 review): it reads no box after the last
// codestream part has joined, refuses a second jbrd before then, and
// requires ftyp second and a jxlp index. Under ftyp minor version 1 the
// last part joins once the parts before it have, wherever it is.
func TestJXLReconstructionDataRules(t *testing.T) {
	ftyp := box("ftyp", []byte("jxl \x00\x00\x00\x00jxl "))
	v1 := box("ftyp", []byte("jxl \x00\x00\x00\x01jxl "))
	jbrd := box("jbrd", []byte("data"))
	other := box("jbrd", []byte("more"))
	for name, tc := range map[string]struct {
		src  []byte
		want string // the payload, or the error's text
		none bool   // the error wraps ErrNoJBRD
	}{
		"encoder layout":           {boxesOf(ftyp, jxlpBox(0, false, "hdr"), jbrd, jxlpBox(1, true, "frame")), "data", false},
		"before jxlc":              {boxesOf(ftyp, jbrd, box("jxlc", []byte("cs"))), "data", false},
		"a second after the end":   {boxesOf(ftyp, jbrd, box("jxlc", []byte("cs")), other), "data", false},
		"after the end only":       {boxesOf(ftyp, box("jxlc", []byte("cs")), jbrd), "only after", true},
		"after the last jxlp":      {boxesOf(ftyp, jxlpBox(0, false, "a"), jxlpBox(1, true, "b"), jbrd), "only after", true},
		"none":                     {boxesOf(ftyp, box("jxlc", []byte("cs"))), "no jbrd", true},
		"two before the end":       {boxesOf(ftyp, jbrd, other, box("jxlc", []byte("cs"))), "two jbrd", false},
		"no ftyp second":           {boxesOf(jbrd, ftyp, box("jxlc", []byte("cs"))), "not ftyp", false},
		"a jxlp without index":     {boxesOf(ftyp, box("jxlp", []byte{0, 0}), jbrd), "shorter than its index", false},
		"short jxlp after the end": {boxesOf(ftyp, jbrd, box("jxlc", []byte("cs")), box("jxlp", nil)), "data", false},
		// Out of order: the codestream ends when box 1 has joined, then 2.
		"after a held last box":     {boxesOf(v1, jxlpBox(0, false, "a"), jxlpBox(2, true, "c"), jbrd, jxlpBox(1, false, "b")), "data", false},
		"after a held last box, v0": {boxesOf(ftyp, jxlpBox(0, false, "a"), jxlpBox(2, true, "c"), jbrd, jxlpBox(1, false, "b")), "out of order", false},
		"after the reordered end":   {boxesOf(v1, jxlpBox(0, false, "a"), jxlpBox(2, true, "c"), jxlpBox(1, false, "b"), jbrd), "only after", true},
		"a box missing":             {boxesOf(v1, jbrd, jxlpBox(0, false, "a"), jxlpBox(2, true, "c")), "missing", false},
	} {
		got, err := JXLReconstructionData(tc.src)
		switch {
		case err == nil:
			if string(got) != tc.want {
				t.Errorf("%s: %q, want %q", name, got, tc.want)
			}
		case !strings.Contains(err.Error(), tc.want) || errors.Is(err, ErrNoJBRD) != tc.none:
			t.Errorf("%s: err = %v; want one about %q (ErrNoJBRD %v)", name, err, tc.want, tc.none)
		}
	}
}

func TestJXLBoxesUnread(t *testing.T) {
	ftyp := box("ftyp", []byte("jxl \x00\x00\x00\x00jxl "))
	last0 := append(binary.BigEndian.AppendUint32(nil, 0), "jxlc rest"...) // size 0: to the end
	for name, tc := range map[string]struct {
		src    []byte
		boxes  int
		unread int
	}{
		"whole":                {boxesOf(ftyp), 2, 0},
		"a size-0 last box":    {append(boxesOf(ftyp), last0...), 3, 0},
		"cut short":            {append(boxesOf(ftyp), box("jxlc", []byte("cs"))[:9]...), 3, 0},
		"DICOM's padding byte": {append(boxesOf(ftyp), 0), 2, 1},
		"a size under 8":       {append(boxesOf(ftyp), 0, 0, 0, 4, 'j', 'x', 'l', 'c'), 2, 8},
		"a short 64-bit size":  {append(boxesOf(ftyp), 0, 0, 0, 1, 'j', 'x', 'l', 'c', 0), 2, 9},
	} {
		boxes, unread := JXLBoxes(tc.src)
		if len(boxes) != tc.boxes || unread != tc.unread {
			t.Errorf("%s: %d boxes, %d bytes unread; want %d, %d", name, len(boxes), unread, tc.boxes, tc.unread)
		}
	}
}

// TestJBRDMarkerBytesFields: crafted headers whose totals are known. APP
// types use every U32 form (0; 1; 2 plus 1 bit; 4 plus 2 bits, which
// libjxl then refuses, but its bits must still be read), COM markers count
// their lengths, and each run of data between markers (0xFF) 64 KiB.
func TestJBRDMarkerBytesFields(t *testing.T) {
	type app struct {
		selector, extraBits, extra uint64
		length                     uint64 // declared, minus 1
	}
	for name, tc := range map[string]struct {
		apps    []app
		coms    []uint64
		between int
		want    uint64
	}{
		"type 0":                {apps: []app{{0, 0, 0, 13}}, want: 14},
		"type 1":                {apps: []app{{1, 0, 0, 99}}, want: 100},
		"type 2 or 3":           {apps: []app{{2, 1, 1, 9}}, want: 10},
		"types 4 to 7":          {apps: []app{{3, 2, 3, 99}, {0, 0, 0, 4}}, want: 105},
		"COM markers":           {coms: []uint64{4, 65535}, want: 5 + 65536},
		"data between":          {between: 2, want: 2 << 16},
		"all of them, in order": {apps: []app{{2, 1, 0, 1}, {3, 2, 1, 2}}, coms: []uint64{3}, between: 1, want: 2 + 3 + 4 + 1<<16},
	} {
		var w jxlBits
		w.put(0, 1)
		for range tc.apps {
			w.put(0xE1-0xC0, 6)
		}
		for range tc.coms {
			w.put(0xFE-0xC0, 6)
		}
		for i := 0; i < tc.between; i++ {
			w.put(0xFF-0xC0, 6)
		}
		w.put(0xDA-0xC0, 6)
		w.put(0xD9-0xC0, 6)
		for _, a := range tc.apps {
			w.put(a.selector, 2)
			w.put(a.extra, int(a.extraBits))
			w.put(a.length, 16)
		}
		for _, c := range tc.coms {
			w.put(c, 16)
		}
		got, err := JBRDMarkerBytes(w.b)
		if err != nil || got != tc.want {
			t.Errorf("%s: %d, %v; want %d", name, got, err, tc.want)
		}
	}
}

// jxlpRaw is a jxlp box of a counter and data, with the last flag set when
// last is true, declaring size bytes when size isn't -1 (0: running to the
// end of the file; more than it holds: cut short).
func jxlpRaw(counter uint32, last bool, data string, size int) []byte {
	b := box("jxlp", jxlp(counter, last, []byte(data)))
	if size >= 0 {
		binary.BigEndian.PutUint32(b, uint32(size))
	}
	return b
}

// TestJXLCodestreamJoin: jxlp boxes are joined as libjxl 0.12 and 0.13 join
// them (decode.cc): in counter order, those that come early held for
// their turn only under ftyp minor version 1; duplicates, a box missing,
// a box after the last and an early box that isn't whole are refused.
func TestJXLCodestreamJoin(t *testing.T) {
	v0 := box("ftyp", []byte("jxl \x00\x00\x00\x00jxl "))
	v1 := box("ftyp", []byte("jxl \x00\x00\x00\x01jxl "))
	p := func(counter uint32, data string) []byte { return jxlpBox(counter, false, data) }
	last := func(counter uint32, data string) []byte { return jxlpBox(counter, true, data) }
	for name, tc := range map[string]struct {
		src  []byte
		want string // the codestream, or the error's text
		err  bool
	}{
		"in order":         {boxesOf(v0, p(0, "ab"), p(1, "cd"), last(2, "ef")), "abcdef", false},
		"in order, v1":     {boxesOf(v1, p(0, "ab"), p(1, "cd"), last(2, "ef")), "abcdef", false},
		"one box":          {boxesOf(v1, last(0, "abc")), "abc", false},
		"reordered":        {boxesOf(v1, p(0, "a"), last(2, "c"), p(1, "b")), "abc", false},
		"reordered, first": {boxesOf(v1, last(2, "c"), p(1, "b"), p(0, "a")), "abc", false},
		// libjxl's own order for a streamed frame: the last box before two
		// held ones and the box whose turn it is.
		"the encoder's order": {boxesOf(v1, p(0, "a"), p(1, "b"), p(3, "d"), p(5, "f"), last(6, "g"), p(4, "e"), p(2, "c")), "abcdefg", false},
		// The last box held, then one in its turn joins the rest.
		"last flag early": {boxesOf(v1, p(0, "a"), last(3, "d"), p(2, "c"), p(1, "b")), "abcd", false},
		"last flag late":  {boxesOf(v1, p(0, "a"), p(2, "c"), p(1, "b"), last(3, "d")), "abcd", false},
		// Out of order needs ftyp minor version 1, as libjxl refuses it.
		"reordered, v0":          {boxesOf(v0, p(0, "a"), last(2, "c"), p(1, "b")), "out of order", true},
		"reordered, no ftyp":     {boxesOf(p(0, "a"), last(2, "c"), p(1, "b")), "out of order", true},
		"reordered, ftyp third":  {boxesOf(p(0, "a"), v1, last(2, "c"), p(1, "b")), "out of order", true},
		"reordered, ftyp short":  {boxesOf(box("ftyp", []byte("jxl \x00\x00\x00\x01")), p(0, "a"), last(2, "c"), p(1, "b")), "out of order", true},
		"reordered, other brand": {boxesOf(box("ftyp", []byte("jxlx\x00\x00\x00\x01jxl ")), p(0, "a"), last(2, "c"), p(1, "b")), "out of order", true},
		"reordered, v2":          {boxesOf(box("ftyp", []byte("jxl \x00\x00\x00\x02jxl ")), p(0, "a"), last(2, "c"), p(1, "b")), "out of order", true},
		"not from 0, v0":         {boxesOf(v0, last(1, "b")), "out of order", true},
		"duplicate in turn":      {boxesOf(v1, p(0, "a"), p(0, "a"), last(1, "b")), "repeated", true},
		"duplicate held":         {boxesOf(v1, p(0, "a"), p(2, "c"), p(2, "c"), p(1, "b"), last(3, "d")), "repeated", true},
		// Joined twice, the held duplicate would take box 3's turn: only
		// the check when it is popped refuses it.
		"duplicate held, no box 3": {boxesOf(v1, p(0, "a"), p(2, "c"), p(2, "c"), p(1, "b"), last(4, "e")), "repeated", true},
		"duplicate after joining":  {boxesOf(v1, p(0, "a"), p(2, "c"), p(1, "b"), p(2, "c"), last(3, "d")), "repeated", true},
		"duplicate last":           {boxesOf(v1, p(0, "a"), last(2, "c"), last(2, "c"), p(1, "b")), "after the last", true},
		// A gap: what follows it never joins, so libjxl's codestream ends
		// before it.
		"a box missing":  {boxesOf(v1, p(0, "a"), last(2, "c")), "box 1 missing", true},
		"none from 0":    {boxesOf(v1, p(1, "b"), last(2, "c")), "box 0 missing", true},
		"after the last": {boxesOf(v1, p(0, "a"), p(2, "c"), last(1, "b")), "after the last", true},
		// A box after the codestream is complete isn't read.
		"a jxlp after the last":         {boxesOf(v1, p(0, "a"), last(1, "b"), p(2, "c")), "ab", false},
		"a held jxlp after the last":    {boxesOf(v1, p(0, "a"), last(2, "c"), p(1, "b"), p(3, "d")), "abc", false},
		"a damaged box after the last":  {append(boxesOf(v1, p(0, "a"), last(2, "c"), p(1, "b")), 0, 0, 0, 3, 'x', 'x', 'x', 'x'), "abc", false},
		"jxlc after jxlp":               {boxesOf(v1, p(0, "a"), box("jxlc", []byte("b"))), "jxlc box after", true},
		"jxlc after a held jxlp":        {boxesOf(v1, p(1, "b"), box("jxlc", []byte("a"))), "jxlc box after", true},
		"a held box cut short":          {append(boxesOf(v1, p(0, "a")), jxlpRaw(2, true, "c", 100)...), "cut short", true},
		"a held box to the end":         {append(boxesOf(v1, p(0, "a")), jxlpRaw(2, true, "c", 0)...), "cut short", true},
		"a box in turn to the end":      {append(boxesOf(v1, p(0, "a"), p(2, "c")), jxlpRaw(1, true, "b", 0)...), "after the last", true},
		"held after a box to the end":   {append(boxesOf(v1, p(0, "a"), last(2, "c")), jxlpRaw(1, false, "b", 0)...), "can't join", true},
		"held after a box cut short":    {append(boxesOf(v1, p(0, "a"), last(2, "c")), jxlpRaw(1, false, "b", 100)...), "can't join", true},
		"in order, the last cut short":  {append(boxesOf(v1, p(0, "a")), jxlpRaw(1, true, "b", 100)...), "ab", false},
		"in order, the last to the end": {append(boxesOf(v0, p(0, "a")), jxlpRaw(1, true, "b", 0)...), "ab", false},
	} {
		got, err := jxlCodestream(tc.src, -1)
		switch {
		case tc.err && err == nil:
			t.Errorf("%s: %q, want an error about %q", name, got, tc.want)
		case tc.err && !strings.Contains(err.Error(), tc.want):
			t.Errorf("%s: err = %v, want one about %q", name, err, tc.want)
		case !tc.err && (err != nil || string(got) != tc.want):
			t.Errorf("%s: %q, %v; want %q", name, got, err, tc.want)
		}
		if tc.err {
			continue
		}
		// With a limit, the codestream's start, from the same boxes.
		for _, limit := range []int{1, 2, 3} {
			got, err := jxlCodestream(tc.src, limit)
			if want := tc.want[:min(limit, len(tc.want))]; err != nil || string(got) != want {
				t.Errorf("%s, limit %d: %q, %v; want %q", name, limit, got, err, want)
			}
		}
	}
}

// TestJXLOutOfOrder: JXLOutOfOrder reports a container whose jxlp boxes
// join in another order than the file's, refused or not, and nothing else.
func TestJXLOutOfOrder(t *testing.T) {
	v0 := box("ftyp", []byte("jxl \x00\x00\x00\x00jxl "))
	v1 := box("ftyp", []byte("jxl \x00\x00\x00\x01jxl "))
	p := func(counter uint32, data string) []byte { return jxlpBox(counter, false, data) }
	last := func(counter uint32, data string) []byte { return jxlpBox(counter, true, data) }
	for name, tc := range map[string]struct {
		src  []byte
		want bool
	}{
		"a bare codestream":   {[]byte{0xFF, 0x0A, 0, 0}, false},
		"jxlc":                {boxesOf(v1, box("jxlc", []byte("abc"))), false},
		"in order":            {boxesOf(v1, p(0, "a"), p(1, "b"), last(2, "c")), false},
		"reordered":           {boxesOf(v1, p(0, "a"), last(2, "c"), p(1, "b")), true},
		"the last box first":  {boxesOf(v1, last(1, "b"), p(0, "a")), true},
		"reordered, v0":       {boxesOf(v0, p(0, "a"), last(2, "c"), p(1, "b")), false}, // refused, nothing held
		"held, then refused":  {boxesOf(v1, p(0, "a"), p(2, "c"), last(1, "b")), true},
		"a box missing":       {boxesOf(v1, p(0, "a"), last(2, "c")), true},
		"in order, then more": {boxesOf(v1, p(0, "a"), last(1, "b"), p(5, "f")), false},
	} {
		if got := JXLOutOfOrder(tc.src); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// TestJXLCodestreamHeldLimit: libjxl holds at most 2^20 boxes for their
// turn (kNumBuffersLimit), and so does the join: 2^20 held boxes before
// box 0 join, one more is refused.
func TestJXLCodestreamHeldLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("12 MiB containers")
	}
	held := func(n int) []byte {
		b := boxesOf(box("ftyp", []byte("jxl \x00\x00\x00\x01jxl ")))
		b = append(b, jxlpBox(uint32(n), true, "")...)
		for i := n - 1; i >= 1; i-- {
			b = append(b, jxlpBox(uint32(i), false, "")...)
		}
		return append(b, jxlpBox(0, false, "x")...)
	}
	if cs, err := jxlCodestream(held(maxHeldJXLP), -1); err != nil || string(cs) != "x" {
		t.Errorf("%d boxes held: %q, %v; want %q", maxHeldJXLP, cs, err, "x")
	}
	if _, err := jxlCodestream(held(maxHeldJXLP+1), -1); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("%d boxes held: err = %v, want the limit's", maxHeldJXLP+1, err)
	}
}

// TestJXLCodestreamAllocation: joining allocates the codestream once, and
// 8 bytes for each jxlp box after the first one held: at most the input's
// size, before the allocator rounds them up, however many boxes there are
// and in whatever order. Each layout has 20,000 boxes.
func TestJXLCodestreamAllocation(t *testing.T) {
	const n = 20000
	v1 := box("ftyp", []byte("jxl \x00\x00\x00\x01jxl "))
	worst := 0.0
	for name, order := range map[string]func(i int) uint32{
		"in order":            func(i int) uint32 { return uint32(i) },
		"reversed":            func(i int) uint32 { return uint32(n - 1 - i) },
		"pairs swapped":       func(i int) uint32 { return uint32(i ^ 1) },
		"the first one last":  func(i int) uint32 { return uint32((i + 1) % n) },
		"even ones, then odd": func(i int) uint32 { return uint32(2*i%n + 2*i/n) },
	} {
		for _, payload := range []string{"", "a", "0123456789abcdef"} {
			b := boxesOf(v1)
			for i := range n {
				c := order(i)
				b = append(b, jxlpBox(c, c == n-1, payload)...)
			}
			var cs []byte
			var err error
			alloc := testutil.AllocatedBytes(func() { cs, err = jxlCodestream(b, -1) })
			if err != nil || len(cs) != n*len(payload) {
				t.Errorf("%s, %d-byte payloads: %d bytes, %v; want %d", name, len(payload), len(cs), err, n*len(payload))
				continue
			}
			if limit := uint64(len(b)) + joinSlack; alloc > limit {
				t.Errorf("%s, %d-byte payloads: %d bytes in, %d allocated, more than %d", name, len(payload), len(b), alloc, limit)
			}
			worst = max(worst, float64(alloc)/float64(len(b)))
		}
	}
	t.Logf("the join allocated at most %.3f times its input", worst)
}

// joinSlack is what Go's allocator may round the join's two allocations
// up by: a large object to its 8 KiB pages.
const joinSlack = 16 << 10

// TestJXLCodestreamEncoderOrder: the two files libjxl 0.13's encoder wrote
// with JXL_ENC_FRAME_SETTING_OUTPUT_MODE 2 (decoder/jpegxl/testdata/frames)
// hold their jxlp boxes out of counter order, the last box before others,
// and join to the boxes' payloads sorted by counter: the codestream the
// walk reads to its end.
func TestJXLCodestreamEncoderOrder(t *testing.T) {
	for _, name := range []string{"jxlp-out-of-order.jxl", "jxlp-out-of-order-icc.jxl"} {
		data := frameVector(t, name)
		boxes, _ := JXLBoxes(data)
		type part struct {
			counter uint32
			last    bool
			data    []byte
		}
		var parts []part
		for _, b := range boxes {
			if b.Type == "jxlp" {
				i := binary.BigEndian.Uint32(b.Payload)
				parts = append(parts, part{i & 0x7FFFFFFF, i>>31 == 1, b.Payload[4:]})
			}
		}
		if len(parts) < 10 || parts[len(parts)-1].last || !slices.ContainsFunc(parts, func(p part) bool { return p.last }) ||
			slices.IsSortedFunc(parts, func(a, b part) int { return int(a.counter) - int(b.counter) }) {
			t.Fatalf("%s: jxlp boxes %+v aren't out of order with the last box early", name, parts)
		}
		slices.SortFunc(parts, func(a, b part) int { return int(a.counter) - int(b.counter) })
		var want []byte
		for i, p := range parts {
			if p.counter != uint32(i) || p.last != (i == len(parts)-1) {
				t.Fatalf("%s: counters %+v", name, parts)
			}
			want = append(want, p.data...)
		}
		cs, err := jxlCodestream(data, -1)
		if err != nil || !bytes.Equal(cs, want) {
			t.Fatalf("%s: joined %d bytes, %v; want %d", name, len(cs), err, len(want))
		}
		h, err := ReadJXLHeader(data)
		if err != nil || h.End != len(want) || h.Frames != 1 {
			t.Errorf("%s: %+v, %v; want one frame ending at %d", name, h, err, len(want))
		}
		// In file order, the same boxes are refused.
		v0 := bytes.Clone(data)
		v0[12+8+7] = 0 // the ftyp box's minor version
		if _, err := ReadJXLHeader(v0); err == nil || !strings.Contains(err.Error(), "out of order") {
			t.Errorf("%s with ftyp minor version 0: err = %v, want out of order", name, err)
		}
	}
}
