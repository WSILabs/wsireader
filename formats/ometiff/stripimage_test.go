package ometiff

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/jpeg"
	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// rowValue is the flat value of row y in plane p of the synthetic level.
// Flat rows survive JPEG exactly (DC only), so assembly can be checked
// byte for byte.
func rowValue(y, p int) byte { return byte(y*37 + p*80 + 11) }

// planarStripTIFF builds a classic TIFF with one w×h page stored as Leica's
// small OME levels are: PlanarConfiguration 2, RowsPerStrip 1, compression
// 7, one 1-component JPEG per row per plane (3h strips).
func planarStripTIFF(t *testing.T, w, h int) []byte {
	t.Helper()
	var strips [][]byte
	for p := 0; p < 3; p++ {
		for y := 0; y < h; y++ {
			g := image.NewGray(image.Rect(0, 0, w, 1))
			for x := range g.Pix {
				g.Pix[x] = rowValue(y, p)
			}
			var b bytes.Buffer
			if err := jpeg.Encode(&b, g, &jpeg.Options{Quality: 100}); err != nil {
				t.Fatal(err)
			}
			strips = append(strips, b.Bytes())
		}
	}
	le := binary.LittleEndian
	type entry struct {
		tag, typ uint16
		vals     []uint32
	}
	n := len(strips)
	offsArr, countsArr := make([]uint32, n), make([]uint32, n)
	entries := []entry{
		{256, 4, []uint32{uint32(w)}}, {257, 4, []uint32{uint32(h)}},
		{258, 3, []uint32{8, 8, 8}}, {259, 3, []uint32{7}}, {262, 3, []uint32{2}},
		{273, 4, offsArr}, {277, 3, []uint32{3}}, {278, 4, []uint32{1}},
		{279, 4, countsArr}, {284, 3, []uint32{2}},
	}
	// Layout: header, IFD, out-of-line arrays, strip data.
	ifdOff := 8
	ifdLen := 2 + 12*len(entries) + 4
	extra := ifdOff + ifdLen
	extraOff := map[int]int{}
	for i, e := range entries {
		size := len(e.vals) * map[uint16]int{3: 2, 4: 4}[e.typ]
		if size > 4 {
			extraOff[i] = extra
			extra += size
		}
	}
	data := extra
	for i, s := range strips {
		offsArr[i], countsArr[i] = uint32(data), uint32(len(s))
		data += len(s)
	}
	out := make([]byte, data)
	copy(out, "II")
	le.PutUint16(out[2:], 42)
	le.PutUint32(out[4:], uint32(ifdOff))
	le.PutUint16(out[ifdOff:], uint16(len(entries)))
	put := func(dst []byte, typ uint16, vals []uint32) {
		for i, v := range vals {
			if typ == 3 {
				le.PutUint16(dst[2*i:], uint16(v))
			} else {
				le.PutUint32(dst[4*i:], v)
			}
		}
	}
	for i, e := range entries {
		at := ifdOff + 2 + 12*i
		le.PutUint16(out[at:], e.tag)
		le.PutUint16(out[at+2:], e.typ)
		le.PutUint32(out[at+4:], uint32(len(e.vals)))
		if off, ok := extraOff[i]; ok {
			le.PutUint32(out[at+8:], uint32(off))
			put(out[off:], e.typ, e.vals)
		} else {
			put(out[at+8:], e.typ, e.vals)
		}
	}
	for i, s := range strips {
		copy(out[offsArr[i]:], s)
	}
	return out
}

// A planar, one-row-per-strip JPEG level assembles every row of every plane
// (#60: only strip 0 used to be read); decoded tiles are exact, edge tiles
// white past the level, and Tile re-encodes a JPEG of the tile's size.
func TestStripImagePlanar(t *testing.T) {
	const w, h = 40, 30
	file := planarStripTIFF(t, w, h)
	tf, err := tiff.Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	p := tf.Pages()[0]
	if !isMultiStripJPEG(p) {
		t.Fatal("isMultiStripJPEG = false")
	}
	tile := wsireader.Size{W: 32, H: 32}
	si, err := newStripImage(2, p, tile, wsireader.Size{W: 4 * w, H: 4 * h}, wsireader.MPP{X: 0.5, Y: 0.5}, bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	if si.grid != (wsireader.Size{W: 2, H: 1}) || si.pyrIndex != 2 {
		t.Fatalf("grid %v pyramid index %d, want 2x1 and 2", si.grid, si.pyrIndex)
	}
	for tx := 0; tx < 2; tx++ {
		img, err := si.decodedTile(tx, 0, decoder.DecodeOptions{Format: decoder.PixelFormatRGB})
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatal(err)
		}
		for y := 0; y < tile.H; y++ {
			for x := 0; x < tile.W; x++ {
				px := img.Pix[y*img.Stride+3*x:][:3]
				gx := tx*tile.W + x
				for c := 0; c < 3; c++ {
					want := byte(0xFF)
					if gx < w && y < h {
						want = rowValue(y, c)
					}
					if px[c] != want {
						t.Fatalf("tile %d pixel (%d,%d) channel %d = %d, want %d", tx, x, y, c, px[c], want)
					}
				}
			}
		}
	}
	b, err := si.Tile(1, 0)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width != tile.W || cfg.Height != tile.H {
		t.Errorf("Tile: %v, %dx%d; want a %dx%d JPEG", err, cfg.Width, cfg.Height, tile.W, tile.H)
	}
	var te *wsireader.TileError
	if _, err := si.Tile(2, 0); !errors.As(err, &te) || !errors.Is(err, wsireader.ErrTileOutOfBounds) {
		t.Errorf("Tile(2,0) = %v, want ErrTileOutOfBounds", err)
	}
}
