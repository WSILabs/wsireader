package wsireader

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/resample"
)

// Gray16 planes (#42 step 2): a 16-bit channel reads as Gray16
// (little-endian uint16) through every read path, exactly as stored, and
// as RGB16 with the gray replicated; never as 8-bit. The fake is
// grayReader with bits16 (plane_format_internal_test.go).

// gray16Region is the expected Gray16 read of the w×h rectangle at (x0, y0):
// the stored values inside the image and 0 (no signal) outside it, or in a
// sparse tile.
func gray16Region(x0, y0, w, h int, sparse map[Point]bool) []byte {
	out := make([]byte, 2*w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			X, Y := x0+x, y0+y
			if X < 0 || Y < 0 || X >= grayW || Y >= grayH || sparse[Point{X: X / grayTile, Y: Y / grayTile}] {
				continue
			}
			binary.LittleEndian.PutUint16(out[2*(y*w+x):], gray16Value(X, Y))
		}
	}
	return out
}

// gray16Tile is tile (tx, ty) as DecodedTile returns it: the whole stored
// tile, padding (0xEEEE) included.
func gray16Tile(tx, ty int) []byte {
	out := make([]byte, 0, 2*grayTile*grayTile)
	for y := 0; y < grayTile; y++ {
		for x := 0; x < grayTile; x++ {
			out = binary.LittleEndian.AppendUint16(out, gray16Value(tx*grayTile+x, ty*grayTile+y))
		}
	}
	return out
}

// widen16 converts Gray16 bytes to f: Gray16 as is, RGB16 with each
// little-endian sample replicated, as decoder.ConvertInto does.
func widen16(gray []byte, f decoder.PixelFormat) []byte {
	if f == decoder.Gray16 {
		return gray
	}
	out := make([]byte, 0, 3*len(gray))
	for i := 0; i+1 < len(gray); i += 2 {
		out = append(out, gray[i], gray[i+1], gray[i], gray[i+1], gray[i], gray[i+1])
	}
	return out
}

func openGray16(t *testing.T, r *grayReader) (*Slide, *Plane, *Level) {
	t.Helper()
	r.bits16 = true
	return openGray(t, r)
}

// dirty returns a w×h image in f whose bytes are all 0x77, so a read that
// leaves any pixel unwritten shows it.
func dirty(w, h int, f decoder.PixelFormat) *decoder.Image {
	img := decoder.NewImageFormat(w, h, f)
	for i := range img.Pix {
		img.Pix[i] = 0x77
	}
	return img
}

var eightBit = []decoder.PixelFormat{decoder.Gray8, decoder.RGB8, decoder.RGBA8}

// TestGray16PlaneResolveFormat: a Gray16 plane reads as Gray16 (native)
// or RGB16, and refuses 8-bit formats (16 → 8 bits would lose data).
func TestGray16PlaneResolveFormat(t *testing.T) {
	_, p, _ := openGray16(t, &grayReader{})
	for _, c := range []struct{ req, want decoder.PixelFormat }{
		{decoder.PixelFormat{}, decoder.Gray16},
		{decoder.Gray16, decoder.Gray16},
		{decoder.RGB16, decoder.RGB16},
	} {
		if got, err := p.ResolveFormat(c.req); err != nil || got != c.want {
			t.Errorf("ResolveFormat(%v) = %v, %v; want %v", c.req, got, err, c.want)
		}
	}
	for _, f := range eightBit {
		if got, err := p.ResolveFormat(f); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("ResolveFormat(%v) = %v, %v; want ErrUnsupportedPixelFormat", f, got, err)
		}
	}
}

