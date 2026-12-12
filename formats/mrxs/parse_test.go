package mrxs

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

func TestParseINI(t *testing.T) {
	src := "\xEF\xBB\xBFignored = before any section\r\n[GENERAL]\r\nSLIDE_ID = ABC\r\nIMAGENUMBER_X = 352\r\n\r\nno equals sign\r\n[LEVEL]\r\nOVERLAP_X = 7.5\r\nBAD = x\r\n"
	f := parseINI([]byte(src))
	if got := f.str("GENERAL", "SLIDE_ID"); got != "ABC" {
		t.Errorf("SLIDE_ID = %q", got)
	}
	if n, err := f.integer("GENERAL", "IMAGENUMBER_X"); err != nil || n != 352 {
		t.Errorf("IMAGENUMBER_X = %d, %v", n, err)
	}
	if x, err := f.float("LEVEL", "OVERLAP_X"); err != nil || x != 7.5 {
		t.Errorf("OVERLAP_X = %v, %v", x, err)
	}
	if _, err := f.integer("LEVEL", "BAD"); err == nil {
		t.Error("BAD parsed as an integer")
	}
	if _, err := f.integer("GENERAL", "MISSING"); err == nil || !strings.Contains(err.Error(), "missing [GENERAL] MISSING") {
		t.Errorf("missing key: err = %v", err)
	}
	if f.intOr("LEVEL", "BAD", 9) != 9 {
		t.Error("intOr didn't fall back")
	}
	if !reflect.DeepEqual(f.order, []string{"GENERAL", "LEVEL"}) {
		t.Errorf("order = %v", f.order)
	}
}

// indexBuilder writes an index file: header, root tables, and records as
// page lists.
type indexBuilder struct {
	b []byte
}

func (ib *indexBuilder) u32(v uint32) int {
	off := len(ib.b)
	ib.b = binary.LittleEndian.AppendUint32(ib.b, v)
	return off
}

func (ib *indexBuilder) put(off int, v uint32) { binary.LittleEndian.PutUint32(ib.b[off:], v) }

// pages appends a record's page list (an empty first page, then one page per
// group) and returns the first page's offset.
func (ib *indexBuilder) pages(groups ...[][]uint32) uint32 {
	first := len(ib.b)
	ib.u32(0)
	nextAt := ib.u32(0)
	for _, g := range groups {
		ib.put(nextAt, uint32(len(ib.b)))
		ib.u32(uint32(len(g)))
		nextAt = ib.u32(0)
		for _, it := range g {
			for _, v := range it {
				ib.u32(v)
			}
		}
	}
	return uint32(first)
}

const testSlideID = "0123456789ABCDEF0123456789ABCDEF"

func buildIndex(hier [][][][]uint32, nonhier [][][][]uint32) []byte {
	ib := &indexBuilder{b: []byte("01.02" + testSlideID)}
	hierRootAt, nonhierRootAt := ib.u32(0), ib.u32(0)
	ib.put(hierRootAt, uint32(len(ib.b)))
	hierTable := len(ib.b)
	for range hier {
		ib.u32(0)
	}
	ib.put(nonhierRootAt, uint32(len(ib.b)))
	nonhierTable := len(ib.b)
	for range nonhier {
		ib.u32(0)
	}
	for i, groups := range hier {
		ib.put(hierTable+4*i, ib.pages(groups...))
	}
	for i, groups := range nonhier {
		ib.put(nonhierTable+4*i, ib.pages(groups...))
	}
	return ib.b
}

