package resample

import (
	"bytes"
	"math"
	"math/rand"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/wsilabs/wsireader/decoder"
)

// randomAxis is a mapping of dst outputs onto a source of srcLen: the
// whole-image one, or a random offset (up to 5 pixels outside the source
// either way) and scale (0.05 to 12).
func randomAxis(rng *rand.Rand, srcLen, dst int) Axis {
	if rng.Intn(4) == 0 {
		return FullAxis(srcLen, dst)
	}
	return Axis{
		SrcLen: srcLen, DstLen: dst,
		Offset: rng.Float64()*float64(srcLen+10) - 5,
		Scale:  math.Exp(rng.Float64()*math.Log(240)) * 0.05,
	}
}

// TestPartBackgroundMatchesPadded: a piece read with a Background from
// the part of its source there is matches the same piece read from a
// source padded with that pixel, byte for byte, for every kernel and
// format: windows reaching past every side, sources holding none, some or
// all of them, the whole-image mapping and others (#211).
func TestPartBackgroundMatchesPadded(t *testing.T) {
	rng := rand.New(rand.NewSource(2111))
	cases := 0
	for i := 0; i < 3000; i++ {
		f := partFormats[rng.Intn(len(partFormats))]
		k := partKernels[rng.Intn(len(partKernels))]
		sw, sh := 1+rng.Intn(40), 1+rng.Intn(40)
		x, y := randomAxis(rng, sw, 1+rng.Intn(30)), randomAxis(rng, sh, 1+rng.Intn(30))

		// The padded source: the background everywhere but a random
		// rectangle (possibly empty), which holds random pixels.
		bpp := f.BytesPerPixel()
		bg := make([]byte, bpp)
		rng.Read(bg)
		padded := randomImage(rng, sw, sh, f, rng.Intn(3))
		hx0, hy0 := rng.Intn(sw+1), rng.Intn(sh+1)
		hx1, hy1 := hx0+rng.Intn(sw-hx0+1), hy0+rng.Intn(sh-hy0+1)
		if rng.Intn(5) == 0 { // the whole source held
			hx0, hy0, hx1, hy1 = 0, 0, sw, sh
		}
		for py := 0; py < sh; py++ {
			for px := 0; px < sw; px++ {
				if px < hx0 || px >= hx1 || py < hy0 || py >= hy1 {
					copy(padded.Pix[py*padded.Stride+px*bpp:], bg)
				}
			}
		}
		held := crop(padded, hx0, hy0, hx1, hy1)

		// A random piece of the output.
		dx0, dy0 := rng.Intn(x.DstLen), rng.Intn(y.DstLen)
		dw, dh := 1+rng.Intn(x.DstLen-dx0), 1+rng.Intn(y.DstLen-dy0)
		want := decoder.NewImageFormat(dw, dh, f)
		if err := PartInto(padded, want, k.k, Part{X: x, Y: y, DstX: dx0, DstY: dy0}); err != nil {
			t.Fatalf("case %d padded: %v", i, err)
		}
		got := randomImage(rng, dw, dh, f, 2) // garbage, so every pixel must be written
		p := Part{X: x, Y: y, SrcX: hx0, SrcY: hy0, DstX: dx0, DstY: dy0, Background: bg}
		if err := PartInto(held, got, k.k, p); err != nil {
			t.Fatalf("case %d with background: %v", i, err)
		}
		if !bytes.Equal(rows(got), rows(want)) {
			t.Errorf("case %d: %v %s, %d×%d source holding [%d, %d)×[%d, %d), axes %+v %+v, piece %d×%d at (%d, %d): differs from the padded source",
				i, f, k.name, sw, sh, hx0, hx1, hy0, hy1, x, y, dw, dh, dx0, dy0)
		}
		cases++
	}
	t.Logf("%d cases", cases)
}

