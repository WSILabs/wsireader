package dicom

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// manyFrames is an instance whose walk takes several reads of walkWindow.
func manyFrames() ([][]byte, []byte) {
	frames := make([][]byte, 30000)
	for i := range frames {
		frames[i] = []byte{byte(i), byte(i >> 8)}
	}
	return frames, append([]byte("HDR"), buildEncapsulated(frames)...)
}

// cancelReader cancels a context after its first read of the items.
type cancelReader struct {
	r      io.ReaderAt
	first  int64
	cancel context.CancelFunc
	once   sync.Once
}

func (c *cancelReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	if off >= c.first {
		c.once.Do(c.cancel)
	}
	return n, err
}

// A walk stopped partway returns ctx's error and records nothing: the
// level still needs a walk, and the next one starts over and reads every
// frame (#220).
func TestWalkStoppedPartway(t *testing.T) {
	frames, blob := manyFrames()
	pd := locate(t, blob)
	ctx, cancel := context.WithCancel(context.Background())
	cr := &cancelReader{r: bytes.NewReader(blob), first: pd.ValueOffset + 8, cancel: cancel}
	fi, err := newFrameIndex(cr, int64(len(blob)), pd)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := fi.walkContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped walk: %v, want context.Canceled", err)
	}
	if s := fi.indexState(); s != wsireader.IndexNeeded || fi.walkOffsets != nil || fi.walkErr != nil {
		t.Errorf("after the stopped walk: %v, %d offsets, %v", s, len(fi.walkOffsets), fi.walkErr)
	}
	if _, ok := fi.knownMaxLength(); ok {
		t.Error("the largest frame is known after a stopped walk")
	}
	for _, i := range []int{0, len(frames) - 1} {
		if got, err := fi.frame(i); err != nil || !bytes.Equal(got, frames[i]) {
			t.Errorf("frame %d after the stopped walk: % x, %v", i, got, err)
		}
	}
	if s := fi.indexState(); s != wsireader.IndexBuilt {
		t.Errorf("after the next walk: %v", s)
	}
	if offs, _, _ := fi.walk(); len(offs) != len(frames) {
		t.Errorf("%d frames walked, want %d", len(offs), len(frames))
	}
	// A ctx already done reads nothing.
	fresh := newIndex(t, blob, pd)
	done, stop := context.WithCancel(context.Background())
	stop()
	if _, _, err := fresh.walkContext(done); !errors.Is(err, context.Canceled) || fresh.indexState() != wsireader.IndexNeeded {
		t.Errorf("a done ctx: %v, %v", err, fresh.indexState())
	}
}

// A read that comes while a walk is held, and then stopped, walks the
// level itself and gets its frame, whether it waited on the walk's lock or
// came after it (run under -race).
func TestReadAfterStoppedWalk(t *testing.T) {
	frames, blob := manyFrames()
	pd := locate(t, blob)
	h := &heldReader{r: bytes.NewReader(blob), first: pd.ValueOffset + 8, started: make(chan struct{}), release: make(chan struct{})}
	fi, err := newFrameIndex(h, int64(len(blob)), pd)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	warmed := make(chan error)
	go func() {
		_, _, err := fi.walkContext(ctx)
		warmed <- err
	}()
	<-h.started // the walk holds the lock, in its first read
	read := make(chan []byte)
	go func() {
		b, err := fi.frame(len(frames) - 1)
		if err != nil {
			t.Error(err)
		}
		read <- b
	}()
	cancel()
	close(h.release)
	if err := <-warmed; !errors.Is(err, context.Canceled) {
		t.Errorf("the stopped walk: %v", err)
	}
	if b := <-read; !bytes.Equal(b, frames[len(frames)-1]) {
		t.Errorf("the waiting read got % x", b)
	}
	if s := fi.indexState(); s != wsireader.IndexBuilt {
		t.Errorf("after: %v", s)
	}
}

// A stopped walk stores nothing in the frame-index cache; the next one
// does.
func TestStoppedWalkNotCached(t *testing.T) {
	freshIndexCache(t)
	p, _ := writeInstance(t, t.TempDir(), "a.dcm", cacheFrames)
	fi := openFileIndex(t, p, cacheInstance)
	done, stop := context.WithCancel(context.Background())
	stop()
	if _, _, err := fi.walkContext(done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if n, _ := indexCacheUsage(); n != 0 {
		t.Errorf("%d entries after a stopped walk", n)
	}
	checkFrames(t, fi, cacheFrames)
	if n, _ := indexCacheUsage(); n != 1 {
		t.Errorf("%d entries after the walk", n)
	}
}

// WarmLevelContext stops with ctx, leaving the level needed; WarmLevel
// then indexes it.
func TestWarmLevelContext(t *testing.T) {
	enc := append([]byte("HDR"), buildEncapsulated(testFrames)...)
	vol := idicom.Instance{
		SOPClassUID: idicom.WSMStorageUID, SeriesUID: "S1",
		ImageType:      []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"},
		TransferSyntax: "1.2.840.10008.1.2.4.50",
		TotalCols:      6, TotalRows: 2, TileCols: 2, TileRows: 2,
		NumFrames: 3, DimOrg: "TILED_FULL",
		SamplesPerPixel: 3, Photometric: "YBR_FULL_422", BitsAllocated: 8,
	}
	vol.PixelData = locate(t, enc)
	tl, err := openSeriesFromInstances([]idicom.Instance{vol}, blobOpener(map[string][]byte{"": enc}, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	done, stop := context.WithCancel(context.Background())
	stop()
	if err := tl.WarmLevelContext(done, 0, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("a done ctx: %v", err)
	}
	if s := tl.ImageIndexState(0, 0); s != wsireader.IndexNeeded {
		t.Errorf("after the stopped warm: %v", s)
	}
	if err := tl.WarmLevel(0, 0); err != nil {
		t.Fatal(err)
	}
	if s := tl.ImageIndexState(0, 0); s != wsireader.IndexBuilt {
		t.Errorf("after WarmLevel: %v", s)
	}
	if err := tl.WarmLevelContext(done, 0, 0); err != nil {
		t.Errorf("an indexed level with a done ctx: %v, want nil (nothing to walk)", err)
	}
}
