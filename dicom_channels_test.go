package wsireader_test

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// levelHash is the sha256 of a level read whole as a region, in the plane's
// native format.
func levelHash(t *testing.T, l *wsireader.Level) (string, decoder.PixelFormat) {
	t.Helper()
	img, err := l.ReadRegion(wsireader.Region{Size: l.Size})
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	bpp := img.Format.BytesPerPixel()
	for y := 0; y < img.Height; y++ {
		h.Write(img.Pix[y*img.Stride : y*img.Stride+img.Width*bpp])
	}
	return hex.EncodeToString(h.Sum(nil)), img.Format
}

// TestDICOMChannelPlanes: IDC fluorescence series (wsi-fixtures v11/v14)
// open as one plane per optical path, ordered by Optical Path Identifier as
// numbers (#42 step 4). The pinned whole-level reads match wsidicom 0.38 and
// frames assembled with pydicom, byte for byte (every channel and level of
// each series was compared; these are a sample).
func TestDICOMChannelPlanes(t *testing.T) {
	for _, tc := range []struct {
		dir      string
		channels int
		bits     int
		native   decoder.PixelFormat
		comp     wsireader.Compression
		levels   []wsireader.Size
		names    map[int]string
		reads    []struct {
			c, level int
			want     string
		}
	}{
		{
			dir: "dicom/IDC-HTAN-OHSU", channels: 12, bits: 8, native: decoder.Gray8, comp: wsireader.CompressionNone,
			levels: []wsireader.Size{{W: 3582, H: 1932}, {W: 1791, H: 966}, {W: 895, H: 483}, {W: 447, H: 241}, {W: 223, H: 120}},
			names:  map[int]string{0: "NUCLEI", 11: "CD45"},
			reads: []struct {
				c, level int
				want     string
			}{
				{0, 0, "37e91cf9785d91f480dad0393ee5a944c273a2c08adf38c516e5a7c92bf48004"},
				{0, 4, "2df86b96dea02ca59b5df8bf7a38136db89806fff986e77f8d15ee936deb0de0"},
				{5, 0, "1877153ae9287ed581468ee8d6e27ef634106a6e4d56397be2b4eea10c476d69"},
				{5, 4, "75a284c32d344a9ebd8c74b50a857b3ee0192352b4596aa4a1bc67f88c8ce602"},
				{11, 0, "84157d94ec1924d41cdac14b3552df102996a501507bad72304a6f97e2240582"},
				{11, 4, "62267ffd0ed3aded39878d9e7c05fb673f9635b9ebb7973d27876697e78da66c"},
			},
		},
		{
			// Optical paths 11 … 48 with gaps: channel 0 is path "11",
			// channel 13 path "28", channel 24 path "45", channel 26 path "48".
			dir: "dicom/IDC-HTAN-WUSTL", channels: 27, bits: 16, native: decoder.Gray16, comp: wsireader.CompressionNone,
			levels: []wsireader.Size{{W: 84, H: 54}},
			names:  map[int]string{0: "SMA", 13: "CD68", 24: "Histone H3", 26: "DNA"},
			reads: []struct {
				c, level int
				want     string
			}{
				{0, 0, "cc6b4dd425d693e80058dc41c634fd364f8a226156f4f940f5d4d00eda7df333"},
				{13, 0, "a837cd4d88c7492eea20012949920f94721ed1e9984e04b32e33303f8d01d66e"},
				{24, 0, "26ad83bd9217f509b33c9b3e220535b104772c9739f787ac8ae13c72259bad55"},
				{26, 0, "3dc61b04fd99f9476d047ffaa91ce9ffa7bec8b8ce911d7a1eb96ed1f01eb9e3"},
			},
		},
		{
			// The coarsest level of a 40-channel CyCIF series, JPEG 2000
			// lossless; paths "0" … "39".
			dir: "dicom/IDC-HTAN-TNP-SARDANA", channels: 40, bits: 16, native: decoder.Gray16, comp: wsireader.CompressionJP2K,
			levels: []wsireader.Size{{W: 817, H: 848}},
			names:  map[int]string{0: "DNA", 37: "PCNA"},
			reads: []struct {
				c, level int
				want     string
			}{
				{0, 0, "e451264b0555df955a4ebfaab833190375acee597d2ce6439d72035e311014cd"},
				{1, 0, "ecefc9754b53425eed7132408def3abc55b5e3377a8d30d13bf407c079c9eb47"},
				{17, 0, "21781dd8daf8ef7a6a0af135b8e31f22e4e0d8cf71f62beda71d4fb3968b4c80"},
				{39, 0, "6c16fb959fc8655e95366967b8b9fc8eed3fde5226b926afd323c2aa4d33b2ef"},
			},
		},
	} {
		t.Run(tc.dir, func(t *testing.T) {
			s, err := wsireader.OpenFile(crossFixture(t, tc.dir))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			pyr, err := s.Pyramid(0)
			if err != nil {
				t.Fatal(err)
			}
			if len(pyr.Channels) != tc.channels || len(pyr.Planes) != tc.channels || len(pyr.FocalPlanes) != 1 {
				t.Fatalf("%d channels, %d planes, %d focal planes; want %d, %d, 1", len(pyr.Channels), len(pyr.Planes), len(pyr.FocalPlanes), tc.channels, tc.channels)
			}
			for c, want := range tc.names {
				if ch := pyr.Channels[c]; ch.Name != want || ch.BitsStored != tc.bits || ch.Samples != 1 || ch.Color != nil {
					t.Errorf("channel %d = %+v, want %q, %d bits, no color", c, ch, want, tc.bits)
				}
			}
			for c, p := range pyr.Planes {
				if p.Format() != tc.native || len(p.Levels) != len(tc.levels) {
					t.Fatalf("plane %d: %v, %d levels; want %v, %d", c, p.Format(), len(p.Levels), tc.native, len(tc.levels))
				}
				for i, l := range p.Levels {
					if l.Size != tc.levels[i] || l.Compression != tc.comp {
						t.Errorf("plane %d level %d: %v %v, want %v %v", c, i, l.Size, l.Compression, tc.levels[i], tc.comp)
					}
				}
			}
			if d := s.Default(); d.C != 0 || d.Format() != tc.native {
				t.Errorf("Default: channel %d %v, want channel 0 %v", d.C, d.Format(), tc.native)
			}
			for _, r := range tc.reads {
				l, err := pyr.Planes[r.c].Level(r.level)
				if err != nil {
					t.Fatal(err)
				}
				got, f := levelHash(t, l)
				if f != tc.native || got != r.want {
					t.Errorf("channel %d level %d: %v sha256 %s, want %v %s (wsidicom)", r.c, r.level, f, got, tc.native, r.want)
				}
			}
		})
	}
}