// TestGray16PlaneDecodedTile: tiles read as Gray16 by default, the stored
// little-endian bytes exactly (values above 255 and 65535 included), and
// as RGB16 replicated; 8-bit requests are refused, and so is predictor 2
// on 16-bit samples.
func TestGray16PlaneDecodedTile(t *testing.T) {
	_, _, l := openGray16(t, &grayReader{})
	for _, tc := range []struct{ tx, ty int }{{0, 0}, {1, 0}, {1, 1}} {
		want := gray16Tile(tc.tx, tc.ty)
		img, err := l.DecodedTile(tc.tx, tc.ty)
		if err != nil {
			t.Fatalf("tile %v: %v", tc, err)
		}
		if img.Format != decoder.Gray16 || img.Stride != 2*grayTile || !bytes.Equal(img.Pix, want) {
			t.Errorf("tile %v default: format %v stride %d pix %v, want Gray16 %v", tc, img.Format, img.Stride, img.Pix, want)
		}
		for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
			img, err := l.DecodedTile(tc.tx, tc.ty, WithFormat(f))
			if err != nil {
				t.Fatalf("tile %v %v: %v", tc, f, err)
			}
			if img.Format != f || img.Stride != grayTile*f.BytesPerPixel() || !bytes.Equal(img.Pix, widen16(want, f)) {
				t.Errorf("tile %v %v: format %v pix %v", tc, f, img.Format, img.Pix)
			}
			// StitchedTile on a non-overlapping level is DecodedTile.
			st, err := l.StitchedTile(tc.tx, tc.ty, WithFormat(f))
			if err != nil || st.Format != f || !bytes.Equal(st.Pix, widen16(want, f)) {
				t.Errorf("tile %v StitchedTile %v: %v, %v", tc, f, st, err)
			}
		}
	}
	// The last pixel is 65535 and (1, 0) is 258: both bytes, little-endian.
	img, _ := l.DecodedTile(1, 1)
	if got := binary.LittleEndian.Uint16(img.Pix[2*(0*grayTile+1):]); got != 0xFFFF {
		t.Errorf("pixel (5, 4) = %d, want 65535", got)
	}
	img, _ = l.DecodedTile(0, 0)
	if img.Pix[2] != 0x02 || img.Pix[3] != 0x01 {
		t.Errorf("pixel (1, 0) bytes = %#x %#x, want 0x02 0x01 (258 little-endian)", img.Pix[2], img.Pix[3])
	}
	for _, f := range eightBit {
		if _, err := l.DecodedTile(0, 0, WithFormat(f)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("DecodedTile(%v): err = %v, want ErrUnsupportedPixelFormat", f, err)
		}
		if _, err := l.StitchedTile(0, 0, WithFormat(f)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("StitchedTile(%v): err = %v, want ErrUnsupportedPixelFormat", f, err)
		}
		if _, err := l.ReadRegion(Region{Size: Size{W: 2, H: 2}}, WithFormat(f)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("ReadRegion(%v): err = %v, want ErrUnsupportedPixelFormat", f, err)
		}
	}

	_, _, l = openGray16(t, &grayReader{predictor: 2})
	if _, err := l.DecodedTile(0, 0); !errors.Is(err, ErrUnsupportedCompression) {
		t.Errorf("predictor 2 DecodedTile: err = %v, want ErrUnsupportedCompression", err)
	}
	if _, err := l.ReadRegion(Region{Size: Size{W: 2, H: 2}}, WithFormat(decoder.RGB16)); !errors.Is(err, ErrUnsupportedCompression) {
		t.Errorf("predictor 2 ReadRegion: err = %v, want ErrUnsupportedCompression", err)
	}
}

