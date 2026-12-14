package wsireader_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
)

// allCompressions is every Compression value. TestAllCompressionsListed
// fails when one is added without being listed here.
var allCompressions = []wsireader.Compression{
	wsireader.CompressionUnknown, wsireader.CompressionNone, wsireader.CompressionJPEG,
	wsireader.CompressionJP2K, wsireader.CompressionLZW, wsireader.CompressionAVIF,
	wsireader.CompressionIRIS, wsireader.CompressionDeflate, wsireader.CompressionWebP,
	wsireader.CompressionJPEGXL, wsireader.CompressionHTJ2K, wsireader.CompressionPNG,
	wsireader.CompressionBMP,
}

func TestAllCompressionsListed(t *testing.T) {
	next := allCompressions[len(allCompressions)-1] + 1
	if s := next.String(); s != fmt.Sprintf("unknown(%d)", uint8(next)) {
		t.Fatalf("Compression %d (%q) is not in allCompressions", next, s)
	}
}

// TestCodecAvailableMatchesDecode checks CodecAvailable against what a decode
// through the registry does: a codec reported unavailable has no decoder or
// one that fails with ErrCodecUnavailable, and a codec reported available has
// a decoder that fails, on junk input, with some other error. CI runs this
// under the default build, -tags nohtj2k and -tags nocgo.
func TestCodecAvailableMatchesDecode(t *testing.T) {
	junk := []byte{0, 1, 2, 3, 4, 5, 6, 7}
	for _, c := range allCompressions {
		got := wsireader.CodecAvailable(c)
		t.Logf("%-8s available=%v", c, got)
		if c == wsireader.CompressionPNG || c == wsireader.CompressionBMP {
			if !got {
				t.Errorf("%s: want available (decoded in pure Go)", c)
			}
			continue
		}
		tag := wsireader.CompressionToTIFFTag(c)
		fac, ok := decoder.GetByCompressionTag(tag)
		if tag == 0 || !ok {
			if got {
				t.Errorf("%s: available, but no decoder is registered (tag %d)", c, tag)
			}
			continue
		}
		dec := fac.New()
		_, err := dec.Decode(junk, decoder.DecodeOptions{Dst: decoder.NewImage(2, 2)})
		dec.Close()
		unavailable := errors.Is(err, decoder.ErrCodecUnavailable)
		if got == unavailable {
			t.Errorf("%s: CodecAvailable=%v, but decode returned %v", c, got, err)
		}
	}
}

// The pure-Go codecs and PNG are available in every build, including nocgo.
func TestCodecAvailablePureGo(t *testing.T) {
	for _, c := range []wsireader.Compression{
		wsireader.CompressionNone, wsireader.CompressionLZW,
		wsireader.CompressionDeflate, wsireader.CompressionPNG, wsireader.CompressionBMP,
	} {
		if !wsireader.CodecAvailable(c) {
			t.Errorf("%s: want available", c)
		}
	}
	if wsireader.CodecAvailable(wsireader.CompressionIRIS) || wsireader.CodecAvailable(wsireader.CompressionUnknown) {
		t.Errorf("iris/unknown: want unavailable")
	}
}
