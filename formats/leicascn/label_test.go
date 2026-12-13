package leicascn

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/jpeg"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestLabel checks the synthesized label (#8): the bottom third of the
// brightfield collection photo at its largest size (1616×4668 on every
// sample). The Leica-1 and Leica-2 hashes are of pixels verified
// bit-identical to the bottom 1556 rows of OpenSlide 4.0.1's "macro" image of
// the same file. OpenSlide can't open Leica-Fluorescence-1; its label was
// checked by eye (the whole printed label, upright).
func TestLabel(t *testing.T) {
	for _, c := range []struct {
		file, sha string
	}{
		{"Leica-1.scn", "aed6806547e76851942052b9d31b579388bcfb00b792466823fabc71f777a374"},
		{"Leica-2.scn", "4e821c471e714de3b647e09d4b9bbbf21c6088068f7557d24db6a60c2c0f828c"},
		{"Leica-Fluorescence-1.scn", "b14053fa28889c7cf6524f46d37f3623010e9dca719139cc21dacbdd215f2d19"},
	} {
		t.Run(c.file, func(t *testing.T) {
			col, tf, f := openSCNTestFile(t, c.file)
			defer f.Close()
			var bright []Image
			for _, im := range col.Images {
				if IsAuxiliary(im, col) && im.IlluminationSource == "brightfield" {
					bright = append(bright, im)
				}
			}
			if len(bright) != 1 {
				t.Fatalf("%d brightfield collection images, want 1", len(bright))
			}
			l, err := newLabelImage(bright[0], tf, tf.ReaderAt())
			if err != nil || l == nil {
				t.Fatalf("newLabelImage: %v, %v", l, err)
			}
			if l.Type() != wsireader.AssociatedLabel || l.Size() != (wsireader.Size{W: 1616, H: 1556}) || l.Compression() != wsireader.CompressionNone {
				t.Errorf("Type %q Size %v Compression %v", l.Type(), l.Size(), l.Compression())
			}
			b, err := l.Bytes()
			testutil.SkipIfNoDecode(t, err)
			if err != nil {
				t.Fatal(err)
			}
			if len(b) != 1616*1556*3 {
				t.Fatalf("Bytes: %d bytes, want %d", len(b), 1616*1556*3)
			}
			sum := sha256.Sum256(b)
			if got := hex.EncodeToString(sum[:]); got != c.sha {
				t.Errorf("label pixels sha256 = %s, want %s", got, c.sha)
			}

			// A downscaled decode is the bottom third of the downscaled photo.
			half, err := l.Decode(decoder.DecodeOptions{Scale: 2, Format: decoder.PixelFormatRGBA})
			if err != nil {
				t.Fatal(err)
			}
			if half.Width != 808 || half.Height != 778 {
				t.Errorf("Scale 2: %d×%d, want 808×778", half.Width, half.Height)
			}
		})
	}
}

// The overview's stored tile is padded to 512×512; Decode returns only the
// image Size reports.
func TestOverviewDecodeIsSize(t *testing.T) {
	col, tf, f := openSCNTestFile(t, "Leica-1.scn")
	defer f.Close()
	a, err := newAssociatedImage(col.Images[0], tf, tf.ReaderAt())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []int{1, 2} {
		img, err := a.Decode(decoder.DecodeOptions{Scale: s, Format: decoder.PixelFormatRGB})
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatal(err)
		}
		if w, h := ceilDiv(101, s), ceilDiv(291, s); img.Width != w || img.Height != h {
			t.Errorf("Scale %d: decoded %d×%d, want %d×%d", s, img.Width, img.Height, w, h)
		}
	}
}
