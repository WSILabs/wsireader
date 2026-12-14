package wsireader

import (
	"bytes"
	"errors"
	"sync"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// halveHook is a stub ICC -> sRGB transform: it halves every color byte
// (alpha untouched) and records which profiles it built transforms for
// and how many it freed. A profile starting with "bad" is rejected.
type halveHook struct {
	mu    sync.Mutex
	built []string
	freed int
}

func (h *halveHook) hook(profile []byte, rgba bool) (func([]byte, int, int, int), func(), bool) {
	if bytes.HasPrefix(profile, []byte("bad")) {
		return nil, nil, false
	}
	h.mu.Lock()
	h.built = append(h.built, string(profile))
	h.mu.Unlock()
	bpp := 3
	if rgba {
		bpp = 4
	}
	apply := func(pix []byte, w, ht, stride int) {
		for y := 0; y < ht; y++ {
			row := pix[y*stride : y*stride+w*bpp]
			for i := range row {
				if bpp == 4 && i%4 == 3 {
					continue
				}
				row[i] /= 2
			}
		}
	}
	free := func() {
		h.mu.Lock()
		h.freed++
		h.mu.Unlock()
	}
	return apply, free, true
}

func (h *halveHook) builds() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.built...)
}

// withHook installs fn as the transform hook for the test.
func withHook(t *testing.T, fn func([]byte, bool) (func([]byte, int, int, int), func(), bool)) {
	t.Helper()
	prev := srgbHook
	srgbHook = fn
	t.Cleanup(func() { srgbHook = prev })
}

// fakeAssoc is a synthetic associated image decoding to a uniform fill.
type fakeAssoc struct {
	fill byte
	tags TIFFTags // non-nil: reported by TIFFTags
}

func (a *fakeAssoc) Type() AssociatedType     { return AssociatedLabel }
func (a *fakeAssoc) Size() Size               { return Size{W: 8, H: 4} }
func (a *fakeAssoc) Compression() Compression { return CompressionNone }
func (a *fakeAssoc) Bytes() ([]byte, error)   { return nil, nil }
func (a *fakeAssoc) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	f := opts.Format
	if f == 0 {
		f = decoder.PixelFormatRGB
	}
	img := decoder.NewImageFormat(8, 4, f)
	for i := range img.Pix {
		img.Pix[i] = a.fill
	}
	return img, nil
}
func (a *fakeAssoc) Encoding() (AssociatedEncoding, bool) { return AssociatedEncoding{}, false }
func (a *fakeAssoc) TIFFTags() (TIFFTags, bool)           { return a.tags, a.tags != nil }
func (a *fakeAssoc) IFDOffset() (int64, bool)             { return 0, false }

// profiledAssoc is a fakeAssoc carrying its own profile (like DICOM).
type profiledAssoc struct {
	fakeAssoc
	icc []byte
}

func (a *profiledAssoc) ICCProfile() []byte { return a.icc }

// slideAssoc is a fakeAssoc that reports whether the slide's profile
// describes it (like an Aperio SVS thumbnail).
type slideAssoc struct {
	fakeAssoc
	slide bool
}

func (a *slideAssoc) SlideColor() bool { return a.slide }

// profiledReader is a knownPixelReader slide with an ICC profile,
// associated images and an MPP.
type profiledReader struct {
	*knownPixelReader
	icc   []byte
	assoc []AssociatedImage
}

func (r *profiledReader) ICCProfile() []byte { return r.icc }

// Pyramids / Level: an uncompressed level, so scaled reads take the plain
// decoded-tile path rather than the codec-scaling strip path.
func (r *profiledReader) Pyramids() []Pyramid {
	l, _ := r.Level(0, 0)
	return []Pyramid{{Levels: []Level{l}}}
}
func (r *profiledReader) Level(image, level int) (Level, error) {
	l, err := r.knownPixelReader.Level(image, level)
	l.Compression = CompressionNone
	l.Downsample = 1
	return l, err
}
func (r *profiledReader) AssociatedImages() []AssociatedImage { return r.assoc }
func (r *profiledReader) Metadata() Metadata {
	return Metadata{MPP: MPP{X: 10, Y: 10}}
}

func newProfiledSlide(icc []byte, assoc ...AssociatedImage) *Slide {
	return &Slide{r: &profiledReader{
		knownPixelReader: &knownPixelReader{
			levelSize: Size{W: 1024, H: 1024},
			tileSize:  Size{W: 256, H: 256},
			fill:      0x42,
		},
		icc:   icc,
		assoc: assoc,
	}}
}

