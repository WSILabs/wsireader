package tiffvalidate

import (
	"strconv"
	"testing"
)

// fakeSink records flag calls.
type fakeSink struct {
	oob    int
	orphan int
}

func (s *fakeSink) OffsetOutOfBounds(level int, msg string) { s.oob++ }
func (s *fakeSink) OrphanIFD(msg string)                    { s.orphan++ }

func TestCheckByteRangeInBounds(t *testing.T) {
	s := &fakeSink{}
	checkRange(s, 0, 100, 50, 1000) // off=100 len=50 size=1000 → in bounds
	if s.oob != 0 {
		t.Fatalf("in-bounds range flagged %d times, want 0", s.oob)
	}
}

func TestCheckByteRangeOutOfBounds(t *testing.T) {
	s := &fakeSink{}
	checkRange(s, 2, 990, 50, 1000) // 990+50 = 1040 > 1000 → flag
	if s.oob != 1 {
		t.Fatalf("out-of-bounds range flagged %d times, want 1", s.oob)
	}
}

func TestCheckByteRangeOverflow(t *testing.T) {
	s := &fakeSink{}
	const maxU64 = ^uint64(0)
	checkRange(s, 0, maxU64-10, 1000, 1<<40) // offset+length overflows
	if s.oob != 1 {
		t.Fatalf("overflowing range flagged %d times, want 1", s.oob)
	}
}

// TestNonstandardCompression: the four archive codes are named in the
// message; JPEG, Deflate, JPEG 2000 (Aperio's and the registered code),
// LZW and uncompressed data aren't flagged (#198).
func TestNonstandardCompression(t *testing.T) {
	for code, name := range map[uint32]string{50001: "WebP", 50002: "JPEG XL", 60001: "AVIF", 60003: "HTJ2K"} {
		msg, ok := NonstandardCompression("SVS", 2, code)
		want := "level 2 is stored as " + name + " (TIFF compression " + strconv.Itoa(int(code)) +
			"), which SVS doesn't define; other SVS readers, OpenSlide and Bio-Formats among them, can't read it"
		if !ok || msg != want {
			t.Errorf("code %d: %q, %v; want %q", code, msg, ok, want)
		}
	}
	for _, code := range []uint32{0, 1, 5, 7, 8, 32946, 33003, 33005, 34712, 50000, 60002} {
		if msg, ok := NonstandardCompression("OME-TIFF", 0, code); ok {
			t.Errorf("code %d flagged: %q", code, msg)
		}
	}
}
