package wsireader_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestNavigationDefaults: a brightfield reader leaves Channels and
// FocalPlanes empty, and the Slide fills one RGB channel and one focal
// plane at offset 0, so its one plane is (C 0, Z 0) with format RGB8.
func TestNavigationDefaults(t *testing.T) {
	s := openSampleSlide(t)
	pyrs := s.Pyramids()
	if len(pyrs) != 1 {
		t.Fatalf("Pyramids() = %d, want 1", len(pyrs))
	}
	pyr := pyrs[0]
	wantCh := wsireader.Channel{Samples: 3, BitsStored: 8, Component: -1}
	if len(pyr.Channels) != 1 || pyr.Channels[0].Name != wantCh.Name || pyr.Channels[0].Color != nil ||
		pyr.Channels[0].Samples != wantCh.Samples || pyr.Channels[0].BitsStored != wantCh.BitsStored ||
		pyr.Channels[0].Component != wantCh.Component || pyr.Channels[0].Properties != nil {
		t.Errorf("Channels = %+v, want [%+v]", pyr.Channels, wantCh)
	}
	if len(pyr.FocalPlanes) != 1 || pyr.FocalPlanes[0] != (wsireader.FocalPlane{OffsetMicrons: 0}) {
		t.Errorf("FocalPlanes = %+v, want [{0}]", pyr.FocalPlanes)
	}
	if pyr.NominalFocalPlane != 0 {
		t.Errorf("NominalFocalPlane = %d, want 0", pyr.NominalFocalPlane)
	}
	if len(pyr.Planes) != 1 {
		t.Fatalf("Planes = %d, want 1", len(pyr.Planes))
	}
	p := &pyr.Planes[0]
	if p.C != 0 || p.Z != 0 {
		t.Errorf("plane (C, Z) = (%d, %d), want (0, 0)", p.C, p.Z)
	}
	if p.Channel.Samples != 3 || p.Channel.BitsStored != 8 || p.Channel.Component != -1 {
		t.Errorf("plane Channel = %+v, want %+v", p.Channel, wantCh)
	}
	if p.FocalPlane.OffsetMicrons != 0 {
		t.Errorf("plane FocalPlane = %+v, want {0}", p.FocalPlane)
	}
	if got := p.Format(); got != decoder.RGB8 {
		t.Errorf("plane Format() = %v, want RGB8", got)
	}
	if got := pyr.LevelCount(); got != len(p.Levels) || got == 0 {
		t.Errorf("LevelCount() = %d, want %d (> 0)", got, len(p.Levels))
	}
	if got := pyr.Size(); got != p.Levels[0].Size {
		t.Errorf("Size() = %v, want level 0's %v", got, p.Levels[0].Size)
	}
}

// TestNavigationRangeErrors: out-of-range pyramid and plane lookups fail
// with their sentinels.
func TestNavigationRangeErrors(t *testing.T) {
	s := openSampleSlide(t)
	for _, i := range []int{-1, len(s.Pyramids()), 99} {
		if p, err := s.Pyramid(i); !errors.Is(err, wsireader.ErrPyramidOutOfRange) || p != nil {
			t.Errorf("Pyramid(%d) = %p, %v; want nil, ErrPyramidOutOfRange", i, p, err)
		}
	}
	pyr, err := s.Pyramid(0)
	if err != nil {
		t.Fatalf("Pyramid(0): %v", err)
	}
	for _, cz := range [][2]int{{1, 0}, {0, 1}, {-1, 0}, {0, -1}, {3, 7}} {
		if p, err := pyr.Plane(cz[0], cz[1]); !errors.Is(err, wsireader.ErrPlaneOutOfRange) || p != nil {
			t.Errorf("Plane(%d, %d) = %p, %v; want nil, ErrPlaneOutOfRange", cz[0], cz[1], p, err)
		}
	}
	p := s.Default()
	for _, i := range []int{-1, len(p.Levels)} {
		if l, err := p.Level(i); !errors.Is(err, wsireader.ErrLevelOutOfRange) || l != nil {
			t.Errorf("Plane.Level(%d) = %p, %v; want nil, ErrLevelOutOfRange", i, l, err)
		}
	}
}

