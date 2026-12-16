package wsireader

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/none" // uncompressed tiles, decoded verbatim
	"github.com/wsilabs/wsireader/internal/fastpath"
)

// grayReader is a fake slideReader with one Gray8 plane (a single 8-bit
// fluorescence channel): one 6×5 level of uncompressed 4×4 tiles whose
// pixel (x, y) is grayValue(x, y). Tile padding past the image holds
// 0xEE, which no read may show. With predictor 2 the tiles store
// horizontal differences, as a TIFF writer would. With bits16 the plane is
// Gray16 instead (a 16-bit channel): pixel (x, y) is gray16Value(x, y),
// stored little-endian.
type grayReader struct {
	knownPixelReader
	predictor int
	sparse    map[Point]bool // tiles stored as empty sparse cells
	icc       []byte
	bits16    bool
}

const grayW, grayH, grayTile = 6, 5, 4

func grayValue(x, y int) byte {
	if x >= grayW || y >= grayH {
		return 0xEE // tile padding
	}
	return byte(1 + x + 10*y)
}

// gray16Value is pixel (x, y) of the Gray16 plane: 1 at the origin, values
// above 255 with both bytes in use elsewhere, 65535 at the last pixel, and
// 0xEEEE in the tile padding.
func gray16Value(x, y int) uint16 {
	switch {
	case x >= grayW || y >= grayH:
		return 0xEEEE // tile padding
	case x == grayW-1 && y == grayH-1:
		return 0xFFFF
	}
	return uint16(1 + 257*x + 4099*y)
}

func (r *grayReader) level() Level {
	return Level{
		Index: 0, Size: Size{W: grayW, H: grayH}, TileSize: Size{W: grayTile, H: grayTile},
		Grid: Size{W: 2, H: 2}, Downsample: 1, Compression: CompressionNone, Predictor: r.predictor,
	}
}

func (r *grayReader) Pyramids() []Pyramid {
	bits := 8
	if r.bits16 {
		bits = 16
	}
	return []Pyramid{{
		Channels: []Channel{{Name: "DAPI", Samples: 1, BitsStored: bits, Component: -1}},
		Planes:   []Plane{{Levels: []Level{r.level()}}},
	}}
}

func (r *grayReader) Level(image, level int) (Level, error) {
	if image != 0 || level != 0 {
		return Level{}, ErrLevelOutOfRange
	}
	return r.level(), nil
}

func (r *grayReader) ICCProfile() []byte { return r.icc }

func (r *grayReader) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	if r.sparse[Point{X: tx, Y: ty}] {
		return nil, ErrSparseTile
	}
	if r.bits16 {
		return r.rawTile16(tx, ty), nil
	}
	b := make([]byte, grayTile*grayTile)
	for y := 0; y < grayTile; y++ {
		prev := byte(0)
		for x := 0; x < grayTile; x++ {
			v := grayValue(tx*grayTile+x, ty*grayTile+y)
			if r.predictor == 2 {
				b[y*grayTile+x] = v - prev
				prev = v
			} else {
				b[y*grayTile+x] = v
			}
		}
	}
	return b, nil
}

// rawTile16 is tile (tx, ty) of the Gray16 plane as a little-endian TIFF
// stores it: whole 16-bit samples, differenced with predictor 2.
func (r *grayReader) rawTile16(tx, ty int) []byte {
	b := make([]byte, 2*grayTile*grayTile)
	for y := 0; y < grayTile; y++ {
		prev := uint16(0)
		for x := 0; x < grayTile; x++ {
			v := gray16Value(tx*grayTile+x, ty*grayTile+y)
			if r.predictor == 2 {
				v, prev = v-prev, v
			}
			binary.LittleEndian.PutUint16(b[2*(y*grayTile+x):], v)
		}
	}
	return b
}

// ImageDecodedTile declines the fast path, so reads decode the raw tiles.
func (r *grayReader) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	return nil, fastpath.ErrUnsupported
}

func (r *grayReader) ImageTileReader(image, level, tx, ty int) (io.ReadCloser, error) {
	return nil, errors.New("grayReader: ImageTileReader unused")
}

