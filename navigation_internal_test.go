package wsireader

import (
	"errors"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// planesReader is a fake slideReader whose Pyramids() returns a fixed
// structure, for the navigation build: it records the image id each raw
// tile read is addressed to, and whether it was closed.
type planesReader struct {
	knownPixelReader
	pyramids  []Pyramid
	lastImage int
	closed    bool
}

func (r *planesReader) Pyramids() []Pyramid { return r.pyramids }
func (r *planesReader) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	r.lastImage = image
	return []byte{byte(image), byte(level)}, nil
}
func (r *planesReader) Close() error { r.closed = true; return nil }

// navLevels is a two-level geometry; tile is the level-0 tile size.
func navLevels(tile int) []Level {
	return []Level{
		{Index: 0, Size: Size{W: 1024, H: 768}, TileSize: Size{W: tile, H: tile}, Grid: Size{W: 4, H: 3}, Downsample: 1},
		{Index: 1, Size: Size{W: 512, H: 384}, TileSize: Size{W: tile, H: tile}, Grid: Size{W: 2, H: 2}, Downsample: 2},
	}
}

// TestNavigationPlaneIDs: a reader reporting several planes gets them
// copied, annotated and numbered in flattened order (pyramid order, then
// plane order); reads address the reader with that id.
func TestNavigationPlaneIDs(t *testing.T) {
	props := map[string]string{"emission": "461"}
	r := &planesReader{pyramids: []Pyramid{
		{
			Name: "fluo",
			Channels: []Channel{
				{Name: "DAPI", Color: &RGB{0, 0, 255}, Samples: 1, BitsStored: 16, Component: -1, Properties: props},
				{Name: "CD45", Samples: 1, BitsStored: 8, Component: -1},
			},
			FocalPlanes:       []FocalPlane{{OffsetMicrons: -1.5}, {OffsetMicrons: 0}, {OffsetMicrons: 1.5}},
			NominalFocalPlane: 1,
			Planes: []Plane{
				{C: 0, Z: 1, Levels: navLevels(256)},
				{C: 1, Z: 1, Levels: navLevels(256)},
				{C: 0, Z: 2, Levels: navLevels(256)},
			},
		},
		{Planes: []Plane{{Levels: navLevels(512)}}},
	}}
	s, err := newSlide(r, 0, 64<<20)
	if err != nil {
		t.Fatalf("newSlide: %v", err)
	}

	pyr0, _ := s.Pyramid(0)
	pyr1, _ := s.Pyramid(1)
	if pyr1.Index != 1 {
		t.Errorf("pyramid 1 Index = %d, want 1 (normalized from position)", pyr1.Index)
	}
	if s.Default() != &pyr0.Planes[0] {
		t.Errorf("Default() is not pyramid 0's (0, nominal) plane")
	}
	wantIDs := []struct {
		pyr  *Pyramid
		c, z int
		id   int
	}{{pyr0, 0, 1, 0}, {pyr0, 1, 1, 1}, {pyr0, 0, 2, 2}, {pyr1, 0, 0, 3}}
	for _, w := range wantIDs {
		p, err := w.pyr.Plane(w.c, w.z)
		if err != nil {
			t.Fatalf("pyramid %d Plane(%d, %d): %v", w.pyr.Index, w.c, w.z, err)
		}
		if p.id != w.id || s.planeByID(w.id) != p {
			t.Errorf("pyramid %d plane (%d, %d): id %d, want %d", w.pyr.Index, w.c, w.z, p.id, w.id)
		}
		l, _ := p.Level(1)
		if _, err := l.Tile(0, 0); err != nil {
			t.Fatal(err)
		}
		if r.lastImage != w.id {
			t.Errorf("pyramid %d plane (%d, %d) level 1 read image %d, want %d", w.pyr.Index, w.c, w.z, r.lastImage, w.id)
		}
	}
	if _, err := pyr0.Plane(1, 2); !errors.Is(err, ErrPlaneOutOfRange) {
		t.Errorf("Plane(1, 2) (not stored) = %v, want ErrPlaneOutOfRange", err)
	}

	cd45, _ := pyr0.Plane(1, 1)
	if cd45.Channel.Name != "CD45" || cd45.FocalPlane.OffsetMicrons != 0 {
		t.Errorf("plane (1, 1): Channel %+v, FocalPlane %+v", cd45.Channel, cd45.FocalPlane)
	}
	if got := cd45.Format(); got != decoder.Gray8 {
		t.Errorf("CD45 Format() = %v, want Gray8", got)
	}
	dapiFar, _ := pyr0.Plane(0, 2)
	if dapiFar.FocalPlane.OffsetMicrons != 1.5 || dapiFar.Channel.Name != "DAPI" {
		t.Errorf("plane (0, 2): Channel %+v, FocalPlane %+v", dapiFar.Channel, dapiFar.FocalPlane)
	}
	if got := dapiFar.Format(); got != decoder.Gray16 {
		t.Errorf("DAPI Format() = %v, want Gray16", got)
	}
	if got := s.planeByID(3).Format(); got != decoder.RGB8 {
		t.Errorf("default-channel Format() = %v, want RGB8", got)
	}

	// The Slide annotates its own copies: the reader's values keep no
	// back-references, and its maps and colors aren't shared.
	src := r.pyramids[0]
	if src.Planes[0].slide != nil || src.Planes[0].pyramid != nil || src.Planes[0].Levels[0].plane != nil {
		t.Error("the navigation build wrote back-references into the reader's slices")
	}
	pyr0.Channels[0].Properties["emission"] = "changed"
	pyr0.Channels[0].Color.B = 1
	if props["emission"] != "461" || r.pyramids[0].Channels[0].Color.B != 255 {
		t.Error("the Slide's channels share the reader's Properties map or Color")
	}
}

