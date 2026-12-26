package wsireader_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/resample"
)

// At scale 1 a strip is a copy of the source: every kernel returns exactly
// the pixels ReadRegion returns, for every strip, including a region that
// doesn't start at the origin. Before #14 the strip was resampled from one
// extra source row, so Lanczos changed most rows (and was slow).
func TestScaledStripsIdentityIsExact(t *testing.T) {
	s := openFixture(t, "svs", "CMU-1-Small-Region.svs")
	defer s.Close()
	l0 := &s.Default().Levels[0]
	region := wsireader.Region{Origin: wsireader.Point{X: 37, Y: 101}, Size: wsireader.Size{W: l0.Size.W - 100, H: l0.Size.H - 200}}
	for _, k := range []resample.Kernel{resample.Nearest, resample.Bilinear, resample.Lanczos, resample.Box} {
		it := s.Default().ScaledStrips(region, region.Size, 200, wsireader.WithStripKernel(k))
		defer it.Close() // a skip or failure below mustn't leave the workers running (#157)
		y := 0
		for {
			img, err := it.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				testutil.SkipIfNoDecode(t, err)
				t.Fatalf("kernel %d strip at %d: %v", k, y, err)
			}
			ref, err := l0.ReadRegion(wsireader.Region{
				Origin: wsireader.Point{X: region.Origin.X, Y: region.Origin.Y + y},
				Size:   wsireader.Size{W: img.Width, H: img.Height},
			}, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				t.Fatal(err)
			}
			for row := 0; row < img.Height; row++ {
				a := img.Pix[row*img.Stride : row*img.Stride+img.Width*3]
				b := ref.Pix[row*ref.Stride : row*ref.Stride+ref.Width*3]
				if string(a) != string(b) {
					t.Fatalf("kernel %d: output row %d differs from ReadRegion", k, y+row)
				}
			}
			y += img.Height
		}
		it.Close()
		if y != region.Size.H {
			t.Errorf("kernel %d: strips cover %d rows, want %d", k, y, region.Size.H)
		}
	}
}

// Next honors a cancelled context even when every tile of the next strip is
// already decoded, so nothing in Next waits on it (#14).
func TestScaledStripsNextAfterCancel(t *testing.T) {
	s := openFixture(t, "svs", "CMU-1-Small-Region.svs")
	defer s.Close()
	l0 := &s.Default().Levels[0]
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	it := s.Default().ScaledStrips(wsireader.Region{Size: l0.Size}, l0.Size, 64, wsireader.WithStripContext(ctx))
	defer it.Close()
	if _, err := it.Next(); err != nil {
		testutil.SkipIfNoDecode(t, err)
		t.Fatal(err)
	}
	cancel()
	for i := 0; i < 3; i++ {
		if _, err := it.Next(); !errors.Is(err, context.Canceled) {
			t.Fatalf("Next after cancel #%d: err = %v, want context.Canceled", i+1, err)
		}
	}
}
