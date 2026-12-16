package wsireader_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestBrightfieldThumbnailIsPlaneRender: on local brightfield samples, the
// slide and pyramid thumbnails are exactly the nominal plane's thumbnail
// (composites are for channel pyramids only). Fixture-gated.
func TestBrightfieldThumbnailIsPlaneRender(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	for _, rel := range []string{
		"svs/CMU-1-Small-Region.svs",
		"ndpi/CMU-1.ndpi",
		"bif/Ventana-1.bif",
		"ome-tiff/CMU-1-Small-Region.ome.tiff",
		"generic-tiff/CMU-1-Small-Region.stripped.tiff",
		"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff",
		"philips-tiff/Philips-4.tiff",
		"mrxs/CMU-1-Saved-1_16.mrxs",
		"dicom/Leica-4",
	} {
		t.Run(rel, func(t *testing.T) {
			path := filepath.Join(dir, filepath.FromSlash(rel))
			if _, err := os.Stat(path); err != nil {
				t.Skip("not present")
			}
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatalf("OpenFile: %v", err)
			}
			defer s.Close()
			bounds := wsireader.Size{W: 200, H: 200}
			for _, opts := range [][]wsireader.DecodeOption{nil, {wsireader.WithFormat(decoder.RGBA8)}} {
				want, err := s.Default().RenderThumbnail(bounds, opts...)
				testutil.SkipIfNoDecode(t, err)
				if err != nil {
					t.Fatal(err)
				}
				got, err := s.RenderThumbnail(bounds, opts...)
				if err != nil || got.Format != want.Format || got.Width != want.Width || got.Height != want.Height || !bytes.Equal(got.Pix, want.Pix) {
					t.Errorf("Slide.RenderThumbnail differs from the plane render (%v)", err)
				}
				for i, pyr := range s.Pyramids() {
					pl, err := pyr.Plane(0, pyr.NominalFocalPlane)
					if err != nil {
						t.Fatal(err)
					}
					if len(pyr.Channels) != 1 || pl.Format() != decoder.RGB8 {
						t.Fatalf("pyramid %d: %d channels, %v; not brightfield", i, len(pyr.Channels), pl.Format())
					}
					want, err := pl.RenderThumbnail(bounds, opts...)
					if err != nil {
						t.Fatal(err)
					}
					got, err := pyr.RenderThumbnail(bounds, opts...)
					if err != nil || !bytes.Equal(got.Pix, want.Pix) {
						t.Errorf("pyramid %d: RenderThumbnail differs from the plane render (%v)", i, err)
					}
				}
			}
		})
	}
}
