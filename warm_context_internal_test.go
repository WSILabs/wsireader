package wsireader

import (
	"context"
	"testing"
)

// ctxWarmReader is a reader whose Warm can be stopped: it records the ctx
// WarmLevelContext gets.
type ctxWarmReader struct {
	*knownPixelReader
	got context.Context
}

func (r *ctxWarmReader) WarmLevelContext(ctx context.Context, image, level int) error {
	r.got = ctx
	return nil
}

// unwrapTo wraps a reader, as the file and COG-WSI wrappers do.
type unwrapTo struct {
	*knownPixelReader
	inner any
}

func (u *unwrapTo) UnwrapReader() any { return u.inner }

type ctxKey struct{}

// Level.WarmContext passes its ctx to a reader that can stop, found
// directly or through the UnwrapReader chain, so a walk can be stopped
// partway (#220).
func TestWarmContextReachesTheReader(t *testing.T) {
	base := &knownPixelReader{levelSize: Size{W: 256, H: 256}, tileSize: Size{W: 256, H: 256}}
	inner := &ctxWarmReader{knownPixelReader: base}
	for name, r := range map[string]slideReader{
		"direct":  inner,
		"wrapped": &unwrapTo{knownPixelReader: base, inner: inner},
	} {
		inner.got = nil
		l := &Level{slide: &Slide{r: r}, plane: &Plane{}}
		ctx := context.WithValue(context.Background(), ctxKey{}, name)
		if err := l.WarmContext(ctx); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if inner.got != ctx {
			t.Errorf("%s: the reader got %v, not the caller's ctx", name, inner.got)
		}
	}
}
