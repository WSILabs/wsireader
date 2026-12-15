package ndpi

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/jpegturbo"
	"github.com/wsilabs/wsireader/internal/testutil"
)

func coefFixture(t *testing.T, name string) string {
	t.Helper()
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "sample_files")
	}
	p := filepath.Join(dir, "ndpi", name)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture missing: %s", p)
	}
	return p
}

// openTestTiler opens an NDPI file at the given tile size (0 = default).
// With coefficients false, every level takes the tjTransform path: the
// reference the coefficient path must match.
func openTestTiler(t *testing.T, path string, tile int, coefficients bool) *tiler {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	st, _ := f.Stat()
	cfg := &format.Config{}
	if tile > 0 {
		cfg.TileSize, cfg.HasTileSize = wsireader.Size{W: tile, H: tile}, true
	}
	r, err := openNDPI(f, st.Size(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	tl := r.(*tiler)
	t.Cleanup(func() { tl.Close() })
	if !coefficients {
		for _, lvl := range tl.levelImpls {
			if si, ok := lvl.(*strippedImage); ok {
				si.coefs = nil
			}
		}
	}
	return tl
}

// multiTileFrames reports whether a level's frames hold more than one tile,
// the levels where the coefficient path applies.
func multiTileFrames(l *strippedImage) bool {
	return l.frameSize.W > l.tileSize.W || l.frameSize.H > l.tileSize.H
}

// TestCoefficientTilesMatchCrop: on every level where frames hold several
// tiles, the coefficient path returns the tjTransform path's bytes (and
// errors), tile for tile, at three tile sizes. The full-walk check of every
// tile is done outside the test suite; this samples the first, middle and
// last rows, and in each the first 24 and last 8 tiles.
func TestCoefficientTilesMatchCrop(t *testing.T) {
	for _, name := range []string{"CMU-1.ndpi", "OS-2.ndpi", "Hamamatsu-1.ndpi"} {
		for _, tile := range []int{0, 256, 1024} {
			t.Run(fmt.Sprintf("%s/tile%d", name, tile), func(t *testing.T) {
				path := coefFixture(t, name)
				got := openTestTiler(t, path, tile, true)
				ref := openTestTiler(t, path, tile, false)
				checked, levels := 0, 0
				for li, lvl := range got.levelImpls {
					gl, ok := lvl.(*strippedImage)
					if !ok || !multiTileFrames(gl) {
						continue
					}
					levels++
					rl := ref.levelImpls[li].(*strippedImage)
					for _, ty := range []int{0, gl.grid.H / 2, gl.grid.H - 1} {
						for tx := 0; tx < gl.grid.W; tx++ {
							if tx >= 24 && tx < gl.grid.W-8 {
								continue
							}
							gb, gerr := gl.Tile(tx, ty)
							rb, rerr := rl.Tile(tx, ty)
							testutil.SkipIfNoDecode(t, rerr)
							if (gerr == nil) != (rerr == nil) || !bytes.Equal(gb, rb) {
								t.Fatalf("level %d tile (%d,%d): coefficient path (%d bytes, err %v) != Crop path (%d bytes, err %v)",
									li, tx, ty, len(gb), gerr, len(rb), rerr)
							}
							checked++
						}
					}
				}
				if levels == 0 {
					t.Skip("no level with multi-tile frames at this tile size")
				}
				if _, n := got.coefs.stats(); n == 0 {
					t.Error("coefficient cache never used")
				}
				t.Logf("%d tiles identical on %d levels", checked, levels)
			})
		}
	}
}

// TestCoefficientTilesConcurrent: many goroutines read tiles from the same
// frames while a one-byte budget evicts every frame as soon as another
// loads, including frames other goroutines are cropping. Every result must
// match the serial tjTransform path. Run with -race.
func TestCoefficientTilesConcurrent(t *testing.T) {
	path := coefFixture(t, "CMU-1.ndpi")
	got := openTestTiler(t, path, 0, true)
	ref := openTestTiler(t, path, 0, false)
	got.coefs.maxBytes = 1
	gl := got.levelImpls[0].(*strippedImage)
	rl := ref.levelImpls[0].(*strippedImage)
	if !multiTileFrames(gl) {
		t.Skip("level 0 frames hold one tile")
	}
	type pt struct{ x, y int }
	var pts []pt
	y0 := gl.grid.H / 2
	for y := y0; y < y0+3; y++ {
		for x := 0; x < min(gl.grid.W-1, 16); x++ {
			pts = append(pts, pt{x, y})
		}
	}
	want := map[pt][]byte{}
	for _, p := range pts {
		b, err := rl.Tile(p.x, p.y)
		testutil.SkipIfNoDecode(t, err)
		if err != nil {
			t.Fatal(err)
		}
		want[p] = b
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(g)))
			for k := 0; k < 60; k++ {
				p := pts[r.Intn(len(pts))]
				b, err := gl.Tile(p.x, p.y)
				if err != nil || !bytes.Equal(b, want[p]) {
					errs <- fmt.Errorf("goroutine %d tile %v: err %v, equal %v", g, p, err, bytes.Equal(b, want[p]))
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// testFrame decodes a small JPEG to coefficients for the cache unit tests.
func testFrame(t *testing.T) *jpegturbo.Frame {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 64, 64)), nil); err != nil {
		t.Fatal(err)
	}
	f, err := jpegturbo.OpenFrame(buf.Bytes())
	testutil.SkipIfNoDecode(t, err)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func frameOpen(f *jpegturbo.Frame) bool {
	_, err := f.Crop(jpegturbo.Region{Width: 8, Height: 8})
	return err == nil
}

func TestCoefCacheSharesOneLoad(t *testing.T) {
	c := newCoefFrameCache(1 << 30)
	f := testFrame(t) // here, not in load: t.Skip/Fatal must run on the test goroutine
	var loads atomic.Int32
	load := func() (*jpegturbo.Frame, error) {
		loads.Add(1)
		time.Sleep(20 * time.Millisecond)
		return f, nil
	}
	k := coefKey{level: 0, frameKey: frameKey{w: 64, h: 64}}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, err := c.acquire(k, load)
			if err != nil {
				t.Error(err)
				return
			}
			c.release(e)
		}()
	}
	wg.Wait()
	if n := loads.Load(); n != 1 {
		t.Errorf("%d loads for one key, want 1", n)
	}
	c.close()
}

