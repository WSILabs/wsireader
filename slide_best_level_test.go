package wsireader

import (
	"context"
	"io"
	"iter"
	"testing"
)

type bestLevelTestReader struct {
	images []Pyramid
}

func (r *bestLevelTestReader) Format() Format      { return "test" }
func (r *bestLevelTestReader) Pyramids() []Pyramid { return r.images }
func (r *bestLevelTestReader) Level(image, level int) (Level, error) {
	return r.images[image].Planes[0].Levels[level], nil
}
func (r *bestLevelTestReader) AssociatedImages() []AssociatedImage         { return nil }
func (r *bestLevelTestReader) Metadata() Metadata                          { return Metadata{} }
func (r *bestLevelTestReader) ICCProfile() []byte                          { return nil }
func (r *bestLevelTestReader) WarmLevel(_, _ int) error                    { return nil }
func (r *bestLevelTestReader) ImageRawTile(_, _, _, _ int) ([]byte, error) { return nil, nil }
func (r *bestLevelTestReader) ImageRawTileInto(_, _, _, _ int, _ []byte) (int, error) {
	return 0, nil
}
func (r *bestLevelTestReader) ImageTileMaxSize(_, _ int) int     { return 0 }
func (r *bestLevelTestReader) ImageTilePrefix(_, _ int) []byte   { return nil }
func (r *bestLevelTestReader) ImageTileBodyMaxSize(_, _ int) int { return 0 }
func (r *bestLevelTestReader) ImageTileBodyInto(_, _, _, _ int, _ []byte) (int, error) {
	return 0, nil
}
func (r *bestLevelTestReader) ImageTileReader(_, _, _, _ int) (io.ReadCloser, error) { return nil, nil }
func (r *bestLevelTestReader) ImageRangeTiles(_ context.Context, _, _ int) iter.Seq2[Point, TileResult] {
	return nil
}
func (r *bestLevelTestReader) Close() error { return nil }

// dsLevel is level i of a 4096-pixel-square image at downsample ds, in
// 256-pixel tiles: the navigation build refuses a level without a positive
// size and tile size.
func dsLevel(i int, ds float64) Level {
	w := max(int(4096/ds), 1)
	return Level{Index: i, Downsample: ds, Size: Size{W: w, H: w}, TileSize: Size{W: 256, H: 256},
		Grid: Size{W: (w + 255) / 256, H: (w + 255) / 256}}
}

func TestBestLevelForDownsample(t *testing.T) {
	slide := &Slide{r: &bestLevelTestReader{
		images: []Pyramid{
			{Index: 0, Planes: []Plane{{Levels: []Level{
				dsLevel(0, 1),
				dsLevel(1, 4),
				dsLevel(2, 16),
				dsLevel(3, 64),
			}}}},
		},
	}}

	cases := []struct {
		downsample float64
		want       int
	}{
		{0.5, 0},
		{1.0, 0},
		{3.9, 0},
		{4.0, 1},
		{8.0, 1},
		{16.0, 2},
		{50.0, 2},
		{64.0, 3},
		{100.0, 3},
	}
	for _, c := range cases {
		got := slide.imageBestLevelForDownsample(0, c.downsample)
		if got != c.want {
			t.Errorf("BestLevelForDownsample(%v): got %d, want %d", c.downsample, got, c.want)
		}
	}
}

func TestImageBestLevelForDownsample(t *testing.T) {
	slide := &Slide{r: &bestLevelTestReader{
		images: []Pyramid{
			{Index: 0, Planes: []Plane{{Levels: []Level{dsLevel(0, 1), dsLevel(1, 8)}}}},
			{Index: 1, Planes: []Plane{{Levels: []Level{dsLevel(0, 2), dsLevel(1, 16)}}}},
		},
	}}

	if got := slide.imageBestLevelForDownsample(0, 4); got != 0 {
		t.Errorf("image=0 ds=4: got %d, want 0", got)
	}
	if got := slide.imageBestLevelForDownsample(1, 4); got != 0 {
		t.Errorf("image=1 ds=4: got %d, want 0", got)
	}
	if got := slide.imageBestLevelForDownsample(1, 16); got != 1 {
		t.Errorf("image=1 ds=16: got %d, want 1", got)
	}
	// Out-of-range image index → 0 (defensive).
	if got := slide.imageBestLevelForDownsample(99, 4); got != 0 {
		t.Errorf("image=99: got %d, want 0", got)
	}
}
