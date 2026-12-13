package wsireader

import (
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// sparseReader is a knownPixelReader whose listed tiles fail: ErrSparseTile
// for an empty cell, or any other error for a broken one.
type sparseReader struct {
	knownPixelReader
	fail map[Point]error
}

func (r *sparseReader) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	if err := r.fail[Point{X: tx, Y: ty}]; err != nil {
		return nil, &TileError{Level: level, X: tx, Y: ty, Err: err}
	}
	return r.knownPixelReader.ImageDecodedTile(image, level, tx, ty, opts)
}

func (r *sparseReader) Pyramids() []Pyramid {
	l, _ := r.Level(0, 0)
	return []Pyramid{{Levels: []Level{l}}}
}

func (r *sparseReader) Level(image, level int) (Level, error) {
	l, err := r.knownPixelReader.Level(image, level)
	l.Grid = Size{W: (r.levelSize.W + r.tileSize.W - 1) / r.tileSize.W, H: (r.levelSize.H + r.tileSize.H - 1) / r.tileSize.H}
	l.Downsample = 1
	return l, err
}

func newSparseSlide(fail map[Point]error) *Slide {
	return &Slide{r: &sparseReader{
		knownPixelReader: knownPixelReader{levelSize: Size{W: 1000, H: 600}, tileSize: Size{W: 256, H: 256}, fill: 0x42},
		fail:             fail,
	}}
}

// checkCells asserts every pixel of img (whose origin is level (x0, y0)) is
// white inside an empty cell and the tile fill elsewhere.
func checkCells(t *testing.T, img *decoder.Image, x0, y0 int, empty map[Point]bool) {
	t.Helper()
	bpp := 3
	if img.Format == decoder.PixelFormatRGBA {
		bpp = 4
	}
	for y := 0; y < img.Height; y++ {
		for x := 0; x < img.Width; x++ {
			want := byte(0x42)
			if empty[Point{X: (x0 + x) / 256, Y: (y0 + y) / 256}] {
				want = 0xFF
			}
			for c := 0; c < bpp; c++ {
				if got := img.Pix[y*img.Stride+x*bpp+c]; got != want {
					t.Fatalf("pixel (%d,%d) channel %d = %#x, want %#x", x0+x, y0+y, c, got, want)
				}
			}
		}
	}
}

// An empty cell reads as white background in ReadRegion. The region is fully
// in bounds and touches no edge tile, so the fast path skips the up-front
// white fill: the cell must be filled on its own, over the caller's stale
// dst contents.
func TestReadRegionSparseCellIsWhite(t *testing.T) {
	empty := map[Point]bool{{X: 1, Y: 0}: true}
	s := newSparseSlide(map[Point]error{{X: 1, Y: 0}: ErrSparseTile})
	defer s.Close()
	for _, f := range []decoder.PixelFormat{decoder.PixelFormatRGB, decoder.PixelFormatRGBA} {
		t.Run(fmt.Sprint(f), func(t *testing.T) {
			dst := decoder.NewImageFormat(400, 300, f)
			for i := range dst.Pix {
				dst.Pix[i] = 0xAA // stale contents
			}
			if err := s.imageReadRegionInto(0, 0, Point{X: 100, Y: 50}, dst, WithFormat(f)); err != nil {
				t.Fatal(err)
			}
			checkCells(t, dst, 100, 50, empty)
		})
	}
}

// Only ErrSparseTile is background: a broken tile still fails the read.
func TestReadRegionBrokenTileFails(t *testing.T) {
	broken := errors.New("corrupt")
	s := newSparseSlide(map[Point]error{{X: 1, Y: 0}: broken})
	defer s.Close()
	_, err := s.imageReadRegion(0, 0, Region{Origin: Point{X: 100, Y: 50}, Size: Size{W: 400, H: 300}})
	if !errors.Is(err, broken) {
		t.Fatalf("err = %v, want the tile's error", err)
	}
}

// ScaledStrips (and so DZI conversion) treats an empty cell the same way.
func TestScaledStripsSparseCellIsWhite(t *testing.T) {
	empty := map[Point]bool{{X: 1, Y: 1}: true, {X: 3, Y: 0}: true}
	s := newSparseSlide(map[Point]error{{X: 1, Y: 1}: ErrSparseTile, {X: 3, Y: 0}: ErrSparseTile})
	defer s.Close()
	full := Size{W: 1000, H: 600}
	it := s.imageScaledStrips(0, Region{Size: full}, full, 128)
	defer it.Close()
	for y := 0; ; {
		strip, err := it.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		checkCells(t, strip, 0, y, empty)
		y += strip.Height
	}

	broken := errors.New("corrupt")
	b := newSparseSlide(map[Point]error{{X: 1, Y: 1}: broken})
	defer b.Close()
	bit := b.imageScaledStrips(0, Region{Size: full}, full, 128)
	defer bit.Close()
	var err error
	for err == nil {
		_, err = bit.Next()
	}
	if !errors.Is(err, broken) {
		t.Fatalf("broken tile: err = %v, want the tile's error", err)
	}
}