// TestNavigationRejectsBadStructure: a reader structure the navigation
// can't represent fails newSlide (so Open) with ErrUnsupportedFormat, and
// the reader is closed.
func TestNavigationRejectsBadStructure(t *testing.T) {
	two := []Channel{{Samples: 1, BitsStored: 8, Component: -1}, {Samples: 1, BitsStored: 8, Component: -1}}
	otherSize := navLevels(256)
	otherSize[1].Size = Size{W: 500, H: 384}
	degenerate := func(edit func(l *Level)) []Pyramid {
		levels := navLevels(256)
		edit(&levels[1])
		return []Pyramid{{Planes: []Plane{{Levels: levels}}}}
	}
	cases := []struct {
		name string
		pyrs []Pyramid
	}{
		{"no pyramids", nil},
		{"no planes", []Pyramid{{Name: "empty"}}},
		{"plane with no levels", []Pyramid{{Planes: []Plane{{}}}}},
		{"C out of range", []Pyramid{{Planes: []Plane{{Levels: navLevels(256)}, {C: 1, Levels: navLevels(256)}}}}},
		{"Z out of range", []Pyramid{{Planes: []Plane{{Levels: navLevels(256)}, {Z: 1, Levels: navLevels(256)}}}}},
		{"negative C", []Pyramid{{Planes: []Plane{{C: -1, Levels: navLevels(256)}}}}},
		{"duplicate (C, Z)", []Pyramid{{Channels: two, Planes: []Plane{{Levels: navLevels(256)}, {Levels: navLevels(256)}}}}},
		{"level count differs", []Pyramid{{Channels: two, Planes: []Plane{{Levels: navLevels(256)}, {C: 1, Levels: navLevels(256)[:1]}}}}},
		{"level size differs", []Pyramid{{Channels: two, Planes: []Plane{{Levels: navLevels(256)}, {C: 1, Levels: otherSize}}}}},
		{"tile size differs", []Pyramid{{Channels: two, Planes: []Plane{{Levels: navLevels(256)}, {C: 1, Levels: navLevels(512)}}}}},
		{"nominal focal plane out of range", []Pyramid{{NominalFocalPlane: 1, Planes: []Plane{{Levels: navLevels(256)}}}}},
		{"no channel-0 plane at the nominal focal plane", []Pyramid{{Channels: two, Planes: []Plane{{C: 1, Levels: navLevels(256)}}}}},
		{"second pyramid bad", []Pyramid{{Planes: []Plane{{Levels: navLevels(256)}}}, {}}},
		// Every read divides by the tile size: a DICOM instance with
		// Columns 0 opened, and ReadRegion divided by zero.
		{"tile width 0", degenerate(func(l *Level) { l.TileSize.W = 0 })},
		{"tile height negative", degenerate(func(l *Level) { l.TileSize.H = -256 })},
		{"width 0", degenerate(func(l *Level) { l.Size.W = 0 })},
		{"height 0", degenerate(func(l *Level) { l.Size.H = 0 })},
		// A region must be a nonempty rectangle inside level 0 (1024 × 768).
		{"region empty", regionPyramid(Region{Size: Size{W: 0, H: 10}})},
		{"region negative height", regionPyramid(Region{Size: Size{W: 10, H: -1}})},
		{"region negative origin", regionPyramid(Region{Origin: Point{X: -1}, Size: Size{W: 10, H: 10}})},
		{"region past the right edge", regionPyramid(Region{Origin: Point{X: 1000}, Size: Size{W: 25, H: 10}})},
		{"region past the bottom edge", regionPyramid(Region{Origin: Point{Y: 1}, Size: Size{W: 10, H: 768}})},
		{"region overflows", regionPyramid(Region{Origin: Point{X: 1 << 62}, Size: Size{W: 1 << 62, H: 10}})},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &planesReader{pyramids: c.pyrs}
			s, err := newSlide(r, 0, 64<<20)
			if !errors.Is(err, ErrUnsupportedFormat) || s != nil {
				t.Fatalf("newSlide = %v, %v; want nil, ErrUnsupportedFormat", s, err)
			}
			t.Log(err)
			if !r.closed {
				t.Error("reader not closed after a failed navigation build")
			}
		})
	}
}

