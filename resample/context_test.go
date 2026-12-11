package resample

import (
	"context"
	"errors"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// ImageIntoContext stops on a done context, for every kernel, and matches
// ImageInto when the context stays live.
func TestImageIntoContext(t *testing.T) {
	src := decoder.NewImageFormat(300, 200, decoder.PixelFormatRGB)
	for i := range src.Pix {
		src.Pix[i] = byte(i * 7)
	}
	for _, k := range []Kernel{Nearest, Bilinear, Lanczos, Box} {
		want := decoder.NewImageFormat(150, 100, decoder.PixelFormatRGB)
		if err := ImageInto(src, want, k); err != nil {
			t.Fatal(err)
		}
		got := decoder.NewImageFormat(150, 100, decoder.PixelFormatRGB)
		if err := ImageIntoContext(context.Background(), src, got, k); err != nil {
			t.Fatal(err)
		}
		if string(got.Pix) != string(want.Pix) {
			t.Errorf("kernel %d: ImageIntoContext differs from ImageInto", k)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := ImageIntoContext(ctx, src, decoder.NewImageFormat(150, 100, decoder.PixelFormatRGB), k); !errors.Is(err, context.Canceled) {
			t.Errorf("kernel %d: cancelled context: err = %v, want context.Canceled", k, err)
		}
	}
}
