package resample

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

var partFormats = []decoder.PixelFormat{decoder.Gray8, decoder.RGB8, decoder.RGBA8, decoder.Gray16, decoder.RGB16}

var partKernels = []struct {
	name string
	k    Kernel
}{{"Nearest", Nearest}, {"Bilinear", Bilinear}, {"Lanczos", Lanczos}, {"Box", Box}}

// randomImage is a w×h image of random samples, with pad spare bytes at
// the end of every row, so Stride is honored.
func randomImage(rng *rand.Rand, w, h int, f decoder.PixelFormat, pad int) *decoder.Image {
	img := decoder.NewImageFormat(w, h, f)
	img.Stride += pad
	img.Pix = make([]byte, img.Stride*h)
	for i := range img.Pix {
		img.Pix[i] = byte(rng.Intn(256))
	}
	return img
}

// crop copies source pixels [x0, x1) × [y0, y1) of src into a new image
// with spare row bytes.
func crop(src *decoder.Image, x0, y0, x1, y1 int) *decoder.Image {
	bpp := src.Format.BytesPerPixel()
	c := decoder.NewImageFormat(x1-x0, y1-y0, src.Format)
	c.Stride += 3
	c.Pix = make([]byte, c.Stride*c.Height)
	for y := y0; y < y1; y++ {
		copy(c.Pix[(y-y0)*c.Stride:], src.Pix[y*src.Stride+x0*bpp:y*src.Stride+x1*bpp])
	}
	return c
}

// rows returns an image's pixels without row padding.
func rows(img *decoder.Image) []byte {
	bpp := img.Format.BytesPerPixel()
	var b []byte
	for y := 0; y < img.Height; y++ {
		b = append(b, img.Pix[y*img.Stride:y*img.Stride+img.Width*bpp]...)
	}
	return b
}

// assemble makes the whole output of p from src in pieces of pw × ph output
// pixels. Each piece gets only the source pixels Axis.Needs names, so a
// piece reading anything else fails.
func assemble(t *testing.T, src *decoder.Image, k Kernel, p Part, pw, ph int) *decoder.Image {
	t.Helper()
	bpp := src.Format.BytesPerPixel()
	out := decoder.NewImageFormat(p.X.DstLen, p.Y.DstLen, src.Format)
	for py := 0; py < p.Y.DstLen; py += ph {
		py1 := min(py+ph, p.Y.DstLen)
		for px := 0; px < p.X.DstLen; px += pw {
			px1 := min(px+pw, p.X.DstLen)
			xlo, xhi, err := p.X.Needs(k, px, px1)
			if err != nil {
				t.Fatal(err)
			}
			ylo, yhi, err := p.Y.Needs(k, py, py1)
			if err != nil {
				t.Fatal(err)
			}
			piece := decoder.NewImageFormat(px1-px, py1-py, src.Format)
			piece.Stride += 5
			piece.Pix = make([]byte, piece.Stride*piece.Height)
			q := Part{X: p.X, Y: p.Y, SrcX: xlo, SrcY: ylo, DstX: px, DstY: py}
			if err := PartInto(crop(src, xlo, ylo, xhi, yhi), piece, k, q); err != nil {
				t.Fatalf("piece (%d, %d): %v", px, py, err)
			}
			for y := 0; y < piece.Height; y++ {
				copy(out.Pix[(py+y)*out.Stride+px*bpp:], piece.Pix[y*piece.Stride:y*piece.Stride+piece.Width*bpp])
			}
		}
	}
	return out
}

