package szi

import (
	"archive/zip"
	"bytes"
	"fmt"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestFuzzSeeds writes a seed for tests/fuzz (see testutil.FuzzSeedEnv): a
// 40×30 SZI in 16-pixel tiles with a one-pixel overlap, every Deep Zoom
// level stored (JPEG, uncompressed in the ZIP), scan properties, and a
// macro, label and thumbnail.
func TestFuzzSeeds(t *testing.T) {
	const w, h, tile, overlap = 40, 30, 16, 1
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, method uint16, body []byte) {
		f, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	add("root/root.dzi", zip.Deflate, []byte(fmt.Sprintf(`<?xml version="1.0"?>
<Image xmlns="http://schemas.microsoft.com/deepzoom/2008" Format="jpeg" Overlap="%d" TileSize="%d">
  <Size Height="%d" Width="%d"/>
</Image>`, overlap, tile, h, w)))
	add("root/scan-properties.xml", zip.Deflate, []byte(boundProperties))
	// Deep Zoom level n is the image halved (rounding up) until level 0 is
	// 1×1; the top level is the full image.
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
				add(fmt.Sprintf("root/root_files/%d/%d_%d.jpeg", lv, col, row), zip.Store,
					testutil.JPEG(t, x1-x0, y1-y0, lv*7+col+row))
			}
		}
	}
	add("root/associated_images/macro.jpg", zip.Store, testutil.JPEG(t, 24, 8, 1))
	add("root/associated_images/label.jpg", zip.Store, testutil.JPEG(t, 8, 6, 2))
	add("root/associated_images/thumbnail.jpg", zip.Store, testutil.JPEG(t, 16, 12, 3))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFuzzSeed(t, "szi-overlap.szi", buf.Bytes())
}
