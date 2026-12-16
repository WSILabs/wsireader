package wsireader_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestDecodedTileTiledNonSelfDescribing covers the allocating DecodedTile path
// on tiled levels whose codec carries no intrinsic dimensions: LZW and
// uncompressed. The ImageScope-exported SVS fixtures use LZW / RAW tile
// compression (vs SVS-standard JPEG/JP2K), which exposed a bug — the allocating
// DecodedTile errored ("Dst is required") because the decode dispatch didn't
// pass a tile-sized Dst, while RawTile / ReadRegion / DecodedTileInto worked.
func TestDecodedTileTiledNonSelfDescribing(t *testing.T) {
	for _, tc := range []struct {
		rel, comp string
	}{
		{"svs/590_crop_lzw_imagescope.tif", "lzw"},
		{"svs/590_crop_none_imagescope.tif", "uncompressed"},
	} {
		tc := tc
		t.Run(tc.comp, func(t *testing.T) {
			s, err := wsireader.OpenFile(crossFixture(t, tc.rel))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			l, err := s.Default().Level(0)
			if err != nil {
				t.Fatal(err)
			}
			// A mid-grid tile (the crop's corner tiles are blank background).
			tx, ty := l.Grid.W/2, l.Grid.H/2

			img, err := l.DecodedTile(tx, ty, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				t.Fatalf("DecodedTile(%d,%d) on %s tiled level: %v", tx, ty, tc.comp, err)
			}
			if img.Width != l.TileSize.W || img.Height != l.TileSize.H {
				t.Fatalf("decoded %dx%d, want tile %dx%d", img.Width, img.Height, l.TileSize.W, l.TileSize.H)
			}
			if img.Format != decoder.RGB8 {
				t.Fatalf("format %v, want RGB", img.Format)
			}
			mn, mx := byte(255), byte(0)
			for _, b := range img.Pix {
				if b < mn {
					mn = b
				}
				if b > mx {
					mx = b
				}
			}
			if mn == mx {
				t.Fatalf("decoded to a constant image (%d) — garbage?", mn)
			}
		})
	}
}

// TestDecodedTilePredictor: the ImageScope LZW export stores its levels with
// Predictor = 2 (horizontal differencing). The uncompressed export is the same
// crop from the same origin (80 rows shorter), so over their shared L0 area the
// decoded pixels must match exactly — through DecodedTile and through
// ReadRegion (the DecodedTileInto path). Before wsireader#50 the differenced
// bytes were returned as pixels.
func TestDecodedTilePredictor(t *testing.T) {
	level0 := func(rel string) *wsireader.Level {
		t.Helper()
		s, err := wsireader.OpenFile(crossFixture(t, rel))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		l, err := s.Default().Level(0)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	lzw, raw := level0("svs/590_crop_lzw_imagescope.tif"), level0("svs/590_crop_none_imagescope.tif")
	if lzw.Predictor != 2 || raw.Predictor > 1 {
		t.Fatalf("Predictor: lzw %d, none %d; want 2 and none", lzw.Predictor, raw.Predictor)
	}
	if lzw.Size.W != raw.Size.W || lzw.TileSize != raw.TileSize {
		t.Fatalf("geometry differs: lzw %v/%v, none %v/%v", lzw.Size, lzw.TileSize, raw.Size, raw.TileSize)
	}
	shared := wsireader.Size{W: raw.Size.W, H: min(lzw.Size.H, raw.Size.H)}

	// Every tile wholly inside the shared area.
	for ty := 0; (ty+1)*raw.TileSize.H <= shared.H; ty++ {
		for tx := 0; tx < raw.Grid.W; tx++ {
			a, err := lzw.DecodedTile(tx, ty)
			if err != nil {
				t.Fatal(err)
			}
			b, err := raw.DecodedTile(tx, ty)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(a.Pix, b.Pix) {
				t.Fatalf("tile (%d,%d): LZW+Predictor pixels != uncompressed pixels", tx, ty)
			}
		}
	}
	a, err := lzw.ReadRegion(wsireader.Region{Size: shared})
	if err != nil {
		t.Fatal(err)
	}
	b, err := raw.ReadRegion(wsireader.Region{Size: shared})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Pix, b.Pix) {
		t.Fatalf("ReadRegion %v: LZW+Predictor pixels != uncompressed pixels", shared)
	}
}

// widenRGBA returns an RGB8 image's pixels as RGBA8 with alpha 0xFF.
func widenRGBA(img *decoder.Image) []byte {
	out := make([]byte, 0, img.Width*img.Height*4)
	for y := 0; y < img.Height; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+img.Width*3]
		for x := 0; x < img.Width; x++ {
			out = append(out, row[3*x], row[3*x+1], row[3*x+2], 0xFF)
		}
	}
	return out
}

