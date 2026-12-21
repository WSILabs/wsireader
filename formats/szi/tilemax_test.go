package szi_test

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/wsilabs/wsireader"
)

// noisyPNG is a w×h RGBA PNG of pseudo-random pixels: it barely
// compresses, so it is larger than w×h×4 bytes.
func noisyPNG(t *testing.T, w, h, seed int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	v := uint32(seed*2654435761 + 1)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v = v*1664525 + 1013904223
			img.Set(x, y, color.NRGBA{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestTileMaxSizeCoversEveryTile: TileMaxSize is the largest tile entry
// in the level, so every stored tile fits it. It was tileSize² × 4 (an
// uncompressed RGBA tile), which a tile with overlap holding noisy RGBA
// PNG exceeds: an 18×18 tile of a 16-pixel grid is 1,296 pixels before
// PNG's own overhead.
func TestTileMaxSizeCoversEveryTile(t *testing.T) {
	const w, h, tile, overlap = 40, 30, 16, 1
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, body []byte) {
		f, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	add("s/s.dzi", []byte(fmt.Sprintf(`<?xml version="1.0"?>
<Image xmlns="http://schemas.microsoft.com/deepzoom/2008" Format="png" Overlap="%d" TileSize="%d">
  <Size Height="%d" Width="%d"/>
</Image>`, overlap, tile, h, w)))
	add("s/scan-properties.xml", []byte(`<?xml version="1.0"?>
<image xmlns="http://www.pathozoom.com/SZI" date="2024-01-01" version="1.0"><properties/></image>`))
	top := 0
	for (1 << top) < max(w, h) {
		top++
	}
	for lv := 0; lv <= top; lv++ {
		div := 1 << (top - lv)
		lw, lh := (w+div-1)/div, (h+div-1)/div
		for row := 0; row*tile < lh; row++ {
			for col := 0; col*tile < lw; col++ {
				x0, y0 := max(col*tile-overlap, 0), max(row*tile-overlap, 0)
				x1, y1 := min((col+1)*tile+overlap, lw), min((row+1)*tile+overlap, lh)
				add(fmt.Sprintf("s/s_files/%d/%d_%d.png", lv, col, row), noisyPNG(t, x1-x0, y1-y0, lv*7+col+row))
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	s, err := wsireader.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	over := 0
	for li := range s.Default().Levels {
		l := &s.Default().Levels[li]
		n := l.TileMaxSize()
		largest := 0
		for y := 0; y < l.Grid.H; y++ {
			for x := 0; x < l.Grid.W; x++ {
				b, err := l.Tile(x, y)
				if err != nil {
					t.Fatal(err)
				}
				largest = max(largest, len(b))
				if len(b) > n {
					over++
					t.Errorf("level %d tile (%d, %d): %d bytes, over TileMaxSize %d", li, x, y, len(b), n)
					continue
				}
				into := make([]byte, n)
				k, err := l.TileInto(x, y, into)
				if err != nil || !bytes.Equal(into[:k], b) {
					t.Errorf("level %d tile (%d, %d): TileInto into TileMaxSize: %d bytes, %v", li, x, y, k, err)
				}
			}
		}
		if n != largest {
			t.Errorf("level %d: TileMaxSize %d, largest tile %d", li, n, largest)
		}
		if l.TileBodyMaxSize() != n {
			t.Errorf("level %d: TileBodyMaxSize %d, want TileMaxSize %d", li, l.TileBodyMaxSize(), n)
		}
	}
	t.Logf("%d tiles over TileMaxSize", over)
}