// TestPartsJoinImageInto: an output made in pieces with ImageInto's own
// mapping (FullAxis), each piece given only the source it needs, is
// ImageInto's output byte for byte, for every kernel and format, down and
// up, in strips of any height and in tiles (#211).
func TestPartsJoinImageInto(t *testing.T) {
	rng := rand.New(rand.NewSource(211))
	geoms := []struct{ sw, sh, dw, dh int }{
		{64, 48, 32, 24}, // 2×
		{37, 29, 11, 9},  // 3.36× and 3.22×
		{37, 29, 23, 17}, // fractional
		{20, 15, 47, 33}, // up
		{19, 13, 19, 13}, // 1:1
		{1, 1, 5, 3},
		{7, 5, 1, 1},
	}
	pieces := []struct{ w, h int }{{1 << 20, 1}, {1 << 20, 3}, {1 << 20, 7}, {5, 4}, {1 << 20, 1 << 20}}
	for _, f := range partFormats {
		for _, g := range geoms {
			src := randomImage(rng, g.sw, g.sh, f, 2)
			for _, k := range partKernels {
				want := decoder.NewImageFormat(g.dw, g.dh, f)
				if err := ImageInto(src, want, k.k); err != nil {
					t.Fatal(err)
				}
				p := Part{X: FullAxis(g.sw, g.dw), Y: FullAxis(g.sh, g.dh)}
				for _, pc := range pieces {
					got := assemble(t, src, k.k, p, pc.w, pc.h)
					if !bytes.Equal(rows(got), rows(want)) {
						t.Errorf("%v %s %dx%d→%dx%d in %dx%d pieces: differs from ImageInto",
							f, k.name, g.sw, g.sh, g.dw, g.dh, pc.w, pc.h)
					}
				}
			}
		}
	}
}

// TestPartsJoinOffset: with a fractional offset and scale (a region that
// starts and ends inside source pixels), the pieces join into the image
// one PartInto of the whole output makes.
func TestPartsJoinOffset(t *testing.T) {
	rng := rand.New(rand.NewSource(212))
	axes := []struct {
		off, scale float64
		dst        int
	}{
		{0.37, 2.7, 13}, {1.6, 3.33, 9}, {0.5, 1, 20}, {0.25, 0.6, 31}, {2, 1.5, 11},
	}
	for _, f := range partFormats {
		for i, ax := range axes {
			ay := axes[(i+2)%len(axes)]
			x := Axis{DstLen: ax.dst, Offset: ax.off, Scale: ax.scale, SrcLen: int(math.Ceil(ax.off + float64(ax.dst)*ax.scale))}
			y := Axis{DstLen: ay.dst, Offset: ay.off, Scale: ay.scale, SrcLen: int(math.Ceil(ay.off + float64(ay.dst)*ay.scale))}
			src := randomImage(rng, x.SrcLen, y.SrcLen, f, 1)
			for _, k := range partKernels {
				p := Part{X: x, Y: y}
				want := decoder.NewImageFormat(x.DstLen, y.DstLen, f)
				if err := PartInto(src, want, k.k, p); err != nil {
					t.Fatal(err)
				}
				for _, pc := range []struct{ w, h int }{{1 << 20, 1}, {1 << 20, 4}, {3, 2}} {
					got := assemble(t, src, k.k, p, pc.w, pc.h)
					if !bytes.Equal(rows(got), rows(want)) {
						t.Errorf("%v %s offset %v×%v scale %v×%v in %dx%d pieces: differs from one call",
							f, k.name, x.Offset, y.Offset, x.Scale, y.Scale, pc.w, pc.h)
					}
				}
			}
		}
	}
}

