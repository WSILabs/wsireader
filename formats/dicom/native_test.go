package dicom

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
	"github.com/wsilabs/wsireader/internal/fastpath"
)

func TestNativeFrameIndex(t *testing.T) {
	payload := []byte("aaaabbbbcccc!!") // 3 frames of 4 bytes, 2 bytes of padding
	blob := buildNativePixelData(payload)
	pd := locate(t, blob)
	fi, err := newNativeFrameIndex(int64(len(blob)), bytes.NewReader(blob), pd, 4, 3)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"aaaa", "bbbb", "cccc"} {
		if got, err := fi.frame(i); err != nil || string(got) != want {
			t.Errorf("frame %d = %q, %v; want %q", i, got, err, want)
		}
	}
	if _, err := fi.frame(3); err == nil {
		t.Error("frame 3 of 3: no error")
	}
	if fi.maxLength() != 4 {
		t.Errorf("maxLength = %d", fi.maxLength())
	}
	// Four 4-byte frames don't fit in 14 bytes.
	if _, err := newNativeFrameIndex(int64(len(blob)), bytes.NewReader(blob), pd, 4, 4); err == nil {
		t.Error("frames past the Pixel Data value: no error")
	}
	// A length that runs past the file.
	if _, err := newNativeFrameIndex(int64(len(blob))-3, bytes.NewReader(blob), pd, 4, 3); err == nil {
		t.Error("Pixel Data past the end of the file: no error")
	}
	if _, err := newNativeFrameIndex(int64(len(blob)), bytes.NewReader(blob), pd, 0, 3); err == nil {
		t.Error("zero frame size: no error")
	}
}

