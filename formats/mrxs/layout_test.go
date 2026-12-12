package mrxs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	"github.com/wsilabs/wsireader/internal/assocdecode"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// oracleDoc is testdata/oracle_regions.json: OpenSlide's read_region output
// (SHA-256 of RGBA) for regions of the MIRAX samples, and its level sizes.
type oracleDoc struct {
	Generator string `json:"generator"`
	Samples   map[string]struct {
		Levels  [][2]int `json:"levels"`
		Regions []struct {
			Level, X, Y, W, H int
			SHA256            string `json:"sha256"`
			Covered           int    `json:"covered"`
		} `json:"regions"`
	} `json:"samples"`
}

// composeRGBA renders a region of a level as OpenSlide does: units drawn in
// layout order, uncovered pixels transparent black.
func composeRGBA(t *testing.T, c *container, lv *zoomLevel, l *levelLayout, x0, y0, w, h int) (rgba []byte, covered int) {
	t.Helper()
	rgba = make([]byte, w*h*4)
	comp := map[string]wsireader.Compression{"JPEG": wsireader.CompressionJPEG, "PNG": wsireader.CompressionPNG}[lv.format]
	decoded := map[int]*decoder.Image{}
	for _, i := range l.intersecting(x0, y0, w, h) {
		u := l.units[i]
		img, ok := decoded[u.img]
		if !ok {
			b, err := c.read(lv.images[u.img].item)
			if err != nil {
				t.Fatal(err)
			}
			if img, err = assocdecode.ViaCodec(comp, b, decoder.DecodeOptions{Format: decoder.PixelFormatRGB}); err != nil {
				testutil.SkipIfNoDecode(t, err)
				t.Fatal(err)
			}
			decoded[u.img] = img
		}
		for y := 0; y < u.h; y++ {
			cy := u.y + y - y0
			if cy < 0 || cy >= h {
				continue
			}
			for x := 0; x < u.w; x++ {
				cx := u.x + x - x0
				if cx < 0 || cx >= w {
					continue
				}
				s := (u.srcY+y)*img.Stride + (u.srcX+x)*3
				d := (cy*w + cx) * 4
				copy(rgba[d:d+3], img.Pix[s:s+3])
				rgba[d+3] = 255
			}
		}
	}
	for i := 3; i < len(rgba); i += 4 {
		if rgba[i] == 255 {
			covered++
		}
	}
	return rgba, covered
}

// Phase 2 gate: every golden region of level 0 composes to exactly
// OpenSlide's pixels (same SHA-256), and the canvas is OpenSlide's level
// size (the 1/16 quick save excepted: a few pixels of blank margin).
func TestLayoutMatchesOpenSlide(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "oracle_regions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc oracleDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	ran := 0
	for name, s := range doc.Samples {
		path := filepath.Join(base, "mrxs", name+".mrxs")
		if !IsMRXS(path) {
			continue
		}
		ran++
		t.Run(name, func(t *testing.T) {
			c, err := openContainer(path)
			if err != nil {
				t.Fatal(err)
			}
			defer c.close()
			l, err := c.layoutLevel(0)
			if err != nil {
				t.Fatal(err)
			}
			want := s.Levels[0]
			if strings.HasSuffix(name, "Saved-1_16") {
				if l.width < want[0] || l.height < want[1] || l.width-want[0] > 8 || l.height-want[1] > 8 {
					t.Errorf("canvas %d×%d, want OpenSlide's %d×%d to within 8 px", l.width, l.height, want[0], want[1])
				}
			} else if l.width != want[0] || l.height != want[1] {
				t.Errorf("canvas %d×%d, OpenSlide's level 0 is %d×%d", l.width, l.height, want[0], want[1])
			}
			for _, r := range s.Regions {
				if r.Level != 0 {
					continue
				}
				rgba, covered := composeRGBA(t, c, &c.levels[0], l, r.X, r.Y, r.W, r.H)
				sum := sha256.Sum256(rgba)
				if got := hex.EncodeToString(sum[:]); got != r.SHA256 {
					t.Errorf("region (%d,%d) %d×%d: pixels differ from OpenSlide (covered %d px, OpenSlide %d)", r.X, r.Y, r.W, r.H, covered, r.Covered)
				}
			}
		})
	}
	if ran == 0 {
		t.Skip("no MRXS samples")
	}
}

func TestLayoutIntersecting(t *testing.T) {
	l := &levelLayout{binSize: 100, bins: map[[2]int][]int{}}
	l.add(unit{x: -50, y: 0, w: 100, h: 100}) // straddles a bin edge at 0
	l.add(unit{x: 90, y: 90, w: 30, h: 30})
	l.add(unit{x: 500, y: 500, w: 10, h: 10})
	for _, c := range []struct {
		x, y, w, h int
		want       []int
	}{
		{0, 0, 100, 100, []int{0, 1}},
		{-45, 10, 5, 5, []int{0}},
		{-60, 10, 5, 5, nil}, // just left of the unit
		{100, 100, 1, 1, []int{1}},
		{120, 120, 300, 300, nil},
		{0, 0, 1000, 1000, []int{0, 1, 2}},
		{0, 0, 0, 10, nil},
	} {
		got := l.intersecting(c.x, c.y, c.w, c.h)
		if len(got) != len(c.want) {
			t.Errorf("intersecting(%d,%d,%d,%d) = %v, want %v", c.x, c.y, c.w, c.h, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("intersecting(%d,%d,%d,%d) = %v, want %v", c.x, c.y, c.w, c.h, got, c.want)
				break
			}
		}
	}
	if floorDiv(-1, 100) != -1 || floorDiv(-100, 100) != -1 || floorDiv(99, 100) != 0 {
		t.Error("floorDiv rounds toward zero")
	}
}

// The synthetic slide: 2×2-image camera frames, cameras 0 and 1 scanned at
// (0,0) and (190,0). Images on unscanned cameras are skipped; the others sit
// at their camera's position plus their offset in the photo.
func TestLayoutSynthetic(t *testing.T) {
	c, err := openContainer(newSynthSlide().write(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	l, err := c.layoutLevel(0)
	if err != nil {
		t.Fatal(err)
	}
	// Images sorted by index: 0,1,2,3,8,9 -> grid (0,0),(1,0),(2,0),(3,0),(0,1),(1,1).
	// Cameras: images x 0-1 -> camera 0 at (0,0); x 2-3 -> camera 1 at (190,0).
	want := []unit{
		{img: 0, w: 100, h: 80, x: 0, y: 0},
		{img: 1, w: 100, h: 80, x: 100, y: 0},
		{img: 2, w: 100, h: 80, x: 190, y: 0},
		{img: 3, w: 100, h: 80, x: 290, y: 0},
		{img: 4, w: 100, h: 80, x: 0, y: 80},
		{img: 5, w: 100, h: 80, x: 100, y: 80},
	}
	if len(l.units) != len(want) {
		t.Fatalf("units = %+v", l.units)
	}
	for i := range want {
		if l.units[i] != want[i] {
			t.Errorf("unit %d = %+v, want %+v", i, l.units[i], want[i])
		}
	}
	// Canvas: (8/1)·100 − 3·10 = 770 wide, (4/1)·80 − 1·10 = 310 high.
	if l.width != 770 || l.height != 310 {
		t.Errorf("canvas %d×%d, want 770×310", l.width, l.height)
	}
	if _, err := c.layoutLevel(1); err == nil {
		t.Error("layoutLevel(1) succeeded before Phase 3 measures it")
	}
}
