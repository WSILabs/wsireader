package wsireader_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// Ventana-1.bif has a slide ICC profile but its associated images carry
// none: WithSRGB leaves them exactly as decoded (in any build, since no
// profile is applied), while RenderThumbnail, from the pyramid, converts.
func TestDecodeAssociatedSlideProfileNotApplied(t *testing.T) {
	s := openWithProfile(t)
	assoc := s.AssociatedImages()
	if len(assoc) == 0 {
		t.Fatal("Ventana-1.bif: no associated images")
	}
	for _, a := range assoc {
		t.Run(string(a.Type()), func(t *testing.T) {
			if src, icc := s.AssociatedColor(a); src != wsireader.ColorSourceNone || icc != nil {
				t.Fatalf("AssociatedColor = %v, %d bytes; want none", src, len(icc))
			}
			if err := s.CheckAssociatedSRGB(a); err != nil {
				t.Errorf("CheckAssociatedSRGB = %v", err)
			}
			plain, err := a.Decode(decoder.DecodeOptions{Format: decoder.PixelFormatRGB})
			testutil.SkipIfNoDecode(t, err)
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.DecodeAssociated(a, wsireader.WithSRGB())
			if err != nil {
				t.Fatal(err)
			}
			if got.ColorManaged || !bytes.Equal(got.Pix, plain.Pix) {
				t.Errorf("WithSRGB changed an associated image without its own profile (ColorManaged %v)", got.ColorManaged)
			}
		})
	}
	thumb, err := s.RenderThumbnail(wsireader.Size{W: 64}, wsireader.WithSRGB())
	if !wantColorManagement {
		if !errors.Is(err, wsireader.ErrColorManagementUnavailable) {
			t.Errorf("RenderThumbnail + WithSRGB without lcms2 = %v", err)
		}
		return
	}
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	if !thumb.ColorManaged {
		t.Error("RenderThumbnail + WithSRGB: ColorManaged not set")
	}
}

// scan_621_grundium_dicom's label, overview and thumbnail instances each
// carry their own ICC profile: WithSRGB converts each with it.
func TestDecodeAssociatedDICOMOwnProfile(t *testing.T) {
	s, err := wsireader.OpenFile(crossFixture(t, "dicom/scan_621_grundium_dicom"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	assoc := s.AssociatedImages()
	if len(assoc) != 3 {
		t.Fatalf("%d associated images, want 3", len(assoc))
	}
	for _, a := range assoc {
		t.Run(string(a.Type()), func(t *testing.T) {
			src, icc := s.AssociatedColor(a)
			if src != wsireader.ColorSourceOwn || len(icc) == 0 {
				t.Fatalf("AssociatedColor = %v, %d bytes; want own", src, len(icc))
			}
			if !wantColorManagement {
				if err := s.CheckAssociatedSRGB(a); !errors.Is(err, wsireader.ErrColorManagementUnavailable) {
					t.Errorf("CheckAssociatedSRGB = %v, want ErrColorManagementUnavailable", err)
				}
				if _, err := s.DecodeAssociated(a, wsireader.WithSRGB()); !errors.Is(err, wsireader.ErrColorManagementUnavailable) {
					t.Errorf("DecodeAssociated + WithSRGB = %v, want ErrColorManagementUnavailable", err)
				}
				return
			}
			if err := s.CheckAssociatedSRGB(a); err != nil {
				t.Fatalf("CheckAssociatedSRGB = %v", err)
			}
			plain, err := s.DecodeAssociated(a)
			testutil.SkipIfNoDecode(t, err)
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.DecodeAssociated(a, wsireader.WithSRGB())
			if err != nil {
				t.Fatal(err)
			}
			if !got.ColorManaged || plain.ColorManaged {
				t.Fatalf("ColorManaged = %v (plain %v), want true (false)", got.ColorManaged, plain.ColorManaged)
			}
			if bytes.Equal(got.Pix, plain.Pix) {
				t.Error("WithSRGB left every pixel unchanged")
			}
			// The fixture's instances share the pyramid's profile, so the
			// result equals ToSRGB on the plain decode.
			if bytes.Equal(icc, s.ICCProfile()) {
				want := cloneImage(plain)
				if !s.ToSRGB(want) || !bytes.Equal(want.Pix, got.Pix) {
					t.Error("DecodeAssociated + WithSRGB differs from ToSRGB with the identical slide profile")
				}
			}
		})
	}
}

// An Aperio SVS thumbnail is built from the pyramid (#53, measured; see
// svs.thumbnailFromPyramid): the slide's profile describes it, and WithSRGB
// converts it exactly as ToSRGB converts pyramid pixels. Its label and
// overview come from cameras and stay unconverted. CMU-1-Small-Region has
// no profile: its thumbnail is SLIDE with nothing to apply.
func TestSVSThumbnailSlideColor(t *testing.T) {
	for _, rel := range []string{"svs/CMU-2.svs", "svs/CMU-1-Small-Region.svs"} {
		t.Run(rel, func(t *testing.T) {
			s, err := wsireader.OpenFile(crossFixture(t, rel)) // t.Skip if missing
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			slideICC := s.ICCProfile()
			seen := false
			for _, a := range s.AssociatedImages() {
				src, icc := s.AssociatedColor(a)
				if a.Type() != wsireader.AssociatedThumbnail {
					if src != wsireader.ColorSourceNone {
						t.Errorf("%s: AssociatedColor = %v, want none", a.Type(), src)
					}
					continue
				}
				seen = true
				if src != wsireader.ColorSourceSlide || !bytes.Equal(icc, slideICC) {
					t.Fatalf("thumbnail: AssociatedColor = %v, %d bytes; want slide, the slide's %d", src, len(icc), len(slideICC))
				}
				plain, err := a.Decode(decoder.DecodeOptions{Format: decoder.PixelFormatRGB})
				testutil.SkipIfNoDecode(t, err)
				if err != nil {
					t.Fatal(err)
				}
				got, err := s.DecodeAssociated(a, wsireader.WithSRGB())
				if len(slideICC) > 0 && !wantColorManagement {
					if !errors.Is(err, wsireader.ErrColorManagementUnavailable) {
						t.Errorf("DecodeAssociated + WithSRGB without lcms2 = %v", err)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				want := cloneImage(plain)
				converted := s.ToSRGB(want)
				if got.ColorManaged != converted || converted != (len(slideICC) > 0) || !bytes.Equal(got.Pix, want.Pix) {
					t.Errorf("thumbnail + WithSRGB: ColorManaged %v, want %v; pixels equal to ToSRGB: %v",
						got.ColorManaged, converted, bytes.Equal(got.Pix, want.Pix))
				}
			}
			if !seen {
				t.Fatal("no thumbnail")
			}
		})
	}
}
