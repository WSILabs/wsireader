package wsireader

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/fastpath"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// jpegDeclaring is an 8×8 baseline JPEG whose SOF0 is rewritten to declare
// w×h.
func jpegDeclaring(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	i := bytes.Index(b, []byte{0xFF, 0xC0})
	if i < 0 {
		t.Fatal("no SOF0")
	}
	binary.BigEndian.PutUint16(b[i+5:], uint16(h))
	binary.BigEndian.PutUint16(b[i+7:], uint16(w))
	return b
}

// j2kDeclaring is a JPEG 2000 main header (SOC, SIZ) declaring w×h.
func j2kDeclaring(w, h int) []byte {
	b := []byte{0xFF, 0x4F, 0xFF, 0x51, 0, 41, 0, 0}
	for _, v := range []uint32{uint32(w), uint32(h), 0, 0} {
		b = binary.BigEndian.AppendUint32(b, v)
	}
	return append(b, make([]byte, 24)...)
}

// A tile codestream may declare at most twice its level's tile size per
// side; a header that can't be read is refused too. Codecs without a
// header to read (LZW, uncompressed) aren't checked.
func TestCheckTileCodestream(t *testing.T) {
	tile := Size{W: 32, H: 40}
	for _, c := range []struct {
		name string
		comp Compression
		data []byte
		ok   bool
	}{
		{"jpeg tile size", CompressionJPEG, jpegDeclaring(t, 32, 40), true},
		{"jpeg edge tile", CompressionJPEG, jpegDeclaring(t, 7, 40), true},
		{"jpeg twice the tile", CompressionJPEG, jpegDeclaring(t, 64, 80), true},
		{"jpeg one pixel wider", CompressionJPEG, jpegDeclaring(t, 65, 80), false},
		{"jpeg one pixel taller", CompressionJPEG, jpegDeclaring(t, 64, 81), false},
		{"the fuzzed BIF tile", CompressionJPEG, jpegDeclaring(t, 18464, 184), false},
		{"jpeg largest", CompressionJPEG, jpegDeclaring(t, 65535, 65535), false},
		{"jpeg without SOF", CompressionJPEG, []byte{0xFF, 0xD8, 0xFF, 0xD9}, false},
		{"j2k tile size", CompressionJP2K, j2kDeclaring(32, 40), true},
		{"htj2k too large", CompressionHTJ2K, j2kDeclaring(4096, 40), false},
		{"j2k without SIZ", CompressionJP2K, []byte("not a codestream"), false},
		{"lzw unchecked", CompressionLZW, []byte("anything"), true},
		{"none unchecked", CompressionNone, nil, true},
	} {
		lvl := Level{TileSize: tile, Compression: c.comp}
		err := checkTileCodestream(lvl, 3, 1, 2, c.data)
		if c.ok && err != nil {
			t.Errorf("%s: %v, want nil", c.name, err)
		}
		if !c.ok && !errors.Is(err, ErrCorruptTile) {
			t.Errorf("%s: err = %v, want ErrCorruptTile", c.name, err)
		}
	}
}

// oversizedTileReader serves one 32×40-tile level whose tiles are JPEGs
// declaring 18464×184, through the core decode path (its fast path
// declines).
type oversizedTileReader struct {
	knownPixelReader
	tile []byte
}

func (r *oversizedTileReader) Level(image, level int) (Level, error) {
	l, err := r.knownPixelReader.Level(image, level)
	l.Grid = Size{W: 4, H: 2}
	l.Downsample = 1
	return l, err
}

func (r *oversizedTileReader) ImageRawTile(image, level, tx, ty int) ([]byte, error) {
	return r.tile, nil
}

func (r *oversizedTileReader) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	return nil, fastpath.ErrUnsupported
}

// A tile whose codestream declares far more than its level's tiles is
// refused before the decoder allocates what the header declares: the
// fuzzed BIF tile made DecodedTile and ReadRegion allocate 10 MB a decode.
func TestDecodedTileRefusesOversizedCodestream(t *testing.T) {
	s := &Slide{r: &oversizedTileReader{
		knownPixelReader: knownPixelReader{levelSize: Size{W: 128, H: 80}, tileSize: Size{W: 32, H: 40}},
		tile:             jpegDeclaring(t, 18464, 184),
	}}
	defer s.Close()
	var err error
	for _, c := range []struct {
		name string
		read func() error
	}{
		{"DecodedTile", func() error { _, err := s.imageDecodedTile(0, 0, 1, 1); return err }},
		{"DecodedTileInto", func() error {
			return s.imageDecodedTileInto(0, 0, 1, 1, decoder.NewImageFormat(32, 40, decoder.RGB8))
		}},
		{"ReadRegion", func() error {
			_, err := s.imageReadRegion(0, 0, Region{Origin: Point{X: 20, Y: 20}, Size: Size{W: 40, H: 40}})
			return err
		}},
	} {
		n := testutil.AllocatedBytes(func() { err = c.read() })
		if !errors.Is(err, ErrCorruptTile) {
			t.Errorf("%s: err = %v, want ErrCorruptTile", c.name, err)
		}
		if n > 1<<20 {
			t.Errorf("%s allocated %d bytes, want at most 1 MiB", c.name, n)
		}
	}
}
