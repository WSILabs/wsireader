package wsireader_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// unsupportedPixelFormats are formats no reader produces yet (#42 step 0):
// every plane is RGB8, readable as RGB8 or RGBA8 only.
var unsupportedPixelFormats = []decoder.PixelFormat{
	decoder.Gray8, decoder.Gray16, decoder.RGB16, {Samples: 2, Bits: 8},
}

func openSmallSVS(t *testing.T) *wsireader.Slide {
	t.Helper()
	s, err := wsireader.OpenFile(crossFixture(t, "svs/CMU-1-Small-Region.svs")) // t.Skip if missing
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// formatReads runs every public pixel read of s once. format is the
// requested output (nil: no WithFormat option); intoFormat is the Format of
// the destinations handed to the Into reads.
func formatReads(t *testing.T, s *wsireader.Slide, format *decoder.PixelFormat, intoFormat decoder.PixelFormat) map[string]func() (*decoder.Image, error) {
	t.Helper()
	var opts []wsireader.DecodeOption
	if format != nil {
		opts = append(opts, wsireader.WithFormat(*format))
	}
	lvl := mustLevel(t, s, 0)
	plane := s.Default()
	tile := lvl.TileSize
	region := wsireader.Region{Origin: wsireader.Point{X: 100, Y: 50}, Size: wsireader.Size{W: 300, H: 200}}
	whole := wsireader.Region{Size: lvl.Size}
	out := wsireader.Size{W: 96, H: 64}
	into := func(sz wsireader.Size) *decoder.Image {
		img := decoder.NewImageFormat(sz.W, sz.H, decoder.RGB8)
		img.Format = intoFormat // may be the zero value or a format no reader produces
		return img
	}
	reads := map[string]func() (*decoder.Image, error){
		"DecodedTile":      func() (*decoder.Image, error) { return lvl.DecodedTile(1, 1, opts...) },
		"ReadRegion":       func() (*decoder.Image, error) { return lvl.ReadRegion(region, opts...) },
		"StitchedTile":     func() (*decoder.Image, error) { return lvl.StitchedTile(1, 1, opts...) },
		"ReadRegionScaled": func() (*decoder.Image, error) { return plane.ReadRegionScaled(whole, out, opts...) },
		"RenderThumbnail":  func() (*decoder.Image, error) { return plane.RenderThumbnail(wsireader.Size{W: 128}, opts...) },
		"RenderMacro":      func() (*decoder.Image, error) { return s.RenderMacro(wsireader.Size{W: 200}, opts...) },
		"DecodedTileInto": func() (*decoder.Image, error) {
			dst := into(tile)
			return dst, lvl.DecodedTileInto(1, 1, dst, opts...)
		},
		"ReadRegionInto": func() (*decoder.Image, error) {
			dst := into(region.Size)
			return dst, lvl.ReadRegionInto(region.Origin, dst, opts...)
		},
		"StitchedTileInto": func() (*decoder.Image, error) {
			dst := into(tile)
			return dst, lvl.StitchedTileInto(1, 1, dst, opts...)
		},
		"ReadRegionScaledInto": func() (*decoder.Image, error) {
			dst := into(out)
			return dst, plane.ReadRegionScaledInto(whole, dst, opts...)
		},
	}
	for i, a := range s.AssociatedImages() {
		a := a
		reads[fmt.Sprintf("DecodeAssociated[%d %s]", i, a.Type())] = func() (*decoder.Image, error) {
			return s.DecodeAssociated(a, opts...)
		}
		var f decoder.PixelFormat
		if format != nil {
			f = *format
		}
		reads[fmt.Sprintf("AssociatedImage.Decode[%d %s]", i, a.Type())] = func() (*decoder.Image, error) {
			return a.Decode(decoder.DecodeOptions{Format: f})
		}
	}
	return reads
}

// TestPixelFormatUnsupported: asking any read path for a format no reader
// produces yet — by WithFormat, an associated image's DecodeOptions, or an
// Into destination's Format — fails with decoder.ErrUnsupportedPixelFormat.
func TestPixelFormatUnsupported(t *testing.T) {
	s := openSmallSVS(t)
	if _, err := mustLevel(t, s, 0).DecodedTile(0, 0); err != nil {
		testutil.SkipIfNoDecode(t, err)
		t.Fatal(err)
	}
	for _, f := range unsupportedPixelFormats {
		f := f
		// Requested by option, into RGB8 destinations.
		for name, read := range formatReads(t, s, &f, decoder.RGB8) {
			if _, err := read(); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
				t.Errorf("%s WithFormat(%v): err = %v, want ErrUnsupportedPixelFormat", name, f, err)
			}
		}
		// Requested by the destination's Format, with no option.
		for name, read := range formatReads(t, s, nil, f) {
			if !strings.Contains(name, "Into") {
				continue
			}
			if _, err := read(); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
				t.Errorf("%s into a %v dst: err = %v, want ErrUnsupportedPixelFormat", name, f, err)
			}
		}
	}
}

