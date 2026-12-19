package ndpi

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
	"github.com/wsilabs/wsireader/wsireadertest"
)

// stubPage is one page of a stub NDPI: a size, a Magnification (65421) and,
// when hasZ, a ZOffsetFromSlideCenter (65424, nm). Without McuStarts every
// level page is a one-frame level, which opens from its size alone.
type stubPage struct {
	w, h uint32
	mag  float32
	z    int32
	hasZ bool
}

// buildNDPIPages returns an NDPI-layout TIFF (8-byte first-IFD pointer,
// 8-byte next-IFD pointers, a 4-byte high-bits word per entry) with one IFD
// per page, holding only the tags opening needs. No pixel data: nothing is
// read.
func buildNDPIPages(t *testing.T, pages []stubPage) []byte {
	t.Helper()
	const makeStr = "Hamamatsu\x00"
	type entry struct {
		tag, typ uint16
		value    uint32
	}
	le := binary.LittleEndian
	buf := new(bytes.Buffer)
	w16 := func(v uint16) { _ = binary.Write(buf, le, v) }
	w32 := func(v uint32) { _ = binary.Write(buf, le, v) }
	w64 := func(v uint64) { _ = binary.Write(buf, le, v) }

	buf.Write([]byte{'I', 'I', 42, 0})
	w64(12 + uint64(len(makeStr))) // first IFD follows the Make string
	makeOff := uint32(buf.Len())
	buf.WriteString(makeStr)

	for i, pg := range pages {
		entries := []entry{
			{256, 4, pg.w}, // ImageWidth LONG
			{257, 4, pg.h}, // ImageLength LONG
			{271, 2, makeOff},
			{273, 4, 0}, // StripOffsets: an empty strip, which associated
			{279, 4, 0}, // StripByteCounts  pages need to open
			{tagFileFormat, 3, 1},
			{tagMagnification, 11, math.Float32bits(pg.mag)},
		}
		if pg.hasZ {
			entries = append(entries, entry{tagZOffsetFromSlideCenter, 9, uint32(pg.z)})
		}
		ifdLen := 2 + 12*len(entries) + 8 + 4*len(entries)
		next := uint64(0)
		if i < len(pages)-1 {
			next = uint64(buf.Len() + ifdLen)
		}
		w16(uint16(len(entries)))
		for _, e := range entries {
			w16(e.tag)
			w16(e.typ)
			if e.tag == 271 {
				w32(uint32(len(makeStr)))
			} else {
				w32(1)
			}
			w32(e.value)
		}
		w64(next)
		for range entries {
			w32(0) // high bits
		}
	}
	return buf.Bytes()
}

func openStub(t *testing.T, pages []stubPage) (*tiler, error) {
	t.Helper()
	data := buildNDPIPages(t, pages)
	f, err := tiff.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("tiff.Open: %v", err)
	}
	cfg := wsireadertest.NewConfig(wsireader.Size{W: 512, H: 512}, wsireader.CorruptTileError)
	r, err := New().Open(f, cfg)
	if err != nil {
		return nil, err
	}
	return r.(*tiler), nil
}

// TestFocalPlanesRefused: several level pages at one size are focal planes
// (tifffile's Z axis) and are refused, not read as extra levels (#94).
func TestFocalPlanesRefused(t *testing.T) {
	cases := []struct {
		name  string
		pages []stubPage
		want  string
	}{
		{
			name: "three planes at level 0",
			pages: []stubPage{
				{w: 4096, h: 2048, mag: 20, z: -2000, hasZ: true},
				{w: 4096, h: 2048, mag: 20, z: 0, hasZ: true},
				{w: 4096, h: 2048, mag: 20, z: 2000, hasZ: true},
				{w: 1024, h: 512, mag: 5, z: 0, hasZ: true},
				{w: 600, h: 200, mag: -1},
			},
			want: "ndpi: 3 pages at 20x (4096 × 2048) with focal offsets -2000 nm, 0 nm, 2000 nm: NDPI focal planes (Z-stacks) aren't supported until a sample needs them (#12)",
		},
		{
			name: "planes on every level",
			pages: []stubPage{
				{w: 4096, h: 2048, mag: 20, z: 0, hasZ: true},
				{w: 1024, h: 512, mag: 5, z: 0, hasZ: true},
				{w: 4096, h: 2048, mag: 20, z: 1000, hasZ: true},
				{w: 1024, h: 512, mag: 5, z: 1000, hasZ: true},
			},
			want: "ndpi: 2 pages at 20x (4096 × 2048) with focal offsets 0 nm, 1000 nm:",
		},
		{
			name: "only a reduced level repeats",
			pages: []stubPage{
				{w: 4096, h: 2048, mag: 20, z: 0, hasZ: true},
				{w: 1024, h: 512, mag: 1.25, z: 500, hasZ: true},
				{w: 1024, h: 512, mag: 1.25, z: -500, hasZ: true},
			},
			want: "ndpi: 2 pages at 1.25x (1024 × 512) with focal offsets 500 nm, -500 nm:",
		},
		{
			// Same size, same (or no) offset: still not a pyramid, and
			// tifffile still makes it a Z axis.
			name: "same offsets",
			pages: []stubPage{
				{w: 4096, h: 2048, mag: 20},
				{w: 4096, h: 2048, mag: 20, z: 0, hasZ: true},
			},
			want: "ndpi: 2 pages at 20x (4096 × 2048) with focal offsets none, 0 nm:",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := openStub(t, tc.pages)
			if err == nil {
				r.Close()
				t.Fatal("opened; want a focal-plane refusal")
			}
			if !errors.Is(err, wsireader.ErrUnsupportedFormat) {
				t.Errorf("error %v doesn't wrap ErrUnsupportedFormat", err)
			}
			if !strings.HasPrefix(err.Error(), tc.want) {
				t.Errorf("error:\n got %q\nwant prefix %q", err, tc.want)
			}
		})
	}
}

// TestFocalOffsetAloneOpens: one level page per size opens as before, even
// with nonzero focal offsets; the guard is several pages at one size, not
// an offset.
func TestFocalOffsetAloneOpens(t *testing.T) {
	r, err := openStub(t, []stubPage{
		{w: 4096, h: 2048, mag: 20, z: 1500, hasZ: true},
		{w: 1024, h: 512, mag: 5, z: -1500, hasZ: true},
		{w: 256, h: 128, mag: 1.25},
		{w: 600, h: 200, mag: -1},
		{w: 600, h: 200, mag: -2}, // associated pages may share a size
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer r.Close()
	levels := r.Pyramids()[0].Planes[0].Levels
	want := []wsireader.Size{{W: 4096, H: 2048}, {W: 1024, H: 512}, {W: 256, H: 128}}
	if len(levels) != len(want) {
		t.Fatalf("levels: got %d, want %d", len(levels), len(want))
	}
	for i, l := range levels {
		if l.Size != want[i] {
			t.Errorf("level %d: size %v, want %v", i, l.Size, want[i])
		}
	}
}
