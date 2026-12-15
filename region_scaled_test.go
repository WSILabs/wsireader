package wsireader_test

import (
	"bytes"
	"github.com/wsilabs/wsireader/internal/testutil"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/resample"
)

func openScaledSample(t *testing.T) *wsireader.Slide {
	t.Helper()
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	path := filepath.Join(dir, "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("sample missing: %v", err)
	}
	slide, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	t.Cleanup(func() { slide.Close() })
	return slide
}

func TestReadRegionScaledOutDims(t *testing.T) {
	slide := openScaledSample(t)
	lvl := &slide.Default().Levels[0]
	img, err := slide.Default().ReadRegionScaled(wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: lvl.Size}, wsireader.Size{W: 256, H: 256})
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatalf("ReadRegionScaled: %v", err)
	}
	if img.Width != 256 || img.Height != 256 {
		t.Errorf("dims: got %dx%d, want 256x256", img.Width, img.Height)
	}
}

func TestReadRegionScaledKernelChoice(t *testing.T) {
	slide := openScaledSample(t)
	lvl := &slide.Default().Levels[0]
	lanczos, err := slide.Default().ReadRegionScaled(wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: lvl.Size}, wsireader.Size{W: 128, H: 128},
		wsireader.WithResampleKernel(resample.Lanczos))
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatalf("Lanczos: %v", err)
	}
	box, err := slide.Default().ReadRegionScaled(wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: lvl.Size}, wsireader.Size{W: 128, H: 128},
		wsireader.WithResampleKernel(resample.Box))
	if err != nil {
		t.Fatalf("Box: %v", err)
	}
	if bytes.Equal(lanczos.Pix, box.Pix) {
		t.Error("Lanczos and Box produced identical output (kernel option may not be wired)")
	}
}

func TestReadRegionScaledTinyOutput(t *testing.T) {
	slide := openScaledSample(t)
	lvl := &slide.Default().Levels[0]
	img, err := slide.Default().ReadRegionScaled(wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: lvl.Size}, wsireader.Size{W: 10, H: 10})
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatalf("ReadRegionScaled tiny: %v", err)
	}
	if img.Width != 10 || img.Height != 10 {
		t.Errorf("dims: got %dx%d, want 10x10", img.Width, img.Height)
	}
}
