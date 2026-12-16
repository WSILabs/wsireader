package resample

import (
	"encoding/binary"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// TestBilinearUpscaleEdges (#77): an upsample's first row and column take
// the edge pixel. The sample coordinate there is −0.25, which used to
// extrapolate with a weight of 1.25 on the edge and −0.25 on its neighbor,
// so 8-bit edges wrapped: a white top row came out 63 (318.75 wrapped) and
// [0, 255] upscaled to 4 px came out 193 64 191 255 (−63.75 wrapped).
func TestBilinearUpscaleEdges(t *testing.T) {
	// 4×4 RGB8, top row white: row 0 of the 8×8 output is white.
	src := decoder.NewImageFormat(4, 4, decoder.RGB8)
	for i := 0; i < 4*3; i++ {
		src.Pix[i] = 255
	}
	dst := decoder.NewImageFormat(8, 8, decoder.RGB8)
	if err := ImageInto(src, dst, Bilinear); err != nil {
		t.Fatal(err)
	}
	for x := 0; x < 8; x++ {
		if v := dst.Pix[3*x]; v != 255 {
			t.Errorf("top row white: output row 0 column %d = %d, want 255", x, v)
		}
	}
	// Left column white: column 0 of the output is white.
	src = decoder.NewImageFormat(4, 4, decoder.RGB8)
	for y := 0; y < 4; y++ {
		src.Pix[y*src.Stride], src.Pix[y*src.Stride+1], src.Pix[y*src.Stride+2] = 255, 255, 255
	}
	if err := ImageInto(src, dst, Bilinear); err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 8; y++ {
		if v := dst.Pix[y*dst.Stride]; v != 255 {
			t.Errorf("left column white: output column 0 row %d = %d, want 255", y, v)
		}
	}
	// [0, 255] from 2 to 4 px: 0, 63.75, 191.25, 255 rounded half up.
	for _, f := range []decoder.PixelFormat{decoder.Gray8, decoder.RGB8, decoder.Gray16} {
		src := decoder.NewImageFormat(2, 1, f)
		dst := decoder.NewImageFormat(4, 1, f)
		bpp := f.BytesPerPixel()
		hi := 255
		if f.Bits == 16 {
			hi = 65535
			binary.LittleEndian.PutUint16(src.Pix[bpp:], 65535)
		} else {
			for c := 0; c < bpp; c++ {
				src.Pix[bpp+c] = 255
			}
		}
		if err := ImageInto(src, dst, Bilinear); err != nil {
			t.Fatal(err)
		}
		want := []int{0, (hi + 2) / 4, (3*hi + 2) / 4, hi} // 0, ¼, ¾, 1 of hi, half up
		for x, w := range want {
			got := int(dst.Pix[x*bpp])
			if f.Bits == 16 {
				got = int(binary.LittleEndian.Uint16(dst.Pix[x*bpp:]))
			}
			if got != w {
				t.Errorf("%v [0, max] 2→4: pixel %d = %d, want %d", f, x, got, w)
			}
		}
	}
}

// TestBoxExactSpans (#79): every Box output is the rounded mean of the
// source pixels in [⌊d·n/out⌋, ⌊(d+1)·n/out⌋), computed exactly, for every
// source and output length from 1 to 40, in Gray8 and RGB8. In particular
// the last box always reaches the last source pixel; at 15 → 11 the float
// edges stopped at 14 and dropped it.
func TestBoxExactSpans(t *testing.T) {
	for n := 1; n <= 40; n++ {
		for out := 1; out <= 40; out++ {
			for _, f := range []decoder.PixelFormat{decoder.Gray8, decoder.RGB8} {
				src := randImage(n, 1, f, 0, uint64(7*n+out))
				dst := decoder.NewImageFormat(out, 1, f)
				if err := ImageInto(src, dst, Box); err != nil {
					t.Fatal(err)
				}
				bpp := f.BytesPerPixel()
				for d := 0; d < out; d++ {
					s0, s1 := d*n/out, (d+1)*n/out
					if s1 == s0 {
						s1 = s0 + 1
					}
					s1 = min(s1, n)
					if d == out-1 && s1 != n {
						t.Fatalf("%d → %d: last box ends at %d, want %d", n, out, s1, n)
					}
					for c := 0; c < bpp; c++ {
						sum := 0
						for s := s0; s < s1; s++ {
							sum += int(src.Pix[s*bpp+c])
						}
						cnt := s1 - s0
						if want, got := (sum+cnt/2)/cnt, int(dst.Pix[d*bpp+c]); got != want {
							t.Fatalf("%v %d → %d: output %d sample %d = %d, want %d (mean of [%d, %d))", f, n, out, d, c, got, want, s0, s1)
						}
					}
				}
			}
		}
	}
	// The issue's case: 15 → 11, black but the last pixel white.
	src := decoder.NewImageFormat(15, 1, decoder.RGB8)
	src.Pix[14*3] = 255
	dst := decoder.NewImageFormat(11, 1, decoder.RGB8)
	if err := ImageInto(src, dst, Box); err != nil {
		t.Fatal(err)
	}
	if v := dst.Pix[10*3]; v != 128 {
		t.Errorf("15 → 11: last output %d, want 128 (mean of pixels 13 and 14)", v)
	}
}