func openGray(t *testing.T, r *grayReader) (*Slide, *Plane, *Level) {
	t.Helper()
	s, err := newSlide(r, 0, 64<<20)
	if err != nil {
		t.Fatalf("newSlide: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	p := s.Default()
	want := decoder.Gray8
	if r.bits16 {
		want = decoder.Gray16
	}
	if p.Format() != want {
		t.Fatalf("plane Format() = %v, want %v", p.Format(), want)
	}
	l, err := p.Level(0)
	if err != nil {
		t.Fatal(err)
	}
	return s, p, l
}

// grayRegion is the expected Gray8 read of the w×h rectangle at (x0, y0):
// the stored values inside the image and 0 (no signal) outside it, or in
// a sparse tile.
func grayRegion(x0, y0, w, h int, sparse map[Point]bool) []byte {
	out := make([]byte, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			X, Y := x0+x, y0+y
			if X < 0 || Y < 0 || X >= grayW || Y >= grayH || sparse[Point{X: X / grayTile, Y: Y / grayTile}] {
				continue
			}
			out[y*w+x] = grayValue(X, Y)
		}
	}
	return out
}

// widen converts Gray8 bytes to f by replication (RGB8, RGBA8 with opaque
// alpha), as decoder.ConvertInto does.
func widen(gray []byte, f decoder.PixelFormat) []byte {
	if f == decoder.Gray8 {
		return gray
	}
	var out []byte
	for _, v := range gray {
		out = append(out, v, v, v)
		if f == decoder.RGBA8 {
			out = append(out, 0xFF)
		}
	}
	return out
}

// TestPlaneResolveFormat: a plane reads in its native format and the
// formats it widens to without loss, and refuses the rest.
func TestPlaneResolveFormat(t *testing.T) {
	_, gray, _ := openGray(t, &grayReader{})
	rgb, err := newSlide(&knownPixelReader{levelSize: Size{W: 8, H: 8}, tileSize: Size{W: 4, H: 4}}, 0, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer rgb.Close()
	for _, c := range []struct {
		name      string
		p         *Plane
		req, want decoder.PixelFormat
		ok        bool
	}{
		{"gray native", gray, decoder.PixelFormat{}, decoder.Gray8, true},
		{"gray Gray8", gray, decoder.Gray8, decoder.Gray8, true},
		{"gray RGB8", gray, decoder.RGB8, decoder.RGB8, true},
		{"gray RGBA8", gray, decoder.RGBA8, decoder.RGBA8, true},
		{"gray Gray16", gray, decoder.Gray16, decoder.PixelFormat{}, false},
		{"gray RGB16", gray, decoder.RGB16, decoder.PixelFormat{}, false},
		{"rgb native", rgb.Default(), decoder.PixelFormat{}, decoder.RGB8, true},
		{"rgb RGBA8", rgb.Default(), decoder.RGBA8, decoder.RGBA8, true},
		{"rgb Gray8", rgb.Default(), decoder.Gray8, decoder.PixelFormat{}, false},
	} {
		got, err := c.p.ResolveFormat(c.req)
		if c.ok {
			if err != nil || got != c.want {
				t.Errorf("%s: ResolveFormat(%v) = %v, %v; want %v", c.name, c.req, got, err, c.want)
			}
			continue
		}
		if !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("%s: ResolveFormat(%v) = %v, %v; want ErrUnsupportedPixelFormat", c.name, c.req, got, err)
		}
	}
}

// TestGrayPlaneDecodedTile: a gray plane's tiles read as Gray8 by default,
// the stored bytes exactly (predictor reversed per 1-sample pixel), and as
// RGB8 / RGBA8 with the gray replicated.
func TestGrayPlaneDecodedTile(t *testing.T) {
	for _, pred := range []int{1, 2} {
		_, _, l := openGray(t, &grayReader{predictor: pred})
		for _, tc := range []struct{ tx, ty int }{{0, 0}, {1, 1}} {
			want := make([]byte, 0, grayTile*grayTile)
			for y := 0; y < grayTile; y++ {
				for x := 0; x < grayTile; x++ {
					want = append(want, grayValue(tc.tx*grayTile+x, tc.ty*grayTile+y))
				}
			}
			img, err := l.DecodedTile(tc.tx, tc.ty)
			if err != nil {
				t.Fatalf("predictor %d tile %v: %v", pred, tc, err)
			}
			if img.Format != decoder.Gray8 || !bytes.Equal(img.Pix, want) {
				t.Errorf("predictor %d tile %v default: format %v pix %v, want Gray8 %v", pred, tc, img.Format, img.Pix, want)
			}
			for _, f := range []decoder.PixelFormat{decoder.Gray8, decoder.RGB8, decoder.RGBA8} {
				img, err := l.DecodedTile(tc.tx, tc.ty, WithFormat(f))
				if err != nil {
					t.Fatalf("predictor %d tile %v %v: %v", pred, tc, f, err)
				}
				if img.Format != f || !bytes.Equal(img.Pix, widen(want, f)) {
					t.Errorf("predictor %d tile %v %v: format %v pix %v", pred, tc, f, img.Format, img.Pix)
				}
			}
			// StitchedTile on a non-overlapping level is DecodedTile.
			st, err := l.StitchedTile(tc.tx, tc.ty)
			if err != nil || st.Format != decoder.Gray8 || !bytes.Equal(st.Pix, want) {
				t.Errorf("predictor %d tile %v StitchedTile: %v, %v", pred, tc, st, err)
			}
		}
		if _, err := l.DecodedTile(0, 0, WithFormat(decoder.Gray16)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("Gray16 from a Gray8 plane: err = %v, want ErrUnsupportedPixelFormat", err)
		}
	}
}

// TestGrayPlaneDecodedTileInto: an Into read of a gray plane follows the
// destination's format (#69 rules, with the plane's native format for a
// zero destination).
func TestGrayPlaneDecodedTileInto(t *testing.T) {
	_, _, l := openGray(t, &grayReader{predictor: 2})
	want := grayRegion(0, 0, grayTile, grayTile, nil)
	for _, f := range []decoder.PixelFormat{decoder.Gray8, decoder.RGB8, decoder.RGBA8, {}} {
		var dst *decoder.Image
		if f.IsZero() {
			dst = &decoder.Image{Width: grayTile, Height: grayTile, Stride: grayTile, Pix: make([]byte, grayTile*grayTile)}
		} else {
			dst = decoder.NewImageFormat(grayTile, grayTile, f)
		}
		if err := l.DecodedTileInto(0, 0, dst); err != nil {
			t.Fatalf("%v dst: %v", f, err)
		}
		wf := decoder.Resolve(f, decoder.Gray8)
		if dst.Format != wf || !bytes.Equal(dst.Pix, widen(want, wf)) {
			t.Errorf("%v dst: format %v pix %v", f, dst.Format, dst.Pix)
		}
		st := decoder.NewImageFormat(grayTile, grayTile, wf)
		if err := l.StitchedTileInto(0, 0, st); err != nil || !bytes.Equal(st.Pix, widen(want, wf)) {
			t.Errorf("%v StitchedTileInto: %v, pix %v", wf, err, st.Pix)
		}
	}
	if err := l.DecodedTileInto(0, 0, decoder.NewImageFormat(grayTile, grayTile, decoder.Gray16)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("Gray16 dst: err = %v, want ErrUnsupportedPixelFormat", err)
	}
	if err := l.DecodedTileInto(0, 0, decoder.NewImageFormat(grayTile, grayTile, decoder.RGB8), WithFormat(decoder.Gray8)); !errors.Is(err, ErrFormatMismatch) {
		t.Errorf("RGB8 dst with WithFormat(Gray8): err = %v, want ErrFormatMismatch", err)
	}
}

// TestRGBPlaneRefusesGray8: an RGB plane can't be read as gray, in any
// read.
func TestRGBPlaneRefusesGray8(t *testing.T) {
	s, err := newSlide(&knownPixelReader{levelSize: Size{W: 8, H: 8}, tileSize: Size{W: 4, H: 4}, fill: 0x42}, 0, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l, _ := s.Default().Level(0)
	if _, err := l.DecodedTile(0, 0, WithFormat(decoder.Gray8)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("DecodedTile(Gray8): err = %v, want ErrUnsupportedPixelFormat", err)
	}
	if _, err := l.ReadRegion(Region{Size: Size{W: 4, H: 4}}, WithFormat(decoder.Gray8)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("ReadRegion(Gray8): err = %v, want ErrUnsupportedPixelFormat", err)
	}
	if err := l.DecodedTileInto(0, 0, decoder.NewImageFormat(4, 4, decoder.Gray8)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("DecodedTileInto(Gray8 dst): err = %v, want ErrUnsupportedPixelFormat", err)
	}
	// The default read is still RGB8, and out of the image it is white.
	img, err := l.ReadRegion(Region{Origin: Point{X: 6, Y: 6}, Size: Size{W: 4, H: 4}})
	if err != nil {
		t.Fatal(err)
	}
	if img.Format != decoder.RGB8 || img.Pix[0] != 0x42 || img.Pix[len(img.Pix)-1] != 0xFF {
		t.Errorf("RGB ReadRegion: format %v, first %#x last %#x; want RGB8, 0x42, 0xFF", img.Format, img.Pix[0], img.Pix[len(img.Pix)-1])
	}
}

// TestGrayPlaneReadRegion: a region read of a gray plane is Gray8 by
// default, with 0 (no signal) outside the image and in an empty sparse
// cell; RGB8 / RGBA8 reads are the same pixels widened (opaque black
// outside).
func TestGrayPlaneReadRegion(t *testing.T) {
	sparse := map[Point]bool{{X: 0, Y: 1}: true}
	_, _, l := openGray(t, &grayReader{predictor: 2, sparse: sparse})
	for _, r := range []Region{
		{Origin: Point{X: 3, Y: 2}, Size: Size{W: 5, H: 4}},    // crosses tiles, past the edge
		{Origin: Point{X: -2, Y: -1}, Size: Size{W: 10, H: 8}}, // the whole image and around it
		{Origin: Point{X: 1, Y: 1}, Size: Size{W: 2, H: 2}},    // in bounds, one tile
	} {
		want := grayRegion(r.Origin.X, r.Origin.Y, r.Size.W, r.Size.H, sparse)
		img, err := l.ReadRegion(r)
		if err != nil {
			t.Fatalf("%+v: %v", r, err)
		}
		if img.Format != decoder.Gray8 || !bytes.Equal(img.Pix, want) {
			t.Errorf("%+v default: format %v\n pix  %v\n want %v", r, img.Format, img.Pix, want)
		}
		for _, f := range []decoder.PixelFormat{decoder.RGB8, decoder.RGBA8} {
			img, err := l.ReadRegion(r, WithFormat(f))
			if err != nil {
				t.Fatalf("%+v %v: %v", r, f, err)
			}
			if img.Format != f || !bytes.Equal(img.Pix, widen(want, f)) {
				t.Errorf("%+v %v: format %v pix %v", r, f, img.Format, img.Pix)
			}
			// An Into read over a dirty destination fills the same way.
			dst := decoder.NewImageFormat(r.Size.W, r.Size.H, f)
			for i := range dst.Pix {
				dst.Pix[i] = 0x77
			}
			if err := l.ReadRegionInto(r.Origin, dst); err != nil || !bytes.Equal(dst.Pix, widen(want, f)) {
				t.Errorf("%+v ReadRegionInto %v: %v, pix %v", r, f, err, dst.Pix)
			}
		}
	}
}

// TestGrayPlaneScaledIdentity: a scaled read or strip of a gray plane at
// scale 1 needs no resampling: Gray8, equal to the region read. A
// resampled gray read is Gray8 too, since the resampler handles one sample
// (#42 step 1, T3).
func TestGrayPlaneScaledIdentity(t *testing.T) {
	_, p, l := openGray(t, &grayReader{})
	full := Region{Size: Size{W: grayW, H: grayH}}
	img, err := p.ReadRegionScaled(full, full.Size)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := l.ReadRegion(full)
	if img.Format != decoder.Gray8 || !bytes.Equal(img.Pix, want.Pix) {
		t.Errorf("identity ReadRegionScaled: format %v pix %v, want %v", img.Format, img.Pix, want.Pix)
	}
	if img, err := p.ReadRegionScaled(full, Size{W: 3, H: 2}); err != nil || img.Format != decoder.Gray8 || img.Width != 3 || img.Height != 2 {
		t.Errorf("resampled gray read: %v, want a 3x2 Gray8 image", err)
	}

	// Strips past the image edge: background 0 outside.
	src := Region{Size: Size{W: 8, H: 6}}
	wantAll, _ := l.ReadRegion(src)
	it := p.ScaledStrips(src, src.Size, 4)
	defer it.Close()
	var got []byte
	for {
		strip, err := it.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if strip.Format != decoder.Gray8 {
			t.Fatalf("strip format %v, want Gray8", strip.Format)
		}
		got = append(got, strip.Pix...)
	}
	if !bytes.Equal(got, wantAll.Pix) {
		t.Errorf("identity strips:\n got  %v\n want %v", got, wantAll.Pix)
	}
}

// TestGrayPlaneSRGBNoOp: WithSRGB leaves a gray plane's pixels as decoded,
// even when the slide's profile can't be applied (it describes colors, not
// a fluorescence signal).
func TestGrayPlaneSRGBNoOp(t *testing.T) {
	_, _, l := openGray(t, &grayReader{icc: []byte("not an ICC profile")})
	for _, f := range []decoder.PixelFormat{decoder.Gray8, decoder.RGB8} {
		img, err := l.DecodedTile(0, 0, WithFormat(f), WithSRGB())
		if err != nil {
			t.Fatalf("%v WithSRGB: %v", f, err)
		}
		want := widen(grayRegion(0, 0, grayTile, grayTile, nil), f)
		if img.ColorManaged || !bytes.Equal(img.Pix, want) {
			t.Errorf("%v WithSRGB: ColorManaged %v, pix %v", f, img.ColorManaged, img.Pix)
		}
	}
}

// TestFillBackground: RGB planes fill white (alpha included); a
// single-sample plane fills 0, widened as decoder.ConvertInto widens it.
// Stride padding is left alone.
func TestFillBackground(t *testing.T) {
	for _, c := range []struct {
		native, f decoder.PixelFormat
		px        []byte
	}{
		{decoder.RGB8, decoder.RGB8, []byte{0xFF, 0xFF, 0xFF}},
		{decoder.RGB8, decoder.RGBA8, []byte{0xFF, 0xFF, 0xFF, 0xFF}},
		{decoder.Gray8, decoder.Gray8, []byte{0}},
		{decoder.Gray8, decoder.RGB8, []byte{0, 0, 0}},
		{decoder.Gray8, decoder.RGBA8, []byte{0, 0, 0, 0xFF}},
		{decoder.Gray16, decoder.Gray16, []byte{0, 0}},
		{decoder.Gray16, decoder.RGB16, []byte{0, 0, 0, 0, 0, 0}},
	} {
		const w, h = 5, 3
		bpp := c.f.BytesPerPixel()
		stride := w*bpp + 2
		img := &decoder.Image{Width: w, Height: h, Stride: stride, Format: c.f, Pix: bytes.Repeat([]byte{0x11}, stride*h)}
		fillBackground(img, c.native)
		for y := 0; y < h; y++ {
			row := img.Pix[y*stride : (y+1)*stride]
			if !bytes.Equal(row[:w*bpp], bytes.Repeat(c.px, w)) || row[w*bpp] != 0x11 || row[w*bpp+1] != 0x11 {
				t.Errorf("%v plane, %v image: row %d = %v", c.native, c.f, y, row)
			}
		}
		// A rectangle: only its pixels change.
		img.Pix = bytes.Repeat([]byte{0x11}, stride*h)
		fillBackgroundRect(img, c.native, 1, 1, 2, 2)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				got := img.Pix[y*stride+x*bpp : y*stride+(x+1)*bpp]
				want := bytes.Repeat([]byte{0x11}, bpp)
				if x >= 1 && x < 3 && y >= 1 && y < 3 {
					want = c.px
				}
				if !bytes.Equal(got, want) {
					t.Errorf("%v plane, %v image rect: pixel (%d,%d) = %v, want %v", c.native, c.f, x, y, got, want)
				}
			}
		}
	}
}

// TestUndoPredictor16BitRefused: horizontal differencing on 16-bit samples
// is refused clearly rather than undone byte by byte.
func TestUndoPredictor16BitRefused(t *testing.T) {
	img := decoder.NewImageFormat(2, 2, decoder.Gray16)
	err := undoPredictor(img, Level{Compression: CompressionLZW, Predictor: 2})
	if !errors.Is(err, ErrUnsupportedCompression) {
		t.Errorf("undoPredictor(Gray16, predictor 2) = %v, want ErrUnsupportedCompression", err)
	}
}