func TestCoefCacheEvictionWaitsForRelease(t *testing.T) {
	f1, f2 := testFrame(t), testFrame(t)
	c := newCoefFrameCache(f1.Bytes()) // room for one frame
	k1 := coefKey{frameKey: frameKey{posX: 1}}
	k2 := coefKey{frameKey: frameKey{posX: 2}}
	e1, err := c.acquire(k1, func() (*jpegturbo.Frame, error) { return f1, nil })
	if err != nil {
		t.Fatal(err)
	}
	e2, err := c.acquire(k2, func() (*jpegturbo.Frame, error) { return f2, nil })
	if err != nil {
		t.Fatal(err)
	}
	if !e1.evicted {
		t.Fatal("first frame not evicted when the second exceeded the budget")
	}
	if !frameOpen(f1) {
		t.Fatal("evicted frame freed while still pinned")
	}
	c.release(e1)
	if frameOpen(f1) {
		t.Error("evicted frame not freed by its last release")
	}
	if b, n := c.stats(); n != 1 || b != f2.Bytes() {
		t.Errorf("stats = %d bytes, %d entries; want %d, 1", b, n, f2.Bytes())
	}
	c.release(e2)
	if !frameOpen(f2) {
		t.Error("cached frame freed on release")
	}
	c.close()
	if frameOpen(f2) {
		t.Error("close left an unpinned frame open")
	}
}

