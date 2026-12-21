package assocdecode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image/color"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestFitsDeclared: a codestream may be padded past its image (Leica SCN's
// 101×291 overview in a 512×512 tile), but not by more than twice a side,
// or the side plus 1024.
func TestFitsDeclared(t *testing.T) {
	for _, c := range []struct {
		w, h int
		size wsireader.Size
		ok   bool
	}{
		{48, 32, wsireader.Size{W: 48, H: 32}, true},
		{512, 512, wsireader.Size{W: 101, H: 291}, true}, // SCN overview
		{1072, 1056, wsireader.Size{W: 48, H: 32}, true},
		{1073, 32, wsireader.Size{W: 48, H: 32}, false},
		{2000, 1500, wsireader.Size{W: 48, H: 32}, false}, // the fuzzed BIF overview, about
		{8000, 6000, wsireader.Size{W: 4000, H: 3000}, true},
		{8001, 6000, wsireader.Size{W: 4000, H: 3000}, false},
		{1024, 1024, wsireader.Size{}, true},
		{65535, 65535, wsireader.Size{}, false},
	} {
		if got := fitsDeclared(c.w, c.h, c.size); got != c.ok {
			t.Errorf("%d×%d in %v: %v, want %v", c.w, c.h, c.size, got, c.ok)
		}
	}
}

// TestViaCodecRefusesOversizedHeader: a codestream whose header declares
// far more than its image is refused before the decoder allocates for it.
// A fuzzed 790-byte JPEG in a 48×32 BIF overview declared about 3 million
// pixels (9 MB per decode); JPEG allows 65535×65535 (13 GB).
func TestViaCodecRefusesOversizedHeader(t *testing.T) {
	small := testutil.JPEG(t, 64, 48, 1)
	big, err := jpeg.ReplaceSOFDimensions(small, 65535, 65535)
	if err != nil {
		t.Fatal(err)
	}
	var derr error
	got := testutil.AllocatedBytes(func() {
		_, derr = ViaCodec(wsireader.CompressionJPEG, big, wsireader.Size{W: 48, H: 32}, decoder.DecodeOptions{})
	})
	if !errors.Is(derr, decoder.ErrDestinationSize) {
		t.Errorf("JPEG declaring 65535×65535 for 48×32: %v, want ErrDestinationSize", derr)
	}
	if got > 1<<20 {
		t.Errorf("allocated %d bytes refusing it", got)
	}

	// PNG: the IHDR, with its checksum redone.
	p := makePNG(t, 8, 8, color.RGBA{R: 9, A: 255})
	ihdr := 8 // signature
	binary.BigEndian.PutUint32(p[ihdr+8:], 50000)
	binary.BigEndian.PutUint32(p[ihdr+12:], 50000)
	binary.BigEndian.PutUint32(p[ihdr+8+13:], crc32.ChecksumIEEE(p[ihdr+4:ihdr+8+13]))
	if _, err := ViaCodec(wsireader.CompressionPNG, p, wsireader.Size{W: 8, H: 8}, decoder.DecodeOptions{}); !errors.Is(err, decoder.ErrDestinationSize) {
		t.Errorf("PNG declaring 50000×50000 for 8×8: %v, want ErrDestinationSize", err)
	}

	// The same images at their declared sizes still decode.
	img, err := ViaCodec(wsireader.CompressionJPEG, small, wsireader.Size{W: 64, H: 48}, decoder.DecodeOptions{})
	testutil.SkipIfNoDecode(t, err)
	if err != nil || img.Width != 64 || img.Height != 48 {
		t.Errorf("64×48 JPEG: %v", err)
	}
}

// TestCodestreamSize reads each header kind, and leaves other codecs
// unread.
func TestCodestreamSize(t *testing.T) {
	prog := testutil.JPEG(t, 40, 24, 3)
	sof, err := jpeg.FirstFragmentSOF(prog)
	if err != nil || sof.Width != 40 {
		t.Fatalf("SOF: %+v, %v", sof, err)
	}
	// A progressive SOF (C2) reads the same as a baseline one.
	i := bytes.Index(prog, []byte{0xFF, 0xC0})
	prog[i+1] = 0xC2
	if w, h, ok, err := codestreamSize(wsireader.CompressionJPEG, prog); err != nil || !ok || w != 40 || h != 24 {
		t.Errorf("progressive JPEG: %d×%d %v %v", w, h, ok, err)
	}

	// JPEG 2000: SOC, then SIZ (Lsiz, Rsiz, Xsiz, Ysiz, XOsiz, YOsiz),
	// inside a JP2 box or not.
	siz := []byte{0xFF, 0x4F, 0xFF, 0x51, 0, 41, 0, 0}
	for _, v := range []uint32{1000, 700, 10, 20} {
		siz = binary.BigEndian.AppendUint32(siz, v)
	}
	siz = append(siz, make([]byte, 24)...)
	for _, b := range [][]byte{siz, append([]byte("\x00\x00\x00\x0cjP  \r\n\x87\nsome boxes"), siz...)} {
		if w, h, ok, err := codestreamSize(wsireader.CompressionJP2K, b); err != nil || !ok || w != 990 || h != 680 {
			t.Errorf("JPEG 2000: %d×%d %v %v, want 990×680", w, h, ok, err)
		}
	}
	if _, _, _, err := codestreamSize(wsireader.CompressionHTJ2K, []byte("no codestream")); err == nil {
		t.Error("HTJ2K without SIZ: no error")
	}

	if _, _, ok, err := codestreamSize(wsireader.CompressionWebP, []byte("RIFF")); ok || err != nil {
		t.Errorf("WebP: read (%v, %v); its header isn't read here", ok, err)
	}
}