func TestAssociatedColorSource(t *testing.T) {
	s := newProfiledSlide([]byte("slide-profile"))
	defer s.Close()
	for _, c := range []struct {
		name string
		a    AssociatedImage
		want ColorSource
		icc  string
	}{
		{"nil", nil, ColorSourceUnknown, ""},
		{"no profile", &fakeAssoc{}, ColorSourceNone, ""},
		{"own profile", &profiledAssoc{icc: []byte("label-profile")}, ColorSourceOwn, "label-profile"},
		{"ICCProfiler with empty profile", &profiledAssoc{}, ColorSourceNone, ""},
		{"TIFF tag 34675", &fakeAssoc{tags: TIFFTags{{Number: 34675, Raw: []byte("tiff-profile")}}}, ColorSourceOwn, "tiff-profile"},
		{"TIFF tags without 34675", &fakeAssoc{tags: TIFFTags{{Number: 256, Raw: []byte{1, 0}}}}, ColorSourceNone, ""},
		{"SlideColorer true", &slideAssoc{slide: true}, ColorSourceSlide, "slide-profile"},
		{"SlideColorer false", &slideAssoc{}, ColorSourceNone, ""},
		{"own TIFF profile wins over SlideColorer", &slideAssoc{fakeAssoc: fakeAssoc{tags: TIFFTags{{Number: 34675, Raw: []byte("tiff-profile")}}}, slide: true}, ColorSourceOwn, "tiff-profile"},
	} {
		src, icc := s.AssociatedColor(c.a)
		if src != c.want || string(icc) != c.icc {
			t.Errorf("%s: AssociatedColor = %v, %q; want %v, %q", c.name, src, icc, c.want, c.icc)
		}
	}
	// On a slide without a profile, SLIDE still names the source; no
	// profile comes back, so nothing is converted.
	bare := newProfiledSlide(nil)
	defer bare.Close()
	if src, icc := bare.AssociatedColor(&slideAssoc{slide: true}); src != ColorSourceSlide || icc != nil {
		t.Errorf("profileless slide: AssociatedColor = %v, %q; want slide, nil", src, icc)
	}
	if ColorSourceOwn.String() != "own" || ColorSourceNone.String() != "none" ||
		ColorSourceSlide.String() != "slide" || ColorSourceUnknown.String() != "unknown" {
		t.Error("ColorSource.String")
	}
}

// An associated image without its own profile is returned unconverted
// under WithSRGB, byte-identical to a.Decode, even though the slide has a
// profile; the slide's profile is never used for it.
func TestDecodeAssociatedUnmanaged(t *testing.T) {
	h := &halveHook{}
	withHook(t, h.hook)
	a := &fakeAssoc{fill: 0x80}
	s := newProfiledSlide([]byte("slide-profile"), a)
	defer s.Close()
	for _, f := range []decoder.PixelFormat{decoder.PixelFormatRGB, decoder.PixelFormatRGBA} {
		plain, err := a.Decode(decoder.DecodeOptions{Format: f})
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.DecodeAssociated(a, WithFormat(f), WithSRGB())
		if err != nil {
			t.Fatal(err)
		}
		if got.ColorManaged || !bytes.Equal(got.Pix, plain.Pix) || got.Format != f {
			t.Errorf("format %d: unmanaged associated image changed (ColorManaged %v)", f, got.ColorManaged)
		}
	}
	if err := s.CheckAssociatedSRGB(a); err != nil {
		t.Errorf("CheckAssociatedSRGB = %v", err)
	}
	if b := h.builds(); len(b) != 0 {
		t.Errorf("transforms built for an unmanaged associated image: %q", b)
	}
}

// A slide profile that can't be applied fails pyramid reads but no longer
// fails an associated image without its own profile.
func TestDecodeAssociatedUnusableSlideProfile(t *testing.T) {
	for _, c := range []struct {
		name string
		hook func([]byte, bool) (func([]byte, int, int, int), func(), bool)
		want error
	}{
		{"no color management", nil, ErrColorManagementUnavailable},
		{"unusable", (&halveHook{}).hook, ErrICCProfileUnusable},
	} {
		t.Run(c.name, func(t *testing.T) {
			withHook(t, c.hook)
			a := &fakeAssoc{fill: 0x80}
			s := newProfiledSlide([]byte("bad-slide-profile"), a)
			defer s.Close()
			if err := s.CheckSRGB(); !errors.Is(err, c.want) {
				t.Fatalf("CheckSRGB = %v, want %v", err, c.want)
			}
			if err := s.CheckAssociatedSRGB(a); err != nil {
				t.Errorf("CheckAssociatedSRGB = %v, want nil", err)
			}
			img, err := s.DecodeAssociated(a, WithSRGB())
			if err != nil {
				t.Fatalf("DecodeAssociated = %v", err)
			}
			if img.ColorManaged || img.Pix[0] != 0x80 {
				t.Error("unmanaged associated image converted")
			}
		})
	}
}