func TestParseIndex(t *testing.T) {
	b := buildIndex(
		[][][][]uint32{
			{{{0, 296, 10, 0}, {2, 306, 20, 0}}, {{5, 296, 30, 1}}}, // two pages
			{},
		},
		[][][][]uint32{{{{0, 0, 400, 50, 2}}}},
	)
	ix, err := parseIndex(b, testSlideID, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []indexItem{{image: 0, offset: 296, length: 10, file: 0}, {image: 2, offset: 306, length: 20, file: 0}, {image: 5, offset: 296, length: 30, file: 1}}
	if !reflect.DeepEqual(ix.hier[0], want) || len(ix.hier[1]) != 0 {
		t.Errorf("hier = %+v", ix.hier)
	}
	if !reflect.DeepEqual(ix.nonhier[0], []indexItem{{offset: 400, length: 50, file: 2}}) {
		t.Errorf("nonhier = %+v", ix.nonhier)
	}

	if _, err := parseIndex(b, "FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF", 2, 1); err == nil || !strings.Contains(err.Error(), "is for slide") {
		t.Errorf("wrong slide: err = %v", err)
	}
	if _, err := parseIndex(b[:20], testSlideID, 2, 1); err == nil {
		t.Error("truncated index: no error")
	}
	// A page whose next pointer points back at itself.
	loop := append([]byte(nil), b...)
	hierTable := binary.LittleEndian.Uint32(loop[len("01.02"+testSlideID):]) // the hierarchical root pointer
	firstPage := binary.LittleEndian.Uint32(loop[hierTable:])                // record 0's first page
	binary.LittleEndian.PutUint32(loop[firstPage+4:], firstPage)
	if _, err := parseIndex(loop, testSlideID, 2, 1); err == nil || !strings.Contains(err.Error(), "loops") {
		t.Errorf("looping page list: err = %v", err)
	}
	// A page claiming more items than the file holds.
	big := buildIndex([][][][]uint32{{{{0, 296, 10, 0}}}}, nil)
	pageCount := len(big) - 4*4 - 8 // the data page's count field
	binary.LittleEndian.PutUint32(big[pageCount:], 1000)
	if _, err := parseIndex(big, testSlideID, 1, 0); err == nil || !strings.Contains(err.Error(), "past the end") {
		t.Errorf("oversized page: err = %v", err)
	}
}

func TestCheckDataHeader(t *testing.T) {
	ascii := []byte("01.01" + testSlideID + "007")
	if err := checkDataHeader(ascii, testSlideID, 7); err != nil {
		t.Errorf("ASCII header: %v", err)
	}
	if err := checkDataHeader(ascii, testSlideID, 8); err == nil {
		t.Error("ASCII header with the wrong file number: no error")
	}
	wide := []byte("01.01" + utf16LE(testSlideID[:16]) + "0\x000")
	if err := checkDataHeader(wide, testSlideID, 19); err != nil {
		t.Errorf("UTF-16LE header: %v", err)
	}
	if err := checkDataHeader(wide, testSlideID, 119); err == nil {
		t.Error("UTF-16LE header with the wrong leading digit: no error")
	}
	other := []byte("01.01" + strings.Repeat("F", 32) + "007")
	if err := checkDataHeader(other, testSlideID, 7); err == nil || !strings.Contains(err.Error(), "another slide") {
		t.Errorf("other slide: err = %v", err)
	}
}

func positionBytes(ps []cameraPos) []byte {
	var b []byte
	for _, p := range ps {
		f := byte(0)
		if p.scanned {
			f = 1
		}
		b = append(b, f)
		b = binary.LittleEndian.AppendUint32(b, uint32(int32(p.x)))
		b = binary.LittleEndian.AppendUint32(b, uint32(int32(p.y)))
	}
	return b
}

func TestDecodePositions(t *testing.T) {
	want := []cameraPos{{x: -5, y: 10, scanned: true}, {x: 1240, y: 7}, {x: 2480, y: -3, scanned: true}}
	raw := positionBytes(want)
	got, err := decodePositions(raw, false, 3)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("raw: %+v, %v", got, err)
	}
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	w.Write(raw)
	w.Close()
	if got, err := decodePositions(z.Bytes(), true, 3); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("zlib: %+v, %v", got, err)
	}
	if _, err := decodePositions(raw, false, 4); err == nil {
		t.Error("wrong grid size: no error")
	}
	if _, err := decodePositions(raw[:10], false, 1); err == nil {
		t.Error("partial entry: no error")
	}
	if _, err := decodePositions([]byte("not zlib"), true, 1); err == nil {
		t.Error("bad zlib stream: no error")
	}
	bad := append([]byte(nil), z.Bytes()...)
	bad[len(bad)-1] ^= 0xFF // break the Adler-32 checksum
	if _, err := decodePositions(bad, true, 3); err == nil {
		t.Error("bad zlib checksum: no error")
	}
}

func TestSlideFolder(t *testing.T) {
	dir := t.TempDir()
	mrxs := filepath.Join(dir, "S.mrxs")
	os.WriteFile(mrxs, []byte{0xFF, 0xD8}, 0o644) // a .mrxs is just a JPEG
	if IsMRXS(mrxs) {
		t.Error("IsMRXS without the data folder")
	}
	os.Mkdir(filepath.Join(dir, "S"), 0o755)
	os.WriteFile(filepath.Join(dir, "S", "Slidedat.ini"), []byte("[GENERAL]\n"), 0o644)
	if !IsMRXS(mrxs) {
		t.Error("IsMRXS = false for a .mrxs with its folder")
	}
	upper := filepath.Join(dir, "S.MRXS")
	if !IsMRXS(upper) {
		t.Error("IsMRXS is case-sensitive about the extension")
	}
	if _, err := slideFolder(filepath.Join(dir, "S.svs")); !errors.Is(err, wsireader.ErrUnsupportedFormat) {
		t.Errorf("non-.mrxs: err = %v", err)
	}
}
