package dicom_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	"github.com/wsilabs/wsireader/decoder/jpegxl"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// jxlSeries are the series in testdata/jxl: one 3DHISTECH-1 area in each
// JPEG XL transfer syntax, made by wsitools and dcmjs from the JPEG series
// (testdata/jxl/PROVENANCE.md). Every series has 128 × 96 frames, a
// 300 × 200 level (3 × 3 frames, the edge frames padded), a 150 × 100 level
// (2 × 2) and a thumbnail.
var jxlSeries = []struct {
	dir         string
	level       wsireader.Compression // the levels' compression
	thumb       wsireader.Compression // the thumbnail's
	frame       []byte                // how every level frame starts
	maxDiff     int                   // largest channel difference from jpeg/, decoded
	meanDiffMax float64               // largest mean channel difference from jpeg/
}{
	{"jpeg", wsireader.CompressionJPEG, wsireader.CompressionJPEG, jpegSOI, 0, 0},
	// .111: each JPEG frame recompressed with its reconstruction data, in a
	// container. libjxl decodes the DCT coefficients with its own, more
	// precise transform and upsampling than libjpeg-turbo's: measured up to
	// 3 apart, mean 0.51 (libjxl 0.12, vcpkg). The bound leaves room for
	// other libjxl versions (Linux CI's apt package is older); a color
	// mix-up would be off by tens.
	{"jxl-jpeg", wsireader.CompressionJPEGXL, wsireader.CompressionJPEGXL, jxlContainer, 6, 1},
	// .110: the decoded JPEG pixels, lossless, as a bare codestream: exact.
	{"jxl-lossless", wsireader.CompressionJPEGXL, wsireader.CompressionJPEGXL, jxlCodestream, 0, 0},
	// .112, lossy (distance 1), written by dcmjs: frames coded in XYB and
	// labeled RGB (see TestJPEGXLCodedColor). Measured up to 22, mean 1.32.
	{"jxl-dcmjs-xyb", wsireader.CompressionJPEGXL, wsireader.CompressionJPEGXL, jxlCodestream, 32, 2},
	// .112 levels from wsitools 0.50.0's encoder, lossy and coded in RGB in
	// libjxl's modular mode: measured up to 20, mean 1.97 with the JPEG
	// thumbnail (libjxl 0.13, vcpkg). The mean bound leaves room for other
	// libjxl versions; a color mix-up would be off by tens. Its DICOM writer
	// copies only JPEG or JPEG 2000 associated images, so the thumbnail stays
	// JPEG.
	{"jxl-wsitools", wsireader.CompressionJPEGXL, wsireader.CompressionJPEG, jxlCodestream, 32, 3},
}

var (
	jpegSOI       = []byte{0xFF, 0xD8, 0xFF}
	jxlCodestream = []byte{0xFF, 0x0A}
	jxlContainer  = []byte{0, 0, 0, 0x0C, 'J', 'X', 'L', ' ', 0x0D, 0x0A, 0x87, 0x0A}
)