// TestGray16PlaneInto: Into reads of a Gray16 plane follow the #69 rules
// with 16-bit formats: the destination's format when WithFormat is absent,
// the plane's native Gray16 for a zero destination, WithFormat for a zero
// destination, ErrFormatMismatch when both are set and differ, and
// ErrUnsupportedPixelFormat (checked first) for an 8-bit format.
func TestGray16PlaneInto(t *testing.T) {
	_, _, l := openGray16(t, &grayReader{})
	want := gray16Tile(1, 0)
	for _, c := range []struct {
		dst, with, got decoder.PixelFormat
	}{
		{decoder.Gray16, decoder.PixelFormat{}, decoder.Gray16},
		{decoder.RGB16, decoder.PixelFormat{}, decoder.RGB16},
		{decoder.Gray16, decoder.Gray16, decoder.Gray16},
		{decoder.RGB16, decoder.RGB16, decoder.RGB16},
		{decoder.PixelFormat{}, decoder.PixelFormat{}, decoder.Gray16},
		{decoder.PixelFormat{}, decoder.RGB16, decoder.RGB16},
	} {
		var opts []DecodeOption
		if !c.with.IsZero() {
			opts = append(opts, WithFormat(c.with))
		}
		// A zero-format destination is sized for the format it will get.
		dst := dirty(grayTile, grayTile, c.got)
		dst.Format = c.dst
		if err := l.DecodedTileInto(1, 0, dst, opts...); err != nil {
			t.Fatalf("dst %v WithFormat %v: %v", c.dst, c.with, err)
		}
		if dst.Format != c.got || !bytes.Equal(dst.Pix, widen16(want, c.got)) {
			t.Errorf("dst %v WithFormat %v: format %v pix %v, want %v", c.dst, c.with, dst.Format, dst.Pix, c.got)
		}
		st := dirty(grayTile, grayTile, c.got)
		st.Format = c.dst
		if err := l.StitchedTileInto(1, 0, st, opts...); err != nil || st.Format != c.got || !bytes.Equal(st.Pix, widen16(want, c.got)) {
			t.Errorf("StitchedTileInto dst %v WithFormat %v: %v, format %v pix %v", c.dst, c.with, err, st.Format, st.Pix)
		}
		r := Region{Origin: Point{X: -1, Y: 2}, Size: Size{W: 8, H: 4}}
		rr := dirty(r.Size.W, r.Size.H, c.got)
		rr.Format = c.dst
		if err := l.ReadRegionInto(r.Origin, rr, opts...); err != nil || rr.Format != c.got ||
			!bytes.Equal(rr.Pix, widen16(gray16Region(r.Origin.X, r.Origin.Y, r.Size.W, r.Size.H, nil), c.got)) {
			t.Errorf("ReadRegionInto dst %v WithFormat %v: %v, format %v pix %v", c.dst, c.with, err, rr.Format, rr.Pix)
		}
	}

	mismatch := []struct{ dst, with decoder.PixelFormat }{
		{decoder.RGB16, decoder.Gray16},
		{decoder.Gray16, decoder.RGB16},
	}
	for _, c := range mismatch {
		if err := l.DecodedTileInto(0, 0, decoder.NewImageFormat(grayTile, grayTile, c.dst), WithFormat(c.with)); !errors.Is(err, ErrFormatMismatch) {
			t.Errorf("DecodedTileInto %v dst, WithFormat(%v): err = %v, want ErrFormatMismatch", c.dst, c.with, err)
		}
		if err := l.ReadRegionInto(Point{}, decoder.NewImageFormat(2, 2, c.dst), WithFormat(c.with)); !errors.Is(err, ErrFormatMismatch) {
			t.Errorf("ReadRegionInto %v dst, WithFormat(%v): err = %v, want ErrFormatMismatch", c.dst, c.with, err)
		}
	}
	for _, f := range eightBit {
		if err := l.DecodedTileInto(0, 0, decoder.NewImageFormat(grayTile, grayTile, f)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("DecodedTileInto %v dst: err = %v, want ErrUnsupportedPixelFormat", f, err)
		}
		if err := l.ReadRegionInto(Point{}, decoder.NewImageFormat(2, 2, f)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("ReadRegionInto %v dst: err = %v, want ErrUnsupportedPixelFormat", f, err)
		}
		// An 8-bit WithFormat on a 16-bit destination: the unsupported
		// format is the error, not the mismatch.
		if err := l.DecodedTileInto(0, 0, decoder.NewImageFormat(grayTile, grayTile, decoder.Gray16), WithFormat(f)); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("Gray16 dst, WithFormat(%v): err = %v, want ErrUnsupportedPixelFormat", f, err)
		}
	}
}

