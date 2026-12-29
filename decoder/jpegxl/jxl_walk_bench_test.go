//go:build cgo && !nocgo && !nojxl

package jpegxl_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/decoder/jpegxl"
)

// BenchmarkCheckHeaders: the header walk Decode runs before libjxl (#161),
// and Decode itself, on testdata/sample_tile.jxl and the first JPEG XL
// tile of each DICOM sample in formats/dicom/testdata/jxl.
func BenchmarkCheckHeaders(b *testing.B) {
	type tile struct {
		name string
		data []byte
	}
	sample, err := os.ReadFile(filepath.Join("testdata", "sample_tile.jxl"))
	if err != nil {
		b.Fatal(err)
	}
	tiles := []tile{{"sample_tile", sample}}
	dirs, err := filepath.Glob(filepath.Join("..", "..", "formats", "dicom", "testdata", "jxl", "jxl-*"))
	if err != nil || len(dirs) == 0 {
		b.Fatalf("no DICOM samples: %v", err)
	}
	for _, d := range dirs {
		var first []byte
		if _, err := slideJXL(d, 1, func(_ string, data []byte) {
			if first == nil {
				first = data
			}
		}); err != nil || first == nil {
			b.Fatalf("%s: %v", d, err)
		}
		tiles = append(tiles, tile{"dicom-" + filepath.Base(d)[len("jxl-"):], first})
	}
	fac, ok := decoder.Get("jpegxl")
	if !ok {
		b.Fatal("no jpegxl decoder")
	}
	for _, tc := range tiles {
		b.Run(tc.name+"/walk", func(b *testing.B) {
			b.SetBytes(int64(len(tc.data)))
			for range b.N {
				if err := jpegxl.CheckHeaders(tc.data); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(tc.name+"/decode", func(b *testing.B) {
			d := fac.New()
			defer d.Close()
			b.SetBytes(int64(len(tc.data)))
			for range b.N {
				if _, err := d.Decode(tc.data, decoder.DecodeOptions{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
