package wsireader

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// fakeSubtileReader is a one-level subtileLayout reader modeled on a BIF
// reduced level (opentile-go#80/opentile-go#83): a 2×2 grid of 64×64 stored tiles, each decomposed
// into 2×2 subtile units of 32×32, so the compositing units form a 4×4 grid
// over a 128×128 level. Units are visited row-major, so a stored tile's four
// units are NOT consecutive (units (0,0),(1,0) then (2,0),(3,0) then (0,1)...
// come back to stored tile (0,0)). A one-slot "last decoded tile" cache
// therefore re-decodes; only a real decoded-frame cache keeps the decode count
// at one per stored tile. Each stored tile decodes to a solid color, honoring
// DecodeOptions.Scale (ceil(64/scale)) and Format like a real codec.
type fakeSubtileReader struct {
	*fakeStitchReader
	decodes int64
	levelH  int      // level (hull) height; fakeSubLevel unless set
	md      Metadata // returned by Metadata (default: none, so no MPP)
}

const (
	fakeSubStored = 64 // stored tile edge
	fakeSubUnit   = 32 // subtile unit edge
	fakeSubTiles  = 2  // stored tiles per axis
	fakeSubUnits  = fakeSubTiles * fakeSubStored / fakeSubUnit
	fakeSubLevel  = fakeSubTiles * fakeSubStored // level edge, 128
)

func newFakeSubtileReader() *fakeSubtileReader {
	return &fakeSubtileReader{fakeStitchReader: newFakeStitchReader(), levelH: fakeSubLevel}
}

// fakeSubColor is stored tile (col,row)'s solid RGB color.
func fakeSubColor(col, row int) [3]byte {
	return [3]byte{byte(40 + 100*col), byte(40 + 100*row), 90}
}

func (f *fakeSubtileReader) TileOrigin(level, col, row int) (int, int, bool) {
	if col < 0 || col >= fakeSubUnits || row < 0 || row >= fakeSubUnits {
		return 0, 0, false
	}
	return col * fakeSubUnit, row * fakeSubUnit, true
}

func (f *fakeSubtileReader) TilesIntersecting(level, x, y, w, h int) []struct{ Col, Row int } {
	var out []struct{ Col, Row int }
	for r := 0; r < fakeSubUnits; r++ {
		for c := 0; c < fakeSubUnits; c++ {
			ox, oy := c*fakeSubUnit, r*fakeSubUnit
			if ox < x+w && ox+fakeSubUnit > x && oy < y+h && oy+fakeSubUnit > y {
				out = append(out, struct{ Col, Row int }{c, r})
			}
		}
	}
	return out
}

func (f *fakeSubtileReader) StitchedSize(level int) (int, int, bool) {
	return fakeSubLevel, f.levelH, true
}

func (f *fakeSubtileReader) Metadata() Metadata { return f.md }

func (f *fakeSubtileReader) UnitSize(level int) (int, int) { return fakeSubUnit, fakeSubUnit }

func (f *fakeSubtileReader) SubtileSource(level, col, row int) (int, int, int, int) {
	per := fakeSubStored / fakeSubUnit
	return col / per, row / per, (col % per) * fakeSubUnit, (row % per) * fakeSubUnit
}

func (f *fakeSubtileReader) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	atomic.AddInt64(&f.decodes, 1)
	scale := opts.Scale
	if scale < 1 {
		scale = 1
	}
	n := (fakeSubStored + scale - 1) / scale
	format := opts.Format
	img := decoder.NewImageFormat(n, n, format)
	bpp := 3
	if format == decoder.PixelFormatRGBA {
		bpp = 4
	}
	c := fakeSubColor(tx, ty)
	for i := 0; i+bpp-1 < len(img.Pix); i += bpp {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2] = c[0], c[1], c[2]
		if bpp == 4 {
			img.Pix[i+3] = 0xFF
		}
	}
	return img, nil
}

func (f *fakeSubtileReader) Level(image, level int) (Level, error) {
	return Level{Size: Size{W: fakeSubLevel, H: f.levelH}, TileSize: Size{W: fakeSubStored, H: fakeSubStored},
		Compression: CompressionJPEG, Downsample: 1, Overlapping: true, OverlapMode: OverlapStitched}, nil
}

func (f *fakeSubtileReader) Pyramids() []Pyramid {
	lvl, _ := f.Level(0, 0)
	return []Pyramid{{Levels: []Level{lvl}}}
}

