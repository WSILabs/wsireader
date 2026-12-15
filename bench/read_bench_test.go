package bench_test

import (
	"errors"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/bench"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// coordGrid returns up to a 16x16 block of interior tile coordinates,
// clipped to [1, Grid-2] on each axis to avoid both the leading edge
// (x=0, y=0) and the trailing edge (x=Grid.W-1, y=Grid.H-1).
// Trailing-edge tiles can have smaller-than-nominal dimensions in
// formats that store edge tiles at their natural size (e.g. SZI/DZI);
// excluding them keeps ReadRegion — which passes a nominal-size scratch
// buffer — from hitting a decoder size-mismatch on the far edge.
// Falls back to (0,0) only when the grid is too small for any interior.
func coordGrid(base *wsireader.Level) [][2]int {
	// Interior range: [1, Grid-2] (exclusive upper bound at Grid-1).
	xLo, xHi := 1, base.Grid.W-1
	yLo, yHi := 1, base.Grid.H-1
	// Clamp upper bound to keep the block at most 16 wide/tall.
	if xHi > xLo+16 {
		xHi = xLo + 16
	}
	if yHi > yLo+16 {
		yHi = yLo + 16
	}
	var out [][2]int
	for y := yLo; y < yHi; y++ {
		for x := xLo; x < xHi; x++ {
			out = append(out, [2]int{x, y})
		}
	}
	if len(out) == 0 {
		out = [][2]int{{0, 0}}
	}
	if _, err := base.Tile(out[0][0], out[0][1]); errors.Is(err, wsireader.ErrSparseTile) {
		return occupiedCoords(base, len(out))
	}
	return out
}

// occupiedCoords returns up to n cells that hold a stored image, scanning
// rows outward from the grid's center. For sparse grids (MIRAX: scanned
// tissue only), where coordGrid's corner block is empty.
func occupiedCoords(base *wsireader.Level, n int) [][2]int {
	var out [][2]int
	for d := 0; d <= base.Grid.H && len(out) < n; d++ {
		for _, y := range []int{base.Grid.H/2 + d, base.Grid.H/2 - d - 1} {
			if y < 1 || y >= base.Grid.H-1 {
				continue
			}
			for x := 1; x < base.Grid.W-1 && len(out) < n; x++ {
				if _, err := base.Tile(x, y); err == nil {
					out = append(out, [2]int{x, y})
				}
			}
		}
	}
	if len(out) == 0 {
		out = [][2]int{{0, 0}}
	}
	return out
}

type pattern struct {
	name string
	read func(s *wsireader.Slide, base *wsireader.Level, tx, ty int) (int64, error)
}

var patterns = []pattern{
	{"tile", func(s *wsireader.Slide, base *wsireader.Level, tx, ty int) (int64, error) {
		b, err := base.Tile(tx, ty)
		_ = b
		return int64(base.TileSize.W) * int64(base.TileSize.H), err
	}},
	{"decodedtile", func(s *wsireader.Slide, base *wsireader.Level, tx, ty int) (int64, error) {
		img, err := base.DecodedTile(tx, ty)
		_ = img
		return int64(base.TileSize.W) * int64(base.TileSize.H), err
	}},
	{"readregion", func(s *wsireader.Slide, base *wsireader.Level, tx, ty int) (int64, error) {
		img, err := base.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: tx * base.TileSize.W, Y: ty * base.TileSize.H}, Size: base.TileSize})
		_ = img
		return int64(base.TileSize.W) * int64(base.TileSize.H), err
	}},
}

func BenchmarkRead(b *testing.B) {
	for _, e := range bench.Matrix {
		path, ok := bench.FixturePath(e.Fixture)
		if !ok {
			b.Run(e.Format, func(b *testing.B) { b.Skipf("fixture missing: %s", path) })
			continue
		}
		s, err := wsireader.OpenFile(path)
		if err != nil {
			b.Run(e.Format, func(b *testing.B) { b.Fatalf("open %s: %v", path, err) })
			continue
		}
		base := &s.Default().Levels[0]
		coords := coordGrid(base)
		tilePix := int64(base.TileSize.W) * int64(base.TileSize.H)

		for _, p := range patterns {
			p := p
			b.Run(e.Format+"/"+p.name+"/single", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					c := coords[i%len(coords)]
					if _, err := p.read(s, base, c[0], c[1]); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(bench.MpixPerSec(int64(b.N)*tilePix, b.Elapsed()), "Mpix/s")
			})
			b.Run(e.Format+"/"+p.name+"/parallel", func(b *testing.B) {
				b.ReportAllocs()
				b.RunParallel(func(pb *testing.PB) {
					n := 0
					for pb.Next() {
						c := coords[n%len(coords)]
						n++
						if _, err := p.read(s, base, c[0], c[1]); err != nil {
							b.Error(err)
							return
						}
					}
				})
				b.ReportMetric(bench.MpixPerSec(int64(b.N)*tilePix, b.Elapsed()), "Mpix/s")
			})
		}
		s.Close()
	}
}