// An associated image with its own profile is converted with that
// profile, not the slide's.
func TestDecodeAssociatedOwnProfile(t *testing.T) {
	h := &halveHook{}
	withHook(t, h.hook)
	a := &profiledAssoc{fakeAssoc: fakeAssoc{fill: 0x80}, icc: []byte("label-profile")}
	s := newProfiledSlide([]byte("slide-profile"), a)
	defer s.Close()
	for _, f := range []decoder.PixelFormat{decoder.PixelFormatRGB, decoder.PixelFormatRGBA} {
		img, err := s.DecodeAssociated(a, WithFormat(f), WithSRGB())
		if err != nil {
			t.Fatal(err)
		}
		if !img.ColorManaged {
			t.Fatalf("format %d: ColorManaged not set", f)
		}
		for i, b := range img.Pix {
			want := byte(0x40)
			if f == decoder.PixelFormatRGBA && i%4 == 3 {
				want = 0x80
			}
			if b != want {
				t.Fatalf("format %d: byte %d = %#x, want %#x", f, i, b, want)
			}
		}
	}
	// Without WithSRGB nothing is converted.
	img, err := s.DecodeAssociated(a)
	if err != nil {
		t.Fatal(err)
	}
	if img.ColorManaged || img.Pix[0] != 0x80 {
		t.Error("DecodeAssociated without WithSRGB converted")
	}
	if b := h.builds(); len(b) != 1 || b[0] != "label-profile" {
		t.Errorf("built transforms for %q, want the label's profile once, for RGB and RGBA (#53)", b)
	}
}

// An image built from the pyramid (SlideColorer) is converted with the
// slide's profile, sharing the pyramid's transform; on a slide without a
// profile it is returned as decoded; a slide profile that can't be applied
// fails it like a pyramid read.
func TestDecodeAssociatedSlideColor(t *testing.T) {
	h := &halveHook{}
	withHook(t, h.hook)
	a := &slideAssoc{fakeAssoc: fakeAssoc{fill: 0x80}, slide: true}
	s := newProfiledSlide([]byte("slide-profile"), a)
	defer s.Close()
	for _, f := range []decoder.PixelFormat{decoder.PixelFormatRGB, decoder.PixelFormatRGBA} {
		img, err := s.DecodeAssociated(a, WithFormat(f), WithSRGB())
		if err != nil {
			t.Fatal(err)
		}
		if !img.ColorManaged {
			t.Fatalf("format %d: ColorManaged not set", f)
		}
		for i, b := range img.Pix {
			want := byte(0x40)
			if f == decoder.PixelFormatRGBA && i%4 == 3 {
				want = 0x80
			}
			if b != want {
				t.Fatalf("format %d: byte %d = %#x, want %#x", f, i, b, want)
			}
		}
	}
	if !s.ToSRGB(decoder.NewImageFormat(2, 2, decoder.PixelFormatRGB)) {
		t.Fatal("ToSRGB not applied")
	}
	if b := h.builds(); len(b) != 1 || b[0] != "slide-profile" {
		t.Errorf("built transforms for %q, want the slide's once, shared with the pyramid", b)
	}

	bare := newProfiledSlide(nil, a)
	defer bare.Close()
	img, err := bare.DecodeAssociated(a, WithSRGB())
	if err != nil {
		t.Fatal(err)
	}
	if img.ColorManaged || img.Pix[0] != 0x80 {
		t.Error("profileless slide: SLIDE image converted")
	}

	bad := newProfiledSlide([]byte("bad-slide-profile"), a)
	defer bad.Close()
	if err := bad.CheckAssociatedSRGB(a); !errors.Is(err, ErrICCProfileUnusable) {
		t.Errorf("CheckAssociatedSRGB with an unusable slide profile = %v", err)
	}
	if _, err := bad.DecodeAssociated(a, WithSRGB()); !errors.Is(err, ErrICCProfileUnusable) {
		t.Errorf("DecodeAssociated with an unusable slide profile = %v", err)
	}
}