// TestPixelFormatZeroIsRGB8: the zero PixelFormat ("the plane's native
// format") reads exactly as RGB8 on every path — no option, WithFormat of
// the zero value, and Into destinations whose Format is zero (filled in as
// RGB8) — and no returned image carries the zero value.
func TestPixelFormatZeroIsRGB8(t *testing.T) {
	s := openSmallSVS(t)
	if _, err := mustLevel(t, s, 0).DecodedTile(0, 0); err != nil {
		testutil.SkipIfNoDecode(t, err)
		t.Fatal(err)
	}
	zero, rgb8 := decoder.PixelFormat{}, decoder.RGB8
	want := map[string]*decoder.Image{}
	for name, read := range formatReads(t, s, &rgb8, decoder.RGB8) {
		img, err := read()
		if err != nil {
			t.Fatalf("%s WithFormat(RGB8): %v", name, err)
		}
		if img.Format != decoder.RGB8 {
			t.Fatalf("%s WithFormat(RGB8): Format %v", name, img.Format)
		}
		want[name] = img
	}
	for _, c := range []struct {
		label      string
		format     *decoder.PixelFormat
		intoFormat decoder.PixelFormat
	}{
		{"no option", nil, decoder.RGB8},
		{"WithFormat(zero)", &zero, decoder.RGB8},
		{"zero-Format dst", nil, zero},
		{"WithFormat(zero), zero-Format dst", &zero, zero},
	} {
		for name, read := range formatReads(t, s, c.format, c.intoFormat) {
			img, err := read()
			if err != nil {
				t.Errorf("%s (%s): %v", name, c.label, err)
				continue
			}
			w := want[name]
			if img.Format != decoder.RGB8 {
				t.Errorf("%s (%s): Format %v, want RGB8", name, c.label, img.Format)
			}
			if img.Width != w.Width || img.Height != w.Height || img.Stride != w.Stride || !bytes.Equal(img.Pix, w.Pix) {
				t.Errorf("%s (%s): pixels differ from WithFormat(RGB8)", name, c.label)
			}
		}
	}
}

// TestPixelFormatCodecZeroIsRGB8: a codec asked for the zero format decodes
// exactly as asked for RGB8, and refuses a format it can't produce.
func TestPixelFormatCodecZeroIsRGB8(t *testing.T) {
	s := openSmallSVS(t)
	lvl := mustLevel(t, s, 0)
	raw, err := lvl.Tile(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	fac, ok := decoder.GetByCompressionTag(wsireader.CompressionToTIFFTag(lvl.Compression))
	if !ok {
		t.Skipf("no decoder for %v", lvl.Compression)
	}
	dec := fac.New()
	defer dec.Close()
	rgb, err := dec.Decode(raw, decoder.DecodeOptions{Format: decoder.RGB8})
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	zero, err := dec.Decode(raw, decoder.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if zero.Format != decoder.RGB8 || !bytes.Equal(zero.Pix, rgb.Pix) {
		t.Errorf("zero format: Format %v, pixels equal %v; want RGB8, true", zero.Format, bytes.Equal(zero.Pix, rgb.Pix))
	}
	dst := &decoder.Image{Width: rgb.Width, Height: rgb.Height, Stride: rgb.Stride, Pix: make([]byte, len(rgb.Pix))}
	if _, err := dec.Decode(raw, decoder.DecodeOptions{Dst: dst}); err != nil {
		t.Fatal(err)
	}
	if dst.Format != decoder.RGB8 || !bytes.Equal(dst.Pix, rgb.Pix) {
		t.Errorf("zero-Format Dst: Format %v, pixels equal %v; want RGB8, true", dst.Format, bytes.Equal(dst.Pix, rgb.Pix))
	}
	for _, f := range unsupportedPixelFormats {
		if _, err := dec.Decode(raw, decoder.DecodeOptions{Format: f}); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
			t.Errorf("Decode Format %v: err = %v, want ErrUnsupportedPixelFormat", f, err)
		}
	}
}
