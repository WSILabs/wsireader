package resample

import (
	"fmt"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// BenchmarkKernels times every kernel through ImageInto per pixel format at
// a 2× downsample, a fractional downsample and a fractional upsample.
func BenchmarkKernels(b *testing.B) {
	kernels := []struct {
		name string
		k    Kernel
	}{{"Nearest", Nearest}, {"Bilinear", Bilinear}, {"Lanczos", Lanczos}, {"Box", Box}}
	sizes := []struct{ sw, sh, dw, dh int }{
		{512, 512, 256, 256},
		{512, 512, 341, 341},
		{256, 256, 384, 384},
	}
	for _, kn := range kernels {
		for _, f := range []decoder.PixelFormat{decoder.Gray8, decoder.RGB8, decoder.RGBA8, decoder.Gray16, decoder.RGB16} {
			for _, s := range sizes {
				name := fmt.Sprintf("%s/%v/%dto%d", kn.name, f, s.sw, s.dw)
				b.Run(name, func(b *testing.B) {
					src := randImage(s.sw, s.sh, f, 0, 7)
					dst := decoder.NewImageFormat(s.dw, s.dh, f)
					b.SetBytes(int64(len(src.Pix)))
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if err := ImageInto(src, dst, kn.k); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		}
	}
}
