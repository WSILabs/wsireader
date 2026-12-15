package ometiff_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
)

func omeFixture(t *testing.T, name string) string {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "sample_files")
	}
	p := filepath.Join(dir, "ome-tiff", name)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture missing: %s", p)
	}
	return p
}

func TestOMETIFFTags(t *testing.T) {
	s, err := wsireader.OpenFile(omeFixture(t, "Leica-1.ome.tiff"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	lvl0, lerr := s.Default().Level(0)
	if lerr != nil {
		t.Fatalf("Level(0): %v", lerr)
	}
	tags, ok := lvl0.TIFFTags()
	if !ok {
		t.Fatal("LevelTIFFTags(0) ok=false")
	}
	if _, ok := tags.Tag(256); !ok {
		t.Error("missing ImageWidth (256)")
	}
	if _, ok := tags.Tag(324); ok {
		t.Error("TileOffsets (324) should be filtered")
	}
	if dirs, ok := s.TIFFDirectories(); !ok || len(dirs) == 0 {
		t.Fatalf("TIFFDirectories empty: %d %v", len(dirs), ok)
	}
}

func TestOMETIFFTagsMultiImage(t *testing.T) {
	s, err := wsireader.OpenFile(omeFixture(t, "Leica-2.ome.tiff"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	imgs := s.Pyramids()
	if len(imgs) < 2 {
		t.Skipf("Leica-2 exposed %d pyramids; need >=2 for multi-image check", len(imgs))
	}
	// Tags must be retrievable for a NON-ZERO image index.
	last := len(imgs) - 1
	lvl0, lerr := imgs[last].Planes[0].Level(0)
	if lerr != nil {
		t.Fatalf("Pyramid(%d).Level(0): %v", last, lerr)
	}
	tags, ok := lvl0.TIFFTags()
	if !ok {
		t.Fatalf("ImageLevelTIFFTags(%d, 0) ok=false — multi-image not handled", last)
	}
	if _, ok := tags.Tag(256); !ok {
		t.Errorf("image %d level 0 missing ImageWidth (256)", last)
	}
}