// TestGray16PlaneReadRegion: region reads are Gray16 by default with 0 (no
// signal, two zero bytes) outside the image and in an empty sparse cell,
// whatever the origin; RGB16 reads are the same pixels replicated. Into
// reads over a dirty destination write every pixel, including on the
// in-bounds path that skips the up-front fill.
func TestGray16PlaneReadRegion(t *testing.T) {
	sparse := map[Point]bool{{X: 0, Y: 1}: true}
	_, _, l := openGray16(t, &grayReader{sparse: sparse})
	for _, r := range []Region{
		{Origin: Point{X: 3, Y: 2}, Size: Size{W: 5, H: 4}},    // crosses tiles, past the edge
		{Origin: Point{X: -2, Y: -1}, Size: Size{W: 10, H: 8}}, // the whole image and around it
		{Origin: Point{X: -3, Y: 3}, Size: Size{W: 4, H: 4}},   // left of the image, a sparse cell
		{Origin: Point{X: 1, Y: 1}, Size: Size{W: 2, H: 2}},    // in bounds, one tile
		{Origin: Point{X: 2, Y: 2}, Size: Size{W: 3, H: 2}},    // in bounds, four tiles, one sparse
		{Origin: Point{X: 4, Y: 4}, Size: Size{W: 2, H: 1}},    // the last row, 65535 at its end
	} {
		want := gray16Region(r.Origin.X, r.Origin.Y, r.Size.W, r.Size.H, sparse)
		img, err := l.ReadRegion(r)
		if err != nil {
			t.Fatalf("%+v: %v", r, err)
		}
		if img.Format != decoder.Gray16 || img.Stride != 2*r.Size.W || !bytes.Equal(img.Pix, want) {
			t.Errorf("%+v default: format %v stride %d\n pix  %v\n want %v", r, img.Format, img.Stride, img.Pix, want)
		}
		for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
			img, err := l.ReadRegion(r, WithFormat(f))
			if err != nil {
				t.Fatalf("%+v %v: %v", r, f, err)
			}
			if img.Format != f || !bytes.Equal(img.Pix, widen16(want, f)) {
				t.Errorf("%+v %v: format %v pix %v", r, f, img.Format, img.Pix)
			}
			dst := dirty(r.Size.W, r.Size.H, f)
			if err := l.ReadRegionInto(r.Origin, dst); err != nil || !bytes.Equal(dst.Pix, widen16(want, f)) {
				t.Errorf("%+v ReadRegionInto %v: %v, pix %v", r, f, err, dst.Pix)
			}
		}
	}
	if _, err := l.ReadRegion(Region{Origin: Point{X: grayW, Y: 0}, Size: Size{W: 2, H: 2}}); !errors.Is(err, ErrRegionEmpty) {
		t.Errorf("region outside the image: err = %v, want ErrRegionEmpty", err)
	}
}

// stitchedGrayReader adds a regionLayout to grayReader: the same tiles on
// a regular grid, so the stitched compositing paths (ReadRegion,
// StitchedTile, ScaledStrips) run on a gray plane and must match the plain
// reads.
type stitchedGrayReader struct{ *grayReader }

func (r stitchedGrayReader) TileOrigin(level, col, row int) (int, int, bool) {
	if col < 0 || row < 0 || col >= 2 || row >= 2 {
		return 0, 0, false
	}
	return col * grayTile, row * grayTile, true
}

func (r stitchedGrayReader) TilesIntersecting(level, x, y, w, h int) []struct{ Col, Row int } {
	var out []struct{ Col, Row int }
	for row := 0; row < 2; row++ {
		for col := 0; col < 2; col++ {
			tx, ty := col*grayTile, row*grayTile
			if tx < x+w && tx+grayTile > x && ty < y+h && ty+grayTile > y {
				out = append(out, struct{ Col, Row int }{col, row})
			}
		}
	}
	return out
}

func (r stitchedGrayReader) StitchedSize(level int) (int, int, bool) { return grayW, grayH, true }