// TestPartBackgroundMatchesPaddedOnTies: as
// TestPartBackgroundMatchesPadded, on two-valued images and white
// backgrounds mapped at whole and half-pixel offsets and simple scales,
// where Lanczos lands exactly halfway between two levels and rounding
// shows any difference in how the products and sums are formed: a build
// that fuses them (FMA, as GOAMD64=v3 does) must fuse both kernels alike
// (#211). Random pixels almost never tie.
func TestPartBackgroundMatchesPaddedOnTies(t *testing.T) {
	rng := rand.New(rand.NewSource(2114))
	scales := []float64{0.5, 1, 1.5, 2, 3, 4}
	tieAxis := func(srcLen, dst int) Axis {
		return Axis{SrcLen: srcLen, DstLen: dst, Offset: float64(rng.Intn(13)-6) / 2, Scale: scales[rng.Intn(len(scales))]}
	}
	for i := 0; i < 40000; i++ {
		f := partFormats[rng.Intn(len(partFormats))]
		k := partKernels[rng.Intn(len(partKernels))]
		if i%2 == 0 {
			k = partKernels[2] // Lanczos, the kernel whose sums are floating point
		}
		sw, sh := 2+rng.Intn(24), 2+rng.Intn(24)
		x, y := tieAxis(sw, 1+rng.Intn(16)), tieAxis(sh, 1+rng.Intn(16))
		bpp := f.BytesPerPixel()
		bg := bytes.Repeat([]byte{0xFF}, bpp)
		// Blocks of black or white, a block's pixels alike in every sample.
		padded := randomImage(rng, sw, sh, f, 1)
		block := 1 + rng.Intn(4)
		for py := 0; py < sh; py++ {
			for px := 0; px < sw; px++ {
				v := byte(((px/block)*7 + (py/block)*13 + i) % 2 * 0xFF)
				for j := 0; j < bpp; j++ {
					padded.Pix[py*padded.Stride+px*bpp+j] = v
				}
			}
		}
		hx0, hy0 := rng.Intn(sw), rng.Intn(sh)
		hx1, hy1 := hx0+1+rng.Intn(sw-hx0), hy0+1+rng.Intn(sh-hy0)
		for py := 0; py < sh; py++ {
			for px := 0; px < sw; px++ {
				if px < hx0 || px >= hx1 || py < hy0 || py >= hy1 {
					copy(padded.Pix[py*padded.Stride+px*bpp:], bg)
				}
			}
		}
		want := decoder.NewImageFormat(x.DstLen, y.DstLen, f)
		if err := PartInto(padded, want, k.k, Part{X: x, Y: y}); err != nil {
			t.Fatalf("case %d padded: %v", i, err)
		}
		got := decoder.NewImageFormat(x.DstLen, y.DstLen, f)
		p := Part{X: x, Y: y, SrcX: hx0, SrcY: hy0, Background: bg}
		if err := PartInto(crop(padded, hx0, hy0, hx1, hy1), got, k.k, p); err != nil {
			t.Fatalf("case %d with background: %v", i, err)
		}
		if !bytes.Equal(rows(got), rows(want)) {
			t.Errorf("case %d: %v %s, %d×%d source holding [%d, %d)×[%d, %d), axes %+v %+v: differs from the padded source",
				i, f, k.name, sw, sh, hx0, hx1, hy0, hy1, x, y)
		}
	}
}

// TestNeedsMatchesTable: Needs, worked out from the first and last
// outputs' windows, is the range the piece's table reads, so a source
// holding it never fails and one holding less is refused before any table
// is made.
func TestNeedsMatchesTable(t *testing.T) {
	rng := rand.New(rand.NewSource(2112))
	for i := 0; i < 20000; i++ {
		a := randomAxis(rng, 1+rng.Intn(200), 1+rng.Intn(100))
		k := partKernels[rng.Intn(len(partKernels))]
		d0 := rng.Intn(a.DstLen)
		d1 := d0 + 1 + rng.Intn(a.DstLen-d0)
		lo, hi, err := a.Needs(k.k, d0, d1)
		if err != nil {
			t.Fatal(err)
		}
		tb, err := a.table(k.k, d0, d1, k.k == Box && !a.integral())
		if err != nil {
			t.Fatal(err)
		}
		if lo != tb.lo || hi != tb.hi {
			t.Fatalf("%s %+v outputs [%d, %d): Needs [%d, %d), the table reads [%d, %d)", k.name, a, d0, d1, lo, hi, tb.lo, tb.hi)
		}
	}
}

// TestAxisTooLarge: an axis whose positions would overflow is refused,
// not read at a wrapped position (an offset of 1e19 read pixel 0, and a
// whole-image mapping of 2^50 onto 2^14 panicked).
func TestAxisTooLarge(t *testing.T) {
	src := decoder.NewImageFormat(8, 1, decoder.Gray8)
	dst := decoder.NewImageFormat(4, 1, decoder.Gray8)
	for _, a := range []Axis{
		{SrcLen: 8, DstLen: 4, Offset: 1e19, Scale: 1},
		{SrcLen: 8, DstLen: 4, Offset: -1e19, Scale: 1},
		{SrcLen: 8, DstLen: 4, Scale: 1e19},
		{SrcLen: 1 << 51, DstLen: 4, Scale: 2},
		FullAxis(1<<50, 1<<14), // SrcLen·DstLen wraps: d·SrcLen/DstLen went backwards
	} {
		for _, k := range partKernels {
			if _, _, err := a.Needs(k.k, 0, 4); err == nil || !strings.Contains(err.Error(), "too large") {
				t.Errorf("%s %+v: Needs err %v, want too large", k.name, a, err)
			}
			if err := PartInto(src, dst, k.k, Part{X: a, Y: FullAxis(1, 1), Background: []byte{9}}); err == nil {
				t.Errorf("%s %+v: PartInto read it", k.name, a)
			}
		}
	}
}