// TestDICOMWUSTLComposite: DisplayDefaults and RenderComposite of a 16-bit
// DICOM series (27 channels, one 84×54 level) match a NumPy reference
// computed from pydicom's frames with the documented math: windows at the
// nearest-rank 0.1st/99.9th percentiles, Min/Max the data range, colors
// from the palette by channel index (the files give none). 27 channels
// make the thumbnail combine as max.
func TestDICOMWUSTLComposite(t *testing.T) {
	s, err := wsireader.OpenFile(crossFixture(t, "dicom/IDC-HTAN-WUSTL"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pyr, err := s.Pyramid(0)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := pyr.DisplayDefaults(0)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	palette := []wsireader.RGB{{B: 255}, {G: 255}, {R: 255}, {G: 255, B: 255}, {R: 255, B: 255}, {R: 255, G: 255}, {R: 255, G: 255, B: 255}}
	// {channel, Start, End, Min, Max}, from the NumPy reference.
	want := [][5]float64{
		{0, 0, 2, 0, 3}, {1, 0, 6, 0, 7}, {2, 0, 4, 0, 6}, {3, 0, 25, 0, 48}, {4, 0, 43, 0, 88},
		{5, 0, 10, 0, 17}, {6, 0, 6, 0, 7}, {7, 0, 10, 0, 14}, {8, 0, 4, 0, 20}, {9, 0, 8, 0, 9},
		{10, 0, 12, 0, 17}, {11, 0, 5, 0, 7}, {12, 0, 14, 0, 25}, {13, 0, 927, 0, 2227}, {14, 0, 4, 0, 4},
		{15, 0, 2, 0, 3}, {16, 0, 3, 0, 4}, {17, 0, 7, 0, 8}, {18, 0, 97, 0, 146}, {19, 0, 34, 0, 38},
		{20, 0, 8, 0, 10}, {21, 0, 2, 0, 4}, {22, 0, 3, 0, 5}, {23, 0, 44, 0, 56}, {24, 0, 1301, 0, 1441},
		{25, 0, 2, 0, 4}, {26, 0, 9, 0, 11},
	}
	if len(defs) != len(want) {
		t.Fatalf("DisplayDefaults: %d entries, want %d", len(defs), len(want))
	}
	for c, w := range want {
		exp := wsireader.ChannelDisplay{Channel: c, Color: palette[c%7], Start: w[1], End: w[2], Min: w[3], Max: w[4], Visible: true}
		if defs[c] != exp {
			t.Errorf("DisplayDefaults[%d] = %+v, want %+v", c, defs[c], exp)
		}
	}
	if pyr.ThumbnailCombine() != wsireader.CombineMax {
		t.Errorf("ThumbnailCombine = %v, want max for 27 channels", pyr.ThumbnailCombine())
	}
	src := wsireader.Region{Size: wsireader.Size{W: 84, H: 54}}
	for mode, want := range map[wsireader.Combine]string{
		wsireader.CombineAdd: "2e3a8183bf0ff36bdb1e7cced9cb0970fe25d90963c29638865f5e7eb806e517",
		wsireader.CombineMax: "feeb2266ba1784bbdaa44d8a994d068d6880e2e8b3111273ca2394d7c8ee8e96",
	} {
		img, err := pyr.RenderComposite(0, src, src.Size, defs, mode)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		for y := 0; y < img.Height; y++ {
			h.Write(img.Pix[y*img.Stride : y*img.Stride+3*img.Width])
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != want {
			t.Errorf("RenderComposite %v: sha256 %s, want %s (NumPy reference)", mode, got, want)
		}
	}
}