// checkQuadrants asserts the center of each stored tile's footprint in img
// (which shows the whole level at img.Width/fakeSubLevel scale) carries that
// tile's color — i.e. tiles were decoded and placed at the right origins.
func checkQuadrants(t *testing.T, img *decoder.Image) {
	t.Helper()
	bpp := 3
	if img.Format == decoder.PixelFormatRGBA {
		bpp = 4
	}
	for row := 0; row < fakeSubTiles; row++ {
		for col := 0; col < fakeSubTiles; col++ {
			x := (2*col + 1) * img.Width / (2 * fakeSubTiles)
			y := (2*row + 1) * img.Height / (2 * fakeSubTiles)
			off := y*img.Stride + x*bpp
			want := fakeSubColor(col, row)
			for ch := 0; ch < 3; ch++ {
				d := int(img.Pix[off+ch]) - int(want[ch])
				if d < -2 || d > 2 {
					t.Fatalf("stored tile (%d,%d) at (%d,%d): pixel %v, want %v", col, row, x, y,
						img.Pix[off:off+3], want)
				}
			}
		}
	}
}

// TestSubtileReadsDecodeEachStoredTileOnce guards opentile-go#140/opentile-go#146: every read path
// over a subtile level decodes each stored tile exactly once, however many
// non-consecutive units it feeds, and places it correctly. Before opentile-go#146 a
// ReadRegionScaled with WithScale(2) bypassed the frame cache, re-decoded per
// unit, and decoded tiles at half size into full-resolution origins.
func TestSubtileReadsDecodeEachStoredTileOnce(t *testing.T) {
	whole := Region{Size: Size{W: fakeSubLevel, H: fakeSubLevel}}
	out := Size{W: 32, H: 32}
	const want = fakeSubTiles * fakeSubTiles
	cases := []struct {
		name string
		read func(s *Slide) (*decoder.Image, error)
	}{
		{"ReadRegion whole level", func(s *Slide) (*decoder.Image, error) {
			return s.imageReadRegion(0, 0, whole)
		}},
		{"ReadRegionScaled non-strip path (RGBA)", func(s *Slide) (*decoder.Image, error) {
			return s.imageReadRegionScaled(0, whole, out, WithFormat(decoder.PixelFormatRGBA))
		}},
		{"ReadRegionScaled strip fast path (RGB)", func(s *Slide) (*decoder.Image, error) {
			return s.imageReadRegionScaled(0, whole, out)
		}},
		{"ReadRegionScaled WithScale(2) (RGB)", func(s *Slide) (*decoder.Image, error) {
			return s.imageReadRegionScaled(0, whole, out, WithScale(2))
		}},
		{"ReadRegionScaled WithScale(2) non-strip path (RGBA)", func(s *Slide) (*decoder.Image, error) {
			return s.imageReadRegionScaled(0, whole, out, WithScale(2), WithFormat(decoder.PixelFormatRGBA))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeSubtileReader()
			s := &Slide{r: f, readBudget: 64 << 20}
			img, err := tc.read(s)
			if err != nil {
				t.Fatal(err)
			}
			if got := atomic.LoadInt64(&f.decodes); got != want {
				t.Errorf("decodes = %d, want %d (one per stored tile)", got, want)
			}
			checkQuadrants(t, img)
		})
	}
}

// TestSubtileReadRegionScaleUnsupported: a stitched-layout ReadRegion with
// scale > 1 is rejected (as StitchedTile is) instead of compositing tiles
// decoded at a reduced size into full-resolution origins.
func TestSubtileReadRegionScaleUnsupported(t *testing.T) {
	f := newFakeSubtileReader()
	s := &Slide{r: f, readBudget: 64 << 20}
	whole := Region{Size: Size{W: fakeSubLevel, H: fakeSubLevel}}
	if _, err := s.imageReadRegion(0, 0, whole, WithScale(2)); !errors.Is(err, decoder.ErrUnsupportedScale) {
		t.Fatalf("ReadRegion scale 2 err = %v, want ErrUnsupportedScale", err)
	}
	if n := atomic.LoadInt64(&f.decodes); n != 0 {
		t.Errorf("decodes = %d, want 0 (rejected before decoding)", n)
	}
	if _, err := s.imageReadRegion(0, 0, whole, WithScale(1)); err != nil {
		t.Fatalf("ReadRegion scale 1: %v", err)
	}
}
