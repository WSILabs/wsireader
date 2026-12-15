package tileorder

import "testing"

func TestColumnMajorIndex(t *testing.T) {
	cases := []struct{ x, y, W, H, want uint32 }{
		{0, 0, 4, 4, 0},
		{0, 3, 4, 4, 3},
		{1, 0, 4, 4, 4},
		{3, 3, 4, 4, 15},
		{5, 2, 7, 11, 5*11 + 2},
	}
	for _, c := range cases {
		if got := ColumnMajor.Index(c.x, c.y, c.W, c.H); got != c.want {
			t.Errorf("Index(%d,%d,%d,%d) = %d, want %d", c.x, c.y, c.W, c.H, got, c.want)
		}
	}
}

func TestColumnMajorRoundTrip(t *testing.T) {
	for _, d := range [][2]uint32{{8, 8}, {7, 11}, {1, 1}, {17, 3}} {
		W, H := d[0], d[1]
		for y := uint32(0); y < H; y++ {
			for x := uint32(0); x < W; x++ {
				gx, gy := ColumnMajor.IndexToXY(ColumnMajor.Index(x, y, W, H), W, H)
				if gx != x || gy != y {
					t.Errorf("W=%d H=%d (%d,%d) round-trips to (%d,%d)", W, H, x, y, gx, gy)
				}
			}
		}
	}
}

func TestColumnMajorRegistered(t *testing.T) {
	got, err := ByName("column-major")
	if err != nil || got != ColumnMajor {
		t.Fatalf("ByName(column-major) = %v, %v", got, err)
	}
}
