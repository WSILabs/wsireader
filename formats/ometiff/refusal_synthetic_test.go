package ometiff_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestRefusesWhatGray8CantRead: tiny synthetic OME-TIFFs for two layouts
// step 1 can't read, refused at open with a clear reason instead of opening
// and failing every read.
//   - jpeg-channels.ome.tif: two channels, each 1-sample JPEG tiles. Gray8
//     decodes only from raw codecs so far.
//   - single-gray-raw.ome.tif: one directory, 1 sample, uncompressed. Without
//     channel information it would be taken as RGB.
func TestRefusesWhatGray8CantRead(t *testing.T) {
	for _, tc := range []struct{ file, want string }{
		{"testdata/jpeg-channels.ome.tif", "channels are read from LZW, Deflate or uncompressed data only"},
		{"testdata/single-gray-raw.ome.tif", "single-channel gray images aren't supported yet"},
	} {
		_, err := wsireader.OpenFile(tc.file)
		if !errors.Is(err, wsireader.ErrUnsupportedFormat) || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want ErrUnsupportedFormat mentioning %q", tc.file, err, tc.want)
		}
	}
}

// TestRefuses16BitLayouts: tiny synthetic OME-TIFFs (two 32 × 32 channels,
// 16 × 16 Deflate tiles; testdata/make_16bit_refusals.py writes them) with
// 16-bit layouts no sample has yet, refused at open naming what is missing
// (#42 step 2).
func TestRefuses16BitLayouts(t *testing.T) {
	for _, tc := range []struct{ file, want string }{
		{"testdata/be16-channels.ome.tif", "channel 0: 16-bit samples in a big-endian file: not supported until a sample needs it (#42)"},
		{"testdata/predictor16-channels.ome.tif", "channel 0: Predictor 2 on 16-bit samples: not supported until a sample needs it (#42)"},
		{"testdata/stripped16-level.ome.tif", "channel 0 level 1: 16-bit stripped level: not supported until a sample needs it (#42)"},
		{"testdata/mixed-bits-channels.ome.tif", "channel 1: 16 bits per sample where the first plane has 8: planes of different bit depths aren't supported"},
	} {
		_, err := wsireader.OpenFile(tc.file)
		if !errors.Is(err, wsireader.ErrUnsupportedFormat) || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want ErrUnsupportedFormat mentioning %q", tc.file, err, tc.want)
		}
	}
}
