package testutil

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

// FuzzSeedEnv names the directory a package's TestFuzzSeeds writes its
// synthetic files to, as seed inputs for the fuzz targets in tests/fuzz.
// To regenerate the committed seeds, from the module root:
//
//	WSIREADER_FUZZ_SEEDS=$PWD/tests/fuzz/testdata/seeds go test ./formats/... ./internal/dicom -run TestFuzzSeeds
//
// (make fuzz-seeds.)
const FuzzSeedEnv = "WSIREADER_FUZZ_SEEDS"

// WriteFuzzSeed writes data as the seed file name in the directory
// FuzzSeedEnv names, and skips t when the variable is unset (an ordinary
// test run writes nothing). A seed of a format opened from a path is a
// folder holding a file per fuzz argument: name is then
// "<format>/<seed>/<file>".
func WriteFuzzSeed(t testing.TB, name string, data []byte) {
	t.Helper()
	dir := os.Getenv(FuzzSeedEnv)
	if dir == "" {
		t.Skipf("%s not set", FuzzSeedEnv)
	}
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// JPEG is a w×h baseline JPEG (4:2:0, quality 70) of a gradient chosen by
// seed.
func JPEG(t testing.TB, w, h, seed int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{byte(x*7 + seed), byte(y*5 + seed), byte(x + y + seed*3), 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 70}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// ICCProfile is a minimal ICC v2 RGB display profile: sRGB's primaries
// (D50) and linear tone curves, which lcms2 accepts.
func ICCProfile() []byte {
	be := binary.BigEndian
	s15 := func(v float64) uint32 { return uint32(int32(v * 65536)) }
	xyz := func(x, y, z float64) []byte {
		b := []byte("XYZ \x00\x00\x00\x00")
		for _, v := range []float64{x, y, z} {
			b = be.AppendUint32(b, s15(v))
		}
		return b
	}
	curv := []byte("curv\x00\x00\x00\x00\x00\x00\x00\x00") // no entries: identity
	tags := []struct {
		sig  string
		data []byte
	}{
		{"wtpt", xyz(0.9642, 1, 0.8249)},
		{"rXYZ", xyz(0.4361, 0.2225, 0.0139)},
		{"gXYZ", xyz(0.3851, 0.7169, 0.0971)},
		{"bXYZ", xyz(0.1431, 0.0606, 0.7141)},
		{"rTRC", curv},
		{"gTRC", curv},
		{"bTRC", curv},
	}
	head := make([]byte, 128)
	be.PutUint32(head[8:], 0x02100000)
	copy(head[12:], "mntrRGB XYZ ")
	copy(head[36:], "acsp")
	be.PutUint32(head[68:], s15(0.9642))
	be.PutUint32(head[72:], s15(1))
	be.PutUint32(head[76:], s15(0.8249))
	table := be.AppendUint32(nil, uint32(len(tags)))
	var data []byte
	at := 128 + 4 + 12*len(tags)
	for _, tg := range tags {
		table = append(table, tg.sig...)
		table = be.AppendUint32(table, uint32(at+len(data)))
		table = be.AppendUint32(table, uint32(len(tg.data)))
		data = append(data, tg.data...)
	}
	out := append(append(head, table...), data...)
	be.PutUint32(out, uint32(len(out)))
	return out
}