// TestNavigationStablePointers: navigation returns the SAME pointers
// across calls and across paths, backed by the Slide's navigation cache.
func TestNavigationStablePointers(t *testing.T) {
	s := openSampleSlide(t)

	p0a, err := s.Pyramid(0)
	if err != nil {
		t.Fatalf("Pyramid(0): %v", err)
	}
	p0b, _ := s.Pyramid(0)
	if p0a != p0b {
		t.Errorf("Pyramid(0) not pointer-stable: %p vs %p", p0a, p0b)
	}
	if got := s.Pyramids()[0]; got != p0a {
		t.Errorf("Pyramids()[0] (%p) != Pyramid(0) (%p)", got, p0a)
	}

	pla, err := p0a.Plane(0, p0a.NominalFocalPlane)
	if err != nil {
		t.Fatalf("Plane(0, nominal): %v", err)
	}
	plb, _ := p0a.Plane(0, p0a.NominalFocalPlane)
	if pla != plb {
		t.Errorf("Plane(0, nominal) not pointer-stable: %p vs %p", pla, plb)
	}
	if pla != &p0a.Planes[0] {
		t.Errorf("Plane(0, nominal) (%p) != &Planes[0] (%p)", pla, &p0a.Planes[0])
	}
	if d := s.Default(); d != pla || s.Default() != d {
		t.Errorf("Default() (%p) != Pyramid(0).Plane(0, nominal) (%p), or not stable", d, pla)
	}

	la, err := pla.Level(0)
	if err != nil {
		t.Fatalf("Level(0): %v", err)
	}
	lb, _ := s.Default().Level(0)
	if la != lb || la != &pla.Levels[0] {
		t.Errorf("Level(0) not pointer-stable: %p vs %p vs %p", la, lb, &pla.Levels[0])
	}
}

// TestNavigationBackReferences: Level.Plane and Plane.Pyramid lead back
// up the tree.
func TestNavigationBackReferences(t *testing.T) {
	s := openSampleSlide(t)
	for _, pyr := range s.Pyramids() {
		for qi := range pyr.Planes {
			p := &pyr.Planes[qi]
			if p.Pyramid() != pyr {
				t.Errorf("pyramid %d plane %d: Pyramid() = %p, want %p", pyr.Index, qi, p.Pyramid(), pyr)
			}
			for li := range p.Levels {
				if got := p.Levels[li].Plane(); got != p {
					t.Errorf("pyramid %d plane %d level %d: Plane() = %p, want %p", pyr.Index, qi, li, got, p)
				}
			}
		}
	}
	var zero wsireader.Level
	if zero.Plane() != nil {
		t.Error("zero Level.Plane() != nil")
	}
}

// TestDefaultOnMultiPyramidOME: on multi-image OME-TIFF (Leica-2: four
// pyramids), Default() is pyramid 0's nominal plane, and every pyramid's
// levels lead back to their own pyramid.
func TestDefaultOnMultiPyramidOME(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	path := filepath.Join(dir, "ome-tiff", "Leica-2.ome.tiff")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("sample missing: %v", err)
	}
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer s.Close()

	pyrs := s.Pyramids()
	if len(pyrs) < 2 {
		t.Fatalf("Pyramids() = %d, want a multi-pyramid file", len(pyrs))
	}
	p0, err := pyrs[0].Plane(0, pyrs[0].NominalFocalPlane)
	if err != nil {
		t.Fatalf("pyramid 0 Plane(0, nominal): %v", err)
	}
	if s.Default() != p0 {
		t.Errorf("Default() = %p, want pyramid 0's nominal plane %p", s.Default(), p0)
	}
	if s.Default().Pyramid().Index != 0 {
		t.Errorf("Default().Pyramid().Index = %d, want 0", s.Default().Pyramid().Index)
	}
	for i, pyr := range pyrs {
		if pyr.Index != i {
			t.Errorf("pyramid %d: Index = %d", i, pyr.Index)
		}
		p, err := pyr.Plane(0, pyr.NominalFocalPlane)
		if err != nil {
			t.Fatalf("pyramid %d Plane(0, nominal): %v", i, err)
		}
		if i > 0 && p == s.Default() {
			t.Errorf("pyramid %d's plane is Default()", i)
		}
		l0, err := p.Level(0)
		if err != nil {
			t.Fatalf("pyramid %d Level(0): %v", i, err)
		}
		if got := l0.Plane().Pyramid().Index; got != i {
			t.Errorf("pyramid %d level 0: Plane().Pyramid().Index = %d", i, got)
		}
		// Each pyramid's level 0 reads its own tiles: the raw tile through
		// navigation equals the reader's (image i, level 0) tile.
		got, err := l0.Tile(0, 0)
		if err != nil {
			t.Fatalf("pyramid %d Tile(0,0): %v", i, err)
		}
		want, err := s.UnwrapReader().(interface {
			ImageRawTile(image, level, tx, ty int) ([]byte, error)
		}).ImageRawTile(i, 0, 0, 0)
		if err != nil {
			t.Fatalf("ImageRawTile(%d, 0, 0, 0): %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("pyramid %d Tile(0,0) differs from ImageRawTile(%d, 0, 0, 0)", i, i)
		}
	}
}

