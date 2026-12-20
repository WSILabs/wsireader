package bif

import (
	"bytes"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

func TestBlankTileBasic(t *testing.T) {
	bt := &blankTiles{}
	b, err := bt.get(1024, 1024, 235)
	if err != nil {
		t.Fatalf("get(1024, 1024, 235) failed: %v", err)
	}
	if len(b) == 0 {
		t.Fatal("get returned empty bytes")
	}
	// Check JPEG SOI and EOI markers
	if b[0] != 0xFF || b[1] != 0xD8 {
		t.Errorf("expected SOI marker (FF D8), got %02X %02X", b[0], b[1])
	}
	if b[len(b)-2] != 0xFF || b[len(b)-1] != 0xD9 {
		t.Errorf("expected EOI marker (FF D9), got %02X %02X", b[len(b)-2], b[len(b)-1])
	}
}

func TestBlankTileCacheSameKey(t *testing.T) {
	bt := &blankTiles{}
	b1, err := bt.get(1024, 1024, 235)
	if err != nil {
		t.Fatalf("first call failed: %v", err)
	}
	b2, err := bt.get(1024, 1024, 235)
	if err != nil {
		t.Fatalf("second call failed: %v", err)
	}
	// Must be the exact same slice (pointer-identical)
	if &b1[0] != &b2[0] {
		t.Error("expected cache hit: returned slices have different backing arrays")
	}
}

func TestBlankTileDifferentWhite(t *testing.T) {
	bt := &blankTiles{}
	b235, err := bt.get(1024, 1024, 235)
	if err != nil {
		t.Fatalf("get(..., 235) failed: %v", err)
	}
	b255, err := bt.get(1024, 1024, 255)
	if err != nil {
		t.Fatalf("get(..., 255) failed: %v", err)
	}
	if bytes.Equal(b235, b255) {
		t.Error("expected different tiles for different white values")
	}
}

func TestBlankTileDifferentDimensions(t *testing.T) {
	bt := &blankTiles{}
	b1024x1024, err := bt.get(1024, 1024, 235)
	if err != nil {
		t.Fatalf("get(1024, 1024, ...) failed: %v", err)
	}
	b1024x1360, err := bt.get(1024, 1360, 235)
	if err != nil {
		t.Fatalf("get(1024, 1360, ...) failed: %v", err)
	}
	if bytes.Equal(b1024x1024, b1024x1360) {
		t.Error("expected different tiles for different dimensions")
	}
}

func TestBlankTileDecoded(t *testing.T) {
	bt := &blankTiles{}
	b, err := bt.get(1024, 1024, 235)
	if err != nil {
		t.Fatalf("get failed: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("jpeg.Decode failed: %v", err)
	}
	bounds := img.Bounds()
	if bounds.Dx() != 1024 || bounds.Dy() != 1024 {
		t.Errorf("expected 1024x1024, got %dx%d", bounds.Dx(), bounds.Dy())
	}

	// Sample 4 corners + 1 center pixel; allow ±2 tolerance for JPEG round-trip
	samples := []struct {
		x, y int
		name string
	}{
		{0, 0, "top-left"},
		{1023, 0, "top-right"},
		{0, 1023, "bottom-left"},
		{1023, 1023, "bottom-right"},
		{512, 512, "center"},
	}

	for _, s := range samples {
		r, g, b, a := img.At(s.x, s.y).RGBA()
		// RGBA returns 16-bit values; scale to 8-bit
		r8 := uint8(r >> 8)
		g8 := uint8(g >> 8)
		b8 := uint8(b >> 8)
		a8 := uint8(a >> 8)

		// All channels should be close to 235 (within ±2 tolerance)
		const tolerance = 2
		if !(r8 >= 233 && r8 <= 237) || !(g8 >= 233 && g8 <= 237) || !(b8 >= 233 && b8 <= 237) {
			t.Errorf("%s: expected ≈235, got R=%d G=%d B=%d", s.name, r8, g8, b8)
		}
		if a8 != 255 {
			t.Errorf("%s: expected A=255, got A=%d", s.name, a8)
		}
	}
}

func TestBlankTileInvalidDimensions(t *testing.T) {
	tests := []struct {
		w, h int
		name string
	}{
		{0, 1024, "zero width"},
		{-1, 1024, "negative width"},
		{1024, 0, "zero height"},
		{1024, -1, "negative height"},
	}

	bt := &blankTiles{}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := bt.get(tc.w, tc.h, 235)
			if err == nil {
				t.Errorf("expected error for %s", tc.name)
			}
		})
	}
}

// The uniform image encodes to the same bytes as the filled raster it
// replaced (#118), including sizes that end in a partial MCU.
func TestBlankTileMatchesRaster(t *testing.T) {
	bt := &blankTiles{}
	for _, c := range []struct {
		w, h  int
		white uint8
	}{{1024, 1360, 255}, {1024, 1024, 235}, {17, 9, 200}, {1, 1, 0}} {
		got, err := bt.get(c.w, c.h, c.white)
		if err != nil {
			t.Fatalf("get(%d, %d, %d): %v", c.w, c.h, c.white, err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, c.w, c.h))
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.white, c.white, c.white, 255
		}
		var want bytes.Buffer
		if err := jpeg.Encode(&want, img, &jpeg.Options{Quality: blankTileQuality}); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want.Bytes()) {
			t.Errorf("%dx%d white %d: %d bytes, the raster encodes to %d", c.w, c.h, c.white, len(got), want.Len())
		}
	}
}

// Encoding a blank tile allocates nothing per pixel: a 1024 × 1360 raster
// was 5.6 MB.
func TestBlankTileAllocation(t *testing.T) {
	bt := &blankTiles{}
	n := testutil.AllocatedBytes(func() {
		if _, err := bt.get(1024, 1360, 255); err != nil {
			t.Fatal(err)
		}
	})
	if n > 1<<20 {
		t.Errorf("a 1024x1360 blank tile allocated %d bytes, want at most 1 MiB", n)
	}
}

// Blank tiles have at most maxBlankTilePixels pixels; the check comes
// before any encoding.
func TestBlankTileLimit(t *testing.T) {
	bt := &blankTiles{}
	for _, c := range []struct{ w, h int }{{4096, 4097}, {8192, 8192}, {65535, 65535}, {1 << 40, 1 << 40}} {
		if _, err := bt.get(c.w, c.h, 255); err == nil || !strings.Contains(err.Error(), "pixels a blank tile may have") {
			t.Errorf("get(%d, %d): err = %v, want the size limit", c.w, c.h, err)
		}
	}
	if len(bt.tiles) != 0 {
		t.Errorf("%d tiles cached after refusals", len(bt.tiles))
	}
}