// TestRawCodecRGBA: RGBA8 reads of LZW and uncompressed levels used to
// fail with a destination-size error, because those codecs copy the stored
// RGB samples verbatim into a Dst allocated in the requested format. They
// now decode the stored layout and add alpha, matching the RGB8 read.
func TestRawCodecRGBA(t *testing.T) {
	for _, rel := range []string{"svs/590_crop_lzw_imagescope.tif", "svs/590_crop_none_imagescope.tif"} {
		t.Run(rel, func(t *testing.T) {
			s, err := wsireader.OpenFile(crossFixture(t, rel))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			l, err := s.Default().Level(0)
			if err != nil {
				t.Fatal(err)
			}
			tx, ty := l.Grid.W/2, l.Grid.H/2
			rgb, err := l.DecodedTile(tx, ty)
			if err != nil {
				t.Fatal(err)
			}
			rgba, err := l.DecodedTile(tx, ty, wsireader.WithFormat(decoder.RGBA8))
			if err != nil {
				t.Fatalf("DecodedTile RGBA8: %v", err)
			}
			if rgba.Format != decoder.RGBA8 || !bytes.Equal(rgba.Pix, widenRGBA(rgb)) {
				t.Errorf("DecodedTile RGBA8 != RGB8 read plus alpha")
			}
			dst := decoder.NewImageFormat(rgb.Width, rgb.Height, decoder.RGBA8)
			if err := l.DecodedTileInto(tx, ty, dst); err != nil {
				t.Fatalf("DecodedTileInto RGBA8 dst: %v", err)
			}
			if !bytes.Equal(dst.Pix, widenRGBA(rgb)) {
				t.Errorf("DecodedTileInto RGBA8 != RGB8 read plus alpha")
			}
			r := wsireader.Region{Origin: wsireader.Point{X: tx*l.TileSize.W - 37, Y: ty*l.TileSize.H - 21}, Size: wsireader.Size{W: 300, H: 200}}
			rrgb, err := l.ReadRegion(r)
			if err != nil {
				t.Fatal(err)
			}
			rrgba, err := l.ReadRegion(r, wsireader.WithFormat(decoder.RGBA8))
			if err != nil {
				t.Fatalf("ReadRegion RGBA8: %v", err)
			}
			if !bytes.Equal(rrgba.Pix, widenRGBA(rrgb)) {
				t.Errorf("ReadRegion RGBA8 != RGB8 read plus alpha")
			}
		})
	}
}

// TestDecodedTileIntoPaddedStride: DecodedTileInto into a destination whose
// rows are padded matches the allocating read row for row, padding
// untouched: a center tile, the last (edge) tile, and the center tile at
// WithScale(2). On LZW and uncompressed tiles it used to fail with
// ErrDestinationSize; on JPEG and JPEG 2000 it wrote packed rows over the
// padding, and so did the NDPI fast path's fallback (edge tiles, scaled
// reads).
func TestDecodedTileIntoPaddedStride(t *testing.T) {
	for _, rel := range []string{
		"svs/590_crop_lzw_imagescope.tif", "svs/590_crop_none_imagescope.tif",
		"svs/CMU-1-Small-Region.svs", "svs/590_crop_jp2k_imagescope.svs",
		"philips-tiff/Philips-4.tiff", "bif/Ventana-1.bif", "ndpi/CMU-1.ndpi",
	} {
		t.Run(rel, func(t *testing.T) {
			s, err := wsireader.OpenFile(crossFixture(t, rel))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			l, err := s.Default().Level(0)
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				name   string
				tx, ty int
				opts   []wsireader.DecodeOption
			}{
				{"center", l.Grid.W / 2, l.Grid.H / 2, nil},
				{"last", l.Grid.W - 1, l.Grid.H - 1, nil},
				{"center scale 2", l.Grid.W / 2, l.Grid.H / 2, []wsireader.DecodeOption{wsireader.WithScale(2)}},
			} {
				want, err := l.DecodedTile(tc.tx, tc.ty, tc.opts...)
				testutil.SkipIfNoDecode(t, err)
				if errors.Is(err, decoder.ErrUnsupportedScale) {
					continue
				}
				if err != nil {
					t.Fatalf("%s: %v", tc.name, err)
				}
				for _, f := range []decoder.PixelFormat{decoder.RGB8, decoder.RGBA8} {
					row := want.Width * f.BytesPerPixel()
					dst := &decoder.Image{Width: want.Width, Height: want.Height, Format: f, Stride: row + 13}
					dst.Pix = make([]byte, dst.Stride*dst.Height)
					for i := range dst.Pix {
						dst.Pix[i] = 0xAB
					}
					if err := l.DecodedTileInto(tc.tx, tc.ty, dst, tc.opts...); err != nil {
						t.Fatalf("%s %v padded dst: %v", tc.name, f, err)
					}
					ref := want.Pix
					if f == decoder.RGBA8 {
						ref = widenRGBA(want)
					}
					for y := 0; y < dst.Height; y++ {
						got := dst.Pix[y*dst.Stride : y*dst.Stride+row]
						if !bytes.Equal(got, ref[y*row:(y+1)*row]) {
							t.Fatalf("%s %v padded dst: row %d differs from DecodedTile", tc.name, f, y)
						}
						for _, b := range dst.Pix[y*dst.Stride+row : (y+1)*dst.Stride] {
							if b != 0xAB {
								t.Fatalf("%s %v padded dst: row %d padding overwritten", tc.name, f, y)
							}
						}
					}
				}
			}
		})
	}
}