// An own profile that can't be applied fails like the slide rule.
func TestDecodeAssociatedOwnProfileNotApplied(t *testing.T) {
	for _, c := range []struct {
		name string
		hook func([]byte, bool) (func([]byte, int, int, int), func(), bool)
		icc  string
		want error
	}{
		{"no color management", nil, "label-profile", ErrColorManagementUnavailable},
		{"unusable", (&halveHook{}).hook, "bad-label-profile", ErrICCProfileUnusable},
	} {
		t.Run(c.name, func(t *testing.T) {
			withHook(t, c.hook)
			a := &profiledAssoc{icc: []byte(c.icc)}
			s := newProfiledSlide(nil, a)
			defer s.Close()
			if err := s.CheckSRGB(); err != nil {
				t.Fatalf("CheckSRGB of an untagged slide = %v", err)
			}
			if err := s.CheckAssociatedSRGB(a); !errors.Is(err, c.want) {
				t.Errorf("CheckAssociatedSRGB = %v, want %v", err, c.want)
			}
			if _, err := s.DecodeAssociated(a, WithSRGB()); !errors.Is(err, c.want) {
				t.Errorf("DecodeAssociated = %v, want %v", err, c.want)
			}
			if _, err := s.DecodeAssociated(a); err != nil {
				t.Errorf("DecodeAssociated without WithSRGB = %v", err)
			}
		})
	}
}

// Images whose profiles have the same bytes share one transform per pixel
// format; Close frees each transform once.
func TestColorTransformsSharedByProfile(t *testing.T) {
	h := &halveHook{}
	withHook(t, h.hook)
	a1 := &profiledAssoc{fakeAssoc: fakeAssoc{fill: 0x80}, icc: []byte("same-profile")}
	a2 := &profiledAssoc{fakeAssoc: fakeAssoc{fill: 0x80}, icc: []byte("same-profile")}
	a3 := &profiledAssoc{fakeAssoc: fakeAssoc{fill: 0x80}, icc: []byte("other-profile")}
	s := newProfiledSlide([]byte("same-profile"), a1, a2, a3)
	if err := s.CheckSRGB(); err != nil {
		t.Fatal(err)
	}
	img := decoder.NewImageFormat(2, 2, decoder.PixelFormatRGB)
	if !s.ToSRGB(img) {
		t.Fatal("ToSRGB not applied")
	}
	for _, a := range []AssociatedImage{a1, a2, a3, a1} {
		if _, err := s.DecodeAssociated(a, WithSRGB()); err != nil {
			t.Fatal(err)
		}
	}
	if b := h.builds(); len(b) != 2 || b[0] != "same-profile" || b[1] != "other-profile" {
		t.Errorf("built transforms for %q, want one per distinct profile", b)
	}
	s.Close()
	if h.freed != 2 {
		t.Errorf("Close freed %d transforms, want 2", h.freed)
	}
}

// RenderMacro converts only the tissue: the white background stays 255.
func TestRenderMacroSRGBBackground(t *testing.T) {
	h := &halveHook{}
	withHook(t, h.hook)
	s := newProfiledSlide([]byte("slide-profile"))
	defer s.Close()
	for _, f := range []decoder.PixelFormat{decoder.PixelFormatRGB, decoder.PixelFormatRGBA} {
		img, err := s.RenderMacro(Size{W: 500}, WithFormat(f), WithSRGB())
		if err != nil {
			t.Fatal(err)
		}
		if !img.ColorManaged {
			t.Fatal("ColorManaged not set")
		}
		bpp := 3
		if f == decoder.PixelFormatRGBA {
			bpp = 4
		}
		px := func(x, y int) []byte { o := y*img.Stride + x*bpp; return img.Pix[o : o+bpp] }
		for _, p := range [][2]int{{0, 0}, {img.Width - 1, 0}, {0, img.Height - 1}, {img.Width - 1, img.Height - 1}} {
			for i, b := range px(p[0], p[1]) {
				if b != 0xFF {
					t.Errorf("format %d: background (%d,%d) byte %d = %#x, want 0xff", f, p[0], p[1], i, b)
				}
			}
		}
		// The tissue (1024 px at 10 µm = 10.24 mm, centered) is converted once.
		if c := px(img.Width/2, img.Height/2); c[0] != 0x21 || c[1] != 0x21 || c[2] != 0x21 {
			t.Errorf("format %d: tissue = %v, want 0x21 (0x42 converted once)", f, c)
		}
	}
	// Without WithSRGB nothing is converted.
	img, err := s.RenderMacro(Size{W: 500})
	if err != nil {
		t.Fatal(err)
	}
	if img.ColorManaged || img.Pix[(img.Height/2)*img.Stride+(img.Width/2)*3] != 0x42 {
		t.Error("RenderMacro without WithSRGB converted")
	}
}
