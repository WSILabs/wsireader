package striplevel

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"sort"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/jpeg"
	_ "github.com/wsilabs/wsireader/decoder/lzw"
	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/internal/tiff"
	"github.com/wsilabs/wsireader/internal/tifflzw"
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
	return stripTIFF([]tiffEntry{
		{256, 4, []uint32{uint32(w)}}, {257, 4, []uint32{uint32(h)}},
		{258, 3, []uint32{8, 8, 8}}, {259, 3, []uint32{7}}, {262, 3, []uint32{2}},
		{277, 3, []uint32{3}}, {278, 4, []uint32{1}}, {284, 3, []uint32{2}},
	}, strips)
}

// tiffEntry is one IFD entry: tag, TIFF type (3 SHORT, 4 LONG), values.
type tiffEntry struct {
	tag, typ uint16
	vals     []uint32
}

// stripTIFF builds a classic little-endian TIFF with one page of the given
// entries (in tag order, without 273/279) whose strips are strips; it adds
// StripOffsets and StripByteCounts.
func stripTIFF(entries []tiffEntry, strips [][]byte) []byte {
	le := binary.LittleEndian
	n := len(strips)
	offsArr, countsArr := make([]uint32, n), make([]uint32, n)
	entries = append(entries, tiffEntry{273, 4, offsArr}, tiffEntry{279, 4, countsArr})
	sort.Slice(entries, func(i, j int) bool { return entries[i].tag < entries[j].tag })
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
	if !IsMultiStripJPEG(p) {
		t.Fatal("IsMultiStripJPEG = false")
	}
	tile := wsireader.Size{W: 32, H: 32}
	si, err := New(2, p, tile, wsireader.Size{W: 4 * w, H: 4 * h}, wsireader.MPP{X: 0.5, Y: 0.5}, bytes.NewReader(file), int64(len(file)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if si.grid != (wsireader.Size{W: 2, H: 1}) || si.pyrIndex != 2 {
		t.Fatalf("grid %v pyramid index %d, want 2x1 and 2", si.grid, si.pyrIndex)
	}
	for tx := 0; tx < 2; tx++ {
		img, err := si.DecodedTile(tx, 0, decoder.DecodeOptions{Format: decoder.RGB8})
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

// rawStripTIFF builds a w×h page of spp chunky 8-bit samples (1 gray, 3
// RGB) stored in strips of rps rows with a raw codec (1 none, 5 LZW, 8
// Deflate) and Predictor pred, from pixels (row-major, interleaved).
func rawStripTIFF(t *testing.T, w, h, spp, comp, pred, rps int, pixels []byte) []byte {
	t.Helper()
	rowBytes := w * spp
	var strips [][]byte
	for y0 := 0; y0 < h; y0 += rps {
		rows := append([]byte(nil), pixels[y0*rowBytes:min(y0+rps, h)*rowBytes]...)
		if pred == 2 { // difference each row right to left
			for r := 0; r < len(rows)/rowBytes; r++ {
				row := rows[r*rowBytes : (r+1)*rowBytes]
				for i := len(row) - 1; i >= spp; i-- {
					row[i] -= row[i-spp]
				}
			}
		}
		var b bytes.Buffer
		switch comp {
		case 1:
			b.Write(rows)
		case 5:
			lw := tifflzw.NewWriter(&b, tifflzw.MSB, 8)
			lw.Write(rows)
			lw.Close()
		case 8:
			zw := zlib.NewWriter(&b)
			zw.Write(rows)
			zw.Close()
		}
		strips = append(strips, b.Bytes())
	}
	bits := []uint32{8}
	photometric := uint32(1)
	if spp == 3 {
		bits, photometric = []uint32{8, 8, 8}, 2
	}
	return stripTIFF([]tiffEntry{
		{256, 4, []uint32{uint32(w)}}, {257, 4, []uint32{uint32(h)}},
		{258, 3, bits}, {259, 3, []uint32{uint32(comp)}}, {262, 3, []uint32{photometric}},
		{277, 3, []uint32{uint32(spp)}}, {278, 4, []uint32{uint32(rps)}}, {317, 3, []uint32{uint32(pred)}},
	}, strips)
}

// Raw-codec strip levels (#42: LuCa-7color's levels 3-5) assemble every
// strip in the stored samples, any rows per strip (a short last strip
// included) and predictor; decoded tiles crop them exactly, filled past the
// level with 0 (gray) or white (RGB), and Tile is the padded crop in TIFF
// LZW, which decoder/lzw decodes back to the same pixels.
func TestStripImageRaw(t *testing.T) {
	const w, h = 45, 37
	tile := wsireader.Size{W: 32, H: 32}
	for _, spp := range []int{1, 3} {
		pixels := make([]byte, w*h*spp)
		for i := range pixels {
			pixels[i] = byte(i*7 + i/91)
		}
		for _, comp := range []int{1, 5, 8} {
			for _, pred := range []int{1, 2} {
				for _, rps := range []int{1, 5, h} {
					name := fmt.Sprintf("spp%d/comp%d/pred%d/rps%d", spp, comp, pred, rps)
					file := rawStripTIFF(t, w, h, spp, comp, pred, rps, pixels)
					tf, err := tiff.Open(bytes.NewReader(file), int64(len(file)))
					if err != nil {
						t.Fatal(err)
					}
					p := tf.Pages()[0]
					if !IsRawStrips(p, nil) || IsMultiStripJPEG(p) {
						t.Fatalf("%s: IsRawStrips %v IsMultiStripJPEG %v", name, IsRawStrips(p, nil), IsMultiStripJPEG(p))
					}
					si, err := New(1, p, tile, wsireader.Size{W: 2 * w, H: 2 * h}, wsireader.MPP{X: 1, Y: 1}, bytes.NewReader(file), int64(len(file)), nil)
					if err != nil {
						t.Fatal(err)
					}
					if si.Compression() != wsireader.CompressionLZW || si.grid != (wsireader.Size{W: 2, H: 2}) {
						t.Fatalf("%s: %v grid %v", name, si.Compression(), si.grid)
					}
					checkRawStripTiles(t, name, si, pixels, w, h, spp, tile)
				}
			}
		}
	}
}

func checkRawStripTiles(t *testing.T, name string, si *Level, pixels []byte, w, h, spp int, tile wsireader.Size) {
	t.Helper()
	native := decoder.Gray8
	bg := byte(0)
	if spp == 3 {
		native, bg = decoder.RGB8, 0xFF
	}
	lzw, ok := decoder.GetByCompressionTag(5)
	if !ok {
		t.Fatal("no LZW decoder")
	}
	for ty := 0; ty < si.grid.H; ty++ {
		for tx := 0; tx < si.grid.W; tx++ {
			want := make([]byte, tile.W*tile.H*spp)
			for y := 0; y < tile.H; y++ {
				for x := 0; x < tile.W; x++ {
					gx, gy := tx*tile.W+x, ty*tile.H+y
					for s := 0; s < spp; s++ {
						v := bg
						if gx < w && gy < h {
							v = pixels[(gy*w+gx)*spp+s]
						}
						want[(y*tile.W+x)*spp+s] = v
					}
				}
			}
			img, err := si.DecodedTile(tx, ty, decoder.DecodeOptions{})
			if err != nil {
				t.Fatalf("%s: DecodedTile(%d,%d): %v", name, tx, ty, err)
			}
			if img.Format != native || !bytes.Equal(img.Pix, want) {
				t.Fatalf("%s: tile (%d,%d) %v differs from the stored pixels", name, tx, ty, img.Format)
			}
			raw, err := si.Tile(tx, ty)
			if err != nil {
				t.Fatal(err)
			}
			if len(raw) > si.TileMaxSize() {
				t.Errorf("%s: tile (%d,%d) is %d bytes, over TileMaxSize %d", name, tx, ty, len(raw), si.TileMaxSize())
			}
			dec := lzw.New()
			got, err := dec.Decode(raw, decoder.DecodeOptions{Dst: decoder.NewImageFormat(tile.W, tile.H, native)})
			dec.Close()
			if err != nil || !bytes.Equal(got.Pix, want) {
				t.Fatalf("%s: raw tile (%d,%d) doesn't decode to the tile's pixels (%v)", name, tx, ty, err)
			}
			// Widened reads, into a caller's Dst too.
			rgba, err := si.DecodedTile(tx, ty, decoder.DecodeOptions{Format: decoder.RGBA8})
			if err != nil {
				t.Fatal(err)
			}
			dst := decoder.NewImageFormat(tile.W, tile.H, decoder.RGBA8)
			out, err := si.DecodedTile(tx, ty, decoder.DecodeOptions{Format: decoder.RGBA8, Dst: dst})
			if err != nil || out != dst || !bytes.Equal(dst.Pix, rgba.Pix) {
				t.Fatalf("%s: RGBA8 into Dst: %v, wrote Dst %v", name, err, out == dst)
			}
			for i := 0; i < tile.W*tile.H; i++ {
				px := rgba.Pix[4*i : 4*i+4]
				for c := 0; c < 3; c++ {
					if px[c] != want[i*spp+c%spp] {
						t.Fatalf("%s: RGBA8 pixel %d = %v", name, i, px)
					}
				}
				if px[3] != 0xFF {
					t.Fatalf("%s: RGBA8 alpha %d", name, px[3])
				}
			}
		}
	}
	_, err := si.DecodedTile(0, 0, decoder.DecodeOptions{Format: decoder.Gray16})
	if !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("%s: Gray16: %v, want ErrUnsupportedPixelFormat", name, err)
	}
	// A reader prefixes its name to a *PixelFormatError (OME: "ome: strip
	// level: …"), so the message must start with "strip level: ".
	var pe *PixelFormatError
	if !errors.As(err, &pe) || !strings.HasPrefix(err.Error(), "strip level: ") {
		t.Errorf("%s: Gray16: %T %q, want a *PixelFormatError reading \"strip level: …\"", name, err, err)
	}
}

// Pages Level can't assemble keep the path they had: planar RGB, other
// bit depths, palette (unless the reader's paletteOK accepts it),
// WhiteIsZero and floating-point samples.
func TestIsRawStrips(t *testing.T) {
	base := func() []tiffEntry {
		return []tiffEntry{
			{256, 4, []uint32{4}}, {257, 4, []uint32{2}}, {258, 3, []uint32{8}}, {259, 3, []uint32{5}},
			{262, 3, []uint32{1}}, {277, 3, []uint32{1}}, {278, 4, []uint32{2}},
		}
	}
	set := func(es []tiffEntry, tag uint16, vals ...uint32) []tiffEntry {
		for i := range es {
			if es[i].tag == tag {
				es[i].vals = vals
				return es
			}
		}
		return append(es, tiffEntry{tag, 3, vals})
	}
	accept := func(*tiff.Page) error { return nil }
	refuse := func(*tiff.Page) error { return errors.New("not an intensity ramp") }
	for _, c := range []struct {
		name      string
		entries   []tiffEntry
		paletteOK func(*tiff.Page) error
		want      bool
	}{
		{"gray LZW", base(), nil, true},
		{"gray Deflate", set(base(), 259, 8), nil, true},
		{"gray Adobe Deflate", set(base(), 259, 32946), nil, true},
		{"gray uncompressed", set(base(), 259, 1), nil, true},
		{"RGB chunky", set(set(set(base(), 277, 3), 258, 8, 8, 8), 262, 2), nil, true},
		{"RGB planar", set(set(set(set(base(), 277, 3), 258, 8, 8, 8), 262, 2), 284, 2), nil, false},
		{"JPEG", set(base(), 259, 7), nil, false},
		{"16-bit", set(base(), 258, 16), nil, false},
		{"palette", set(base(), 262, 3), nil, false},
		{"palette, paletteOK refuses", set(base(), 262, 3), refuse, false},
		{"palette, paletteOK accepts", set(base(), 262, 3), accept, true},
		{"WhiteIsZero", set(base(), 262, 0), accept, false},
		{"signed", set(base(), 339, 2), nil, false},
		{"floating-point predictor", set(base(), 317, 3), nil, false},
	} {
		file := stripTIFF(c.entries, [][]byte{make([]byte, 8)})
		tf, err := tiff.Open(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			t.Fatal(err)
		}
		if got := IsRawStrips(tf.Pages()[0], c.paletteOK); got != c.want {
			t.Errorf("%s: IsRawStrips = %v, want %v", c.name, got, c.want)
		}
	}
}

// A level whose strips overlap (each covering the rest of the file) is
// refused before any strip is read: the level decodes every strip, so N
// overlapping strips would cost N times the file (#106).
func TestOverlappingStrips(t *testing.T) {
	const w, h = 64, 64 // 64 strips of up to 4 KiB each: far more than the file
	file := rawStripTIFF(t, w, h, 1, 1, 1, 1, make([]byte, w*h))
	le := binary.LittleEndian
	entries := int(le.Uint16(file[8:]))
	var offsAt, countsAt int
	for i := 0; i < entries; i++ {
		e := file[10+12*i:]
		switch le.Uint16(e) {
		case 273:
			offsAt = int(le.Uint32(e[8:]))
		case 279:
			countsAt = int(le.Uint32(e[8:]))
		}
	}
	first := le.Uint32(file[offsAt:])
	for s := 0; s < h; s++ { // every strip: from the first strip to the end
		le.PutUint32(file[offsAt+4*s:], first)
		le.PutUint32(file[countsAt+4*s:], uint32(len(file))-first)
	}
	tf, err := tiff.Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	si, err := New(1, tf.Pages()[0], wsireader.Size{W: 32, H: 32}, wsireader.Size{W: w, H: h}, wsireader.MPP{X: 1, Y: 1}, bytes.NewReader(file), int64(len(file)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := si.assembled(); err == nil || !strings.Contains(err.Error(), "total more than") {
		t.Errorf("assembling overlapping strips: err = %v, want strips totaling more than the file", err)
	}
}
