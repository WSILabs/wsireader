package boxhalve

import (
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

func benchHalve(b *testing.B, f decoder.PixelFormat) {
	src := randImage(1024, 1024, f, 0, 7)
	b.SetBytes(int64(len(src.Pix)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Halve(src, 1)
	}
}

func BenchmarkHalveRGB8(b *testing.B)   { benchHalve(b, decoder.RGB8) }
func BenchmarkHalveRGBA8(b *testing.B)  { benchHalve(b, decoder.RGBA8) }
func BenchmarkHalveGray8(b *testing.B)  { benchHalve(b, decoder.Gray8) }
func BenchmarkHalveGray16(b *testing.B) { benchHalve(b, decoder.Gray16) }
func BenchmarkHalveRGB16(b *testing.B)  { benchHalve(b, decoder.RGB16) }
