package wsireader_test

import (
	"github.com/wsilabs/wsireader/internal/testutil"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
)

func TestDecodedTileWithJPEGDecoder(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	slide, err := wsireader.OpenFile(filepath.Join(dir, "svs/CMU-1-Small-Region.svs"))
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer slide.Close()

	img, err := mustLevel(t, slide, 0).DecodedTile(0, 0)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatalf("DecodedTile: %v", err)
	}
	if img.Width == 0 || img.Height == 0 {
		t.Errorf("decoded image has zero dimensions: %+v", img)
	}
	if img.Format != decoder.PixelFormatRGB {
		t.Errorf("default format: got %v, want PixelFormatRGB", img.Format)
	}
}

func TestImageDecodedTileWithJPEGDecoder(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	slide, err := wsireader.OpenFile(filepath.Join(dir, "svs/CMU-1-Small-Region.svs"))
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer slide.Close()

	img, err := mustImageLevel(t, slide, 0, 0).DecodedTile(0, 0)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatalf("ImageDecodedTile: %v", err)
	}
	if img.Width == 0 || img.Height == 0 {
		t.Errorf("decoded image has zero dimensions: %+v", img)
	}
}

func TestDecodedTileWithRGBAFormat(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	slide, err := wsireader.OpenFile(filepath.Join(dir, "svs/CMU-1-Small-Region.svs"))
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer slide.Close()

	img, err := mustLevel(t, slide, 0).DecodedTile(0, 0, wsireader.WithFormat(decoder.PixelFormatRGBA))
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatalf("DecodedTile(RGBA): %v", err)
	}
	if img.Format != decoder.PixelFormatRGBA {
		t.Errorf("WithFormat(RGBA): got %v, want PixelFormatRGBA", img.Format)
	}
}