func openJXLSeries(t *testing.T, dir string) *wsireader.Slide {
	t.Helper()
	s, err := wsireader.OpenFile(filepath.Join("testdata", "jxl", dir))
	if err != nil {
		t.Fatalf("open %s: %v", dir, err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func thumbnailOf(t *testing.T, s *wsireader.Slide) wsireader.AssociatedImage {
	t.Helper()
	for _, a := range s.AssociatedImages() {
		if a.Type() == wsireader.AssociatedThumbnail {
			return a
		}
	}
	t.Fatal("no thumbnail")
	return nil
}

// TestJPEGXLSyntaxes: each JPEG XL transfer syntax (.110, .111, .112) is
// reported as JPEG XL, on levels and associated images alike, and the raw
// tiles are the stored frames (#155). They used to be reported as JPEG.
func TestJPEGXLSyntaxes(t *testing.T) {
	for _, c := range jxlSeries {
		t.Run(c.dir, func(t *testing.T) {
			s := openJXLSeries(t, c.dir)
			levels := s.Default().Levels
			if len(levels) != 2 {
				t.Fatalf("%d levels, want 2", len(levels))
			}
			for i, want := range []struct{ size, grid wsireader.Size }{
				{wsireader.Size{W: 300, H: 200}, wsireader.Size{W: 3, H: 3}},
				{wsireader.Size{W: 150, H: 100}, wsireader.Size{W: 2, H: 2}},
			} {
				l := levels[i]
				if l.Compression != c.level {
					t.Errorf("level %d compression = %v, want %v", i, l.Compression, c.level)
				}
				if l.Size != want.size || l.Grid != want.grid || l.TileSize != (wsireader.Size{W: 128, H: 96}) {
					t.Errorf("level %d: size %v grid %v tile %v, want %v, %v, 128×96", i, l.Size, l.Grid, l.TileSize, want.size, want.grid)
				}
				for ty := 0; ty < want.grid.H; ty++ {
					for tx := 0; tx < want.grid.W; tx++ {
						raw, err := mustLevel(t, s, i).Tile(tx, ty)
						if err != nil {
							t.Fatalf("level %d tile (%d,%d): %v", i, tx, ty, err)
						}
						if !bytes.HasPrefix(raw, c.frame) {
							t.Errorf("level %d tile (%d,%d) starts % x, want % x", i, tx, ty, raw[:min(len(raw), len(c.frame))], c.frame)
						}
					}
				}
			}
			if got := thumbnailOf(t, s).Compression(); got != c.thumb {
				t.Errorf("thumbnail compression = %v, want %v", got, c.thumb)
			}
		})
	}
}

// TestJPEGXLDecode: every tile and thumbnail of each JPEG XL series decodes,
// to the pixels of the JPEG series it was made from. The lossless (.110)
// series must match exactly; the others within what each was measured at.
func TestJPEGXLDecode(t *testing.T) {
	ref := openJXLSeries(t, "jpeg")
	for _, c := range jxlSeries[1:] {
		t.Run(c.dir, func(t *testing.T) {
			s := openJXLSeries(t, c.dir)
			var max int
			var sum, n float64
			add := func(what string, got, want *decoder.Image) {
				t.Helper()
				if got.Width != want.Width || got.Height != want.Height || got.Format != want.Format {
					t.Fatalf("%s: %d×%d %v, want %d×%d %v", what, got.Width, got.Height, got.Format, want.Width, want.Height, want.Format)
				}
				m, s, k := imageDiff(got, want)
				if m > max {
					max = m
				}
				sum += s
				n += k
			}
			for i, l := range s.Default().Levels {
				for ty := 0; ty < l.Grid.H; ty++ {
					for tx := 0; tx < l.Grid.W; tx++ {
						got, err := mustLevel(t, s, i).DecodedTile(tx, ty)
						testutil.SkipIfNoDecode(t, err)
						if err != nil {
							t.Fatalf("level %d tile (%d,%d): %v", i, tx, ty, err)
						}
						want, err := mustLevel(t, ref, i).DecodedTile(tx, ty)
						if err != nil {
							t.Fatalf("jpeg level %d tile (%d,%d): %v", i, tx, ty, err)
						}
						add("tile", got, want)
					}
				}
				// A region across every frame, edges included, goes through
				// the same decoder.
				r := wsireader.Region{Size: l.Size}
				got, err := mustLevel(t, s, i).ReadRegion(r)
				if err != nil {
					t.Fatalf("level %d region: %v", i, err)
				}
				want, err := mustLevel(t, ref, i).ReadRegion(r)
				if err != nil {
					t.Fatalf("jpeg level %d region: %v", i, err)
				}
				add("region", got, want)
			}
			got, err := s.DecodeAssociated(thumbnailOf(t, s))
			if err != nil {
				t.Fatalf("thumbnail: %v", err)
			}
			want, err := ref.DecodeAssociated(thumbnailOf(t, ref))
			if err != nil {
				t.Fatalf("jpeg thumbnail: %v", err)
			}
			add("thumbnail", got, want)
			mean := sum / n
			t.Logf("max %d, mean %.3f", max, mean)
			if max > c.maxDiff || mean > c.meanDiffMax {
				t.Errorf("decoded pixels differ from jpeg/ by up to %d (mean %.3f), want at most %d (mean %.3f)", max, mean, c.maxDiff, c.meanDiffMax)
			}
		})
	}
}

// imageDiff returns the largest channel difference between a and b (same
// size and format), their sum, and the number of channel values compared.
func imageDiff(a, b *decoder.Image) (max int, sum, n float64) {
	row := a.Width * a.Format.BytesPerPixel()
	for y := 0; y < a.Height; y++ {
		pa := a.Pix[y*a.Stride : y*a.Stride+row]
		pb := b.Pix[y*b.Stride : y*b.Stride+row]
		for i := range pa {
			d := int(pa[i]) - int(pb[i])
			if d < 0 {
				d = -d
			}
			if d > max {
				max = d
			}
			sum += float64(d)
		}
		n += float64(row)
	}
	return max, sum, n
}

// TestUnknownTransferSyntax: a series in a transfer syntax wsireader doesn't
// decode opens with CompressionUnknown rather than a guess of JPEG (#155).
// Its raw tiles are the stored frames, and decoding fails with
// ErrUnsupportedCompression. The JPEG series is relabeled as two real
// syntaxes of the same length: JPEG 2000 Part 2 Multi-component Lossless
// (.92) and JPEG-LS Lossless (.80), which shares JPEG's marker structure but
// isn't JPEG.
func TestUnknownTransferSyntax(t *testing.T) {
	for _, ts := range []string{"1.2.840.10008.1.2.4.92", "1.2.840.10008.1.2.4.80"} {
		t.Run(ts, func(t *testing.T) { testUnknownTransferSyntax(t, ts) })
	}
}

func testUnknownTransferSyntax(t *testing.T, ts string) {
	dir := t.TempDir()
	src := filepath.Join("testdata", "jxl", "jpeg")
	ents, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		old, repl := []byte("1.2.840.10008.1.2.4.50"), []byte(ts)
		if bytes.Count(b, old) != 1 || len(repl) != len(old) {
			t.Fatalf("%s: %d copies of the transfer syntax UID, want 1 of the same length", e.Name(), bytes.Count(b, old))
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), bytes.Replace(b, old, repl, 1), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := wsireader.OpenFile(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()
	ref := openJXLSeries(t, "jpeg")
	for i, l := range s.Default().Levels {
		if l.Compression != wsireader.CompressionUnknown {
			t.Errorf("level %d compression = %v, want unknown", i, l.Compression)
		}
		raw, err := mustLevel(t, s, i).Tile(0, 0)
		if err != nil {
			t.Fatalf("level %d tile: %v", i, err)
		}
		want, err := mustLevel(t, ref, i).Tile(0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw, want) {
			t.Errorf("level %d tile (0,0) isn't the stored frame", i)
		}
		if _, err := mustLevel(t, s, i).DecodedTile(0, 0); !errors.Is(err, wsireader.ErrUnsupportedCompression) {
			t.Errorf("level %d DecodedTile error = %v, want ErrUnsupportedCompression", i, err)
		}
	}
	thumb := thumbnailOf(t, s)
	if got := thumb.Compression(); got != wsireader.CompressionUnknown {
		t.Errorf("thumbnail compression = %v, want unknown", got)
	}
	if _, err := s.DecodeAssociated(thumb); !errors.Is(err, wsireader.ErrUnsupportedCompression) {
		t.Errorf("thumbnail decode error = %v, want ErrUnsupportedCompression", err)
	}
}

// TestJPEGXLOversizedFrame: a JPEG XL frame whose header declares far more
// than its tile or image is refused before libjxl allocates it (#155). A
// 2,361-byte flat 4096 × 4096 file replaces tile (0,0) of the lossless
// series' level 0 and its 150 × 100 thumbnail, zero-padded to each frame's
// length so every item length stays valid. Without the header check libjxl
// decoded the tile to 4096 × 4096 (50 MB). The check needs no codec, so the
// refusals hold in every build.
func TestJPEGXLOversizedFrame(t *testing.T) {
	vectors := filepath.Join("..", "..", "internal", "codestream", "testdata", "jxl")
	big, err := os.ReadFile(filepath.Join(vectors, "4096x4096.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	small, err := os.ReadFile(filepath.Join(vectors, "64x40.jxl"))
	if err != nil {
		t.Fatal(err)
	}
	// Tile (0,1) gets the same frame in a container whose jxlp boxes are
	// out of order: index 1 (the last) first, holding a 64×40 decoy, then
	// index 0 with the 4096×4096 codestream. libjxl 0.12 joins them by
	// index (ftyp minor version 1) and decodes 4096×4096, and so does the
	// header check, which refuses it; read in file order, the header would
	// say 64×40 (#155 review).
	box := func(typ string, payload []byte) []byte {
		return append(binary.BigEndian.AppendUint32(nil, uint32(8+len(payload))), append([]byte(typ), payload...)...)
	}
	decoy := append([]byte{0, 0, 0, 0x0C, 'J', 'X', 'L', ' ', 0x0D, 0x0A, 0x87, 0x0A}, box("ftyp", []byte("jxl \x00\x00\x00\x01jxl "))...)
	decoy = append(decoy, box("jxlp", append([]byte{0x80, 0, 0, 1}, small[:64]...))...)
	decoy = append(decoy, box("jxlp", append([]byte{0, 0, 0, 0}, big...))...)

	ref := openJXLSeries(t, "jxl-lossless")
	frame := func(tx, ty int) []byte {
		b, err := mustLevel(t, ref, 0).Tile(tx, ty)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	thumb, err := thumbnailOf(t, ref).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	src, dir := filepath.Join("testdata", "jxl", "jxl-lossless"), t.TempDir()
	for name, swaps := range map[string][][2][]byte{
		"level-0.dcm":   {{frame(0, 0), big}, {frame(0, 1), decoy}},
		"level-1.dcm":   nil,
		"thumbnail.dcm": {{thumb, big}},
	} {
		b, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range swaps {
			old, repl := s[0], s[1]
			if bytes.Count(b, old) != 1 || len(repl) > len(old) {
				t.Fatalf("%s: frame found %d times, %d bytes for a %d-byte file", name, bytes.Count(b, old), len(old), len(repl))
			}
			padded := append(append([]byte(nil), repl...), make([]byte, len(old)-len(repl))...)
			b = bytes.Replace(b, old, padded, 1)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := wsireader.OpenFile(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()
	l := mustLevel(t, s, 0)
	if raw, err := l.Tile(0, 0); err != nil || !bytes.HasPrefix(raw, big) {
		t.Fatalf("tile (0,0) isn't the crafted frame (err %v)", err)
	}
	if img, err := l.DecodedTile(0, 0); !errors.Is(err, wsireader.ErrCorruptTile) {
		t.Errorf("DecodedTile: %v, err %v, want ErrCorruptTile", img != nil, err)
	}
	if _, err := l.ReadRegion(wsireader.Region{Size: l.TileSize}); !errors.Is(err, wsireader.ErrCorruptTile) {
		t.Errorf("ReadRegion: %v, want ErrCorruptTile", err)
	}
	if img, err := l.DecodedTile(0, 1); !errors.Is(err, wsireader.ErrCorruptTile) {
		t.Errorf("DecodedTile of the out-of-order container: %v, err %v, want ErrCorruptTile", img != nil, err)
	}
	if _, err := s.DecodeAssociated(thumbnailOf(t, s)); !errors.Is(err, decoder.ErrDestinationSize) {
		t.Errorf("thumbnail: %v, want ErrDestinationSize", err)
	}
	// The other frames still decode.
	_, err = l.DecodedTile(1, 0)
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Errorf("tile (1,0): %v", err)
	}
}

// TestJPEGXLReconstruct: every .111 frame (JPEG XL JPEG Recompression)
// reconstructs to the JPEG series' frame byte for byte (#156), the
// thumbnail too; frames of the other JPEG XL syntaxes have no JPEG to
// rebuild. Skipped where ReconstructJPEG can't run: libjxl older than 0.13
// (#166).
func TestJPEGXLReconstruct(t *testing.T) {
	if !wsireader.CodecAvailable(wsireader.CompressionJPEGXL) {
		t.Skip("no JPEG XL codec in this build")
	}
	ref := openJXLSeries(t, "jpeg")
	for _, sr := range jxlSeries[1:] {
		s := openJXLSeries(t, sr.dir)
		for i, lv := range s.Default().Levels {
			rl := ref.Default().Levels[i]
			for ty := 0; ty < lv.Grid.H; ty++ {
				for tx := 0; tx < lv.Grid.W; tx++ {
					frame, err := lv.Tile(tx, ty)
					if err != nil {
						t.Fatal(err)
					}
					got, err := jpegxl.ReconstructJPEG(frame, lv.TileSize.W, lv.TileSize.H)
					if sr.dir != "jxl-jpeg" {
						if !errors.Is(err, jpegxl.ErrNoJPEGReconstruction) {
							t.Errorf("%s level %d (%d,%d): err = %v, want ErrNoJPEGReconstruction", sr.dir, i, tx, ty, err)
						}
						continue
					}
					if errors.Is(err, decoder.ErrCodecUnavailable) {
						t.Skipf("JPEG reconstruction unavailable: %v", err)
					}
					want, err2 := rl.Tile(tx, ty)
					if err != nil || err2 != nil || !bytes.Equal(got, want) {
						t.Errorf("%s level %d (%d,%d): reconstructed %d bytes (%v), the JPEG frame %d", sr.dir, i, tx, ty, len(got), err, len(want))
					}
				}
			}
		}
		if sr.dir == "jxl-jpeg" {
			b, err := thumbnailOf(t, s).Bytes()
			if err != nil {
				t.Fatal(err)
			}
			want, err := thumbnailOf(t, ref).Bytes()
			if err != nil {
				t.Fatal(err)
			}
			sz := thumbnailOf(t, s).Size()
			if got, err := jpegxl.ReconstructJPEG(b, sz.W, sz.H); err != nil || !bytes.Equal(got, want) {
				t.Errorf("thumbnail: reconstructed %d bytes (%v), the JPEG %d", len(got), err, len(want))
			}
		}
	}
}

// TestJPEGXLCodedColor: how the samples' JPEG XL frames are coded (#181).
// The lossy .112 frames are XYB, although both writers label them RGB
// (PROVENANCE.md): libjxl's defaults code lossy images in XYB.
func TestJPEGXLCodedColor(t *testing.T) {
	f, _ := decoder.GetByCompressionTag(50002)
	inspect, ok := f.(decoder.CodestreamInspector)
	if !ok {
		t.Skip("no JPEG XL codec in this build")
	}
	for _, c := range []struct {
		dir string
		ce  decoder.ColorEncoding
		ss  decoder.ChromaSubsampling
	}{
		{"jxl-jpeg", decoder.ColorYCbCr, decoder.Subsampling420}, // .111, labeled YBR_FULL_422
		{"jxl-lossless", decoder.ColorRGB, decoder.Subsampling444},
		// .112 coded in XYB and labeled RGB. Whether that is valid DICOM is
		// unsettled: a Whole Slide Microscopy image lists no XYB (PS3.3
		// C.8.12.4.1.5). dcmjs can't encode lossy JPEG XL without XYB.
		{"jxl-dcmjs-xyb", decoder.ColorXYB, decoder.Subsampling444},
		// .112 coded in RGB (wsitools 0.50.0, xyb=false) and labeled RGB.
		{"jxl-wsitools", decoder.ColorRGB, decoder.Subsampling444},
	} {
		s := openJXLSeries(t, c.dir)
		n := 0
		for i, lv := range s.Default().Levels {
			for ty := 0; ty < lv.Grid.H; ty++ {
				for tx := 0; tx < lv.Grid.W; tx++ {
					frame, err := lv.Tile(tx, ty)
					if err != nil {
						t.Fatal(err)
					}
					ci, err := inspect.Inspect(frame)
					if err != nil || ci.ColorEncoding != c.ce || ci.ChromaSubsampling != c.ss {
						t.Errorf("%s level %d (%d,%d): %v %v (%v), want %v %v", c.dir, i, tx, ty, ci.ColorEncoding, ci.ChromaSubsampling, err, c.ce, c.ss)
					}
					n++
				}
			}
		}
		if n == 0 {
			t.Errorf("%s: no frames", c.dir)
		}
		if thumb := thumbnailOf(t, s); thumb.Compression() == wsireader.CompressionJPEGXL {
			b, err := thumb.Bytes()
			if err != nil {
				t.Fatal(err)
			}
			ci, err := inspect.Inspect(b)
			if err != nil || ci.ColorEncoding != c.ce || ci.ChromaSubsampling != c.ss {
				t.Errorf("%s thumbnail: %v %v (%v), want %v %v", c.dir, ci.ColorEncoding, ci.ChromaSubsampling, err, c.ce, c.ss)
			}
		}
	}
}
