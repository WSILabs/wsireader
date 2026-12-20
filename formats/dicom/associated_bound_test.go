package dicom

import (
	"math"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

// An uncompressed associated image whose Total Pixel Matrix overflows an int
// is refused. Color-by-plane used to panic: w*h*samples wrapped negative, so
// splitting the planes sliced the frame with a huge length.
func TestNativeAssociatedSizeOutOfRange(t *testing.T) {
	for _, planar := range []int{0, 1} {
		a := &associatedImage{
			typ:         "label",
			size:        wsireader.Size{W: math.MaxInt32, H: math.MaxInt32},
			compression: wsireader.CompressionNone,
			data:        make([]byte, 6),
			samples:     3,
			photometric: "RGB",
			planar:      planar,
		}
		if _, err := a.Decode(decoder.DecodeOptions{}); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Errorf("planar %d: err = %v, want size out of range", planar, err)
		}
	}
}