// TestGray16PlaneStitched: the stitched compositing paths fill 0 and blit
// two bytes per sample: ReadRegion, StitchedTile and StitchedTileInto at a
// display size other than the stored tile's, and identity strips.
func TestGray16PlaneStitched(t *testing.T) {
	s, err := newSlide(stitchedGrayReader{&grayReader{bits16: true}}, 0, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := s.Default()
	if p.Format() != decoder.Gray16 {
		t.Fatalf("plane Format() = %v, want Gray16", p.Format())
	}
	l, _ := p.Level(0)
	for _, r := range []Region{
		{Origin: Point{X: 3, Y: 2}, Size: Size{W: 5, H: 4}},
		{Origin: Point{X: -2, Y: -1}, Size: Size{W: 10, H: 8}},
		{Origin: Point{X: 1, Y: 1}, Size: Size{W: 2, H: 2}},
	} {
		want := gray16Region(r.Origin.X, r.Origin.Y, r.Size.W, r.Size.H, nil)
		for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
			img, err := l.ReadRegion(r, WithFormat(f))
			if err != nil || img.Format != f || !bytes.Equal(img.Pix, widen16(want, f)) {
				t.Errorf("stitched ReadRegion %+v %v: %v, pix %v", r, f, err, img)
			}
		}
	}
	// A stored-size display tile past the edge: 0 beyond the image.
	st, err := l.StitchedTile(1, 1)
	if want := gray16Region(grayTile, grayTile, grayTile, grayTile, nil); err != nil || st.Format != decoder.Gray16 || !bytes.Equal(st.Pix, want) {
		t.Errorf("StitchedTile(1, 1): %v, %v; want Gray16 %v", st, err, want)
	}
	// 3×3 display tiles: tile (1, 1) is (3, 3)-(6, 6), its last row outside.
	for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
		dst := dirty(3, 3, f)
		want := widen16(gray16Region(3, 3, 3, 3, nil), f)
		if err := l.StitchedTileInto(1, 1, dst); err != nil || !bytes.Equal(dst.Pix, want) {
			t.Errorf("StitchedTileInto 3x3 %v: %v, pix %v, want %v", f, err, dst.Pix, want)
		}
	}
	src := Region{Origin: Point{X: -1, Y: 0}, Size: Size{W: 8, H: 6}}
	if got, want := readStrips(t, p, src, src.Size, 4), gray16Region(-1, 0, 8, 6, nil); !bytes.Equal(got, want) {
		t.Errorf("stitched identity strips:\n got  %v\n want %v", got, want)
	}
}

// readStrips concatenates every strip of a ScaledStrips read, checking
// each is Gray16.
func readStrips(t *testing.T, p *Plane, src Region, out Size, stripH int) []byte {
	t.Helper()
	it := p.ScaledStrips(src, out, stripH)
	defer it.Close()
	var got []byte
	for {
		strip, err := it.Next()
		if errors.Is(err, io.EOF) {
			return got
		}
		if err != nil {
			t.Fatalf("strip: %v", err)
		}
		if strip.Format != decoder.Gray16 || strip.Stride != 2*out.W {
			t.Fatalf("strip format %v stride %d, want Gray16 stride %d", strip.Format, strip.Stride, 2*out.W)
		}
		got = append(got, strip.Pix...)
	}
}

