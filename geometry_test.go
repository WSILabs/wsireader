package wsireader

import "testing"

func TestSize(t *testing.T) {
	s := Size{W: 10, H: 20}
	if s.Area() != 200 {
		t.Fatalf("Area: want 200, got %d", s.Area())
	}
	if s.String() != "10x20" {
		t.Fatalf("String: want 10x20, got %s", s.String())
	}
}

func TestPoint(t *testing.T) {
	p := Point{X: 3, Y: 4}
	if p.String() != "(3,4)" {
		t.Fatalf("String: want (3,4), got %s", p.String())
	}
}

func TestRegionContains(t *testing.T) {
	r := Region{Origin: Point{X: 5, Y: 5}, Size: Size{W: 10, H: 10}}
	tests := []struct {
		p    Point
		want bool
	}{
		{Point{X: 5, Y: 5}, true},
		{Point{X: 14, Y: 14}, true},
		{Point{X: 15, Y: 14}, false}, // exclusive far X
		{Point{X: 14, Y: 15}, false}, // exclusive far Y
		{Point{X: 15, Y: 15}, false}, // both far edges
		{Point{X: 4, Y: 5}, false},   // below-origin X
		{Point{X: 5, Y: 4}, false},   // below-origin Y
	}
	for _, tt := range tests {
		if got := r.Contains(tt.p); got != tt.want {
			t.Errorf("Contains(%v) = %v, want %v", tt.p, got, tt.want)
		}
	}
}