// TestPartNeedsIsTight: a source piece one pixel short of what Needs names,
// on any side, is refused rather than read out of place.
func TestPartNeedsIsTight(t *testing.T) {
	rng := rand.New(rand.NewSource(213))
	src := randomImage(rng, 64, 64, decoder.RGB8, 0)
	p := Part{X: Axis{SrcLen: 64, DstLen: 20, Offset: 0.3, Scale: 3.1}, Y: FullAxis(64, 20)}
	for _, k := range partKernels {
		d0, d1 := 5, 9 // an inner piece, so the window doesn't reach the edges
		xlo, xhi, _ := p.X.Needs(k.k, d0, d1)
		ylo, yhi, _ := p.Y.Needs(k.k, d0, d1)
		if xlo == 0 || xhi == 64 || ylo == 0 || yhi == 64 {
			t.Fatalf("%s: window [%d, %d)×[%d, %d) reaches an edge; pick an inner piece", k.name, xlo, xhi, ylo, yhi)
		}
		dst := decoder.NewImageFormat(d1-d0, d1-d0, decoder.RGB8)
		q := Part{X: p.X, Y: p.Y, DstX: d0, DstY: d0}
		for _, c := range []struct {
			name           string
			x0, y0, x1, y1 int
		}{
			{"exact", xlo, ylo, xhi, yhi},
			{"left", xlo + 1, ylo, xhi, yhi},
			{"right", xlo, ylo, xhi - 1, yhi},
			{"top", xlo, ylo + 1, xhi, yhi},
			{"bottom", xlo, ylo, xhi, yhi - 1},
		} {
			q.SrcX, q.SrcY = c.x0, c.y0
			err := PartInto(crop(src, c.x0, c.y0, c.x1, c.y1), dst, k.k, q)
			if c.name == "exact" {
				if err != nil {
					t.Errorf("%s exact: %v", k.name, err)
				}
			} else if !errors.Is(err, errNotHeld) {
				t.Errorf("%s one short at the %s: err %v, want errNotHeld", k.name, c.name, err)
			}
		}
	}
}

// TestPartOffsetMeaning: an offset shifts where each output reads, as the
// Axis documentation says.
func TestPartOffsetMeaning(t *testing.T) {
	src := decoder.NewImageFormat(16, 1, decoder.Gray8)
	for i := range src.Pix {
		src.Pix[i] = byte(10 * i)
	}
	read := func(k Kernel, x Axis) []byte {
		dst := decoder.NewImageFormat(x.DstLen, 1, decoder.Gray8)
		if err := PartInto(src, dst, k, Part{X: x, Y: FullAxis(1, 1)}); err != nil {
			t.Fatal(err)
		}
		return dst.Pix
	}
	// Nearest and Lanczos at scale 1, offset 2: pixel d is source pixel d+2.
	for _, k := range []Kernel{Nearest, Lanczos} {
		got := read(k, Axis{SrcLen: 16, DstLen: 8, Offset: 2, Scale: 1})
		for d, v := range got[3:5] { // inner pixels: Lanczos clamps near the edges
			if want := src.Pix[d+3+2]; v != want {
				t.Errorf("kernel %d: pixel %d = %d, want %d", k, d+3, v, want)
			}
		}
	}
	// Box at scale 2, offset 1: pixel d averages source pixels 2d+1 and 2d+2.
	for d, v := range read(Box, Axis{SrcLen: 16, DstLen: 7, Offset: 1, Scale: 2}) {
		if want := byte((int(src.Pix[2*d+1]) + int(src.Pix[2*d+2]) + 1) / 2); v != want {
			t.Errorf("Box: pixel %d = %d, want %d", d, v, want)
		}
	}
	// Bilinear at scale 1, offset 0.5: pixel d is halfway between d and d+1.
	for d, v := range read(Bilinear, Axis{SrcLen: 16, DstLen: 15, Offset: 0.5, Scale: 1}) {
		if want := byte((int(src.Pix[d]) + int(src.Pix[d+1]) + 1) / 2); v != want {
			t.Errorf("Bilinear: pixel %d = %d, want %d", d, v, want)
		}
	}
}

