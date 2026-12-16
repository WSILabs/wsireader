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
