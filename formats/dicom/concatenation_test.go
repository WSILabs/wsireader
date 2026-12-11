package dicom_test

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/formats/dicom"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// 3DHISTECH-2 (openslide-testdata, CC0; local-only, 2.4 GB) stores level 0
// as a concatenation of two instances, 4_1 and 4_2, in extensionless files
// with no Dimension Organization Type and sparse per-frame positions (#28).
func threeDHistech2(t *testing.T) string {
	t.Helper()
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	dir := filepath.Join(base, "dicom", "3DHISTECH-2")
	if _, err := os.Stat(filepath.Join(dir, "4_2")); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	return dir
}

func TestConcatenationLevels(t *testing.T) {
	dir := threeDHistech2(t)
	list, err := dicom.ListWSMSeries(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].LevelCount != 10 || list[0].InstanceCount != 13 {
		t.Fatalf("list = %+v, want one series: 10 levels, 13 instances", list)
	}
	tl, err := dicom.OpenSeries(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	if n := len(tl.Pyramids()[0].Levels); n != 10 {
		t.Fatalf("%d levels, want 10", n)
	}
	l0, _ := tl.Level(0, 0)
	if l0.Size != (wsireader.Size{W: 267776, H: 370688}) || dicom.LevelParts(tl, 0) != 2 {
		t.Errorf("level 0: size %v, %d parts; want 267776x370688 from 2 parts", l0.Size, dicom.LevelParts(tl, 0))
	}
	// 25,264 frames in 4_1 and 16,118 in 4_2, every one placed.
	if a, b := len(dicom.PartTiles(tl, 0, 0)), len(dicom.PartTiles(tl, 0, 1)); a != 25264 || b != 16118 {
		t.Errorf("level 0 tiles by part = %d, %d; want 25264, 16118", a, b)
	}
}

// Each sampled level-0 tile, from either part, matches level 1 (a separate
// instance) at the same place, after a 2x downsample: the frames of both
// parts land where the level above says the tissue is. A frame-offset or
// position mistake puts the wrong tile there, which the shifted comparison
// shows is easy to tell apart.
func TestConcatenationRegistration(t *testing.T) {
	dir := threeDHistech2(t)
	tl, err := dicom.OpenSeries(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	s, err := wsireader.OpenFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l0, l1 := s.Levels()[0], s.Levels()[1]
	const ts = 512

	for part := 0; part < 2; part++ {
		tiles := dicom.PartTiles(tl, 0, part)
		checked := 0
		for i := 0; i < len(tiles) && checked < 8; i += len(tiles)/64 + 1 {
			tx, ty := tiles[i][0], tiles[i][1]
			// Level 1 must hold this place too (its tile and the shifted one).
			if !dicom.HasTile(tl, 1, tx/2, ty/2) || !dicom.HasTile(tl, 1, tx/2+1, ty/2) {
				continue
			}
			a, err := l0.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: tx * ts, Y: ty * ts}, Size: wsireader.Size{W: ts, H: ts}}, wsireader.WithFormat(decoder.PixelFormatRGB))
			if err != nil {
				testutil.SkipIfNoDecode(t, err)
				t.Fatal(err)
			}
			if stddev(a) < 8 {
				continue // background: matches anything
			}
			half := downsample2(a)
			b, err := l1.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: tx * ts / 2, Y: ty * ts / 2}, Size: wsireader.Size{W: ts / 2, H: ts / 2}}, wsireader.WithFormat(decoder.PixelFormatRGB))
			if err != nil {
				testutil.SkipIfNoDecode(t, err)
				t.Fatal(err)
			}
			shifted, err := l1.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: tx*ts/2 + ts/2, Y: ty * ts / 2}, Size: wsireader.Size{W: ts / 2, H: ts / 2}}, wsireader.WithFormat(decoder.PixelFormatRGB))
			if err != nil {
				testutil.SkipIfNoDecode(t, err)
				t.Fatal(err)
			}
			mad, wrong := meanAbsDiff(half, b), meanAbsDiff(half, shifted)
			t.Logf("part %d tile (%d,%d): MAD %.1f vs level 1, %.1f vs the next tile over", part+1, tx, ty, mad, wrong)
			if mad > 8 || mad*2 > wrong {
				t.Errorf("part %d tile (%d,%d): MAD %.1f vs level 1 (%.1f shifted): misplaced?", part+1, tx, ty, mad, wrong)
			}
			checked++
		}
		if checked < 4 {
			t.Errorf("part %d: only %d tissue tiles checked", part+1, checked)
		}
	}
}

func downsample2(a *decoder.Image) []byte {
	w, h := a.Width/2, a.Height/2
	out := make([]byte, w*h*3)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			for c := 0; c < 3; c++ {
				s := int(a.Pix[(2*y)*a.Stride+(2*x)*3+c]) + int(a.Pix[(2*y)*a.Stride+(2*x+1)*3+c]) +
					int(a.Pix[(2*y+1)*a.Stride+(2*x)*3+c]) + int(a.Pix[(2*y+1)*a.Stride+(2*x+1)*3+c])
				out[(y*w+x)*3+c] = byte((s + 2) / 4)
			}
		}
	}
	return out
}

func meanAbsDiff(a []byte, b *decoder.Image) float64 {
	var sum float64
	w := b.Width
	for y := 0; y < b.Height; y++ {
		for x := 0; x < w*3; x++ {
			sum += math.Abs(float64(a[y*w*3+x]) - float64(b.Pix[y*b.Stride+x]))
		}
	}
	return sum / float64(b.Width*b.Height*3)
}

func stddev(a *decoder.Image) float64 {
	var s, s2, n float64
	for y := 0; y < a.Height; y++ {
		for x := 0; x < a.Width*3; x++ {
			v := float64(a.Pix[y*a.Stride+x])
			s += v
			s2 += v * v
			n++
		}
	}
	m := s / n
	return math.Sqrt(s2/n - m*m)
}