// TestPartIntoRefuses: pieces outside the output, unusable axes, an
// unknown kernel and an empty source are errors, not panics or reads out
// of place.
func TestPartIntoRefuses(t *testing.T) {
	src := decoder.NewImageFormat(8, 8, decoder.RGB8)
	dst := decoder.NewImageFormat(4, 4, decoder.RGB8)
	full := Part{X: FullAxis(8, 4), Y: FullAxis(8, 4)}
	for _, c := range []struct {
		name string
		p    Part
		k    Kernel
	}{
		{"piece left of the output", Part{X: full.X, Y: full.Y, DstX: -1}, Box},
		{"piece past the output", Part{X: full.X, Y: full.Y, DstY: 1}, Box},
		{"zero scale", Part{X: Axis{SrcLen: 8, DstLen: 4}, Y: full.Y}, Lanczos},
		{"NaN offset", Part{X: Axis{SrcLen: 8, DstLen: 4, Scale: 2, Offset: math.NaN()}, Y: full.Y}, Bilinear},
		{"infinite scale", Part{X: Axis{SrcLen: 8, DstLen: 4, Scale: math.Inf(1)}, Y: full.Y}, Nearest},
		{"no source", Part{X: Axis{DstLen: 4, Scale: 2}, Y: full.Y}, Box},
		{"unknown kernel", full, Kernel(99)},
	} {
		if err := PartInto(src, dst, c.k, c.p); err == nil {
			t.Errorf("%s: no error", c.name)
		}
	}
	empty := decoder.NewImageFormat(0, 8, decoder.RGB8)
	for _, k := range partKernels {
		if err := ImageInto(empty, dst, k.k); err == nil {
			t.Errorf("%s: an empty source resampled into a 4×4 output without an error", k.name)
		}
	}
	if err := ImageInto(src, decoder.NewImageFormat(0, 0, decoder.RGB8), Lanczos); err != nil {
		t.Errorf("empty output: %v, want nil (nothing to write)", err)
	}
	if _, _, err := full.X.Needs(Box, 2, 9); err == nil {
		t.Error("Needs past the output: no error")
	}
}

func ExamplePartInto() {
	// A 12×4 source resampled to 4×2 in two 1-row strips.
	src := decoder.NewImageFormat(12, 4, decoder.Gray8)
	for i := range src.Pix {
		src.Pix[i] = byte(i)
	}
	x, y := FullAxis(12, 4), FullAxis(4, 2)
	for row := 0; row < 2; row++ {
		lo, hi, _ := y.Needs(Box, row, row+1)
		piece := &decoder.Image{Width: 12, Height: hi - lo, Stride: 12, Format: decoder.Gray8, Pix: src.Pix[lo*12 : hi*12]}
		strip := decoder.NewImageFormat(4, 1, decoder.Gray8)
		_ = PartInto(piece, strip, Box, Part{X: x, Y: y, SrcY: lo, DstY: row})
		fmt.Println(strip.Pix)
	}
	// Output:
	// [7 10 13 16]
	// [31 34 37 40]
}

// TestPartLanczosPastTheSource: Lanczos outputs centered past the source
// read as one centered half a pixel past it, not as zero or as lobes alone
// (on [100 120 140 160], offsets 6 and -6 gave [160 0 0] and [0 0 0]).
func TestPartLanczosPastTheSource(t *testing.T) {
	src := decoder.NewImageFormat(4, 1, decoder.Gray8)
	copy(src.Pix, []byte{100, 120, 140, 160})
	read := func(off float64, n int) []byte {
		dst := decoder.NewImageFormat(n, 1, decoder.Gray8)
		if err := PartInto(src, dst, Lanczos, Part{X: Axis{SrcLen: 4, DstLen: n, Offset: off, Scale: 1}, Y: FullAxis(1, 1)}); err != nil {
			t.Fatal(err)
		}
		return dst.Pix
	}
	end, start := read(3.5, 1)[0], read(-0.5, 1)[0]
	for d, v := range read(6, 3) {
		if v != end {
			t.Errorf("offset 6: pixel %d = %d, want %d (centered at 3.5)", d, v, end)
		}
	}
	for d, v := range read(-6, 3) {
		if v != start {
			t.Errorf("offset -6: pixel %d = %d, want %d (centered at -0.5)", d, v, start)
		}
	}
	if end < 150 || start > 110 {
		t.Errorf("edge reads %d and %d, want near 160 and 100", end, start)
	}
}
