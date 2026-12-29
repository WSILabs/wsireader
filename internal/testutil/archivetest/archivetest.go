// Package archivetest builds and checks test TIFFs that store their levels
// in the codecs wsitools writes into archives (WebP, JPEG XL, AVIF, HTJ2K).
package archivetest

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// JXLTile is a 256×256 JPEG XL codestream for tests that store JPEG
// XL tiles in a TIFF: internal/codestream's test file 256x256.jxl.
func JXLTile(t *testing.T) []byte {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	b, err := os.ReadFile(filepath.Join(filepath.Dir(here), "..", "..", "codestream", "testdata", "jxl", "256x256.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Tags is a 512×256 RGB level of 256×256 tiles compressed with
// TIFF code comp, with desc as its ImageDescription.
func Tags(comp uint32, desc string) []testutil.TIFFTag {
	return LevelTags(512, 256, comp, desc)
}

// LevelTags is a w×h RGB level of 256×256 tiles compressed with TIFF code
// comp, with desc as its ImageDescription (none when desc is empty).
func LevelTags(w, h int, comp uint32, desc string) []testutil.TIFFTag {
	tags := []testutil.TIFFTag{
		{Num: 256, Type: 3, Vals: []uint32{uint32(w)}},
		{Num: 257, Type: 3, Vals: []uint32{uint32(h)}},
		{Num: 258, Type: 3, Vals: []uint32{8, 8, 8}},
		{Num: 259, Type: 3, Vals: []uint32{comp}},
		{Num: 262, Type: 3, Vals: []uint32{2}},
		{Num: 277, Type: 3, Vals: []uint32{3}},
		{Num: 284, Type: 3, Vals: []uint32{1}},
		{Num: 322, Type: 3, Vals: []uint32{256}},
		{Num: 323, Type: 3, Vals: []uint32{256}},
	}
	if desc != "" {
		tags = append(tags, testutil.TIFFTag{Num: 270, Type: 2, Str: desc})
	}
	return tags
}

// Level is a directory for testutil.BuildTIFF: a level as LevelTags
// describes it, each of its 256×256 tiles a copy of tile.
func Level(w, h int, comp uint32, desc string, tile []byte) testutil.TIFFDir {
	tiles := make([][]byte, ((w+255)/256)*((h+255)/256))
	for i := range tiles {
		tiles[i] = tile
	}
	return testutil.TIFFDir{Tags: LevelTags(w, h, comp, desc), Data: tiles}
}

// CheckJXLLevel checks level 0 of a slide built from Tags
// with JPEG XL (50002) and two copies of JXLTile: the level reports
// JPEG XL, Tile returns the stored codestream, and, where JPEG XL is
// built, each tile decodes as the codestream does on its own.
func CheckJXLLevel(t *testing.T, s *wsireader.Slide, jxl []byte) {
	t.Helper()
	l, err := s.Default().Level(0)
	if err != nil {
		t.Fatal(err)
	}
	if l.Compression != wsireader.CompressionJPEGXL {
		t.Fatalf("Compression = %v, want %v", l.Compression, wsireader.CompressionJPEGXL)
	}
	if l.Grid != (wsireader.Size{W: 2, H: 1}) {
		t.Fatalf("Grid = %v, want 2×1", l.Grid)
	}
	for x := range 2 {
		got, err := l.Tile(x, 0)
		if err != nil || !bytes.Equal(got, jxl) {
			t.Errorf("Tile(%d, 0) = %d bytes, %v; want the %d stored bytes", x, len(got), err, len(jxl))
		}
	}
	if !wsireader.CodecAvailable(wsireader.CompressionJPEGXL) {
		t.Log("JPEG XL not built: tiles not decoded")
		return
	}
	fac, ok := decoder.GetByCompressionTag(50002)
	if !ok {
		t.Fatal("no JPEG XL decoder registered")
	}
	dec := fac.New()
	defer dec.Close()
	want, err := dec.Decode(jxl, decoder.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for x := range 2 {
		got, err := l.DecodedTile(x, 0)
		if err != nil {
			t.Fatalf("DecodedTile(%d, 0): %v", x, err)
		}
		if got.Width != want.Width || got.Height != want.Height || !samePixels(got, want) {
			t.Errorf("DecodedTile(%d, 0): %d×%d, not the codestream's %d×%d pixels", x, got.Width, got.Height, want.Width, want.Height)
		}
	}
}

func samePixels(a, b *decoder.Image) bool {
	if a.Format != b.Format {
		return false
	}
	n := a.Width * a.Format.BytesPerPixel()
	for y := range a.Height {
		if !bytes.Equal(a.Pix[y*a.Stride:y*a.Stride+n], b.Pix[y*b.Stride:y*b.Stride+n]) {
			return false
		}
	}
	return true
}