// TestGray16PlaneScaledIdentity: scaled reads, strips and thumbnails at
// scale 1 need no resampling, so they work on Gray16 before the resampler
// does: each equals the region read, with 0 outside the image.
func TestGray16PlaneScaledIdentity(t *testing.T) {
	_, p, l := openGray16(t, &grayReader{})
	full := Region{Size: Size{W: grayW, H: grayH}}
	want, err := l.ReadRegion(full)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []decoder.PixelFormat{{}, decoder.Gray16, decoder.RGB16} {
		wf := decoder.Resolve(f, decoder.Gray16)
		img, err := p.ReadRegionScaled(full, full.Size, WithFormat(f))
		if err != nil || img.Format != wf || !bytes.Equal(img.Pix, widen16(want.Pix, wf)) {
			t.Errorf("identity ReadRegionScaled %v: %v, %v", f, img, err)
		}
		dst := dirty(grayW, grayH, wf)
		dst.Format = f
		if err := p.ReadRegionScaledInto(full, dst); err != nil || dst.Format != wf || !bytes.Equal(dst.Pix, widen16(want.Pix, wf)) {
			t.Errorf("identity ReadRegionScaledInto %v dst: %v, format %v pix %v", f, err, dst.Format, dst.Pix)
		}
	}
	// A destination with padded rows (a view into a larger buffer): each
	// row lands at its stride, and the padding is left alone.
	row := 2 * grayW
	padded := &decoder.Image{Width: grayW, Height: grayH, Stride: row + 4, Format: decoder.Gray16,
		Pix: bytes.Repeat([]byte{0x77}, (row+4)*grayH)}
	if err := p.ReadRegionScaledInto(full, padded); err != nil {
		t.Fatalf("padded ReadRegionScaledInto: %v", err)
	}
	for y := 0; y < grayH; y++ {
		got := padded.Pix[y*padded.Stride : (y+1)*padded.Stride]
		if !bytes.Equal(got[:row], want.Pix[y*row:(y+1)*row]) || !bytes.Equal(got[row:], []byte{0x77, 0x77, 0x77, 0x77}) {
			t.Errorf("padded ReadRegionScaledInto row %d = %v", y, got)
		}
	}
	// Past the edge: 0 outside.
	edge := Region{Origin: Point{X: 4, Y: 3}, Size: Size{W: 4, H: 4}}
	if img, err := p.ReadRegionScaled(edge, edge.Size); err != nil || !bytes.Equal(img.Pix, gray16Region(4, 3, 4, 4, nil)) {
		t.Errorf("identity ReadRegionScaled past the edge: %v, %v", img, err)
	}
	// A thumbnail never upscales, so a bound past the image is level 0.
	if img, err := p.RenderThumbnail(Size{W: 100, H: 100}); err != nil || img.Format != decoder.Gray16 || !bytes.Equal(img.Pix, want.Pix) {
		t.Errorf("identity RenderThumbnail: %v, %v", img, err)
	}
	for _, src := range []Region{
		{Size: Size{W: 8, H: 6}},
		{Origin: Point{X: -2, Y: -1}, Size: Size{W: 9, H: 7}},
	} {
		got := readStrips(t, p, src, src.Size, 4)
		if want := gray16Region(src.Origin.X, src.Origin.Y, src.Size.W, src.Size.H, nil); !bytes.Equal(got, want) {
			t.Errorf("identity strips %+v:\n got  %v\n want %v", src, got, want)
		}
	}
}

// resamplerTakes reports whether the resampler accepts format f.
func resamplerTakes(f decoder.PixelFormat) bool {
	src := decoder.NewImageFormat(2, 2, f)
	dst := decoder.NewImageFormat(1, 1, f)
	return resample.ImageInto(src, dst, resample.Box) == nil
}