func TestDecodeNative(t *testing.T) {
	gray := []byte{10, 20, 30, 40}                          // 2×2 MONOCHROME2
	rgb := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}    // 2×2 RGB, by pixel
	planar := []byte{1, 4, 7, 10, 2, 5, 8, 11, 3, 6, 9, 12} // same image, by plane
	wantRGB := rgb
	wantGray := []byte{10, 10, 10, 20, 20, 20, 30, 30, 30, 40, 40, 40}
	base := idicom.Instance{TileCols: 2, TileRows: 2, BitsAllocated: 8}
	for _, c := range []struct {
		name  string
		edit  func(*idicom.Instance)
		raw   []byte
		want  []byte
		valid bool
	}{
		{"MONOCHROME2", func(in *idicom.Instance) { in.SamplesPerPixel, in.Photometric = 1, "MONOCHROME2" }, gray, wantGray, true},
		{"RGB", func(in *idicom.Instance) { in.SamplesPerPixel, in.Photometric = 3, "RGB" }, rgb, wantRGB, true},
		{"RGB planar", func(in *idicom.Instance) { in.SamplesPerPixel, in.Photometric, in.PlanarConfig = 3, "RGB", 1 }, planar, wantRGB, true},
		{"16-bit", func(in *idicom.Instance) {
			in.SamplesPerPixel, in.Photometric, in.BitsAllocated, in.BitsStored = 1, "MONOCHROME2", 16, 15
		}, nil, nil, false},
		{"MONOCHROME1", func(in *idicom.Instance) { in.SamplesPerPixel, in.Photometric = 1, "MONOCHROME1" }, nil, nil, false},
		{"YBR_FULL", func(in *idicom.Instance) { in.SamplesPerPixel, in.Photometric = 3, "YBR_FULL" }, nil, nil, false},
	} {
		in := base
		c.edit(&in)
		err := nativeDecodable(in)
		if !c.valid {
			if !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
				t.Errorf("%s: nativeDecodable = %v, want ErrUnsupportedPixelFormat", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		img, err := decodeNative(c.raw, in, decoder.DecodeOptions{Format: decoder.RGB8})
		if err != nil || !bytes.Equal(img.Pix, c.want) {
			t.Errorf("%s: RGB = %v, %v; want %v", c.name, img.Pix, err, c.want)
		}
		rgba, err := decodeNative(c.raw, in, decoder.DecodeOptions{Format: decoder.RGBA8})
		if err != nil || rgba.Pix[3] != 0xFF || rgba.Pix[4] != c.want[3] {
			t.Errorf("%s: RGBA = %v, %v", c.name, rgba.Pix, err)
		}
		if _, err := decodeNative(c.raw[1:], in, decoder.DecodeOptions{}); !errors.Is(err, decoder.ErrCorruptInput) {
			t.Errorf("%s: short frame: %v", c.name, err)
		}
	}
}

// A native MONOCHROME2 series end to end: raw tiles are the frame bytes,
// decoded tiles are gray RGB; an encapsulated series declines the fast path.
func TestTilerNativeSeries(t *testing.T) {
	frames := append(bytes.Repeat([]byte{7}, 4), bytes.Repeat([]byte{9}, 4)...)
	blob := buildNativePixelData(frames)
	vol := idicom.Instance{
		SOPClassUID: idicom.WSMStorageUID, SeriesUID: "S1",
		ImageType:      []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"},
		TransferSyntax: "1.2.840.10008.1.2.1",
		TotalCols:      4, TotalRows: 2, TileCols: 2, TileRows: 2,
		NumFrames: 2, DimOrg: "TILED_FULL",
		SamplesPerPixel: 1, Photometric: "MONOCHROME2", BitsAllocated: 8,
	}
	vol.PixelData = locate(t, blob)
	tl, err := openSeriesFromInstances([]idicom.Instance{vol}, blobOpener(map[string][]byte{"": blob}, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	if lv, _ := tl.Level(0, 0); lv.Compression != wsireader.CompressionNone {
		t.Errorf("compression %v", lv.Compression)
	}
	if raw, err := tl.ImageRawTile(0, 0, 1, 0); err != nil || !bytes.Equal(raw, []byte{9, 9, 9, 9}) {
		t.Errorf("raw tile (1,0) = %v, %v", raw, err)
	}
	img, err := tl.ImageDecodedTile(0, 0, 1, 0, decoder.DecodeOptions{Format: decoder.RGB8})
	if err != nil || !bytes.Equal(img.Pix, bytes.Repeat([]byte{9}, 12)) {
		t.Errorf("decoded tile (1,0) = %v, %v", img, err)
	}
	// The location of a native frame is its computed range (#24).
	if src, off, n, err := tl.ImageTileLocation(0, 0, 1, 0); err != nil || src != 0 || !bytes.Equal(blob[off:off+n], []byte{9, 9, 9, 9}) {
		t.Errorf("location of (1,0) = %d, %d, %d, %v", src, off, n, err)
	}
	if _, err := tl.ImageDecodedTile(0, 0, 0, 0, decoder.DecodeOptions{Scale: 2}); !errors.Is(err, decoder.ErrUnsupportedScale) {
		t.Errorf("scale 2: %v", err)
	}
	// Native frames need no index: Warm reads nothing and succeeds (it
	// walked the pixels as item headers before #220).
	if err := tl.WarmLevel(0, 0); err != nil {
		t.Errorf("WarmLevel: %v", err)
	}
	if s := tl.ImageIndexState(0, 0); s != wsireader.IndexNotNeeded {
		t.Errorf("index state %v, want not-needed", s)
	}
	enc := append([]byte("HDR"), buildEncapsulated([][]byte{{0xFF, 0xD8}})...)
	ev := vol
	ev.TotalCols, ev.NumFrames, ev.PixelData = 2, 1, locate(t, enc)
	te, err := openSeriesFromInstances([]idicom.Instance{ev}, blobOpener(map[string][]byte{"": enc}, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer te.Close()
	if _, err := te.ImageDecodedTile(0, 0, 0, 0, decoder.DecodeOptions{}); !errors.Is(err, fastpath.ErrUnsupported) {
		t.Errorf("encapsulated: %v, want fastpath.ErrUnsupported", err)
	}
}

func TestCheckOnePlane(t *testing.T) {
	ch := func(id string, cols int) levelInfo {
		in := inst("VOLUME", cols, cols)
		in.OpticalPathIDs = []string{id}
		return levelInfo{inst: in}
	}
	for _, c := range []struct {
		name   string
		levels []levelInfo
		want   string
	}{
		{"one channel", []levelInfo{ch("A", 400), ch("A", 200)}, ""},
		{"channel per instance", []levelInfo{ch("A", 400), ch("B", 400), ch("A", 200), ch("B", 200)}, "2 optical paths"},
		{"same size, same path", []levelInfo{ch("A", 400), ch("A", 400)}, "ambiguous"},
		{"paths in one instance", []levelInfo{{inst: func() idicom.Instance {
			in := inst("VOLUME", 400, 400)
			in.NumOpticalPaths = 3
			return in
		}()}}, "3 optical paths"},
	} {
		err := checkOnePlane(c.levels)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestSameExtent(t *testing.T) {
	lv := func(cols int, w, h float64) levelInfo {
		in := inst("VOLUME", cols, cols)
		in.ImagedVolumeWidth, in.ImagedVolumeHeight = w, h
		return levelInfo{inst: in}
	}
	// tcga_hnsc's shape: a small VOLUME instance covering half the height.
	kept, dropped := sameExtent([]levelInfo{lv(2040, 1.02, 0.768), lv(1020, 1.0201, 0.7679), lv(144, 1.02, 0.3825), lv(72, 0, 0)})
	if len(kept) != 3 || kept[2].inst.TotalCols != 72 || len(dropped) != 1 || !strings.Contains(dropped[0], "not a level") {
		t.Errorf("kept %d (%v), dropped %v", len(kept), kept, dropped)
	}
}

// A TILED_SPARSE level with no frame at a position reports the empty cell
// as wsireader.ErrSparseTile, like the other formats (#24); a stored frame
// still reads.
func TestSparseCellIsErrSparseTile(t *testing.T) {
	blob := buildNativePixelData(bytes.Repeat([]byte{5}, 4))
	vol := idicom.Instance{
		SOPClassUID: idicom.WSMStorageUID, SeriesUID: "S1",
		ImageType:      []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"},
		TransferSyntax: "1.2.840.10008.1.2.1",
		TotalCols:      4, TotalRows: 2, TileCols: 2, TileRows: 2,
		NumFrames: 1, DimOrg: "TILED_SPARSE",
		FramePositions:  []idicom.FramePos{{Col: 3, Row: 1}}, // tile (1,0) only
		SamplesPerPixel: 1, Photometric: "MONOCHROME2", BitsAllocated: 8,
	}
	vol.PixelData = locate(t, blob)
	tl, err := openSeriesFromInstances([]idicom.Instance{vol}, blobOpener(map[string][]byte{"": blob}, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	if raw, err := tl.ImageRawTile(0, 0, 1, 0); err != nil || !bytes.Equal(raw, []byte{5, 5, 5, 5}) {
		t.Errorf("stored tile (1,0) = %v, %v", raw, err)
	}
	_, err = tl.ImageRawTile(0, 0, 0, 0)
	var te *wsireader.TileError
	if !errors.Is(err, wsireader.ErrSparseTile) || !errors.As(err, &te) || te.X != 0 || te.Y != 0 {
		t.Errorf("empty cell (0,0): %v, want a TileError wrapping ErrSparseTile", err)
	}
}
