package wsireader_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// intoReads are the public reads into a caller's image, each paired with
// the allocating read whose pixels it must match.
type intoRead struct {
	name string
	into func(s *wsireader.Slide, dst *decoder.Image, opts ...wsireader.DecodeOption) error
	want func(s *wsireader.Slide, opts ...wsireader.DecodeOption) (*decoder.Image, error)
	size func(s *wsireader.Slide) (int, int)
}

func intoReads() []intoRead {
	lvl := func(s *wsireader.Slide) *wsireader.Level { l, _ := s.Default().Level(0); return l }
	region := wsireader.Region{Origin: wsireader.Point{X: 100, Y: 50}, Size: wsireader.Size{W: 300, H: 200}}
	return []intoRead{
		{"DecodedTileInto",
			func(s *wsireader.Slide, dst *decoder.Image, o ...wsireader.DecodeOption) error {
				return lvl(s).DecodedTileInto(1, 1, dst, o...)
			},
			func(s *wsireader.Slide, o ...wsireader.DecodeOption) (*decoder.Image, error) {
				return lvl(s).DecodedTile(1, 1, o...)
			},
			func(s *wsireader.Slide) (int, int) { l := lvl(s); return l.TileSize.W, l.TileSize.H }},
		{"ReadRegionInto",
			func(s *wsireader.Slide, dst *decoder.Image, o ...wsireader.DecodeOption) error {
				return lvl(s).ReadRegionInto(region.Origin, dst, o...)
			},
			func(s *wsireader.Slide, o ...wsireader.DecodeOption) (*decoder.Image, error) {
				return lvl(s).ReadRegion(region, o...)
			},
			func(*wsireader.Slide) (int, int) { return region.Size.W, region.Size.H }},
		{"StitchedTileInto",
			func(s *wsireader.Slide, dst *decoder.Image, o ...wsireader.DecodeOption) error {
				return lvl(s).StitchedTileInto(1, 1, dst, o...)
			},
			func(s *wsireader.Slide, o ...wsireader.DecodeOption) (*decoder.Image, error) {
				return lvl(s).StitchedTile(1, 1, o...)
			},
			func(s *wsireader.Slide) (int, int) { l := lvl(s); return l.TileSize.W, l.TileSize.H }},
		{"ReadRegionScaledInto",
			func(s *wsireader.Slide, dst *decoder.Image, o ...wsireader.DecodeOption) error {
				return s.Default().ReadRegionScaledInto(region, dst, o...)
			},
			func(s *wsireader.Slide, o ...wsireader.DecodeOption) (*decoder.Image, error) {
				return s.Default().ReadRegionScaled(region, wsireader.Size{W: 150, H: 100}, o...)
			},
			func(*wsireader.Slide) (int, int) { return 150, 100 }},
	}
}

func openIntoFixture(t *testing.T) *wsireader.Slide {
	t.Helper()
	s, err := wsireader.OpenFile(crossFixture(t, "svs/CMU-1-Small-Region.svs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// TestIntoFollowsDestinationFormat (#69): with no WithFormat, an Into read
// writes the destination's own format. An RGBA8 destination on a JPEG level
// used to get RGB-packed bytes, because the JPEG codec followed the
// requested format (RGB8 by default).
func TestIntoFollowsDestinationFormat(t *testing.T) {
	s := openIntoFixture(t)
	for _, r := range intoReads() {
		t.Run(r.name, func(t *testing.T) {
			want, err := r.want(s, wsireader.WithFormat(decoder.RGBA8))
			testutil.SkipIfNoDecode(t, err)
			if err != nil {
				t.Fatal(err)
			}
			w, h := r.size(s)
			dst := decoder.NewImageFormat(w, h, decoder.RGBA8)
			if err := r.into(s, dst); err != nil {
				t.Fatal(err)
			}
			if dst.Format != decoder.RGBA8 || !bytes.Equal(dst.Pix, want.Pix) {
				t.Errorf("RGBA8 dst without WithFormat: format %v, pixels equal to the RGBA8 read: %v", dst.Format, bytes.Equal(dst.Pix, want.Pix))
			}
			// A zero-format destination still gets the native format.
			wantRGB, _ := r.want(s)
			zero := decoder.NewImageFormat(w, h, decoder.RGB8)
			zero.Format = decoder.PixelFormat{}
			zero.Pix = zero.Pix[:w*h*3]
			if err := r.into(s, zero); err != nil {
				t.Fatal(err)
			}
			if zero.Format != decoder.RGB8 || !bytes.Equal(zero.Pix, wantRGB.Pix) {
				t.Errorf("zero-format dst: format %v, equal to the default read: %v", zero.Format, bytes.Equal(zero.Pix, wantRGB.Pix))
			}
		})
	}
}

// TestIntoRefusesContradictoryFormat (#69): WithFormat that differs from
// the destination's format fails before decoding instead of writing the
// wrong layout.
func TestIntoRefusesContradictoryFormat(t *testing.T) {
	s := openIntoFixture(t)
	for _, r := range intoReads() {
		t.Run(r.name, func(t *testing.T) {
			w, h := r.size(s)
			dst := decoder.NewImageFormat(w, h, decoder.RGBA8)
			err := r.into(s, dst, wsireader.WithFormat(decoder.RGB8))
			if !errors.Is(err, wsireader.ErrFormatMismatch) {
				t.Errorf("RGBA8 dst with WithFormat(RGB8): err = %v, want ErrFormatMismatch", err)
			}
			// Agreeing formats are fine.
			testutil.SkipIfNoDecode(t, r.into(s, dst, wsireader.WithFormat(decoder.RGBA8)))
		})
	}
}