func TestCoefCacheDoesNotCacheFailures(t *testing.T) {
	c := newCoefFrameCache(1 << 30)
	k := coefKey{}
	boom := errors.New("boom")
	if _, err := c.acquire(k, func() (*jpegturbo.Frame, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	f := testFrame(t)
	loaded := false
	e, err := c.acquire(k, func() (*jpegturbo.Frame, error) { loaded = true; return f, nil })
	if err != nil || !loaded {
		t.Fatalf("second acquire: err %v, loaded %v", err, loaded)
	}
	c.release(e)
	c.close()
}

// TestCoefCacheLoadPanicReleasesWaiters: a load that panics still finishes
// its entry, so callers waiting on the same frame get an error instead of
// waiting forever (as they would in a server that recovers panics).
func TestCoefCacheLoadPanicReleasesWaiters(t *testing.T) {
	c := newCoefFrameCache(1 << 30)
	k := coefKey{}
	started, proceed := make(chan struct{}), make(chan struct{})
	go func() {
		defer func() { _ = recover() }()
		_, _ = c.acquire(k, func() (*jpegturbo.Frame, error) {
			close(started)
			<-proceed
			panic("load failed")
		})
	}()
	<-started
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() {
			_, err := c.acquire(k, func() (*jpegturbo.Frame, error) { return nil, errors.New("reloaded") })
			errs <- err
		}()
	}
	time.Sleep(20 * time.Millisecond) // let the waiters queue on the entry
	close(proceed)
	for i := 0; i < 4; i++ {
		select {
		case err := <-errs:
			if err == nil {
				t.Error("waiter got a frame from a load that panicked")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("waiter still blocked after the load panicked")
		}
	}
	if _, n := c.stats(); n != 0 {
		t.Errorf("%d entries left after the failed load", n)
	}
}

func TestCoefCacheClose(t *testing.T) {
	f := testFrame(t)
	c := newCoefFrameCache(1 << 30)
	e, err := c.acquire(coefKey{}, func() (*jpegturbo.Frame, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	c.close()
	if !frameOpen(f) {
		t.Fatal("close freed a frame still in use")
	}
	c.release(e)
	if frameOpen(f) {
		t.Error("frame in use at close not freed by its release")
	}
	if _, err := c.acquire(coefKey{}, func() (*jpegturbo.Frame, error) { return testFrame(t), nil }); !errors.Is(err, errCoefCacheClosed) {
		t.Errorf("acquire after close: err = %v", err)
	}
}

// TestSetReadBudgetSizesCache: the cache gets 1/coefCacheShare of the
// Slide's read budget, and lowering the budget evicts down to it.
func TestSetReadBudgetSizesCache(t *testing.T) {
	tl := openTestTiler(t, coefFixture(t, "CMU-1.ndpi"), 0, true)
	if tl.coefs.maxBytes != coefCacheBytes {
		t.Fatalf("default maxBytes = %d, want %d", tl.coefs.maxBytes, coefCacheBytes)
	}
	tl.SetReadBudget(512 << 20)
	if want := int64(512<<20) / coefCacheShare; tl.coefs.maxBytes != want {
		t.Fatalf("maxBytes = %d, want %d", tl.coefs.maxBytes, want)
	}
	l := tl.levelImpls[0].(*strippedImage)
	if !multiTileFrames(l) {
		t.Skip("level 0 frames hold one tile")
	}
	for x := 0; x < 2*l.frameSize.W/l.tileSize.W; x++ {
		_, err := l.Tile(x, l.grid.H/2)
		testutil.SkipIfNoDecode(t, err)
	}
	if b, n := tl.coefs.stats(); n == 0 || b == 0 {
		t.Fatalf("cache empty after reading two frames: %d bytes, %d entries", b, n)
	}
	tl.SetReadBudget(coefCacheShare) // 1 byte
	if b, n := tl.coefs.stats(); n != 0 || b != 0 {
		t.Errorf("after lowering the budget: %d bytes, %d entries; want 0, 0", b, n)
	}
}