// regionPyramid is one pyramid of navLevels(256) reporting a valid region
// and then r.
func regionPyramid(r Region) []Pyramid {
	return []Pyramid{{Planes: []Plane{{Levels: navLevels(256)}},
		Regions: []Region{{Size: Size{W: 1024, H: 768}}, r}}}
}

// TestNavigationRegions (#145): a pyramid without regions gets one
// covering level 0; a reader's regions are copied as given, edges
// included.
func TestNavigationRegions(t *testing.T) {
	given := []Region{
		{Origin: Point{X: 0, Y: 0}, Size: Size{W: 1024, H: 1}},
		{Origin: Point{X: 1000, Y: 700}, Size: Size{W: 24, H: 68}},
	}
	r := &planesReader{pyramids: []Pyramid{
		{Planes: []Plane{{Levels: navLevels(256)}}},
		{Planes: []Plane{{Levels: navLevels(256)}}, Regions: given},
	}}
	s, err := newSlide(r, 0, 64<<20)
	if err != nil {
		t.Fatalf("newSlide: %v", err)
	}
	pyr0, _ := s.Pyramid(0)
	if want := (Region{Size: Size{W: 1024, H: 768}}); len(pyr0.Regions) != 1 || pyr0.Regions[0] != want {
		t.Errorf("default Regions = %v, want [%v]", pyr0.Regions, want)
	}
	pyr1, _ := s.Pyramid(1)
	if len(pyr1.Regions) != 2 || pyr1.Regions[0] != given[0] || pyr1.Regions[1] != given[1] {
		t.Fatalf("Regions = %v, want %v", pyr1.Regions, given)
	}
	given[0].Size.W = 1 // the slide keeps its own copy
	if pyr1.Regions[0].Size.W != 1024 {
		t.Error("Regions aliases the reader's slice")
	}
}

// TestNavigationLazyBuild: a Slide constructed without newSlide (the
// in-package test fakes) builds its navigation on first use, and an
// invalid structure leaves it empty rather than panicking.
func TestNavigationLazyBuild(t *testing.T) {
	s := &Slide{r: &planesReader{pyramids: []Pyramid{{Planes: []Plane{{Levels: navLevels(256)}}}}}}
	if s.Default() == nil || len(s.Pyramids()) != 1 {
		t.Fatal("lazily built navigation is empty")
	}
	bad := &Slide{r: &planesReader{}}
	if bad.Default() != nil || len(bad.Pyramids()) != 0 {
		t.Error("invalid lazily built navigation is not empty")
	}
	if _, err := bad.Pyramid(0); !errors.Is(err, ErrPyramidOutOfRange) {
		t.Errorf("Pyramid(0) on an invalid navigation = %v, want ErrPyramidOutOfRange", err)
	}
	if _, err := bad.RenderThumbnail(Size{W: 64}); !errors.Is(err, ErrPyramidOutOfRange) {
		t.Errorf("RenderThumbnail on an invalid navigation = %v, want ErrPyramidOutOfRange", err)
	}
}