// TestPartBackgroundMemory: a piece whose windows reach far past a small
// source (output pixels wider than the source) takes memory for the
// source and the tables, not for the padding, and gives the background
// share each output's weights give it. Windows too large to keep are
// refused.
func TestPartBackgroundMemory(t *testing.T) {
	const n = 1 << 16 // the source axis: a padded source would be 12 GiB
	src := decoder.NewImageFormat(64, 64, decoder.RGB8)
	for i := range src.Pix {
		src.Pix[i] = 100
	}
	white := []byte{255, 255, 255}
	ax := Axis{SrcLen: n, DstLen: 8, Scale: n / 8}
	for _, k := range partKernels {
		dst := decoder.NewImageFormat(8, 8, decoder.RGB8)
		p := Part{X: ax, Y: ax, SrcX: n/2 - 32, SrcY: n/2 - 32, Background: white}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if err := PartInto(src, dst, k.k, p); err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&after)
		allocs := after.TotalAlloc - before.TotalAlloc
		if allocs > 16<<20 {
			t.Errorf("%s: %d bytes allocated, want the source's and the tables' (under 16 MiB)", k.name, allocs)
		}
		// The source sits in outputs 3 and 4 along each axis (Box), or
		// near them; every output away from them is white.
		if dst.Pix[0] != 255 || dst.Pix[len(dst.Pix)-1] != 255 {
			t.Errorf("%s: corners %d and %d, want 255", k.name, dst.Pix[0], dst.Pix[len(dst.Pix)-1])
		}
		t.Logf("%s: %d bytes per call", k.name, allocs)
	}

	huge := Axis{SrcLen: 1 << 49, DstLen: 10, Scale: (1 << 49) / 10}
	for _, k := range []Kernel{Lanczos, Box} {
		dst := decoder.NewImageFormat(10, 10, decoder.RGB8)
		err := PartInto(src, dst, k, Part{X: huge, Y: huge, Background: white})
		if err == nil || !strings.Contains(err.Error(), "too large") {
			t.Errorf("kernel %d over 2^49 pixels: err %v, want too large", k, err)
		}
	}
	for _, k := range []Kernel{Nearest, Bilinear} {
		dst := decoder.NewImageFormat(10, 10, decoder.RGB8)
		if err := PartInto(src, dst, k, Part{X: huge, Y: huge, Background: white}); err != nil {
			t.Errorf("kernel %d over 2^49 pixels: %v", k, err)
		}
	}
	if a := testing.AllocsPerRun(10, func() { _, _, _ = huge.Needs(Lanczos, 0, 10) }); a != 0 {
		t.Errorf("Needs on a 2^49-pixel axis allocated %v times, want 0", a)
	}

	// Windows that fit in memory but would take each of src's rows through
	// millions of background weights: refused, before any table is made,
	// rather than run for seconds per output (a 2^24-pixel square onto 8×8
	// took 32 s).
	far := Part{X: Axis{SrcLen: 1 << 20, DstLen: 4, Scale: 1 << 18}, Y: FullAxis(64, 4), Background: white}
	start := time.Now()
	err := PartInto(src, decoder.NewImageFormat(4, 4, decoder.RGB8), Lanczos, far)
	if err == nil || !strings.Contains(err.Error(), "too far past") {
		t.Errorf("Lanczos windows of 2^20 past a 64-row source: err %v, want too far past", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("refusing took %v", d)
	}
	for _, k := range []Kernel{Nearest, Bilinear, Box} {
		if err := PartInto(src, decoder.NewImageFormat(4, 4, decoder.RGB8), k, far); err != nil {
			t.Errorf("kernel %d, linear in the source: %v", k, err)
		}
	}
}

// TestPartBackgroundRefuses: a background that isn't one pixel of the
// source's format is refused.
func TestPartBackgroundRefuses(t *testing.T) {
	src := decoder.NewImageFormat(4, 4, decoder.RGB8)
	dst := decoder.NewImageFormat(2, 2, decoder.RGB8)
	p := Part{X: Axis{SrcLen: 8, DstLen: 2, Scale: 4}, Y: FullAxis(4, 2), Background: []byte{1, 2}}
	if err := PartInto(src, dst, Box, p); err == nil || !strings.Contains(err.Error(), "background") {
		t.Errorf("a 2-byte RGB8 background: err %v", err)
	}
}