// TestDefaultReadsEqualPyramidPlaneReads: reads through Default() and
// through Pyramid(0).Plane(0, nominal) are the same, as are the Pyramid,
// Plane and Slide thumbnails.
func TestDefaultReadsEqualPyramidPlaneReads(t *testing.T) {
	s := openSampleSlide(t)
	pyr, err := s.Pyramid(0)
	if err != nil {
		t.Fatalf("Pyramid(0): %v", err)
	}
	viaPyr, err := pyr.Plane(0, pyr.NominalFocalPlane)
	if err != nil {
		t.Fatalf("Plane(0, nominal): %v", err)
	}
	def := s.Default()

	src := wsireader.Region{Origin: wsireader.Point{X: 100, Y: 80}, Size: wsireader.Size{W: 600, H: 400}}
	out := wsireader.Size{W: 150, H: 100}
	a, err := def.ReadRegionScaled(src, out)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatalf("Default().ReadRegionScaled: %v", err)
	}
	b, err := viaPyr.ReadRegionScaled(src, out)
	if err != nil {
		t.Fatalf("Pyramid(0).Plane(0, nominal).ReadRegionScaled: %v", err)
	}
	if !bytes.Equal(a.Pix, b.Pix) {
		t.Error("ReadRegionScaled differs between Default() and Pyramid(0).Plane(0, nominal)")
	}

	bounds := wsireader.Size{W: 128}
	thS, err := s.RenderThumbnail(bounds)
	if err != nil {
		t.Fatalf("Slide.RenderThumbnail: %v", err)
	}
	thP, err := pyr.RenderThumbnail(bounds)
	if err != nil {
		t.Fatalf("Pyramid.RenderThumbnail: %v", err)
	}
	thD, err := def.RenderThumbnail(bounds)
	if err != nil {
		t.Fatalf("Plane.RenderThumbnail: %v", err)
	}
	if !bytes.Equal(thS.Pix, thP.Pix) || !bytes.Equal(thS.Pix, thD.Pix) {
		t.Error("RenderThumbnail differs between Slide, Pyramid and Plane")
	}
	szP, errP := pyr.ThumbnailSize(bounds)
	szD, errD := def.ThumbnailSize(bounds)
	if errP != nil || errD != nil || szP != szD || szP != (wsireader.Size{W: thS.Width, H: thS.Height}) {
		t.Errorf("ThumbnailSize: pyramid %v (%v), plane %v (%v), rendered %dx%d", szP, errP, szD, errD, thS.Width, thS.Height)
	}

	la, _ := def.Level(0)
	lb, _ := viaPyr.Level(0)
	ta, err := la.Tile(0, 0)
	if err != nil {
		t.Fatalf("Tile: %v", err)
	}
	tb, _ := lb.Tile(0, 0)
	if !bytes.Equal(ta, tb) {
		t.Error("Tile(0,0) differs between Default() and Pyramid(0).Plane(0, nominal)")
	}
}
