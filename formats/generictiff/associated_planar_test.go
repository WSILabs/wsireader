package generictiff

import (
	"bytes"
	"fmt"
	"io"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/tifflzw"
)

// planarSource lays out a w×h RGB image stored PlanarConfiguration 2 with rps
// rows per strip (0: tag absent, one strip per plane): every strip of plane 0,
// then plane 1, then plane 2. It returns the page info, the file bytes, the
// planes back to back, and the interleaved RGB pixels.
func planarSource(t *testing.T, w, h, rps int, comp uint32) (associatedSourceInfo, []byte, []byte, []byte) {
	t.Helper()
	rgb := make([]byte, w*h*3)
	planes := make([]byte, w*h*3)
	for i := 0; i < w*h; i++ {
		for c := 0; c < 3; c++ {
			v := byte(i*17 + c*80 + i*i%7)
			rgb[i*3+c] = v
			planes[c*w*h+i] = v
		}
	}
	r := rps
	if r == 0 {
		r = h
	}
	var file []byte
	info := associatedSourceInfo{
		width: uint32(w), height: uint32(h), rowsPerStrip: uint32(rps),
		samples: 3, compression: comp, photometric: 2, planar: 2,
	}
	for c := 0; c < 3; c++ {
		plane := planes[c*w*h : (c+1)*w*h]
		for y := 0; y < h; y += r {
			end := min(y+r, h)
			strip := plane[y*w : end*w]
			if comp == 5 {
				var buf bytes.Buffer
				lw := tifflzw.NewWriter(&buf, tifflzw.MSB, 8)
				if _, err := lw.Write(strip); err != nil {
					t.Fatal(err)
				}
				if err := lw.Close(); err != nil {
					t.Fatal(err)
				}
				strip = buf.Bytes()
			}
			info.stripOffsets = append(info.stripOffsets, uint64(len(file)))
			info.stripCounts = append(info.stripCounts, uint64(len(strip)))
			file = append(file, strip...)
		}
	}
	return info, file, planes, rgb
}

// TestAssociated_Planar: a PlanarConfiguration 2 strip image opens (multi-strip
// LZW used to fail the open: its strips hold one sample), decodes to the right
// RGB, Bytes() is the planes back to back, and Encoding refuses it
// (AssociatedEncoding can't say "planar").
func TestAssociated_Planar(t *testing.T) {
	const w, h = 7, 5
	for _, tc := range []struct {
		comp uint32
		rps  int
	}{
		{5, 2}, // 3 strips per plane, the last one row
		{5, 1},
		{5, 0}, // no RowsPerStrip: one strip per plane
		{1, 2},
	} {
		t.Run(fmt.Sprintf("comp%d/rps%d", tc.comp, tc.rps), func(t *testing.T) {
			info, file, planes, rgb := planarSource(t, w, h, tc.rps, tc.comp)
			a, err := newAssociatedImage(TypeLabel, info, bytes.NewReader(file), int64(len(file)), nil)
			if err != nil {
				t.Fatalf("newAssociatedImage: %v", err)
			}
			for _, format := range []decoder.PixelFormat{decoder.RGB8, decoder.RGBA8} {
				img, err := a.Decode(decoder.DecodeOptions{Format: format})
				if err != nil {
					t.Fatalf("Decode %v: %v", format, err)
				}
				bpp := format.BytesPerPixel()
				for i := 0; i < w*h; i++ {
					o := (i/w)*img.Stride + (i%w)*bpp
					if !bytes.Equal(img.Pix[o:o+3], rgb[i*3:i*3+3]) {
						t.Fatalf("%v pixel %d = %v, want %v", format, i, img.Pix[o:o+3], rgb[i*3:i*3+3])
					}
				}
			}
			got, err := a.Bytes()
			if err != nil {
				t.Fatal(err)
			}
			if tc.comp == 5 {
				lr := tifflzw.NewReader(bytes.NewReader(got), tifflzw.MSB, 8)
				got, err = io.ReadAll(lr)
				lr.Close()
				if err != nil {
					t.Fatalf("Bytes() LZW: %v", err)
				}
			}
			if !bytes.Equal(got, planes) {
				t.Errorf("Bytes() is not the planes back to back")
			}
			if _, ok := a.Encoding(); ok {
				t.Error("Encoding ok for a planar image")
			}
		})
	}
}