// TestGray16PlaneResampled: scaled reads, strips and thumbnails that
// resample read and resample in Gray16 (RGB16 when asked). Until the
// resampler takes 16-bit samples (#42 step 2, U1) each fails clearly with
// decoder.ErrUnsupportedPixelFormat, and the rest is skipped.
func TestGray16PlaneResampled(t *testing.T) {
	_, p, _ := openGray16(t, &grayReader{})
	full := Region{Size: Size{W: grayW, H: grayH}}
	out := Size{W: 3, H: 2}
	if !resamplerTakes(decoder.Gray16) || !resamplerTakes(decoder.RGB16) {
		for name, err := range map[string]error{
			"ReadRegionScaled":       second(p.ReadRegionScaled(full, out)),
			"ReadRegionScaled RGB16": second(p.ReadRegionScaled(full, out, WithFormat(decoder.RGB16))),
			"ReadRegionScaledInto":   p.ReadRegionScaledInto(full, decoder.NewImageFormat(out.W, out.H, decoder.Gray16)),
			"RenderThumbnail":        second(p.RenderThumbnail(Size{W: 3})),
			"ScaledStrips":           firstStripErr(p, full, out),
		} {
			if !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
				t.Errorf("%s before 16-bit resampling: err = %v, want ErrUnsupportedPixelFormat", name, err)
			}
		}
		t.Skip("pending #42 step 2 U1: the resampler doesn't take Gray16 / RGB16 yet")
	}

	g, err := p.ReadRegionScaled(full, out)
	if err != nil || g.Format != decoder.Gray16 || g.Width != out.W || g.Height != out.H {
		t.Fatalf("ReadRegionScaled: %v, %v; want a %dx%d Gray16 image", g, err, out.W, out.H)
	}
	// Values above 255 survive: 16-bit samples, not 8.
	maxV := uint16(0)
	for i := 0; i+1 < len(g.Pix); i += 2 {
		maxV = max(maxV, binary.LittleEndian.Uint16(g.Pix[i:]))
	}
	if maxV <= 255 {
		t.Errorf("resampled Gray16 max %d, want > 255", maxV)
	}
	c, err := p.ReadRegionScaled(full, out, WithFormat(decoder.RGB16))
	if err != nil || c.Format != decoder.RGB16 || !bytes.Equal(c.Pix, widen16(g.Pix, decoder.RGB16)) {
		t.Errorf("RGB16 ReadRegionScaled: %v, %v; want the Gray16 read replicated", c, err)
	}
	dst := dirty(out.W, out.H, decoder.Gray16)
	if err := p.ReadRegionScaledInto(full, dst); err != nil || !bytes.Equal(dst.Pix, g.Pix) {
		t.Errorf("ReadRegionScaledInto: %v, pix %v, want %v", err, dst.Pix, g.Pix)
	}
	if th, err := p.RenderThumbnail(Size{W: 3}); err != nil || th.Format != decoder.Gray16 || th.Width != 3 {
		t.Errorf("RenderThumbnail: %v, %v; want a Gray16 image 3 wide", th, err)
	}
	if got := readStrips(t, p, full, out, 1); len(got) != 2*out.W*out.H {
		t.Errorf("resampled strips: %d bytes, want %d", len(got), 2*out.W*out.H)
	}
}

func second(_ *decoder.Image, err error) error { return err }

// firstStripErr is the error of the first strip of a ScaledStrips read.
func firstStripErr(p *Plane, src Region, out Size) error {
	it := p.ScaledStrips(src, out, 1)
	defer it.Close()
	_, err := it.Next()
	return err
}

// TestGray16PlaneSRGBNoOp: WithSRGB leaves a Gray16 plane's pixels as
// decoded, in Gray16 and RGB16, even when the slide's profile can't be
// applied; ToSRGB doesn't touch 16-bit images either.
func TestGray16PlaneSRGBNoOp(t *testing.T) {
	s, _, l := openGray16(t, &grayReader{icc: []byte("not an ICC profile")})
	for _, f := range []decoder.PixelFormat{decoder.Gray16, decoder.RGB16} {
		want := widen16(gray16Tile(1, 1), f)
		img, err := l.DecodedTile(1, 1, WithFormat(f), WithSRGB())
		if err != nil {
			t.Fatalf("%v WithSRGB: %v", f, err)
		}
		if img.ColorManaged || !bytes.Equal(img.Pix, want) {
			t.Errorf("%v WithSRGB: ColorManaged %v, pix %v", f, img.ColorManaged, img.Pix)
		}
		if s.ToSRGB(img) || img.ColorManaged || !bytes.Equal(img.Pix, want) {
			t.Errorf("%v ToSRGB changed the image: ColorManaged %v, pix %v", f, img.ColorManaged, img.Pix)
		}
		r := Region{Origin: Point{X: -1, Y: -1}, Size: Size{W: 8, H: 7}}
		reg, err := l.ReadRegion(r, WithFormat(f), WithSRGB())
		if err != nil || reg.ColorManaged || !bytes.Equal(reg.Pix, widen16(gray16Region(-1, -1, 8, 7, nil), f)) {
			t.Errorf("%v ReadRegion WithSRGB: %v, %v", f, reg, err)
		}
	}
}
